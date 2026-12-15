//go:build companion

package companion

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

const smsPkg = "me.example.companion"

// fakeSMSDevice answers the SMS setup's commands as the SCR01 would.
type fakeSMSDevice struct {
	mu          sync.Mutex
	commands    []string
	granted     map[string]bool
	byUs        []string
	applied     bool
	holderSaved bool
	origHolder  string
	smsip       bool
	changed     bool
	pid         int
	bound       string
	capPhone    bool
	holders     []string
	pcRestarts  int
	// failSMSIPOff: the next "smsip off" fails (Samsung IMS restarted under it).
	failSMSIPOff bool
	// install is the companion's firstInstallTime; roleInstall is role.install.
	install, roleInstall string
}

func newFakeSMSDevice() *fakeSMSDevice {
	return &fakeSMSDevice{granted: map[string]bool{"READ_SMS": true}, pid: 1000,
		bound: voice.OurSMSCinnamonSHA, capPhone: true,
		holders: []string{"com.samsung.android.messaging"}, origHolder: "com.samsung.android.messaging",
		install: "2026-12-01 10:00:00"}
}

func (d *fakeSMSDevice) probe() string {
	var b strings.Builder
	fmt.Fprintf(&b, "smscap_android=%t\nsmscap_phone=%t\nims=%d\nphone=2000\n", d.bound == voice.OurSMSCinnamonSHA, d.capPhone, d.pid)
	fmt.Fprintf(&b, `<boolean name="smsip" value="%t" />`+"\n"+`<boolean name="enableServiceSmsip" value="%t" />`+"\n", d.smsip, d.smsip)
	if d.changed {
		b.WriteString("smsip_changed=1\n")
	}
	if d.smsip {
		b.WriteString("services=service=[mmtel, smsip]\nregistered=1\n")
	} else {
		b.WriteString("services=service=[mmtel]\nregistered=1\n")
	}
	fmt.Fprintf(&b, "cinsha=%s\n", d.bound)
	fmt.Fprintf(&b, "role: Role(name=%s, holders=%s)\n", voice.SMSRole, strings.Join(d.holders, ","))
	for name, on := range d.granted {
		fmt.Fprintf(&b, "perm: android.permission.%s: granted=%t\n", name, on)
	}
	fmt.Fprintf(&b, "byus=%s\n", strings.Join(d.byUs, " "))
	if d.applied {
		b.WriteString("applied=1\n")
	}
	if d.holderSaved {
		b.WriteString("holder_saved=1\n")
	}
	b.WriteString("pc=com.google.android.permissioncontroller\n")
	fmt.Fprintf(&b, "install=%s\nrole_install=%s\n", d.install, d.roleInstall)
	return b.String()
}

func (d *fakeSMSDevice) shell(_ context.Context, command string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	pid := fmt.Sprint(d.pid)
	switch {
	case command == voice.SMSProbeCommand(smsPkg):
		return d.probe(), nil
	}
	d.commands = append(d.commands, command)
	switch {
	case strings.HasPrefix(command, "mkdir -p "+voice.SMSStateDir+" && touch"):
		d.applied = true
	case strings.Contains(command, "pm grant"):
		for _, p := range voice.SMSPermissions {
			if !d.granted[p] {
				d.granted[p] = true
				d.byUs = append(d.byUs, p)
			}
		}
	case command == voice.SMSIPOnCommand(pid):
		d.smsip, d.changed = true, true
		d.pid++
		d.commands[len(d.commands)-1] = "#smsip on"
	case command == voice.SMSIPOffCommand(pid) && d.failSMSIPOff:
		d.failSMSIPOff = false
		d.commands[len(d.commands)-1] = "#smsip off failed"
		return "nsenter: no such process", exitErr(1)
	case command == voice.SMSIPOffCommand(pid):
		d.smsip, d.changed = false, false
		d.pid++
		d.commands[len(d.commands)-1] = "#smsip off"
	case command == voice.IMSKickCommand:
	case strings.Contains(command, "holder.orig ] ||"):
		d.holderSaved, d.applied = true, true
	case command == voice.SMSRoleAddCommand(smsPkg):
		d.holders = []string{smsPkg}
		d.roleInstall = d.install
	case command == voice.SMSRoleRestoreCommand(smsPkg):
		d.holders = []string{d.origHolder}
		d.holderSaved, d.roleInstall = false, ""
	case command == voice.SMSRoleForgetCommand:
		d.holderSaved, d.roleInstall = false, ""
	case strings.Contains(command, "pm revoke"):
		for _, p := range d.byUs {
			if p != "READ_SMS" {
				d.granted[p] = false
			}
		}
		d.byUs = nil
	case command == voice.PermissionControllerRestartCommand("com.google.android.permissioncontroller"):
		d.pcRestarts++
	case command == voice.SMSClearStateCommand:
		d.applied = false
	case command == voice.PhoneRestartCommand:
		d.capPhone = d.bound == voice.OurSMSCinnamonSHA
	default:
		return "", fmt.Errorf("unexpected command %q", command)
	}
	return "", nil
}

