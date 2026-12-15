//go:build companion

package companion

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

// scriptedShell answers the probe from a list, the last answer repeating, and
// records every other command.
type scriptedShell struct {
	probes   []string
	commands []string
	// fail makes these commands fail.
	fail map[string]bool
}

func (s *scriptedShell) run(_ context.Context, command string) (string, error) {
	if command == voice.PersistProbeCommand {
		return "", nil
	}
	if command == voice.ProbeCommand {
		answer := s.probes[0]
		if len(s.probes) > 1 {
			s.probes = s.probes[1:]
		}
		return answer, nil
	}
	s.commands = append(s.commands, command)
	if s.fail[command] {
		return "", errors.New("failed")
	}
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

	// Switches on: no fix, only the kick a new Samsung IMS needs.
	ready := &scriptedShell{probes: []string{readyProbe}}
	if ok, detail := (&voiceSetup{shell: ready.run}).run(t.Context(), always); !ok || detail != "" ||
		len(ready.commands) != 1 || ready.commands[0] != voice.IMSKickCommand {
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
	if v.fixedIMSPid != "200" || v.kickedIMSPid != "200" {
		t.Errorf("fixed %q, kicked %q", v.fixedIMSPid, v.kickedIMSPid)
	}
}

func TestVoiceSetupRestartsIMSOncePerProcess(t *testing.T) {
	saved := []time.Duration{imsPollEvery, imsRestartMax}
	imsPollEvery, imsRestartMax = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { imsPollEvery, imsRestartMax = saved[0], saved[1] })

	off := func(pid string) string {
		return "overlay=true\nims=" + pid + "\n" +
			"<boolean name=\"enableIms\" value=\"true\" />\n" +
			"<boolean name=\"enableServiceVolte\" value=\"false\" />\n"
	}
	shell := &scriptedShell{probes: []string{off("100"), off("200")}}
	v := &voiceSetup{shell: shell.run}
	for range 3 {
		if ok, detail := v.run(t.Context(), always); ok || detail != "Samsung IMS has VoLTE turned off" {
			t.Fatalf("%v %q", ok, detail)
		}
	}
	if fixes := count(shell.commands, voice.IMSSwitchFixCommand("100")) + count(shell.commands, voice.IMSSwitchFixCommand("200")); fixes != 1 {
		t.Fatalf("restarted Samsung IMS %d times: %q", fixes, shell.commands)
	}

	// IMS wrote its defaults back: after a while the fix is tried again.
	v.fixedAt = time.Now().Add(-fixBackoff[0])
	_, _ = v.run(t.Context(), always)
	if count(shell.commands, voice.IMSSwitchFixCommand("200")) != 1 {
		t.Fatalf("not tried again: %q", shell.commands)
	}
}

// An IMS that keeps writing VoLTE off back is restarted at most len(fixBackoff)
// times, spaced out; and one slow to come back is not restarted again next pass.
func TestVoiceSetupIMSFixBacksOff(t *testing.T) {
	saved := []time.Duration{imsPollEvery, imsRestartMax}
	imsPollEvery, imsRestartMax = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { imsPollEvery, imsRestartMax = saved[0], saved[1] })

	off := "overlay=true\nims=100\n" +
		"<boolean name=\"enableIms\" value=\"true\" />\n" +
		"<boolean name=\"enableServiceVolte\" value=\"false\" />\n"
	// The same pid throughout: IMS is slow, no new one shows within imsRestartMax.
	shell := &scriptedShell{probes: []string{off}}
	v := &voiceSetup{shell: shell.run}
	fixes := func() int { return count(shell.commands, voice.IMSSwitchFixCommand("100")) }
	for range 3 {
		_, _ = v.run(t.Context(), always)
	}
	if fixes() != 1 || v.fixedIMSPid != "100" || v.fixedAt.IsZero() {
		t.Fatalf("slow IMS: %d fixes, fixed %q", fixes(), v.fixedIMSPid)
	}
	// Within the second wait: left alone.
	v.fixedAt = time.Now().Add(-fixBackoff[0])
	_, _ = v.run(t.Context(), always)
	v.fixedAt = time.Now().Add(-fixBackoff[0])
	_, _ = v.run(t.Context(), always)
	if fixes() != 2 {
		t.Fatalf("second wait: %d fixes", fixes())
	}
	v.fixedAt = time.Now().Add(-fixBackoff[1])
	_, _ = v.run(t.Context(), always)
	// Past the last try: never again, however long it waits.
	v.fixedAt = time.Now().Add(-24 * time.Hour)
	_, _ = v.run(t.Context(), always)
	if fixes() != len(fixBackoff) {
		t.Fatalf("capped: %d fixes", fixes())
	}
	// The switches read on: the count starts over.
	shell.probes = []string{readyProbe}
	_, _ = v.run(t.Context(), always)
	if v.fixTries != 0 {
		t.Fatalf("tries %d", v.fixTries)
	}
}

