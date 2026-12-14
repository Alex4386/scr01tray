package voice

import (
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

const companionPkg = "me.alex4386.utils.scr01tray.companion"

func TestParseSMSProbe(t *testing.T) {
	p := ParseSMSProbe(`smscap_android=true
smscap_phone=false
ims=4321
phone=999 1000
<boolean name="smsip" value="false" />
<boolean name="enableServiceSmsip" value="true" />
smsip_changed=1
services=service=[mmtel, smsip]
registered=2
cinsha=53ce1c076f7a71caba724a247095c4857ef0169e97f42a6c1e11fdb2f34e05bf
role:     roles {
role:       name: android.app.role.SMS
role:       holders: com.samsung.android.messaging
role:     }
role:     roles {
role:       name: android.app.role.DIALER
smsdef=com.samsung.android.messaging
perm:     android.permission.READ_SMS: granted=true, flags=[ USER_SET ]
perm:     android.permission.SEND_SMS: granted=false, flags=[ ]
perm:     android.permission.RECEIVE_SMS: granted=true
byus=RECEIVE_SMS SEND_SMS bogus
applied=1
holder_saved=1
pc=com.google.android.permissioncontroller
`)
	want := SMSProbe{
		SMSCapableAndroid: true, EnableServiceSmsip: true, SMSIPChanged: true,
		IMSServices: []string{"mmtel", "smsip"}, Registered: true, IMSPid: "4321", PhonePid: "999",
		BoundSHA:   OurSMSCinnamonSHA,
		RoleListed: true, RoleHolders: []string{"com.samsung.android.messaging"},
		SMSDefault:  "com.samsung.android.messaging",
		Granted:     map[string]bool{"READ_SMS": true, "RECEIVE_SMS": true},
		GrantedByUs: []string{"RECEIVE_SMS", "SEND_SMS"}, Applied: true, HolderSaved: true,
		PermissionController: "com.google.android.permissioncontroller",
	}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("got  %+v\nwant %+v", p, want)
	}
	if !p.HasService("SMSIP") || p.HasService("rcs") {
		t.Error("HasService")
	}
	if got := p.Missing(); !reflect.DeepEqual(got, []string{"SEND_SMS", "RECEIVE_MMS", "RECEIVE_WAP_PUSH"}) {
		t.Errorf("missing: %v", got)
	}

	oneLine := ParseSMSProbe("role: Role(name=android.app.role.SMS, holders=[" + companionPkg + "])\nsmsdef=null\n")
	if !oneLine.RoleListed || !reflect.DeepEqual(oneLine.RoleHolders, []string{companionPkg}) || oneLine.SMSDefault != "" {
		t.Errorf("one line: %+v", oneLine)
	}
	none := ParseSMSProbe("smscap_android=Error: no such resource\nservices=\nsmsdef=\n")
	if none.RoleListed || none.SMSCapableAndroid || len(none.IMSServices) != 0 || none.Applied {
		t.Errorf("none: %+v", none)
	}
}

func TestSMSCommands(t *testing.T) {
	grant := SMSGrantCommand(companionPkg, []string{"SEND_SMS", "evil; reboot"})
	if !strings.Contains(grant, "pm grant '"+companionPkg+"' android.permission.SEND_SMS") || strings.Contains(grant, "reboot") {
		t.Errorf("grant: %s", grant)
	}
	revoke := SMSRevokeCommand(companionPkg, []string{"READ_SMS", "SEND_SMS"})
	if strings.Contains(revoke, "android.permission.READ_SMS") || !strings.Contains(revoke, "pm revoke '"+companionPkg+"' android.permission.SEND_SMS") {
		t.Errorf("revoke keeps READ_SMS: %s", revoke)
	}
	on := SMSIPOnCommand("12")
	if !strings.Contains(on, "exit 3") || !strings.HasSuffix(on, "kill '12'") {
		t.Errorf("on: %s", on)
	}
	off := SMSIPOffCommand("12")
	for _, name := range []string{"smsip", "enableServiceSmsip"} {
		if !strings.Contains(off, "grep -qx "+name+" $M && off "+name) {
			t.Errorf("off does not reverse only what it changed (%s): %s", name, off)
		}
	}
	if strings.Contains(off, "enableIms") || strings.Contains(off, "Volte") {
		t.Errorf("off touches voice switches: %s", off)
	}
	restore := SMSRoleRestoreCommand(companionPkg)
	if !strings.Contains(restore, "remove-role-holder --user 0 "+SMSRole) || !strings.Contains(restore, "settings delete secure sms_default_application") {
		t.Errorf("restore: %s", restore)
	}
	all := []string{SMSProbeCommand(companionPkg), grant, revoke, on, off, SMSSaveHolderCommand("", "null"),
		SMSSaveHolderCommand("a.b", "a.b"), SMSRoleAddCommand(companionPkg), restore,
		PermissionControllerRestartCommand("com.android.permissioncontroller"), SMSClearStateCommand}
	for _, command := range all {
		if out, err := exec.Command("/bin/sh", "-n", "-c", command).CombinedOutput(); err != nil {
			t.Errorf("%v: %s\n%s", err, out, command)
		}
		for _, never := range []string{"system_server", "kill -9 1", "svc ", "airplane", "reboot", "setprop", "resetprop"} {
			if strings.Contains(command, never) {
				t.Errorf("%q in %s", never, command)
			}
		}
	}
}

// The on command's sed turns on the two SMS switches and nothing else.
func TestSMSIPSedTouchesOnlySMS(t *testing.T) {
	xml := `<boolean name="smsip" value="false" />
<boolean name="enableServiceSmsip" value="false" />
<boolean name="enableIms" value="false" />`
	cmd := exec.Command("/bin/sh", "-c", `sed -e 's/name="smsip" value="false"/name="smsip" value="true"/' `+
		`-e 's/name="enableServiceSmsip" value="false"/name="enableServiceSmsip" value="true"/'`)
	cmd.Stdin = strings.NewReader(xml)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, `"smsip" value="true"`) || !strings.Contains(got, `"enableServiceSmsip" value="true"`) ||
		!strings.Contains(got, `"enableIms" value="false"`) {
		t.Error(got)
	}
	if !strings.Contains(SMSIPOnCommand("1"), `s/name="smsip" value="false"/name="smsip" value="true"/`) {
		t.Error("the test's sed is not the command's")
	}
}
