//go:build companion

package companion

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/netmode"
	"github.com/Alex4386/scr01tray/internal/rtprelay"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestVoLTESetupDefaultsOn(t *testing.T) {
	if !netmode.VoLTESetup(nil) || !netmode.VoLTESetup(netmode.DefaultPolicy()) || !netmode.VoLTESetup(&pb.CallPolicy{}) {
		t.Fatal("unset is not on")
	}
	if netmode.VoLTESetup(&pb.CallPolicy{VolteSetup: proto.Bool(false)}) {
		t.Fatal("off reads on")
	}
	dir := t.TempDir()
	if _, err := NewPolicyStore(dir).Set(&pb.CallPolicy{VolteSetup: proto.Bool(false)}); err != nil {
		t.Fatal(err)
	}
	if got := NewPolicyStore(dir).Get(); got.VolteSetup == nil || got.GetVolteSetup() {
		t.Fatalf("not kept: %v", got)
	}
}

// commandsBut is what the engine's shell ran apart from the read-only probe.
func commandsBut(e *engine, skip string) []string {
	var out []string
	for _, c := range e.shell.list() {
		if c != skip {
			out = append(out, c)
		}
	}
	return out
}

func TestVoLTESetupOffOnlyChecks(t *testing.T) {
	var on atomic.Bool
	e := newEngine(t, false, nil, func(cfg *AudioConfig) { cfg.VoLTESetup = on.Load })
	// Off: the pass reads the setup, and call audio still arms when it is there.
	e.ready(t)
	e.audio.Recheck()
	time.Sleep(50 * time.Millisecond)
	if changed := commandsBut(e, voice.ProbeCommand); len(changed) != 0 {
		t.Fatalf("applied while off: %q", changed)
	}
	if ok, detail := e.audio.VoiceSetup(); !ok {
		t.Fatalf("ready setup reads %q", detail)
	}

	// On: a pass runs at once, with the persistent fixes and the kick.
	on.Store(true)
	e.audio.PolicyChanged()
	waitFor(t, "setup pass", func() bool { return e.shell.has(voice.IMSKickCommand) && e.shell.has(voice.PersistProbeCommand) })

	// Off again: nothing more is applied, nothing undone.
	on.Store(false)
	e.audio.PolicyChanged()
	before := len(commandsBut(e, voice.ProbeCommand))
	time.Sleep(50 * time.Millisecond)
	e.audio.Recheck()
	time.Sleep(50 * time.Millisecond)
	if after := commandsBut(e, voice.ProbeCommand); len(after) != before {
		t.Fatalf("ran after turning off: %q", after[before:])
	}
}

func TestVoiceSetupCheckSaysOff(t *testing.T) {
	shell := &scriptedShell{probes: []string{"overlay=true\nims=100\n" +
		"<boolean name=\"enableIms\" value=\"true\" />\n<boolean name=\"enableServiceVolte\" value=\"false\" />\n"}}
	v := &voiceSetup{shell: shell.run}
	ok, detail := v.check(t.Context())
	if ok || !strings.HasPrefix(detail, volteSetupOff) || len(shell.commands) != 0 {
		t.Fatalf("%v %q %q", ok, detail, shell.commands)
	}
}

// imsDevice is Samsung IMS as the reregister sees it: a pid, whether it is
// registered, and when it registers.
type imsDevice struct {
	mu         sync.Mutex
	pid        string
	registered bool
	// registersOn: "kick" (the first kick), "restart" (the kick of a new IMS), "phone", or "".
	registersOn string
	// busy: a call is up as the root shell's guard sees it.
	busy     bool
	commands []string
}

