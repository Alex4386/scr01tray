package voice

import (
	"regexp"
	"strings"
)

// The SMS device steps behind the companion's Enable SMS (root) setting. Each
// builder is one idempotent shell command; SMSProbeCommand reads the state they act
// on, so turning the setting off undoes exactly what turning it on did.

// SMSStateDir keeps what the SMS steps changed, to undo it.
const SMSStateDir = StateDir + "/sms"

// SMSRole is Android's role for the default SMS app.
const SMSRole = "android.app.role.SMS"

// SMSPermissions are what the SMS app needs, short names (android.permission.*).
var SMSPermissions = []string{"READ_SMS", "RECEIVE_SMS", "SEND_SMS", "RECEIVE_MMS", "RECEIVE_WAP_PUSH"}

// SMSProbe is what SMSProbeCommand found.
type SMSProbe struct {
	// config_sms_capable for the framework and for the phone process.
	SMSCapableAndroid, SMSCapablePhone bool
	// Samsung IMS's SMS over IMS switches, read in its mount namespace.
	SMSIP, EnableServiceSmsip bool
	// SMSIPChanged: the companion turned them on (the marker exists).
	SMSIPChanged bool
	// IMSServices is the last service=[...] list dumpsys secims shows.
	IMSServices []string
	// Registered: Samsung IMS shows a registration (informational, as Probe's).
	Registered bool
	IMSPid     string
	// BoundSHA is what init's namespace has at the Cinnamon target.
	BoundSHA string
	PhonePid string
	// RoleListed: dumpsys role knows android.app.role.SMS.
	RoleListed  bool
	RoleHolders []string
	// SMSDefault is settings' sms_default_application ("" when null).
	SMSDefault string
	Granted    map[string]bool
	// GrantedByUs are the permissions the companion granted (to revoke).
	GrantedByUs []string
	// Applied: the steps ran at least once and are not all undone.
	Applied bool
	// HolderSaved: the holder before ours is saved.
	HolderSaved bool
	// PermissionController is its package, e.g. com.google.android.permissioncontroller.
	PermissionController string
	// Install is the companion's firstInstallTime; RoleInstall is the install the
	// SMS steps gave the role to (role.install), "" when they gave it to none.
	Install, RoleInstall string
}

// OwnRole says whether the SMS steps gave the role to this install, so turning the
// setting off may take it back. A role the user granted, or one an earlier install
// got, stays. A saved holder with no role.install is ours too: older companions
// never wrote role.install, and an in-place update keeps their holder.orig, which
// must not be dropped (the user's SMS app could never be given the role back).
func (p SMSProbe) OwnRole() bool {
	if p.RoleInstall == "" {
		return p.HolderSaved
	}
	return p.RoleInstall == p.Install
}

// Missing are the SMSPermissions not granted.
func (p SMSProbe) Missing() []string {
	var missing []string
	for _, permission := range SMSPermissions {
		if !p.Granted[permission] {
			missing = append(missing, permission)
		}
	}
	return missing
}

// HasService says whether IMS registered a service, e.g. "smsip".
func (p SMSProbe) HasService(name string) bool {
	for _, service := range p.IMSServices {
		if strings.EqualFold(service, name) {
			return true
		}
	}
	return false
}