func (d *fakeSMSDevice) held(context.Context) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, h := range d.holders {
		if h == smsPkg {
			return true
		}
	}
	return false
}

// steps names the commands run since the last call.
func (d *fakeSMSDevice) steps() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var names []string
	for _, c := range d.commands {
		switch {
		case strings.HasPrefix(c, "mkdir -p "+voice.SMSStateDir+" && touch"):
			names = append(names, "mark")
		case strings.Contains(c, "pm grant"):
			names = append(names, "grant")
		case strings.HasPrefix(c, "#"):
			names = append(names, c[1:])
		case c == voice.IMSKickCommand:
			names = append(names, "kick")
		case strings.Contains(c, "holder.orig ] ||"):
			names = append(names, "save holder")
		case strings.HasPrefix(c, "cmd role add-role-holder"):
			names = append(names, "role")
		case strings.HasPrefix(c, "if cmd role remove-role-holder"):
			names = append(names, "role restore")
		case c == voice.SMSRoleForgetCommand:
			names = append(names, "role forget")
		case strings.Contains(c, "pm revoke"):
			names = append(names, "revoke")
		case strings.HasPrefix(c, "am force-stop"):
			names = append(names, "pc")
		case c == voice.SMSClearStateCommand:
			names = append(names, "clear")
		case c == voice.PhoneRestartCommand:
			names = append(names, "phone restart")
		default:
			names = append(names, "?")
		}
	}
	d.commands = nil
	return names
}

func quickSMSWaits(t *testing.T) {
	poll, restart, settle, register := imsPollEvery, imsRestartMax, overlaySettle, smsRegisterMax
	imsPollEvery, imsRestartMax, overlaySettle, smsRegisterMax = time.Millisecond, 50*time.Millisecond, time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		imsPollEvery, imsRestartMax, overlaySettle, smsRegisterMax = poll, restart, settle, register
	})
}

func newTestSMSSetup(d *fakeSMSDevice) *smsSetup {
	return &smsSetup{shell: d.shell, pkg: smsPkg, held: d.held,
		roleAvailable: func(context.Context) bool { return true }}
}

func idleAlways() bool { return true }