func (d *imsDevice) shell(_ context.Context, command string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if command == voice.ProbeCommand {
		count := "0"
		if d.registered {
			count = "1"
		}
		return "overlay=true\nims=" + d.pid + "\n" +
			"<boolean name=\"enableIms\" value=\"true\" />\n<boolean name=\"enableServiceVolte\" value=\"true\" />\n" +
			"registered=" + count + "\n", nil
	}
	if command == voice.IMSPidCommand {
		return d.pid + "\n", nil
	}
	d.commands = append(d.commands, command)
	switch command {
	case voice.IMSKickCommand:
		if d.registersOn == "kick" || d.registersOn == "restart" && d.pid != "100" {
			d.registered = true
		}
	case netmode.GuardedCommand(voice.IMSRestartCommand(d.pid)):
		if d.busy {
			return "busy=1\n", nil
		}
		d.pid = "200"
	case netmode.GuardedCommand(voice.PhoneRestartCommand):
		if d.busy {
			return "busy=1\n", nil
		}
		if d.registersOn == "phone" {
			d.registered = true
		}
	}
	return "", nil
}

func (d *imsDevice) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.commands...)
}

func shortReregister(t *testing.T) {
	saved := []time.Duration{reregisterKickWait, reregisterRestartWait, reregisterPollEvery, reregisterLockWait}
	reregisterKickWait, reregisterRestartWait, reregisterPollEvery = 20*time.Millisecond, 40*time.Millisecond, time.Millisecond
	reregisterLockWait = 5 * time.Second
	t.Cleanup(func() {
		reregisterKickWait, reregisterRestartWait, reregisterPollEvery, reregisterLockWait = saved[0], saved[1], saved[2], saved[3]
	})
}

// bareAudio is a CallAudio without its loop: only Reregister runs.
func bareAudio(shell Shell) *CallAudio {
	return &CallAudio{
		cfg:       AudioConfig{Root: func(context.Context) bool { return true }},
		setup:     &voiceSetup{shell: shell},
		setupLock: make(chan struct{}, 1),
		wake:      make(chan struct{}, 1),
		call:      &pb.Call{State: pb.Call_STATE_IDLE},
	}
}

// neverRestartsAndroid fails when a command could restart Android (a soft reboot).
func neverRestartsAndroid(t *testing.T, commands []string) {
	t.Helper()
	for _, c := range commands {
		kills := strings.Contains(c, "kill")
		for _, bad := range []string{"system_server", "zygote"} {
			if kills && strings.Contains(c, bad) {
				t.Fatalf("ran %q", c)
			}
		}
		for _, bad := range []string{"reboot", "ctl.restart", "ctl.stop", "killall", "stop zygote", "kill -9 1 "} {
			if strings.Contains(c, bad) {
				t.Fatalf("ran %q", c)
			}
		}
	}
}

// onlyAllowed fails unless every command is the kick, the guarded Samsung IMS
// restart of the IMS pid, or the guarded phone restart.
func onlyAllowed(t *testing.T, commands []string, imsPids ...string) {
	t.Helper()
	allowed := map[string]bool{
		voice.IMSKickCommand:                              true,
		netmode.GuardedCommand(voice.PhoneRestartCommand): true,
	}
	for _, pid := range imsPids {
		allowed[netmode.GuardedCommand(voice.IMSRestartCommand(pid))] = true
	}
	for _, c := range commands {
		if !allowed[c] {
			t.Fatalf("ran a command outside the allowed set: %q", c)
		}
	}
	neverRestartsAndroid(t, commands)
}

var (
	imsRestartCmd   = netmode.GuardedCommand(voice.IMSRestartCommand("100"))
	phoneRestartCmd = netmode.GuardedCommand(voice.PhoneRestartCommand)
)

