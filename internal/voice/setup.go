package voice

import (
	"regexp"
	"strings"
)

// SipServerDebugProp, set in memory only, makes Samsung IMS fake the modem's media
// setup, so a call's RTP reaches Android. It must not change during a call.
const SipServerDebugProp = "persist.ril.ims.sipserverDebug"

// The local ports of the call's RTP on the IMS interface.
const (
	RTPFirstPort = 1230
	RTPLastPort  = 1240
)

// The Cinnamon accent overlay is preinstalled, so trusted: ours is bind-mounted
// over it and sets config_voice_capable and config_device_volte_available. The SMS
// variant (android/voice-overlay/sms, its SHA in android/voice-overlay/sms/SHA256)
// sets config_sms_capable too, and is used only while Enable SMS is on.
const (
	StockCinnamonSHA  = "7a206d842ad6baa60a22e10df8b154dc92b76e4ee3f5006adfbca9c89e2d8f19"
	OurCinnamonSHA    = "4c0d349c8a9f8a014808a527d679edb0ad17c1a938f8a01b99c262569aa80ba6"
	OurSMSCinnamonSHA = "53ce1c076f7a71caba724a247095c4857ef0169e97f42a6c1e11fdb2f34e05bf"
	CinnamonTarget    = "/product/overlay/AccentColorCinnamon/AccentColorCinnamonOverlay.apk"
	CinnamonPackage   = "com.android.theme.color.cinnamon"
	CinnamonIdmap     = "/data/resource-cache/product@overlay@AccentColorCinnamon@AccentColorCinnamonOverlay.apk@idmap"
)

// StateDir holds the overlay, the IMS switch backup and the voice helper's pidfile.
const StateDir = "/data/adb/scr01_voice"

// IMSSwitchFile is Samsung IMS's switches, seen only inside its mount namespace.
const IMSSwitchFile = "/data/user_de/0/com.sec.imsservice/shared_prefs/imsswitch_0.xml"

// KSUBusybox has an nsenter that works where the system's may not.
const KSUBusybox = "/data/adb/ksu/bin/busybox"

// ResetPropPaths are tried in order: KernelSU's, then Magisk's.
var ResetPropPaths = []string{"/data/adb/ksu/bin/resetprop", "/debug_ramdisk/resetprop", "/sbin/resetprop"}

// Quote makes s one shell word.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// busybox sets $BB to KernelSU's busybox, or nothing for the system's tools.
var busybox = "BB=; [ -x " + KSUBusybox + " ] && BB=" + KSUBusybox + "; "

// imsPid sets $P to Samsung IMS's first pid.
const imsPid = "set -- $(pidof com.sec.imsservice); P=$1; "

// ProbeCommand prints key=value lines and the IMS switch lines; ParseProbe reads them.
// cinsha is what init's namespace has at the Cinnamon target: stock or one of ours.
var ProbeCommand = busybox + imsPid +
	`echo "overlay=$(cmd overlay lookup android android:bool/config_voice_capable 2>&1)"; ` +
	`echo "smscap=$(cmd overlay lookup android android:bool/config_sms_capable 2>&1)"; ` +
	`echo "cinsha=$(nsenter -t 1 -m -- sha256sum ` + CinnamonTarget + ` 2>/dev/null | cut -d' ' -f1)"; ` +
	`echo "ims=$P"; ` +
	`[ -n "$P" ] && $BB nsenter -t "$P" -m -- grep -E 'name="(enableIms|enableServiceVolte)"' ` + IMSSwitchFile + ` 2>/dev/null; ` +
	`echo "registered=$(dumpsys secims 2>/dev/null | grep -c 'VoLTE|REGISTERED')"`

// Probe is what ProbeCommand found.
type Probe struct {
	VoiceCapable bool
	IMSEnabled   bool
	VoLTEEnabled bool
	// HasIMSSwitch and HasVoLTESwitch: the switch file has that line at all.
	HasIMSSwitch   bool
	HasVoLTESwitch bool
	// Registered is informational: the count format is not checked on every build.
	Registered bool
	IMSPid     string
	// SMSCapable: config_sms_capable as the overlay manager looks it up.
	SMSCapable bool
	// BoundSHA is the SHA-256 at the Cinnamon target in init's namespace.
	BoundSHA string
}

