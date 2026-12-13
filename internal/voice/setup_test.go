package voice

import (
	"os/exec"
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
	if ready != (Probe{VoiceCapable: true, IMSEnabled: true, VoLTEEnabled: true, Registered: true, IMSPid: "4321"}) {
		t.Errorf("%+v", ready)
	}
	off := ParseProbe(`overlay=false
ims=
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="false" />
registered=0`)
	if off != (Probe{IMSEnabled: true}) {
		t.Errorf("%+v", off)
	}
	if got := ParseProbe("overlay=Error: no such resource\nims=12 34"); got != (Probe{}) {
		t.Errorf("%+v", got)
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
	if !strings.Contains(OverlayBindCommand(path), Quote(path)) {
		t.Error("bind command does not quote the path")
	}
	if !strings.Contains(IMSSwitchFixCommand("123"), "kill '123'") {
		t.Error(IMSSwitchFixCommand("123"))
	}
}

// The commands are at least valid sh.
func TestCommandsParse(t *testing.T) {
	for _, command := range []string{ProbeCommand, OverlayBindCommand("/a/b.apk"), OverlayEnableCommand,
		PhoneRestartCommand, IMSSwitchFixCommand("1"), IMSKickCommand} {
		if out, err := exec.Command("/bin/sh", "-n", "-c", command).CombinedOutput(); err != nil {
			t.Errorf("%v: %s\n%s", err, out, command)
		}
	}
}