// SMSProbeCommand prints key=value lines, the SMS switch lines from Samsung IMS and
// the SMS role's lines from dumpsys role; ParseSMSProbe reads them. Only the
// service list is kept from dumpsys secims (its other lines carry the number).
func SMSProbeCommand(pkg string) string {
	sd := SMSStateDir
	return busybox + imsPid +
		`echo "smscap_android=$(cmd overlay lookup android android:bool/config_sms_capable 2>&1)"; ` +
		`echo "smscap_phone=$(cmd overlay lookup com.android.phone android:bool/config_sms_capable 2>&1)"; ` +
		`echo "ims=$P"; echo "phone=$(pidof com.android.phone)"; ` +
		`[ -n "$P" ] && $BB nsenter -t "$P" -m -- grep -E 'name="(smsip|enableServiceSmsip)"' ` + IMSSwitchFile + ` 2>/dev/null; ` +
		`[ -f ` + sd + `/smsip.changed ] && echo "smsip_changed=1"; ` +
		`S=$(dumpsys secims 2>/dev/null); echo "services=$(echo "$S" | grep -o 'service=\[[^]]*\]' | tail -n 1)"; ` +
		`echo "registered=$(echo "$S" | grep -c 'VoLTE|REGISTERED')"; S=; ` +
		`echo "cinsha=$(nsenter -t 1 -m -- sha256sum ` + CinnamonTarget + ` 2>/dev/null | cut -d' ' -f1)"; ` +
		`dumpsys role 2>/dev/null | grep -A 3 -F ` + SMSRole + ` | sed 's/^/role: /'; ` +
		`echo "smsdef=$(settings get secure sms_default_application 2>/dev/null)"; ` +
		`dumpsys package ` + Quote(pkg) + ` 2>/dev/null | grep -E 'android\.permission\.(` + strings.Join(SMSPermissions, "|") + `): granted=' | sed 's/^ */perm: /'; ` +
		`echo "byus=$(cat ` + sd + `/granted 2>/dev/null | tr '\n' ' ')"; ` +
		`[ -f ` + sd + `/applied ] && echo "applied=1"; ` +
		`[ -f ` + sd + `/holder.orig ] && echo "holder_saved=1"; ` +
		`echo "pc=$(pm list packages 2>/dev/null | grep -m 1 permissioncontroller | cut -d: -f2)"; ` +
		`echo "install=$(` + installTime(pkg) + `)"; ` +
		`echo "role_install=$(cat ` + sd + `/role.install 2>/dev/null)"`
}

// installTime prints pkg's firstInstallTime: it changes when the app is installed
// again, not when it is updated.
func installTime(pkg string) string {
	return "dumpsys package " + Quote(pkg) + " 2>/dev/null | grep -m 1 firstInstallTime | cut -d= -f2"
}

var (
	smsSwitchLine = regexp.MustCompile(`name="(smsip|enableServiceSmsip)"\s+value="(\w+)"`)
	permLine      = regexp.MustCompile(`android\.permission\.(\w+): granted=(true|false)`)
	packageName   = regexp.MustCompile(`^[A-Za-z][\w]*(\.[A-Za-z_][\w]*)+$`)
)