func TestReregisterEscalates(t *testing.T) {
	shortReregister(t)
	cases := []struct {
		registersOn     string
		restartPhone    bool
		want            []string
		registered      bool
		canRestartPhone bool
		detail          string
	}{
		{"kick", true, []string{voice.IMSKickCommand}, true, false, "IMS registered"},
		{"restart", true, []string{voice.IMSKickCommand, imsRestartCmd, voice.IMSKickCommand}, true, false,
			"IMS registered after restarting Samsung IMS"},
		{"phone", false, []string{voice.IMSKickCommand, imsRestartCmd, voice.IMSKickCommand}, false, true,
			"IMS is still not registered after restarting Samsung IMS"},
		{"phone", true, []string{voice.IMSKickCommand, imsRestartCmd, voice.IMSKickCommand, phoneRestartCmd}, true, false,
			"IMS registered after restarting the phone service"},
		{"", true, []string{voice.IMSKickCommand, imsRestartCmd, voice.IMSKickCommand, phoneRestartCmd}, false, false,
			"IMS is still not registered after restarting the phone service"},
	}
	for _, c := range cases {
		device := &imsDevice{pid: "100", registersOn: c.registersOn}
		a := bareAudio(device.shell)
		result, err := a.Reregister(t.Context(), nil, nil, c.restartPhone)
		if err != nil {
			t.Fatal(err)
		}
		commands := device.list()
		if result.registered != c.registered || result.canRestartPhone != c.canRestartPhone || result.detail != c.detail ||
			strings.Join(commands, "\n") != strings.Join(c.want, "\n") {
			t.Fatalf("%s/%v: %+v %q", c.registersOn, c.restartPhone, result, commands)
		}
		onlyAllowed(t, commands, "100")
	}
}

// A call the root shell sees (before Android's callback says so) stops the restart.
func TestReregisterKillsOnlyWhileIdle(t *testing.T) {
	shortReregister(t)
	device := &imsDevice{pid: "100", busy: true}
	result, err := bareAudio(device.shell).Reregister(t.Context(), nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	commands := device.list()
	if result.restartedIMS || result.restartedPhone || result.canRestartPhone || result.detail != callDuringReregister ||
		strings.Join(commands, "\n") != strings.Join([]string{voice.IMSKickCommand, imsRestartCmd}, "\n") || device.pid != "100" {
		t.Fatalf("%+v %q", result, commands)
	}
	onlyAllowed(t, commands, "100")
}

// VoLTE Calls turned off during the wait: nothing is killed.
func TestReregisterStopsWhenTurnedOff(t *testing.T) {
	shortReregister(t)
	device := &imsDevice{pid: "100"}
	var on atomic.Bool
	on.Store(true)
	a := bareAudio(device.shell)
	registered := func(ctx context.Context) (bool, bool) {
		on.Store(false)
		return a.voiceRegistered(ctx)
	}
	result, err := a.Reregister(t.Context(), registered, on.Load, true)
	if err != nil {
		t.Fatal(err)
	}
	if commands := device.list(); result.detail != volteOffDuring || len(commands) != 1 || commands[0] != voice.IMSKickCommand {
		t.Fatalf("%+v %q", result, commands)
	}
	// Off before it starts: refused.
	if _, err := a.Reregister(t.Context(), nil, on.Load, false); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("off: %v", err)
	}
}

