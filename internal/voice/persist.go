package voice

import (
	"sort"
	"strings"
)

// The persistent VoLTE fixes for LG U+, as scr01voice.sh applied them by hand: an
// IMS APN, the subscription's VoLTE user switch, three carrier config overrides and
// persist.dbg.volte_avail_ovr. They survive a reboot but not every reinstall or SIM
// change, so voice setup checks them and sets only what is wrong.

// LGUPlusNumeric is LG U+'s MCC+MNC.
const LGUPlusNumeric = "45006"

// VoLTEAvailProp makes the framework take VoLTE as available on the device.
const VoLTEAvailProp = "persist.dbg.volte_avail_ovr"

// VoLTECarrierConfig are the carrier config values VoLTE needs on LG U+.
var VoLTECarrierConfig = map[string]bool{
	"carrier_volte_available_bool":             true,
	"carrier_volte_provisioned_bool":           true,
	"carrier_volte_provisioning_required_bool": false,
}

// ccKeys is VoLTECarrierConfig's keys in a fixed order.
func ccKeys() []string {
	keys := make([]string, 0, len(VoLTECarrierConfig))
	for key := range VoLTECarrierConfig {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// simSub sets $sub to the subscription in SIM slot 0, from siminfo.
const simSub = `sub=$(content query --uri content://telephony/siminfo --projection _id:sim_id 2>/dev/null | ` +
	`grep "sim_id=0" | sed -n 's/.* _id=\([0-9]*\),.*/\1/p' | head -1); `

// apnQuery sets $A to LG U+'s APN types, as content query prints them.
const apnQuery = `A=$(content query --uri content://telephony/carriers --projection type --where "numeric='` + LGUPlusNumeric + `'" 2>&1); `

// hasIMSAPN is true when $A has a row whose type list holds ims.
const hasIMSAPN = `echo "$A" | grep -q -i -E 'type=([^,]*,)*ims(,|$)'`

// apnRead is true when $A is a query result, rows or none (not an error).
const apnRead = `echo "$A" | grep -q -E '^Row: |^No result found'`

// PersistProbeCommand prints key=value lines; ParsePersistProbe reads them.
var PersistProbeCommand = func() string {
	command := JavaEnv + simSub +
		`echo "numeric=$(getprop gsm.sim.operator.numeric)"; ` +
		`echo "sub=$sub"; ` +
		`[ -n "$sub" ] && echo "vt=$(content query --uri content://telephony/siminfo --projection volte_vt_enabled --where "_id=$sub" 2>/dev/null | ` +
		`sed -n 's/.*volte_vt_enabled=\([^,]*\).*/\1/p' | head -1)"; ` +
		`echo "ovr=$(getprop ` + VoLTEAvailProp + `)"; ` +
		`echo "phone=$(pidof com.android.phone)"; ` +
		apnQuery + apnRead + ` && echo "apnread=1"; ` + hasIMSAPN + ` && echo "imsapn=1"; `
	for _, key := range ccKeys() {
		command += `echo "cc_` + key + `=$(cmd phone cc get-value -s 0 ` + key + ` 2>&1 | head -1)"; `
	}
	return command + "true"
}()

// PersistProbe is what PersistProbeCommand found.
type PersistProbe struct {
	// LGUPlus: the SIM is LG U+'s. Nothing is changed for another SIM.
	LGUPlus bool
	// Sub is the subscription in SIM slot 0 ("" when unknown).
	Sub string
	// VTEnabled is siminfo's volte_vt_enabled for Sub.
	VTEnabled bool
	// AvailOvr: persist.dbg.volte_avail_ovr is 1.
	AvailOvr bool
	// APNRead: the APN table was read. IMSAPN: it has an ims-type row for LG U+.
	APNRead, IMSAPN bool
	// CarrierConfig is each VoLTECarrierConfig key's value, when cmd phone cc read one.
	CarrierConfig map[string]bool
	// PhonePid is the phone process's pid ("" when unknown).
	PhonePid string
}

// UnreadableCarrierConfig is the VoLTECarrierConfig keys cmd phone cc could not read.
func (p PersistProbe) UnreadableCarrierConfig() []string {
	var keys []string
	for _, key := range ccKeys() {
		if _, known := p.CarrierConfig[key]; !known {
			keys = append(keys, key)
		}
	}
	return keys
}

func ParsePersistProbe(output string) PersistProbe {
	p := PersistProbe{CarrierConfig: map[string]bool{}}
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch {
		case key == "numeric":
			// Dual SIM builds list one per slot: slot 0 is first.
			first, _, _ := strings.Cut(value, ",")
			p.LGUPlus = strings.TrimSpace(first) == LGUPlusNumeric
		case key == "sub":
			if isDigits(value) {
				p.Sub = value
			}
		case key == "vt":
			p.VTEnabled = value == "1"
		case key == "ovr":
			p.AvailOvr = value == "1"
		case key == "apnread":
			p.APNRead = value == "1"
		case key == "phone":
			if isDigits(value) {
				p.PhonePid = value
			}
		case key == "imsapn":
			p.IMSAPN = value == "1"
		case strings.HasPrefix(key, "cc_"):
			if on, known := ccValue(value); known {
				p.CarrierConfig[strings.TrimPrefix(key, "cc_")] = on
			}
		}
	}
	return p
}

// ccValue reads a boolean from `cmd phone cc get-value`'s line, "KEY = true" (the
// key is already cut off up to the first "="). Anything else is unknown.
func ccValue(value string) (on, known bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return false, false
	}
	switch fields[len(fields)-1] {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// PersistStep is one fix: Name for the log, Command to run.
type PersistStep struct {
	Name, Command string
}

// PersistPlan is the fixes the probe found wrong, none for a SIM that is not LG U+.
// A carrier config value is set only when it reads wrong: each set makes telephony
// and Samsung IMS read their config again, which can drop VoLTE's registration, so
// an unreadable one is left as it is.
func PersistPlan(p PersistProbe) []PersistStep {
	if !p.LGUPlus {
		return nil
	}
	var steps []PersistStep
	if p.APNRead && !p.IMSAPN {
		steps = append(steps, PersistStep{"ims apn", IMSAPNAddCommand})
	}
	if p.Sub != "" && !p.VTEnabled {
		steps = append(steps, PersistStep{"volte_vt_enabled", VTEnableCommand(p.Sub)})
	}
	var wrong []string
	for _, key := range ccKeys() {
		if on, known := p.CarrierConfig[key]; known && on != VoLTECarrierConfig[key] {
			wrong = append(wrong, key)
		}
	}
	if len(wrong) > 0 {
		steps = append(steps, PersistStep{"carrier config " + strings.Join(wrong, " "), CarrierConfigCommand(wrong)})
	}
	if !p.AvailOvr {
		steps = append(steps, PersistStep{VoLTEAvailProp, "setprop " + VoLTEAvailProp + " 1"})
	}
	return steps
}

// IMSAPNAddCommand adds LG U+'s IMS APN, checking again first: only when the APN table
// reads and has no ims-type row for LG U+. Other rows are never touched.
const IMSAPNAddCommand = JavaEnv + apnQuery + apnRead + " || exit 3; " + hasIMSAPN + " && exit 0; " +
	`content insert --uri content://telephony/carriers --bind name:s:"LG U+ IMS" --bind apn:s:IMS --bind type:s:ims ` +
	`--bind mcc:s:450 --bind mnc:s:06 --bind numeric:s:` + LGUPlusNumeric + ` --bind protocol:s:IPV4V6 --bind roaming_protocol:s:IP ` +
	`--bind carrier_enabled:i:1`

// VTEnableCommand turns on the VoLTE user switch of subscription sub (digits).
func VTEnableCommand(sub string) string {
	return JavaEnv + `content update --uri content://telephony/siminfo --bind volte_vt_enabled:i:1 --where "_id=` + sub + `"`
}

// CarrierConfigCommand sets keys (of VoLTECarrierConfig) for SIM slot 0, persistent.
func CarrierConfigCommand(keys []string) string {
	var parts []string
	for _, key := range keys {
		value := "false"
		if VoLTECarrierConfig[key] {
			value = "true"
		}
		parts = append(parts, "cmd phone cc set-value -s 0 -p "+key+" "+value)
	}
	return strings.Join(parts, " && ")
}