// ParseSMSProbe reads SMSProbeCommand's output.
func ParseSMSProbe(output string) SMSProbe {
	p := SMSProbe{Granted: map[string]bool{}}
	inRole := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if m := smsSwitchLine.FindStringSubmatch(line); m != nil {
			if m[1] == "smsip" {
				p.SMSIP = m[2] == "true"
			} else {
				p.EnableServiceSmsip = m[2] == "true"
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "role: "); ok {
			rest = strings.TrimSpace(rest)
			switch {
			case strings.Contains(rest, SMSRole):
				p.RoleListed, inRole = true, true
				// Role(name=android.app.role.SMS, holders=a,b) on one line.
				if _, holders, ok := strings.Cut(rest, "holders="); ok {
					p.RoleHolders = append(p.RoleHolders, holderList(holders)...)
				}
			case strings.Contains(rest, "name"):
				inRole = false
			case inRole && strings.Contains(rest, "holders"):
				_, holders, _ := strings.Cut(rest, "holders")
				p.RoleHolders = append(p.RoleHolders, holderList(holders)...)
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "perm: "); ok {
			if m := permLine.FindStringSubmatch(rest); m != nil && m[2] == "true" {
				p.Granted[m[1]] = true
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "smscap_android":
			p.SMSCapableAndroid = value == "true"
		case "smscap_phone":
			p.SMSCapablePhone = value == "true"
		case "ims":
			if isDigits(value) {
				p.IMSPid = value
			}
		case "phone":
			if fields := strings.Fields(value); len(fields) > 0 && isDigits(fields[0]) {
				p.PhonePid = fields[0]
			}
		case "registered":
			p.Registered = value != "0" && isDigits(value)
		case "cinsha":
			if len(value) == 64 {
				p.BoundSHA = value
			}
		case "smsip_changed":
			p.SMSIPChanged = value == "1"
		case "services":
			list := strings.TrimSuffix(strings.TrimPrefix(value, "service=["), "]")
			p.IMSServices = nil
			for _, service := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
				p.IMSServices = append(p.IMSServices, service)
			}
		case "smsdef":
			if packageName.MatchString(value) {
				p.SMSDefault = value
			}
		case "byus":
			for _, permission := range strings.Fields(value) {
				if isPermission(permission) {
					p.GrantedByUs = append(p.GrantedByUs, permission)
				}
			}
		case "applied":
			p.Applied = value == "1"
		case "holder_saved":
			p.HolderSaved = value == "1"
		case "pc":
			if packageName.MatchString(value) {
				p.PermissionController = value
			}
		case "install":
			p.Install = value
		case "role_install":
			p.RoleInstall = value
		}
	}
	return p
}

// holderList reads "holders: a" / "=a,b" / "=[a, b]" / `: "a"`.
func holderList(text string) []string {
	text = strings.TrimLeft(text, ":= ")
	text = strings.Trim(text, "[]{}()")
	var holders []string
	for _, field := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == '"' }) {
		field = strings.Trim(field, "[]{}()")
		if packageName.MatchString(field) {
			holders = append(holders, field)
		}
	}
	return holders
}

func isPermission(name string) bool {
	for _, permission := range SMSPermissions {
		if name == permission {
			return true
		}
	}
	return false
}

// SMSGrantCommand grants the missing SMS permissions and notes each one it granted,
// once, in SMSStateDir/granted.
func SMSGrantCommand(pkg string, missing []string) string {
	commands := []string{"mkdir -p " + SMSStateDir}
	for _, permission := range missing {
		if !isPermission(permission) {
			continue
		}
		commands = append(commands, "pm grant "+Quote(pkg)+" android.permission."+permission+
			" && { grep -qx "+permission+" "+SMSStateDir+"/granted 2>/dev/null || echo "+permission+" >> "+SMSStateDir+"/granted; }")
	}
	return strings.Join(commands, "; ")
}

// SMSRevokeCommand revokes what SMSGrantCommand granted, READ_SMS excepted (the
// companion had it before: it reads messages without the setting). A revoke kills
// the companion, and this shell with it: each permission leaves the list only after
// its revoke, so the next run carries on.
func SMSRevokeCommand(pkg string, permissions []string) string {
	var commands []string
	for _, permission := range permissions {
		if !isPermission(permission) {
			continue
		}
		if permission != "READ_SMS" {
			commands = append(commands, "pm revoke "+Quote(pkg)+" android.permission."+permission)
		}
		commands = append(commands, "sed -i '/^"+permission+"$/d' "+SMSStateDir+"/granted 2>/dev/null")
	}
	commands = append(commands, "rm -f "+SMSStateDir+"/granted")
	return strings.Join(commands, "; ")
}