func TestSMSSetupOnThenOff(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	s := newTestSMSSetup(d)
	ctx := t.Context()

	ready, detail, overIMS := s.on(ctx, idleAlways, true)
	if !ready || detail != "" || !overIMS {
		t.Fatalf("on: %t %q %t", ready, detail, overIMS)
	}
	want := "mark grant pc smsip on kick save holder role"
	if got := strings.Join(d.steps(), " "); got != want {
		t.Fatalf("on steps %q, want %q", got, want)
	}
	// Again: nothing to do.
	if ready, _, _ := s.on(ctx, idleAlways, true); !ready {
		t.Fatal("not ready again")
	}
	if steps := d.steps(); len(steps) != 0 {
		t.Fatalf("again: %v", steps)
	}

	result := s.off(ctx, idleAlways, true)
	if got := strings.Join(d.steps(), " "); got != "smsip off kick role restore revoke" {
		t.Fatalf("off steps %q", got)
	}
	if result.beforeOverlayLeft || result.detail != "Turning SMS off" {
		t.Fatalf("off: %+v", result)
	}
	if d.granted["SEND_SMS"] || !d.granted["READ_SMS"] || d.holders[0] != d.origHolder {
		t.Fatalf("not undone: %v %v", d.granted, d.holders)
	}
	// The voice setup puts the voice-only overlay back; the next pass finishes.
	d.bound = voice.OurCinnamonSHA
	if result := s.off(ctx, idleAlways, false); result != (offResult{}) {
		t.Fatalf("off 2: %+v", result)
	}
	if got := strings.Join(d.steps(), " "); got != "pc clear" {
		t.Fatalf("off 2 steps %q", got)
	}
	// Nothing left: nothing runs.
	if result := s.off(ctx, idleAlways, false); result != (offResult{}) {
		t.Fatalf("off 3: %+v", result)
	}
	if steps := d.steps(); len(steps) != 0 {
		t.Fatalf("off 3: %v", steps)
	}
}

// exitErr is a command's non-zero exit.
type exitErr int

func (e exitErr) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitErr) ExitCode() int { return int(e) }

// A failed "smsip off" keeps the state, so a later pass still undoes the switch.
func TestSMSSetupOffKeepsStateWhenAStepFails(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	s := newTestSMSSetup(d)
	ctx := t.Context()
	if ready, _, _ := s.on(ctx, idleAlways, true); !ready {
		t.Fatal("not ready")
	}
	d.steps()
	d.failSMSIPOff = true
	d.bound = voice.OurCinnamonSHA
	if result := s.off(ctx, idleAlways, false); result.detail != "Turning SMS off" {
		t.Fatalf("off: %+v", result)
	}
	for _, step := range d.steps() {
		if step == "clear" {
			t.Fatal("cleared the state with SMS over IMS still on")
		}
	}
	if !d.applied || !d.changed {
		t.Fatalf("state lost: applied %t changed %t", d.applied, d.changed)
	}
	if result := s.off(ctx, idleAlways, false); result != (offResult{}) {
		t.Fatalf("off 2: %+v", result)
	}
	if got := strings.Join(d.steps(), " "); got != "smsip off kick pc clear" {
		t.Fatalf("off 2 steps %q", got)
	}
	if d.smsip || d.changed || d.applied {
		t.Fatalf("not undone: smsip %t changed %t applied %t", d.smsip, d.changed, d.applied)
	}
}

func TestSMSSetupWaitsForTheCall(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	s := newTestSMSSetup(d)
	busy := func() bool { return false }
	if ready, detail, _ := s.on(t.Context(), busy, true); ready || detail != waitingForCall {
		t.Fatalf("%t %q", ready, detail)
	}
	if result := s.off(t.Context(), busy, true); result.detail != waitingForCall || !result.beforeOverlayLeft {
		t.Fatalf("%+v", result)
	}
	if steps := d.steps(); len(steps) != 0 {
		t.Fatalf("ran during a call: %v", steps)
	}
	// A call that starts after the permissions: the rest waits.
	calls := 0
	idleOnce := func() bool { calls++; return calls <= 2 }
	if ready, detail, _ := s.on(t.Context(), idleOnce, true); ready || detail != waitingForCall {
		t.Fatalf("%t %q", ready, detail)
	}
	for _, step := range d.steps() {
		if step == "role" || step == "smsip on" {
			t.Fatalf("%s ran during a call", step)
		}
	}
}

