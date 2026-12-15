package voice

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseProbe(t *testing.T) {
	ready := ParseProbe(`overlay=true
ims=4321
    <boolean name="enableIms" value="true" />
    <boolean name="enableServiceVolte" value="true" />
registered=1
`)
	if ready != (Probe{VoiceCapable: true, IMSEnabled: true, VoLTEEnabled: true,
		HasIMSSwitch: true, HasVoLTESwitch: true, Registered: true, IMSPid: "4321"}) {
		t.Errorf("%+v", ready)
	}
	off := ParseProbe(`overlay=false
ims=
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="false" />
registered=0`)
	if off != (Probe{IMSEnabled: true, HasIMSSwitch: true, HasVoLTESwitch: true}) {
		t.Errorf("%+v", off)
	}
	if got := ParseProbe("overlay=Error: no such resource\nims=12 34"); got != (Probe{}) {
		t.Errorf("%+v", got)
	}
}

func TestProbeSwitches(t *testing.T) {
	on := "<boolean name=\"enableIms\" value=\"true\" />\n"
	volteOff := "<boolean name=\"enableServiceVolte\" value=\"false\" />\n"
	volteOn := "<boolean name=\"enableServiceVolte\" value=\"true\" />\n"
	for _, c := range []struct {
		output          string
		missing, offNow bool
	}{
		{"ims=1\n" + on + volteOn, false, false},
		{"ims=1\n" + on + volteOff, false, true},
		{"ims=1\n" + on, true, false},
		{"ims=1\n", true, false},
		{"ims=\n", false, false},
	} {
		p := ParseProbe(c.output)
		if p.SwitchesMissing() != c.missing || p.SwitchesOff() != c.offNow {
			t.Errorf("%q: missing %v off %v", c.output, p.SwitchesMissing(), p.SwitchesOff())
		}
	}
}

func TestCallIdle(t *testing.T) {
	for registry, want := range map[string][2]bool{
		"  mCallState=0\n  mCallIncomingNumber=\n": {true, true},
		"mCallState=1":               {false, true},
		"mCallState=2 mCallState=0":  {false, true},
		"mServiceState=... no state": {false, false},
	} {
		idle, known := CallIdle(registry)
		if idle != want[0] || known != want[1] {
			t.Errorf("%q: %v %v", registry, idle, known)
		}
	}
}

func TestQuoteKeepsOneWord(t *testing.T) {
	path := "/data/user/0/app/it's here/voice-cinnamon.apk"
	out, err := exec.Command("/bin/sh", "-c", "printf %s "+Quote(path)).Output()
	if err != nil || string(out) != path {
		t.Fatalf("%q %v", out, err)
	}
	if !strings.Contains(OverlayBindCommand(path, OurCinnamonSHA), Quote(path)) {
		t.Error("bind command does not quote the path")
	}
	if !strings.Contains(IMSSwitchFixCommand("123"), "kill '123'") {
		t.Error(IMSSwitchFixCommand("123"))
	}
}

// The commands are at least valid sh.
func TestCommandsParse(t *testing.T) {
	for _, command := range []string{ProbeCommand, OverlayBindCommand("/a/b.apk", OurSMSCinnamonSHA), OverlayEnableCommand(false), OverlayEnableCommand(true),
		PhoneRestartCommand, IMSSwitchFixCommand("1"), IMSKickCommand, IMSRestartCommand("1")} {
		if out, err := exec.Command("/bin/sh", "-n", "-c", command).CombinedOutput(); err != nil {
			t.Errorf("%v: %s\n%s", err, out, command)
		}
	}
}