// SMSIPOnCommand turns on Samsung IMS's SMS over IMS switches in its own mount
// namespace, keeping the first original and noting which it turned on, then
// restarts it. Exit 3 when there is nothing to turn on (nothing restarts).
func SMSIPOnCommand(pid string) string {
	marker := SMSStateDir + "/smsip.changed"
	orig := SMSStateDir + "/imsswitch_0.xml.orig"
	tmp := "/data/local/tmp/imsswitch_0.sms"
	inner := "F=" + IMSSwitchFile + "; C=; " +
		`grep -q 'name="smsip" value="false"' $F && C="$C smsip"; ` +
		`grep -q 'name="enableServiceSmsip" value="false"' $F && C="$C enableServiceSmsip"; ` +
		`[ -n "$C" ] || exit 3; ` +
		"[ -f " + orig + " ] || cp -p $F " + orig + "; " +
		`sed -e 's/name="smsip" value="false"/name="smsip" value="true"/' ` +
		`-e 's/name="enableServiceSmsip" value="false"/name="enableServiceSmsip" value="true"/' ` +
		"$F > " + tmp + " && cat " + tmp + " > $F; rm -f " + tmp + "; " +
		"for n in $C; do grep -qx $n " + marker + " 2>/dev/null || echo $n >> " + marker + "; done"
	return busybox + "mkdir -p " + SMSStateDir + "; " +
		"$BB nsenter -t " + Quote(pid) + " -m -- sh -c " + Quote(inner) + " && kill " + Quote(pid)
}

// SMSIPOffCommand turns off only the switches SMSIPOnCommand turned on, then
// restarts Samsung IMS. Exit 3 without the marker.
func SMSIPOffCommand(pid string) string {
	marker := SMSStateDir + "/smsip.changed"
	tmp := "/data/local/tmp/imsswitch_0.sms"
	inner := "F=" + IMSSwitchFile + "; M=" + marker + "; [ -f $M ] || exit 3; " +
		`off() { sed -e "s/name=\"$1\" value=\"true\"/name=\"$1\" value=\"false\"/" $F > ` + tmp + " && cat " + tmp + " > $F; rm -f " + tmp + "; }; " +
		"grep -qx smsip $M && off smsip; grep -qx enableServiceSmsip $M && off enableServiceSmsip; rm -f $M"
	return busybox + "$BB nsenter -t " + Quote(pid) + " -m -- sh -c " + Quote(inner) + " && kill " + Quote(pid)
}

// SMSSaveHolderCommand keeps, once, the SMS role's holder and sms_default_application
// from before ours, and marks the steps applied.
func SMSSaveHolderCommand(holder, smsDefault string) string {
	return "mkdir -p " + SMSStateDir + "; " +
		"[ -f " + SMSStateDir + "/holder.orig ] || printf %s " + Quote(holder) + " > " + SMSStateDir + "/holder.orig; " +
		"[ -f " + SMSStateDir + "/smsdef.orig ] || printf %s " + Quote(smsDefault) + " > " + SMSStateDir + "/smsdef.orig; " +
		"touch " + SMSStateDir + "/applied"
}

// SMSRoleAddCommand makes pkg the SMS app (flag 1: don't kill it), and notes which
// install got it in role.install. When the install time can't be read it writes no
// role.install and fails.
func SMSRoleAddCommand(pkg string) string {
	return "cmd role add-role-holder --user 0 " + SMSRole + " " + Quote(pkg) + " 1 && " +
		"settings put secure sms_default_application " + Quote(pkg) + " && " +
		"{ T=$(" + installTime(pkg) + "); [ -n \"$T\" ] && mkdir -p " + SMSStateDir + " && printf '%s\\n' \"$T\" > " + SMSStateDir + "/role.install; }"
}

// SMSRoleRestoreCommand gives the SMS role back: pkg removed, the saved holder put
// back when it is still installed, sms_default_application restored or deleted.
// When the removal fails, nothing else runs and the saved holder stays for the next
// try (exit 1).
func SMSRoleRestoreCommand(pkg string) string {
	sd := SMSStateDir
	return "if cmd role remove-role-holder --user 0 " + SMSRole + " " + Quote(pkg) + " 1; then " +
		"H=$(cat " + sd + "/holder.orig 2>/dev/null); " +
		`[ -n "$H" ] && [ "$H" != ` + Quote(pkg) + ` ] && pm path "$H" >/dev/null 2>&1 && cmd role add-role-holder --user 0 ` + SMSRole + ` "$H" 0; ` +
		"D=$(cat " + sd + "/smsdef.orig 2>/dev/null); " +
		`if [ -n "$D" ] && [ "$D" != null ] && [ "$D" != ` + Quote(pkg) + ` ]; then settings put secure sms_default_application "$D"; ` +
		"else settings delete secure sms_default_application; fi; " +
		"rm -f " + sd + "/holder.orig " + sd + "/smsdef.orig " + sd + "/role.install; " +
		"else false; fi"
}

