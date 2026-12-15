// Package netmode is the SCR01's network mode: the RIL modes, the allowed network
// type masks, and the shell commands the companion runs as root to read and change
// them through RadioTool (android/companion, run with app_process). It is pure: the
// companion runs the commands and hands the output back here.
package netmode

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// RIL modes (RILConstants in Android 11).
const (
	ModeLTEOnly = 11
	ModeNROnly  = 23
	ModeNRLTE   = 24
)

// Allowed network type masks (TelephonyManager.NETWORK_TYPE_BITMASK_*).
const (
	// LTE | LTE_CA.
	MaskLTE int64 = 4096 | 262144
	MaskNR  int64 = 524288
	// Every type in R (3GPP | 3GPP2); only used when the tool can't say.
	MaskAllR int64 = 916479
)

// ModeOf is the saved RIL mode as the app shows it; -1 is unknown.
func ModeOf(ril int) pb.NetworkMode {
	switch {
	case ril == ModeNRLTE:
		return pb.NetworkMode_NETWORK_MODE_NR_LTE
	case ril == ModeLTEOnly:
		return pb.NetworkMode_NETWORK_MODE_LTE_ONLY
	case ril == ModeNROnly:
		return pb.NetworkMode_NETWORK_MODE_NR_ONLY
	case ril >= 0:
		return pb.NetworkMode_NETWORK_MODE_OTHER
	}
	return pb.NetworkMode_NETWORK_MODE_UNSPECIFIED
}

// RILMode is the RIL mode for a mode the app can set.
func RILMode(mode pb.NetworkMode) (int, bool) {
	switch mode {
	case pb.NetworkMode_NETWORK_MODE_NR_LTE:
		return ModeNRLTE, true
	case pb.NetworkMode_NETWORK_MODE_LTE_ONLY:
		return ModeLTEOnly, true
	case pb.NetworkMode_NETWORK_MODE_NR_ONLY:
		return ModeNROnly, true
	}
	return 0, false
}

// IncludesLTE says whether a RIL mode allows LTE.
func IncludesLTE(ril int) bool {
	switch ril {
	case 8, 9, 10, 11, 12, 15, 17, 19, 20, 22:
		return true
	}
	return ril >= 24 && ril <= 33
}

// IncludesNR says whether a RIL mode allows NR.
func IncludesNR(ril int) bool { return ril >= 23 && ril <= 33 }

// AccessFromNetworkType reads gsm.network.type (the first SIM's field).
func AccessFromNetworkType(prop string) pb.RadioAccess {
	first, _, _ := strings.Cut(strings.TrimSpace(prop), ",")
	switch strings.TrimSpace(first) {
	case "LTE":
		return pb.RadioAccess_RADIO_ACCESS_LTE
	case "LTE_CA":
		return pb.RadioAccess_RADIO_ACCESS_LTE_CA
	case "NR_SA", "NR":
		return pb.RadioAccess_RADIO_ACCESS_NR_SA
	case "Unknown", "":
		return pb.RadioAccess_RADIO_ACCESS_NONE
	}
	return pb.RadioAccess_RADIO_ACCESS_OTHER
}

// OnLTE says whether an access is LTE, with or without carrier aggregation.
func OnLTE(access pb.RadioAccess) bool {
	return access == pb.RadioAccess_RADIO_ACCESS_LTE || access == pb.RadioAccess_RADIO_ACCESS_LTE_CA
}

// IMS is Samsung IMS's last registration event in dumpsys secims.
type IMS struct {
	Known      bool
	Registered bool
	// Rat is the event's rat number; -1 when it had none.
	Rat int
	// Line is the state and rat only, never identities.
	Line string
}

var (
	imsState = regexp.MustCompile(`\[([^|\]]+)\|([A-Z_]+)\][^\n]*?(?:rat=|RAT = )(\d+)`)
	imsTask  = regexp.MustCompile(`RegisterTask\(s\): [^(]*\(([A-Z_]+)(?:, rat = (\d+))?`)
)