// A kick that fails is tried once per Samsung IMS, and the engine's own kick after
// run does not repeat one run made.
func TestVoiceSetupFailedKickOnce(t *testing.T) {
	shell := &scriptedShell{probes: []string{readyProbe}, fail: map[string]bool{voice.IMSKickCommand: true}}
	v := &voiceSetup{shell: shell.run}
	for range 3 {
		_, _ = v.run(t.Context(), always)
		v.kick(t.Context())
	}
	if n := count(shell.commands, voice.IMSKickCommand); n != 1 {
		t.Fatalf("kicked %d times", n)
	}
	shell.probes = []string{strings.Replace(readyProbe, "ims=100", "ims=300", 1)}
	v.kick(t.Context())
	_, _ = v.run(t.Context(), always)
	if n := count(shell.commands, voice.IMSKickCommand); n != 2 {
		t.Fatalf("new IMS: kicked %d times", n)
	}
}

func count(commands []string, want string) int {
	n := 0
	for _, command := range commands {
		if command == want {
			n++
		}
	}
	return n
}

// Switches that already read on (they outlive a reboot) still get one kick for
// each new Samsung IMS, and a kick cut short by a call is made after it.
func TestVoiceSetupKicksEachNewIMSOnce(t *testing.T) {
	restarted := strings.Replace(readyProbe, "ims=100", "ims=300", 1)
	shell := &scriptedShell{probes: []string{readyProbe}}
	v := &voiceSetup{shell: shell.run}

	calls := 0
	callAfterProbe := func() bool { calls++; return calls == 1 }
	if ok, detail := v.run(t.Context(), callAfterProbe); ok || detail != waitingForCall || len(shell.commands) != 0 {
		t.Fatalf("during a call: %v %q %q", ok, detail, shell.commands)
	}
	for range 2 {
		if ok, detail := v.run(t.Context(), always); !ok || detail != "" {
			t.Fatalf("%v %q", ok, detail)
		}
	}
	shell.probes = []string{restarted}
	for range 2 {
		if ok, _ := v.run(t.Context(), always); !ok {
			t.Fatal("not ready")
		}
	}
	if count(shell.commands, voice.IMSKickCommand) != 2 || len(shell.commands) != 2 || v.kickedIMSPid != "300" {
		t.Fatalf("kicked %q: %q", v.kickedIMSPid, shell.commands)
	}
}

func TestVoiceSetupReportsMissingSwitches(t *testing.T) {
	noVoLTE := "overlay=true\nims=100\n<boolean name=\"enableIms\" value=\"true\" />\n"
	shell := &scriptedShell{probes: []string{noVoLTE}}
	ok, detail := (&voiceSetup{shell: shell.run}).run(t.Context(), always)
	if ok || detail != "Samsung IMS's settings have no VoLTE switch" {
		t.Fatalf("%v %q", ok, detail)
	}
	// Nothing to fix: no IMS restart, only the kick.
	if len(shell.commands) != 1 || shell.commands[0] != voice.IMSKickCommand {
		t.Fatalf("commands: %q", shell.commands)
	}
}