// SMSRoleForgetCommand drops the saved holder when the role is not ours to take
// back (the user granted it, or an earlier install got it): pkg keeps the role.
const SMSRoleForgetCommand = "rm -f " + SMSStateDir + "/holder.orig " + SMSStateDir + "/smsdef.orig " + SMSStateDir + "/role.install"

// PermissionControllerRestartCommand stops the permission controller, which caches
// whether the SMS role is available; Android starts it again when needed.
func PermissionControllerRestartCommand(pkg string) string {
	return "am force-stop " + Quote(pkg)
}

// SMSClearStateCommand is the last step of turning the setting off. The IMS
// switch's .orig is kept.
const SMSClearStateCommand = "rm -f " + SMSStateDir + "/applied"

// SMSSettingFile keeps the Enable SMS setting next to its state, as root's: a
// reinstall wipes the app's own copy, and must carry on rather than undo the steps.
const SMSSettingFile = SMSStateDir + "/setting"

// SMSSetting is what SMSSettingReadCommand found.
type SMSSetting struct {
	// Root: the read ran as root; without it nothing below is known.
	Root bool
	// Found: the setting file exists; Enabled and MMSAPN are its values.
	Found           bool
	Enabled, MMSAPN bool
	// Leftover: SMS state with no setting file, from a companion before it.
	Leftover bool
	// APNApplied: the MMS APN step's record is there.
	APNApplied bool
}

// Adopt says what a fresh install takes on: the setting file's values, else on for
// leftover state (MMS APN on when its record is there). ok is false with nothing.
func (s SMSSetting) Adopt() (enabled, mmsAPN, ok bool) {
	switch {
	case !s.Root:
		return false, false, false
	case s.Found:
		return s.Enabled, s.MMSAPN, true
	case s.Leftover:
		return true, s.APNApplied, true
	}
	return false, false, false
}

// SMSSettingReadCommand prints the setting file and whether SMS state is left.
func SMSSettingReadCommand() string {
	sd := SMSStateDir
	return `echo "uid=$(id -u)"; ` +
		"[ -f " + SMSSettingFile + " ] && { echo setting=1; cat " + SMSSettingFile + "; }; " +
		"{ [ -f " + sd + "/applied ] || [ -f " + sd + "/smsip.changed ] || [ -f " + sd + "/holder.orig ] || [ -s " + sd + "/granted ]; } && echo leftover=1; " +
		"[ -f " + sd + "/apn.applied ] && echo apn_applied=1; true"
}

// ParseSMSSetting reads SMSSettingReadCommand's output.
func ParseSMSSetting(output string) SMSSetting {
	var s SMSSetting
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		on := strings.TrimSpace(value) == "1"
		switch key {
		case "uid":
			s.Root = strings.TrimSpace(value) == "0"
		case "setting":
			s.Found = on
		case "enabled":
			s.Enabled = on
		case "mms_apn":
			s.MMSAPN = on
		case "leftover":
			s.Leftover = on
		case "apn_applied":
			s.APNApplied = on
		}
	}
	return s
}

// SMSSettingWriteCommand writes the setting file.
func SMSSettingWriteCommand(enabled, mmsAPN bool) string {
	bit := func(on bool) string {
		if on {
			return "1"
		}
		return "0"
	}
	return "mkdir -p " + SMSStateDir + " && printf 'enabled=" + bit(enabled) + "\\nmms_apn=" + bit(mmsAPN) + "\\n' > " +
		SMSSettingFile + ".tmp && mv -f " + SMSSettingFile + ".tmp " + SMSSettingFile
}