// ParseIMS reads the last registration line.
func ParseIMS(text string) IMS {
	var ims IMS
	for _, line := range strings.Split(text, "\n") {
		state, rat := "", -1
		if m := imsState.FindStringSubmatch(line); m != nil {
			state = m[2]
			rat, _ = strconv.Atoi(m[3])
		} else if m := imsTask.FindStringSubmatch(line); m != nil {
			state = m[1]
			if m[2] != "" {
				rat, _ = strconv.Atoi(m[2])
			}
		} else {
			continue
		}
		ims = IMS{
			Known:      true,
			Registered: state == "REGISTERED" || strings.Contains(line, "onRegistered"),
			Rat:        rat,
			Line:       state + " rat=" + strconv.Itoa(rat),
		}
	}
	return ims
}

// RegisteredOnLTE says whether the last event is a registration on LTE: what a
// VoLTE call needs. Unknown or a registration on another rat is no.
func (i IMS) RegisteredOnLTE() bool {
	return i.Known && i.Registered && OnLTE(IMSAccess(i.Rat))
}

// IMSAccess is the access of an IMS rat number: Samsung IMS logs both the RIL radio
// technology (14 LTE, 19 LTE_CA, 20 NR) and the network type (13 LTE).
func IMSAccess(rat int) pb.RadioAccess {
	switch rat {
	case 13, 14:
		return pb.RadioAccess_RADIO_ACCESS_LTE
	case 19:
		return pb.RadioAccess_RADIO_ACCESS_LTE_CA
	case 20:
		return pb.RadioAccess_RADIO_ACCESS_NR_SA
	}
	return pb.RadioAccess_RADIO_ACCESS_OTHER
}

// ToolState is what RadioTool and the probe printed.
type ToolState struct {
	// SubID and Slot are -1 when unknown.
	SubID, Slot int
	// All, Power and Effective are masks; All is 0 and the others -1 when unknown.
	All, Power, Effective int64
	// Modem is the mode the modem has now (getPreferredNetworkType); -1 when unknown.
	Modem int
	// ReasonAPI: the allowed network types for a reason are there (R).
	ReasonAPI bool
	// Ok is the result of hold or set; nil when none ran.
	Ok          *bool
	Unsupported string
	Error       string
	// Busy: the idle guard found a call, so nothing ran.
	Busy bool
	// Saved is Settings.Global preferred_network_mode<sub>; -1 when unknown.
	Saved int
	// SavedList is Settings.Global preferred_network_mode, a mode per slot.
	SavedList   string
	NetworkType string
	// CallIdle: every mCallState is 0; CallKnown: there was one.
	CallIdle, CallKnown bool
	IMS                 IMS
}

// Access is what gsm.network.type says.
func (t ToolState) Access() pb.RadioAccess { return AccessFromNetworkType(t.NetworkType) }

// Failed says whether the tool could not read the state.
func (t ToolState) Failed() bool {
	return t.Error != "" || t.Unsupported != "" || t.SubID < 0 || t.Modem < 0
}

// ParseTool reads the key=value lines of RadioTool and the probe.
func ParseTool(output string) ToolState {
	t := ToolState{SubID: -1, Slot: -1, Power: -1, Effective: -1, Modem: -1, Saved: -1}
	var ims []string
	fallback := -1
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "ims: "); ok {
			ims = append(ims, rest)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "calls:"); ok {
			fields := strings.Fields(rest)
			t.CallKnown, t.CallIdle = len(fields) > 0, len(fields) > 0
			for _, f := range fields {
				if f != "0" {
					t.CallIdle = false
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "sub":
			t.SubID = atoi(value, -1)
		case "sub_fallback":
			fallback = atoi(value, -1)
		case "slot":
			t.Slot = atoi(value, -1)
		case "all":
			t.All = atoi64(value, 0)
		case "power":
			t.Power = atoi64(value, -1)
		case "effective":
			t.Effective = atoi64(value, -1)
		case "modem":
			t.Modem = atoi(value, -1)
		case "reason_api":
			t.ReasonAPI = value == "1" || value == "true"
		case "ok":
			result := value == "1" || value == "true"
			t.Ok = &result
		case "unsupported":
			t.Unsupported = value
		case "error":
			t.Error = value
		case "busy":
			t.Busy = value == "1"
		case "saved":
			t.Saved = atoi(value, -1)
		case "list":
			t.SavedList = value
		case "type":
			t.NetworkType = value
		}
	}
	if t.SubID < 0 && fallback >= 0 {
		t.SubID = fallback
	}
	t.IMS = ParseIMS(strings.Join(ims, "\n"))
	return t
}