var switchLine = regexp.MustCompile(`name="(enableIms|enableServiceVolte)"\s+value="(\w+)"`)

func ParseProbe(output string) Probe {
	var p Probe
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if m := switchLine.FindStringSubmatch(line); m != nil {
			on := m[2] == "true"
			if m[1] == "enableIms" {
				p.IMSEnabled, p.HasIMSSwitch = on, true
			} else {
				p.VoLTEEnabled, p.HasVoLTESwitch = on, true
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "overlay":
			p.VoiceCapable = strings.TrimSpace(value) == "true"
		case "smscap":
			p.SMSCapable = strings.TrimSpace(value) == "true"
		case "cinsha":
			if value = strings.TrimSpace(value); len(value) == 64 {
				p.BoundSHA = value
			}
		case "ims":
			if isDigits(value) {
				p.IMSPid = value
			}
		case "registered":
			p.Registered = value != "" && value != "0" && isDigits(value)
		}
	}
	return p
}

// SwitchesMissing: Samsung IMS runs, but its switch file lacks a switch line, so
// IMSSwitchFixCommand has nothing to turn on.
func (p Probe) SwitchesMissing() bool {
	return p.IMSPid != "" && (!p.HasIMSSwitch || !p.HasVoLTESwitch)
}

// SwitchesOff: a switch line is there and says false, which IMSSwitchFixCommand fixes.
func (p Probe) SwitchesOff() bool {
	return (p.HasIMSSwitch && !p.IMSEnabled) || (p.HasVoLTESwitch && !p.VoLTEEnabled)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ExitUnexpectedOverlay is OverlayBindCommand's exit when the target is neither the
// stock overlay nor ours: nothing is touched then.
const ExitUnexpectedOverlay = 5

// namespaces are the processes whose mount namespace needs the overlay: init, the
// framework, the zygotes (for processes still to start) and the phone.
const namespaces = "1 $(pidof system_server) $(pidof zygote64) $(pidof zygote) $(pidof com.android.phone)"

// OtherOverlay is the other one of our two overlay variants, or "".
func OtherOverlay(sha string) string {
	switch sha {
	case OurCinnamonSHA:
		return OurSMSCinnamonSHA
	case OurSMSCinnamonSHA:
		return OurCinnamonSHA
	}
	return ""
}

// OverlayBindCommand copies the overlay at apkPath (whose SHA-256 is wantSHA) into
// StateDir and binds it over the Cinnamon overlay in each namespace: over the stock
// one, or in place of our other variant (unmounted first). Anything else at the
// target: exit 5 before touching anything.
func OverlayBindCommand(apkPath, wantSHA string) string {
	base := apkPath[strings.LastIndex(apkPath, "/")+1:]
	if base == "" {
		base = "voice-cinnamon.apk"
	}
	other := OtherOverlay(wantSHA)
	if other == "" {
		other = "none"
	}
	sha := func(pid string) string {
		return `"$(nsenter -t ` + pid + ` -m -- sha256sum $T 2>/dev/null | cut -d' ' -f1)"`
	}
	return "S=" + StateDir + "/" + Quote(base) + "; T=" + CinnamonTarget + "; W=" + wantSHA + "; O=" + other + "; " +
		"mkdir -p " + StateDir + " && " +
		`{ [ "$(sha256sum $S 2>/dev/null | cut -d' ' -f1)" = $W ] || cp ` + Quote(apkPath) + ` $S; } && ` +
		"chmod 644 $S && chcon u:object_r:vendor_overlay_file:s0 $S || exit 4; " +
		`[ "$(sha256sum $S 2>/dev/null | cut -d' ' -f1)" = $W ] || exit 4; ` +
		"for pid in " + namespaces + "; do " +
		"case " + sha("$pid") + " in $W|$O|" + StockCinnamonSHA + ") ;; *) exit 5;; esac; done; " +
		"for pid in " + namespaces + "; do " +
		"n=0; while [ " + sha("$pid") + " = $O ] && [ $n -lt 3 ]; do nsenter -t $pid -m -- umount $T || exit 6; n=$((n+1)); done; " +
		"case " + sha("$pid") + " in " + StockCinnamonSHA + ") nsenter -t $pid -m -- mount -o bind $S $T || exit 6;; $W) ;; *) exit 6;; esac; " +
		"done; exit 0"
}

// OverlayEnableCommand makes the overlay manager read the overlay again. When
// switching between our variants it disables the overlay first: a resource set that
// changed is not read again otherwise.
func OverlayEnableCommand(switching bool) string {
	command := `n=0; while [ -n "$(pidof idmap2d)" ] && [ $n -lt 10 ]; do kill $(pidof idmap2d) 2>/dev/null; sleep 1; n=$((n+1)); done; ` +
		"rm -f " + CinnamonIdmap + "; cmd overlay enable --user 0 " + CinnamonPackage
	if switching {
		command = "cmd overlay disable --user 0 " + CinnamonPackage + "; " + command
	}
	return command
}

// PhoneRestartCommand restarts the phone process, which reads voice capability once.
const PhoneRestartCommand = "kill -TERM $(pidof com.android.phone)"

// IMSServicePackage is Samsung IMS. It is persistent: Android starts it again when it
// is killed, without restarting anything else.
const IMSServicePackage = "com.sec.imsservice"

// IMSPidCommand prints Samsung IMS's pid: the cheap read polled after a restart.
const IMSPidCommand = "pidof " + IMSServicePackage

// IMSRestartCommand kills Samsung IMS (pid), after checking that pid is Samsung IMS: it
// never kills anything else. It exits 3 when pid is not Samsung IMS.
func IMSRestartCommand(pid string) string { return imsRestartCommand("/proc", pid) }

// imsRestartCommand is IMSRestartCommand reading cmdline under procRoot (tests).
func imsRestartCommand(procRoot, pid string) string {
	proc := procRoot + "/" + pid + "/cmdline"
	return `[ "$(tr '\0' '\n' < ` + Quote(proc) + ` 2>/dev/null | head -n 1)" = ` + IMSServicePackage +
		" ] || exit 3; kill " + Quote(pid)
}

// IMSSwitchFixCommand turns on Samsung IMS's IMS and VoLTE switches in its own mount
// namespace, keeping the first original, and restarts it to read them. With no switch
// to turn on it fails and restarts nothing.
func IMSSwitchFixCommand(pid string) string {
	orig := StateDir + "/imsswitch_0.xml.orig"
	inner := `grep -qE 'name="(enableIms|enableServiceVolte)" value="false"' ` + IMSSwitchFile + " || exit 3; " +
		"[ -f " + orig + " ] || cp -p " + IMSSwitchFile + " " + orig + "; " +
		`sed -e 's/name="enableIms" value="false"/name="enableIms" value="true"/' ` +
		`-e 's/name="enableServiceVolte" value="false"/name="enableServiceVolte" value="true"/' ` +
		IMSSwitchFile + " > /data/local/tmp/imsswitch_0.new && cat /data/local/tmp/imsswitch_0.new > " + IMSSwitchFile +
		"; rm -f /data/local/tmp/imsswitch_0.new"
	return busybox + "mkdir -p " + StateDir + "; " +
		"$BB nsenter -t " + Quote(pid) + " -m -- sh -c " + Quote(inner) + " && kill " + Quote(pid)
}

// JavaEnv gives a root shell the environment Java tools (content, app_process) need, from zygote.
const JavaEnv = `for kv in $(tr '\0' '\n' < /proc/$(pidof zygote64 | cut -d' ' -f1)/environ); do ` +
	`case "$kv" in ANDROID_*=*|BOOTCLASSPATH=*|DEX2OATBOOTCLASSPATH=*|SYSTEMSERVERCLASSPATH=*) export "$kv";; esac; done; `

// IMSKickCommand makes a running Samsung IMS apply its switches.
const IMSKickCommand = JavaEnv +
	"content update --uri content://com.sec.ims.settings/imsswitch --bind service:s:volte --bind enabled:b:true"

var callState = regexp.MustCompile(`mCallState=(\d+)`)

// CallIdle reads mCallState from `dumpsys telephony.registry`: idle when every phone
// says 0. known is false when there is none.
func CallIdle(telephonyRegistry string) (idle, known bool) {
	matches := callState.FindAllStringSubmatch(telephonyRegistry, -1)
	if len(matches) == 0 {
		return false, false
	}
	for _, m := range matches {
		if m[1] != "0" {
			return false, true
		}
	}
	return true, true
}