// Samsung IMS and the phone process are restarted at most once per cooldown, however
// often Re-register is pressed; the phone restart is still offered after a skip.
func TestReregisterCooldown(t *testing.T) {
	shortReregister(t)
	device := &imsDevice{pid: "100"}
	a := bareAudio(device.shell)
	if _, err := a.Reregister(t.Context(), nil, nil, false); err != nil {
		t.Fatal(err)
	}
	first := len(device.list())
	result, err := a.Reregister(t.Context(), nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	again := device.list()[first:]
	if result.restartedIMS || !result.canRestartPhone || len(again) != 1 || again[0] != voice.IMSKickCommand {
		t.Fatalf("again: %+v %q", result, again)
	}
	// The confirmed phone restart: the IMS restart is skipped, the phone restarted once.
	result, err = a.Reregister(t.Context(), nil, nil, true)
	if err != nil || !result.restartedPhone || result.canRestartPhone {
		t.Fatalf("phone: %+v %v", result, err)
	}
	result, err = a.Reregister(t.Context(), nil, nil, true)
	if err != nil || result.restartedPhone || result.canRestartPhone {
		t.Fatalf("phone again: %+v %v", result, err)
	}
	phones := 0
	for _, c := range device.list() {
		if c == phoneRestartCmd {
			phones++
		}
	}
	if phones != 1 {
		t.Fatalf("%d phone restarts: %q", phones, device.list())
	}
	onlyAllowed(t, device.list(), "100")
}

// A failed read after the kick says so, rather than that IMS is not running.
func TestReregisterProbeFailsAfterKick(t *testing.T) {
	shortReregister(t)
	device := &imsDevice{pid: "100"}
	probes := 0
	a := bareAudio(func(ctx context.Context, command string) (string, error) {
		if command == voice.ProbeCommand {
			probes++
			if probes > 1 {
				return "", errors.New("shell gone")
			}
		}
		return device.shell(ctx, command)
	})
	result, err := a.Reregister(t.Context(), func(context.Context) (bool, bool) { return false, true }, nil, false)
	if err != nil || result.detail != couldNotCheckSetup || result.restartedIMS {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestIMSRestartCommandKillsOnlyIMS(t *testing.T) {
	command := voice.IMSRestartCommand("1234")
	if !strings.Contains(command, "/proc/1234/cmdline") || !strings.Contains(command, voice.IMSServicePackage) ||
		!strings.HasSuffix(command, "kill '1234'") {
		t.Fatalf("%q", command)
	}
	neverRestartsAndroid(t, []string{command, voice.PhoneRestartCommand, voice.IMSKickCommand})
}

func TestReregisterImsRefused(t *testing.T) {
	shortTimes(t)
	shortReregister(t)
	device := &imsDevice{pid: "100", registersOn: "kick"}
	var root atomic.Bool
	root.Store(true)
	audio := NewCallAudio(AudioConfig{
		Shell: device.shell,
		Root:  func(context.Context) bool { return root.Load() },
		StartHelper: func(context.Context, string) (*rtprelay.Client, error) {
			return nil, errors.New("no helper in tests")
		},
		Every: time.Hour,
	})
	t.Cleanup(audio.Stop)
	policy := NewPolicyStore(t.TempDir())
	server := startServer(t, Config{Calls: &phone{}, Audio: audio, Policy: policy})
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	reregister := func() error {
		_, err := conn.Client.ReregisterIms(t.Context(), &pb.ReregisterImsRequest{})
		return err
	}

	capabilities, err := conn.Client.GetCapabilities(t.Context(), &pb.GetCapabilitiesRequest{})
	if err != nil || !capabilities.Capabilities.ImsReregister {
		t.Fatalf("capability: %v %v", capabilities, err)
	}

	root.Store(false)
	if err := reregister(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without root: %v", err)
	}
	root.Store(true)

	if _, err := policy.Set(&pb.CallPolicy{VolteSetup: proto.Bool(false)}); err != nil {
		t.Fatal(err)
	}
	if err := reregister(); status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != volteCallsOff {
		t.Fatalf("with VoLTE Calls off: %v", err)
	}
	if _, err := policy.Set(&pb.CallPolicy{}); err != nil {
		t.Fatal(err)
	}

	for _, state := range []pb.Call_State{pb.Call_STATE_RINGING, pb.Call_STATE_ACTIVE} {
		audio.SetCall(call(state))
		if err := reregister(); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("during a call (%s): %v", state, err)
		}
	}
	audio.SetCall(call(pb.Call_STATE_IDLE))

	// One at a time: while one waits for the setup, another is refused.
	if !audio.lockSetup(t.Context()) {
		t.Fatal("no lock")
	}
	first := make(chan error, 1)
	go func() { first <- reregister() }()
	waitFor(t, "first running", audio.reregistering.Load)
	if err := reregister(); status.Code(err) != codes.Aborted {
		audio.unlockSetup()
		t.Fatalf("second at once: %v", err)
	}
	audio.unlockSetup()
	if err := <-first; err != nil {
		t.Fatalf("first: %v", err)
	}
	neverRestartsAndroid(t, device.list())
}
