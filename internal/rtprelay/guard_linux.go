//go:build linux

package rtprelay

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

// pollEvery is how often the guard reads the call state and Samsung IMS's pid.
const pollEvery = 2 * time.Second

// guard owns sipserverDebug, and the helper's place among processes: one helper at
// a time, outside the app's process group and cgroup.
type guard struct {
	send      func(kind byte, payload []byte)
	resetprop string
	pidfile   string
	// mu orders property changes; gen is the newest arm or disarm request, so a
	// waiting disarm gives way to a later arm.
	mu  sync.Mutex
	gen atomic.Int64
}

func newGuard(send func(kind byte, payload []byte)) *guard {
	return &guard{send: send, pidfile: filepath.Join(voice.StateDir, "voice.pid")}
}

// start replaces an older helper, leaves the app's process lifetime and says hello.
func (g *guard) start() Hello {
	g.replaceOld()
	escaped := escape()
	g.resetprop = findResetProp()
	return Hello{Armed: propArmed(), ResetProp: g.resetprop != "", Escaped: escaped, IMSPid: imsPid()}
}

// replaceOld stops the helper the pidfile names, if it is one, and takes its place.
// The old one exits without disarming: this one carries on.
func (g *guard) replaceOld() {
	if data, err := os.ReadFile(g.pidfile); err == nil {
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err == nil && pid > 1 && pid != os.Getpid() && isVoiceHelper(pid) {
			_ = syscall.Kill(pid, syscall.SIGTERM)
			for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err != nil {
					break
				}
			}
		}
	}
	_ = os.MkdirAll(voice.StateDir, 0o700)
	_ = os.WriteFile(g.pidfile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
}

func isVoiceHelper(pid int) bool {
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	return bytes.Contains(cmdline, []byte("libscr01pty.so")) && bytes.Contains(cmdline, []byte("voice"))
}

// escape leaves the app's session and cgroup, best effort: KernelSU's su runs the
// helper as the app's child, and Android kills an app's whole cgroup.
func escape() bool {
	_, _ = syscall.Setsid()
	escaped := false
	pid := []byte(strconv.Itoa(os.Getpid()))
	for _, procs := range []string{"/acct/cgroup.procs", "/sys/fs/cgroup/cgroup.procs"} {
		f, err := os.OpenFile(procs, os.O_WRONLY, 0)
		if err != nil {
			continue
		}
		if _, err := f.Write(pid); err == nil {
			escaped = true
		}
		_ = f.Close()
	}
	return escaped
}

// onTerm runs cleanup and exits 0 on SIGTERM, which a newer helper sends: the
// property stays as it is.
func onTerm(cleanup func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	go func() {
		<-signals
		cleanup()
		os.Exit(0)
	}()
}

func findResetProp() string {
	for _, path := range voice.ResetPropPaths {
		if info, err := os.Stat(path); err == nil && info.Mode()&0o111 != 0 {
			return path
		}
	}
	path, _ := exec.LookPath("resetprop")
	return path
}

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

func propArmed() bool {
	value, _ := run("getprop", voice.SipServerDebugProp)
	return strings.TrimSpace(value) == "true"
}

// callIdle is true only when telephony says every phone is idle.
func callIdle() bool {
	registry, err := run("dumpsys", "telephony.registry")
	if err != nil {
		return false
	}
	idle, known := voice.CallIdle(registry)
	return idle && known
}

func waitIdle() {
	for !callIdle() {
		time.Sleep(pollEvery)
	}
}

// setProp sets the property in memory only (-n: the property service refuses it
// otherwise) and checks it took.
func (g *guard) setProp(value string) error {
	if _, err := run(g.resetprop, "-n", voice.SipServerDebugProp, value); err != nil {
		return err
	}
	if got, _ := run("getprop", voice.SipServerDebugProp); strings.TrimSpace(got) != value {
		return syscall.EPERM
	}
	return nil
}

func (g *guard) sendState() {
	state := byte(0)
	if propArmed() {
		state = 1
	}
	g.send(KindProp, []byte{state})
}

// request numbers an arm or disarm in the order the companion sent them; call it
// before starting the goroutine, whose start order is not the companion's.
func (g *guard) request() int64 { return g.gen.Add(1) }

// arm sets the property, only with no call up: it must not change during a call.
func (g *guard) arm(gen int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if gen != g.gen.Load() {
		return
	}
	defer g.sendState()
	switch {
	case g.resetprop == "":
		g.send(KindError, []byte("arm: resetprop missing"))
	case !callIdle():
		g.send(KindError, []byte("arm: a call is up"))
	default:
		if err := g.setProp("true"); err != nil {
			g.send(KindError, []byte("arm: "+ErrnoName(err)))
		}
	}
}

// disarm clears the property once no call is up, unless a later request came.
func (g *guard) disarm(gen int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if gen != g.gen.Load() {
		return
	}
	for !callIdle() {
		time.Sleep(pollEvery)
		if gen != g.gen.Load() {
			return
		}
	}
	g.clear()
	g.sendState()
}

// clear unsets an armed property; the caller holds mu and has checked for idle.
func (g *guard) clear() {
	if g.resetprop == "" || !propArmed() {
		return
	}
	if err := g.setProp("false"); err != nil {
		g.send(KindError, []byte("disarm: "+ErrnoName(err)))
	}
}

// finish disarms, once idle, and gives up the pidfile if it is still ours.
func (g *guard) finish() {
	g.gen.Add(1)
	g.mu.Lock()
	g.clear()
	g.mu.Unlock()
	if data, err := os.ReadFile(g.pidfile); err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(os.Getpid()) {
		_ = os.Remove(g.pidfile)
	}
}

// watchIMS tells of each new Samsung IMS process, which forgets the switches' effect.
func (g *guard) watchIMS(last string) {
	for {
		time.Sleep(pollEvery)
		if pid := imsPid(); pid != "" && pid != last {
			g.send(KindIMS, []byte(pid))
			last = pid
		} else if pid == "" {
			last = ""
		}
	}
}

// imsPid is Samsung IMS's pid, from /proc.
func imsPid() string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		if name[0] < '0' || name[0] > '9' {
			continue
		}
		cmdline, err := os.ReadFile("/proc/" + name + "/cmdline")
		if err != nil {
			continue
		}
		if first, _, _ := bytes.Cut(cmdline, []byte{0}); string(first) == "com.sec.imsservice" {
			return name
		}
	}
	return ""
}
