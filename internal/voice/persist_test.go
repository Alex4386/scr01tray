package voice

import (
	"strings"
	"testing"
)

const persistAllWrong = `numeric=45006
sub=3
vt=0
ovr=
apnread=1
cc_carrier_volte_available_bool=carrier_volte_available_bool = false
cc_carrier_volte_provisioned_bool=carrier_volte_provisioned_bool = false
cc_carrier_volte_provisioning_required_bool=carrier_volte_provisioning_required_bool = true
`

const persistAllRight = `numeric=45006,
sub=3
vt=1
ovr=1
apnread=1
imsapn=1
cc_carrier_volte_available_bool=carrier_volte_available_bool = true
cc_carrier_volte_provisioned_bool=carrier_volte_provisioned_bool = true
cc_carrier_volte_provisioning_required_bool=carrier_volte_provisioning_required_bool = false
`

func stepNames(steps []PersistStep) []string {
	var names []string
	for _, step := range steps {
		names = append(names, step.Name)
	}
	return names
}

func TestPersistPlanFixesOnlyWhatIsWrong(t *testing.T) {
	if steps := PersistPlan(ParsePersistProbe(persistAllRight)); len(steps) != 0 {
		t.Fatalf("all right: %q", stepNames(steps))
	}
	steps := PersistPlan(ParsePersistProbe(persistAllWrong))
	want := []string{
		"ims apn",
		"volte_vt_enabled",
		"carrier config carrier_volte_available_bool carrier_volte_provisioned_bool carrier_volte_provisioning_required_bool",
		VoLTEAvailProp,
	}
	if got := stepNames(steps); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("steps %q", got)
	}
	if steps[1].Command != VTEnableCommand("3") || !strings.Contains(steps[1].Command, `--where "_id=3"`) {
		t.Errorf("vt: %s", steps[1].Command)
	}
	cc := steps[2].Command
	for _, part := range []string{
		"cmd phone cc set-value -s 0 -p carrier_volte_available_bool true",
		"cmd phone cc set-value -s 0 -p carrier_volte_provisioned_bool true",
		"cmd phone cc set-value -s 0 -p carrier_volte_provisioning_required_bool false",
	} {
		if !strings.Contains(cc, part) {
			t.Errorf("cc lacks %q: %s", part, cc)
		}
	}
	if steps[3].Command != "setprop persist.dbg.volte_avail_ovr 1" {
		t.Errorf("prop: %s", steps[3].Command)
	}
}

func TestPersistPlanSetsOnlyTheWrongCarrierConfigKey(t *testing.T) {
	probe := strings.Replace(persistAllRight,
		"carrier_volte_provisioned_bool = true", "carrier_volte_provisioned_bool = false", 1)
	steps := PersistPlan(ParsePersistProbe(probe))
	if len(steps) != 1 || steps[0].Command != "cmd phone cc set-value -s 0 -p carrier_volte_provisioned_bool true" {
		t.Fatalf("steps %+v", steps)
	}
}

func TestPersistPlanLeavesAnUnreadableCarrierConfigKey(t *testing.T) {
	probe := strings.Replace(persistAllRight,
		"carrier_volte_available_bool = true", "Unknown command: cc", 1)
	p := ParsePersistProbe(probe)
	if steps := PersistPlan(p); len(steps) != 0 {
		t.Fatalf("steps %+v", steps)
	}
	if keys := p.UnreadableCarrierConfig(); len(keys) != 1 || keys[0] != "carrier_volte_available_bool" {
		t.Fatalf("unreadable %q", keys)
	}
	if p := ParsePersistProbe(persistAllRight + "phone=1234\n"); p.PhonePid != "1234" || len(p.UnreadableCarrierConfig()) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestPersistPlanLeavesOtherSIMs(t *testing.T) {
	probe := strings.Replace(persistAllWrong, "numeric=45006", "numeric=45005", 1)
	if steps := PersistPlan(ParsePersistProbe(probe)); len(steps) != 0 {
		t.Fatalf("steps %q", stepNames(steps))
	}
	if steps := PersistPlan(ParsePersistProbe("")); len(steps) != 0 {
		t.Fatalf("empty: %q", stepNames(steps))
	}
}

func TestPersistPlanAddsNoAPNWhenTheTableIsUnread(t *testing.T) {
	probe := strings.Replace(persistAllRight, "apnread=1\nimsapn=1\n", "", 1)
	if steps := PersistPlan(ParsePersistProbe(probe)); len(steps) != 0 {
		t.Fatalf("steps %q", stepNames(steps))
	}
}

func TestPersistPlanSkipsTheSwitchWithoutASubscription(t *testing.T) {
	probe := strings.Replace(persistAllRight, "sub=3\nvt=1\n", "sub=\n", 1)
	if steps := PersistPlan(ParsePersistProbe(probe)); len(steps) != 0 {
		t.Fatalf("steps %q", stepNames(steps))
	}
	if p := ParsePersistProbe("sub=3; rm\n"); p.Sub != "" {
		t.Errorf("sub %q", p.Sub)
	}
}

func TestIMSAPNAddCommandChecksFirst(t *testing.T) {
	c := IMSAPNAddCommand
	check, insert := strings.Index(c, hasIMSAPN+" && exit 0"), strings.Index(c, "content insert")
	if check < 0 || insert < check || !strings.Contains(c, apnRead+" || exit 3") {
		t.Fatalf("command: %s", c)
	}
	for _, bind := range []string{"type:s:ims", "numeric:s:45006", "apn:s:IMS", "mcc:s:450", "mnc:s:06"} {
		if !strings.Contains(c, bind) {
			t.Errorf("lacks %s", bind)
		}
	}
	if strings.Contains(c, "content update") || strings.Contains(c, "content delete") {
		t.Error("touches other rows")
	}
}

func TestPersistProbeCommandReadsEveryKey(t *testing.T) {
	for key := range VoLTECarrierConfig {
		if !strings.Contains(PersistProbeCommand, "cmd phone cc get-value -s 0 "+key) {
			t.Errorf("lacks %s", key)
		}
	}
}