// A call that starts between binding the overlay and restarting the phone process
// leaves the restart pending: it is made once after the call.
func TestVoiceSetupRestartsThePhoneAfterACall(t *testing.T) {
	apk := filepath.Join("..", "..", "android", "companion", "src", "main", "assets", "voice-cinnamon.apk")
	if !overlayIsOurs(apk, voice.OurCinnamonSHA) {
		t.Skip("no voice overlay asset")
	}
	saved := []time.Duration{overlaySettle, phoneRestart}
	overlaySettle, phoneRestart = time.Millisecond, time.Millisecond
	t.Cleanup(func() { overlaySettle, phoneRestart = saved[0], saved[1] })

	shell := &scriptedShell{probes: []string{"overlay=false\nims=100\n", readyProbe}}
	v := &voiceSetup{shell: shell.run, overlayAPK: apk}
	// Idle is asked at the start, before binding, before enabling, then before the restart.
	calls := 0
	callBeforeRestart := func() bool { calls++; return calls != 4 }
	if ok, detail := v.run(t.Context(), callBeforeRestart); ok || detail != waitingForCall || !v.phoneRestartPending {
		t.Fatalf("%v %q %v: %q", ok, detail, v.phoneRestartPending, shell.commands)
	}
	if count(shell.commands, voice.PhoneRestartCommand) != 0 {
		t.Fatalf("restarted during a call: %q", shell.commands)
	}
	for range 2 {
		if ok, detail := v.run(t.Context(), always); !ok || detail != "" {
			t.Fatalf("%v %q", ok, detail)
		}
	}
	if count(shell.commands, voice.PhoneRestartCommand) != 1 || v.phoneRestartPending {
		t.Fatalf("commands: %q", shell.commands)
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
	// Only the one kick of a new Samsung IMS.
	if len(shell.commands) != 1 || shell.commands[0] != voice.IMSKickCommand {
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

// persist sets a carrier config key only when it reads wrong, once per phone
// process, and has Samsung IMS kicked again after a change.
func TestVoiceSetupPersistOncePerPhone(t *testing.T) {
	probe := "numeric=45006\nsub=3\nvt=1\novr=1\napnread=1\nimsapn=1\nphone=500\n" +
		"cc_carrier_volte_available_bool=carrier_volte_available_bool = false\n" +
		"cc_carrier_volte_provisioned_bool=Unknown command\n" +
		"cc_carrier_volte_provisioning_required_bool=carrier_volte_provisioning_required_bool = false\n"
	var sets []string
	shell := func(_ context.Context, command string) (string, error) {
		switch {
		case command == voice.PersistProbeCommand:
			return probe, nil
		case strings.Contains(command, "cc set-value"):
			sets = append(sets, command)
		}
		return "", nil
	}
	v := &voiceSetup{shell: shell, kickedIMSPid: "100"}
	for range 3 {
		v.persistAt = time.Time{}
		v.persist(t.Context(), always)
	}
	if len(sets) != 1 || sets[0] != "cmd phone cc set-value -s 0 -p carrier_volte_available_bool true" {
		t.Fatalf("sets %q", sets)
	}
	if v.kickedIMSPid != "" {
		t.Error("IMS not kicked again after a change")
	}
	// A new phone process: tried once more.
	probe = strings.Replace(probe, "phone=500", "phone=600", 1)
	v.persistAt = time.Time{}
	v.persist(t.Context(), always)
	if len(sets) != 2 {
		t.Fatalf("sets %q", sets)
	}
}

// A probe that fails is not run again every pass.
func TestVoiceSetupPersistProbeFailureWaits(t *testing.T) {
	probes := 0
	shell := func(_ context.Context, command string) (string, error) {
		if command == voice.PersistProbeCommand {
			probes++
			return "", errors.New("failed")
		}
		return "", nil
	}
	v := &voiceSetup{shell: shell}
	v.persist(t.Context(), always)
	v.persist(t.Context(), always)
	if probes != 1 {
		t.Fatalf("probed %d times", probes)
	}
}