func TestSMSSetupWaitsForTheOverlay(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	d.bound, d.capPhone = voice.OurCinnamonSHA, false
	s := newTestSMSSetup(d)
	if ready, detail, _ := s.on(t.Context(), idleAlways, true); ready || detail != "Waiting for the phone process" {
		t.Fatalf("%t %q", ready, detail)
	}
	for _, step := range d.steps() {
		if step == "phone restart" || step == "role" {
			t.Fatalf("%s before the SMS overlay", step)
		}
	}
	// Bound, but the phone process started before: one restart, not more.
	d.bound = voice.OurSMSCinnamonSHA
	_, _, _ = s.on(t.Context(), idleAlways, true)
	_, _, _ = s.on(t.Context(), idleAlways, true)
	restarts := 0
	for _, step := range d.steps() {
		if step == "phone restart" {
			restarts++
		}
	}
	if restarts != 1 {
		t.Fatalf("%d phone restarts", restarts)
	}
}

func TestSMSSetupNeverTouchesTheSystem(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	var all []string
	record := func(ctx context.Context, command string) (string, error) {
		all = append(all, command)
		return d.shell(ctx, command)
	}
	s := newTestSMSSetup(d)
	s.shell = record
	_, _, _ = s.on(t.Context(), idleAlways, true)
	_ = s.off(t.Context(), idleAlways, true)
	d.bound = voice.OurCinnamonSHA
	_ = s.off(t.Context(), idleAlways, false)
	for _, command := range all {
		for _, forbidden := range []string{"system_server", "kill -9 1", "svc ", "airplane", "reboot", "setprop", "resetprop", "stop;", "start;"} {
			if strings.Contains(command, forbidden) {
				t.Errorf("%q in %q", forbidden, command)
			}
		}
	}
}

// An older companion gave itself the role and saved the holder, but wrote no
// role.install; it was then updated in place. Turning SMS off gives the role back
// to the saved holder instead of forgetting it.
func TestSMSSetupOffRestoresAnOlderCompanionsRole(t *testing.T) {
	quickSMSWaits(t)
	d := newFakeSMSDevice()
	s := newTestSMSSetup(d)
	ctx := t.Context()
	if ready, _, _ := s.on(ctx, idleAlways, true); !ready {
		t.Fatal("not ready")
	}
	d.steps()
	d.roleInstall = ""
	d.bound = voice.OurCinnamonSHA
	_ = s.off(ctx, idleAlways, false)
	got := strings.Join(d.steps(), " ")
	if strings.Contains(got, "forget") || !strings.Contains(got, "role restore") {
		t.Fatalf("off steps %q", got)
	}
	if len(d.holders) != 1 || d.holders[0] != "com.samsung.android.messaging" {
		t.Fatalf("holders %v", d.holders)
	}
}

// Turning SMS off leaves a role the steps did not give this install: one the user
// granted, or one an earlier install got (the companion was installed again).
func TestSMSSetupOffKeepsARoleItDidNotGive(t *testing.T) {
	for _, tc := range []struct {
		name, roleInstall, want string
	}{
		// The user granted it: the steps saved no holder.
		{"user granted", "", "smsip off kick revoke pc clear"},
		{"earlier install", "2026-11-01 09:00:00", "smsip off kick role forget revoke pc clear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quickSMSWaits(t)
			d := newFakeSMSDevice()
			s := newTestSMSSetup(d)
			ctx := t.Context()
			if ready, _, _ := s.on(ctx, idleAlways, true); !ready {
				t.Fatal("not ready")
			}
			d.steps()
			d.roleInstall = tc.roleInstall
			if tc.roleInstall == "" {
				d.holderSaved = false
			}
			d.bound = voice.OurCinnamonSHA
			if result := s.off(ctx, idleAlways, false); result != (offResult{}) {
				t.Fatalf("off: %+v", result)
			}
			got := strings.Join(d.steps(), " ")
			if got != tc.want {
				t.Fatalf("off steps %q", got)
			}
			if len(d.holders) != 1 || d.holders[0] != smsPkg {
				t.Fatalf("role taken from this install: %v", d.holders)
			}
		})
	}
}