// IMSRestartCommand kills the pid only when its cmdline is Samsung IMS: a pid that
// is system_server, zygote or gone is left alone (exit 3).
func TestIMSRestartCommandChecksCmdline(t *testing.T) {
	proc := t.TempDir()
	bin := t.TempDir()
	for pid, cmdline := range map[string]string{
		"100": IMSServicePackage + "\x00",
		"200": "system_server\x00",
		"300": "zygote64\x00-Xzygote\x00",
		"400": IMSServicePackage + ":remote\x00",
	} {
		if err := os.MkdirAll(filepath.Join(proc, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, pid, "cmdline"), []byte(cmdline), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(bin, "log")
	if err := os.WriteFile(filepath.Join(bin, "kill"), []byte("#!/bin/sh\necho \"kill $*\" >> \""+log+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pid    string
		killed bool
	}{{"100", true}, {"200", false}, {"300", false}, {"400", false}, {"999", false}} {
		_ = os.Remove(log)
		// kill is a shell builtin: the function stands in for it.
		cmd := exec.Command("/bin/sh", "-c", "kill() { \""+filepath.Join(bin, "kill")+"\" \"$@\"; }; "+imsRestartCommand(proc, c.pid))
		err := cmd.Run()
		logged, _ := os.ReadFile(log)
		if c.killed {
			if err != nil || string(logged) != "kill "+c.pid+"\n" {
				t.Errorf("pid %s: err=%v log=%q", c.pid, err, logged)
			}
			continue
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 3 || len(logged) != 0 {
			t.Errorf("pid %s: want exit 3 and no kill, got err=%v log=%q", c.pid, err, logged)
		}
	}
}

func TestParseProbeOverlayVariant(t *testing.T) {
	p := ParseProbe("overlay=true\nsmscap=true\ncinsha=" + OurSMSCinnamonSHA + "\nims=1\n")
	if !p.VoiceCapable || !p.SMSCapable || p.BoundSHA != OurSMSCinnamonSHA {
		t.Errorf("%+v", p)
	}
	if p := ParseProbe("smscap=Error\ncinsha=\n"); p.SMSCapable || p.BoundSHA != "" {
		t.Errorf("%+v", p)
	}
}

// fakeDevice runs OverlayBindCommand against fake tools: the Cinnamon target holds
// a SHA, mount and umount change it, and every change is logged.
func fakeDevice(t *testing.T, target, apk string) (run func(want string) (int, string), state func() string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("target", target)
	write("below", StockCinnamonSHA)
	write("apk", apk)
	write("pidof", "#!/bin/sh\nexit 1\n")
	write("mkdir", "#!/bin/sh\nexit 0\n")
	write("chmod", "#!/bin/sh\nexit 0\n")
	write("chcon", "#!/bin/sh\nexit 0\n")
	write("nsenter", "#!/bin/sh\nshift 4\nexec \"$@\"\n")
	write("cp", "#!/bin/sh\ncat \"$FAKE/apk\" > \"$FAKE/copied\"\n")
	write("sha256sum", "#!/bin/sh\ncase \"$1\" in *AccentColorCinnamonOverlay.apk) echo \"$(cat \"$FAKE/target\") $1\";; "+
		"*) [ -f \"$FAKE/copied\" ] && echo \"$(cat \"$FAKE/copied\") $1\";; esac\n")
	write("umount", "#!/bin/sh\necho umount >> \"$FAKE/log\"\ncat \"$FAKE/below\" > \"$FAKE/target\"\n")
	write("mount", "#!/bin/sh\necho mount >> \"$FAKE/log\"\ncat \"$FAKE/copied\" > \"$FAKE/target\"\n")
	run = func(want string) (int, string) {
		_ = os.Remove(filepath.Join(dir, "log"))
		cmd := exec.Command("/bin/sh", "-c", OverlayBindCommand("/data/app/voice-sms-cinnamon.apk", want))
		cmd.Env = append(os.Environ(), "FAKE="+dir, "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		code := 0
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		log, _ := os.ReadFile(filepath.Join(dir, "log"))
		return code, strings.Join(strings.Fields(string(log)), " ")
	}
	state = func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "target"))
		return string(data)
	}
	return run, state
}

func TestOverlayBindSwitchesOnlyBetweenOurVariants(t *testing.T) {
	for _, test := range []struct {
		name, target, apk, want string
		code                    int
		log, after              string
	}{
		{"stock to sms", StockCinnamonSHA, OurSMSCinnamonSHA, OurSMSCinnamonSHA, 0, "mount", OurSMSCinnamonSHA},
		{"voice to sms", OurCinnamonSHA, OurSMSCinnamonSHA, OurSMSCinnamonSHA, 0, "umount mount", OurSMSCinnamonSHA},
		{"sms to voice", OurSMSCinnamonSHA, OurCinnamonSHA, OurCinnamonSHA, 0, "umount mount", OurCinnamonSHA},
		{"already sms", OurSMSCinnamonSHA, OurSMSCinnamonSHA, OurSMSCinnamonSHA, 0, "", OurSMSCinnamonSHA},
		{"unknown overlay", strings.Repeat("ab", 32), OurSMSCinnamonSHA, OurSMSCinnamonSHA, ExitUnexpectedOverlay, "", strings.Repeat("ab", 32)},
		{"wrong asset", StockCinnamonSHA, strings.Repeat("cd", 32), OurSMSCinnamonSHA, 4, "", StockCinnamonSHA},
	} {
		run, state := fakeDevice(t, test.target, test.apk)
		code, log := run(test.want)
		if code != test.code || log != test.log || state() != test.after {
			t.Errorf("%s: exit %d, log %q, target %.8s", test.name, code, log, state())
		}
	}
}

// The overlay assets shipped with the companion are the ones the SHAs pin.
func TestOverlayAssetsMatchTheirSHAs(t *testing.T) {
	assets := filepath.Join("..", "..", "android", "companion", "src", "main", "assets")
	for name, want := range map[string]string{
		"voice-cinnamon.apk": OurCinnamonSHA, "voice-sms-cinnamon.apk": OurSMSCinnamonSHA,
	} {
		data, err := os.ReadFile(filepath.Join(assets, name))
		if err != nil {
			t.Logf("%s: %v (skipped)", name, err)
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: SHA-256 %s, the code pins %s", name, got, want)
		}
	}
	if pinned, err := os.ReadFile(filepath.Join("..", "..", "android", "voice-overlay", "sms", "SHA256")); err == nil {
		if got := strings.TrimSpace(string(pinned)); got != OurSMSCinnamonSHA {
			t.Errorf("android/voice-overlay/sms/SHA256 is %s, the code pins %s", got, OurSMSCinnamonSHA)
		}
	}
}