func atoi(s string, otherwise int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return otherwise
	}
	return n
}

func atoi64(s string, otherwise int64) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return otherwise
	}
	return n
}

// Holding says whether the POWER reason limits the allowed types.
func (t ToolState) Holding() bool {
	return t.Power >= 0 && t.All > 0 && t.Power&t.All != t.All
}

// HeldTo says whether the POWER reason is mask and the modem follows it: the map
// alone can say so while the modem was never told.
func (t ToolState) HeldTo(mask int64) bool {
	if t.Power < 0 || t.All <= 0 || t.Power != mask&t.All || t.Modem < 0 {
		return false
	}
	switch mask {
	case MaskLTE:
		return !IncludesNR(t.Modem)
	case MaskNR:
		return !IncludesLTE(t.Modem)
	}
	return true
}

// ToolClass is RadioTool, in the companion's APK.
const ToolClass = "me.alex4386.utils.scr01tray.companion.RadioTool"

func toolInvocation(apk string, args ...string) string {
	return "CLASSPATH=" + voice.Quote(apk) + " app_process /system/bin " + ToolClass + " " + strings.Join(args, " ") + " 2>&1"
}

// ToolCommand runs RadioTool as root. args are numbers or fixed words only.
func ToolCommand(apk string, args ...string) string {
	return voice.JavaEnv + toolInvocation(apk, args...)
}

// Arg formats a number for ToolCommand.
func Arg[N int | int64](n N) string { return strconv.FormatInt(int64(n), 10) }

// idleGuard succeeds only when every phone's mCallState is 0 (1 ringing, 2 off hook).
// It fails when the state can't be read: no change on a guess.
const idleGuard = `[ "$(dumpsys telephony.registry 2>/dev/null | grep -o -E 'mCallState=[0-9]+' | sort -u | tr '\n' ' ')" = "mCallState=0 " ]`

// GuardedCommand runs command only while no call is up, and prints busy=1 otherwise.
func GuardedCommand(command string) string {
	return "if " + idleGuard + "; then " + command + "; else echo busy=1; fi"
}

// imsLines keeps the LGU VoLTE profile only: the emergency or SMS profile's lines say
// nothing about VoLTE calls.
const (
	callsLine = `echo "calls: $(dumpsys telephony.registry 2>/dev/null | grep -o -E 'mCallState=[0-9]+' | cut -d= -f2 | tr '\n' ' ')"`
	imsLines  = `dumpsys secims 2>/dev/null | grep -E '\|[A-Z_]+\].*(rat=|RAT = )[0-9]+|RegisterTask\(s\):' | grep -F 'LGU VoLTE' | grep -v -i -E 'impi|impu|imsi|msisdn|sip:|tel:' | tail -3 | sed 's/^/ims: /'`
	typeLine  = `echo "type=$(getprop gsm.network.type)"`
)

// ProbeCommand reads everything in one root shell: RadioTool's state, the saved
// modes, the network type, the call state and the IMS registration.
func ProbeCommand(apk string) string {
	return voice.JavaEnv +
		`S=$(` + toolInvocation(apk, "state") + `); echo "$S"; ` +
		`sub=$(echo "$S" | sed -n 's/^sub=//p'); ` +
		`case "$sub" in ''|null|-*) sub=$(settings get global multi_sim_data_call);; esac; ` +
		`case "$sub" in ''|null|-*) sub=$(content query --uri content://telephony/siminfo --where sim_id=0 --projection _id 2>/dev/null | sed -n 's/.*_id=\([0-9]*\).*/\1/p' | head -1);; esac; ` +
		`echo "sub_fallback=$sub"; ` +
		`echo "saved=$(settings get global preferred_network_mode$sub)"; ` +
		`echo "list=$(settings get global preferred_network_mode)"; ` +
		typeLine + "; " + callsLine + "; " + imsLines
}

