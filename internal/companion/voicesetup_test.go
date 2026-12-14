//go:build companion

package companion

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

// scriptedShell answers the probe from a list, the last answer repeating, and
// records every other command.
type scriptedShell struct {
	probes   []string
	commands []string
}

func (s *scriptedShell) run(_ context.Context, command string) (string, error) {
	if command == voice.ProbeCommand {
		answer := s.probes[0]
		if len(s.probes) > 1 {
			s.probes = s.probes[1:]
		}
		return answer, nil
	}
	s.commands = append(s.commands, command)
	return "", nil
}

func always() bool { return true }

func TestVoiceSetupRefusesAnotherOverlay(t *testing.T) {
	apk := filepath.Join(t.TempDir(), "voice-cinnamon.apk")
	if err := os.WriteFile(apk, []byte("not the proven overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := &scriptedShell{probes: []string{"overlay=false\nims=100\n"}}
	v := &voiceSetup{shell: shell.run, overlayAPK: apk}
	ok, detail := v.run(t.Context(), always)
	if ok || detail != notSetUpForCalls || len(shell.commands) != 0 {
		t.Fatalf("%v %q %v", ok, detail, shell.commands)
	}
}

func TestVoiceSetupFixesIMSOnlyWhenASwitchIsOff(t *testing.T) {
	saved := []time.Duration{imsPollEvery, imsRestartMax}
	imsPollEvery, imsRestartMax = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { imsPollEvery, imsRestartMax = saved[0], saved[1] })

	ready := &scriptedShell{probes: []string{readyProbe}}
	if ok, detail := (&voiceSetup{shell: ready.run}).run(t.Context(), always); !ok || detail != "" || len(ready.commands) != 0 {
		t.Fatalf("ready: %v %q %v", ok, detail, ready.commands)
	}

	off := `overlay=true
ims=100
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="false" />
`
	restarted := `overlay=true
ims=200
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="true" />
`
	shell := &scriptedShell{probes: []string{off, off, restarted}}
	v := &voiceSetup{shell: shell.run}
	ok, detail := v.run(t.Context(), always)
	if !ok || detail != "" {
		t.Fatalf("%v %q", ok, detail)
	}
	if len(shell.commands) != 2 || shell.commands[0] != voice.IMSSwitchFixCommand("100") || shell.commands[1] != voice.IMSKickCommand {
		t.Fatalf("commands: %q", shell.commands)
	}
	if v.fixedIMSPid != "200" {
		t.Errorf("pid %q", v.fixedIMSPid)
	}
}

func TestVoiceSetupRestartsIMSOncePerProcess(t *testing.T) {
	saved := []time.Duration{imsPollEvery, imsRestartMax}
	imsPollEvery, imsRestartMax = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { imsPollEvery, imsRestartMax = saved[0], saved[1] })

	stillOff := `overlay=true
ims=200
<boolean name="enableIms" value="true" />
<boolean name="enableServiceVolte" value="false" />
`
	shell := &scriptedShell{probes: []string{"overlay=true\nims=100\n", stillOff}}
	v := &voiceSetup{shell: shell.run}
	for range 3 {
		if ok, _ := v.run(t.Context(), always); ok {
			t.Fatal("ready with VoLTE off")
		}
	}
	fixes := 0
	for _, command := range shell.commands {
		if command == voice.IMSSwitchFixCommand("100") || command == voice.IMSSwitchFixCommand("200") {
			fixes++
		}
	}
	if fixes != 1 {
		t.Fatalf("restarted Samsung IMS %d times: %q", fixes, shell.commands)
	}
}

func TestVoiceSetupDoesNothingDuringACall(t *testing.T) {
	shell := &scriptedShell{probes: []string{"overlay=false\n"}}
	ok, detail := (&voiceSetup{shell: shell.run}).run(t.Context(), func() bool { return false })
	if ok || detail != waitingForCall || len(shell.commands) != 0 || len(shell.probes) != 1 {
		t.Fatalf("%v %q %v", ok, detail, shell.commands)
	}
}

// A stock image that is already SMS capable is left alone with Enable SMS off.
func TestVoiceSetupLeavesAnSMSCapableStockImage(t *testing.T) {
	stock := readyProbe + "smscap=true\ncinsha=" + voice.StockCinnamonSHA + "\n"
	shell := &scriptedShell{probes: []string{stock}}
	v := &voiceSetup{shell: shell.run, wantSMS: func() bool { return false }}
	for range 3 {
		if ok, detail := v.run(t.Context(), always); !ok || detail != "" {
			t.Fatalf("%v %q", ok, detail)
		}
	}
	if len(shell.commands) != 0 {
		t.Fatalf("commands: %q", shell.commands)
	}
}

func TestVoiceSetupSwitchesToTheSMSOverlayOnce(t *testing.T) {
	assets := filepath.Join("..", "..", "android", "companion", "src", "main", "assets")
	smsAPK := filepath.Join(assets, "voice-sms-cinnamon.apk")
	if _, err := os.Stat(smsAPK); err != nil {
		t.Skip("no SMS overlay asset")
	}
	saved := []time.Duration{overlaySettle, phoneRestart}
	overlaySettle, phoneRestart = time.Millisecond, time.Millisecond
	t.Cleanup(func() { overlaySettle, phoneRestart = saved[0], saved[1] })

	voiceBound := readyProbe + "cinsha=" + voice.OurCinnamonSHA + "\n"
	shell := &scriptedShell{probes: []string{voiceBound}}
	v := &voiceSetup{shell: shell.run, overlayAPK: filepath.Join(assets, "voice-cinnamon.apk"),
		smsOverlayAPK: smsAPK, wantSMS: func() bool { return true }}
	// The device does not take it (still the voice one): one try in 10 minutes.
	for range 3 {
		if ok, _ := v.run(t.Context(), always); !ok {
			t.Fatal("voice broken by the SMS switch")
		}
	}
	binds := 0
	for _, command := range shell.commands {
		if command == voice.OverlayBindCommand(smsAPK, voice.OurSMSCinnamonSHA) {
			binds++
		}
	}
	if binds != 1 || v.smsDetail != "Waiting to switch the overlay again" {
		t.Fatalf("%d binds, %q: %q", binds, v.smsDetail, shell.commands)
	}
	if shell.commands[1] != voice.OverlayEnableCommand(true) {
		t.Errorf("not disabled first: %q", shell.commands[1])
	}

	// Without the asset: the voice overlay stays, and the SMS state says why.
	missing := &voiceSetup{shell: (&scriptedShell{probes: []string{voiceBound}}).run,
		smsOverlayAPK: filepath.Join(t.TempDir(), "none.apk"), wantSMS: func() bool { return true }}
	if ok, _ := missing.run(t.Context(), always); !ok || missing.smsDetail != "This companion has no SMS overlay: update it" {
		t.Fatalf("missing: %v %q", ok, missing.smsDetail)
	}
}