// WaitCommand is the cheap read polled while waiting: no app_process.
func WaitCommand() string {
	return typeLine + "; " + callsLine + "; " + imsLines
}

// TypeCommand reads the network type alone.
func TypeCommand() string { return typeLine }

// SavedCommand prints the saved mode of a subscription.
func SavedCommand(sub int) string {
	return `echo "saved=$(settings get global preferred_network_mode` + Arg(sub) + `)"`
}

// PutSavedCommand writes the saved mode of a subscription that is not the current one.
func PutSavedCommand(sub, mode int) string {
	return "settings put global preferred_network_mode" + Arg(sub) + " " + Arg(mode)
}

// SetListCommand rewrites slot's mode in the global list (24,26). False when it
// already matches or the list does not parse.
func SetListCommand(slot, mode int, current string) (string, bool) {
	current = strings.TrimSpace(current)
	if current == "" || current == "null" || slot < 0 {
		return "", false
	}
	parts := strings.Split(current, ",")
	if slot >= len(parts) {
		return "", false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return "", false
		}
		parts[i] = strconv.Itoa(n)
	}
	if parts[slot] == strconv.Itoa(mode) {
		return "", false
	}
	parts[slot] = strconv.Itoa(mode)
	return "settings put global preferred_network_mode " + strings.Join(parts, ","), true
}

// Marker kinds and holds.
const (
	KindPower      = "power"
	KindPersistent = "persistent"
	HoldLTE        = "lte"
	HoldNR         = "nr"
)

// MarkerFile, in the companion's data dir, says a hold is on, so a restart undoes it.
const MarkerFile = "network-hold.json"

// Marker is one hold: in memory (power) or through the saved mode (persistent).
type Marker struct {
	Kind      string `json:"kind"`
	Hold      string `json:"hold"`
	SavedMode int    `json:"saved_mode"`
	SubID     int    `json:"sub_id"`
	// PrevPower is the POWER mask before the hold, restored after it.
	PrevPower int64 `json:"prev_power"`
	// SetMode is the mode a persistent hold wrote (11 or 23).
	SetMode   int   `json:"set_mode"`
	StartedMs int64 `json:"started_ms"`
}

// Mask is the POWER mask the hold sets.
func (m Marker) Mask() int64 {
	if m.Hold == HoldNR {
		return MaskNR
	}
	return MaskLTE
}

func EncodeMarker(m Marker) ([]byte, error) { return json.Marshal(m) }

func DecodeMarker(data []byte) (Marker, error) {
	var m Marker
	err := json.Unmarshal(data, &m)
	return m, err
}

// NeedsLTEHold says whether an outgoing call should wait for LTE first.
func NeedsLTEHold(access pb.RadioAccess, saved int, policy *pb.CallPolicy) bool {
	return policy.GetLteForOutgoingCalls() && access == pb.RadioAccess_RADIO_ACCESS_NR_SA && IncludesLTE(saved)
}

// DefaultPolicy is the call policy before anyone changes it.
func DefaultPolicy() *pb.CallPolicy {
	return &pb.CallPolicy{LteForOutgoingCalls: true, BackToSaAfterCall: true, AutoAnswerAfterMs: 3000}
}

// VoLTESetup says whether the companion applies and keeps the VoLTE setup (VoLTE
// Calls). Unset means on, as before the setting existed.
func VoLTESetup(policy *pb.CallPolicy) bool {
	return policy == nil || policy.VolteSetup == nil || policy.GetVolteSetup()
}

// ClampAutoAnswer keeps the delay within 0..30 s.
func ClampAutoAnswer(ms int32) int32 { return min(max(ms, 0), 30000) }
