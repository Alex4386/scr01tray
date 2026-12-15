package mms

import (
	"strings"
	"testing"
)

const probeNeedsMMS = `@@pref
Row: 0 _id=3, numeric=45006, apn=internet.lguplus.co.kr, type=default,supl, mmsc=NULL, mmsproxy=NULL, mmsport=NULL
@@all
@@orig
@@applied
@@end
`

func TestParseAPNProbe(t *testing.T) {
	p := ParseAPNProbe(probeNeedsMMS)
	if p.Preferred == nil || p.Preferred.ID != "3" || p.Preferred.Type != "default,supl" || !p.Preferred.MMSCNull || p.Orig.Present {
		t.Fatalf("%+v", p)
	}
	p = ParseAPNProbe("@@pref\n@@all\nRow: 0 _id=5, numeric=45006, apn=internet.lguplus.co.kr, type=, mmsc=http://a:1, mmsproxy=, mmsport=\n" +
		"Row: 1 _id=6, numeric=45006, apn=ims, type=ims, mmsc=NULL, mmsproxy=NULL, mmsport=NULL\n" +
		"@@orig\nid=5\ntype=default\nmmsc_null=1\n@@applied\nid=5\ntype=default,mms\nmmsc=http://omammsc.uplus.co.kr:9084\n@@end")
	if p.Preferred != nil || len(p.Candidates) != 2 || !p.Orig.Present || !p.Orig.MMSCNull || p.Applied.MMSC != LGUPlusMMSC {
		t.Fatalf("%+v", p)
	}
	if ParseAPNProbe("@@pref\nError: no permission\n").Preferred != nil {
		t.Error("error line read as a row")
	}
}

func TestPlanAPN(t *testing.T) {
	plan := PlanAPN(ParseAPNProbe(probeNeedsMMS))
	if !plan.Apply || plan.Type != "default,supl,mms" || !plan.SetMMSC {
		t.Fatalf("%+v", plan)
	}
	ready := strings.Replace(probeNeedsMMS, "type=default,supl, mmsc=NULL", "type=default,mms,supl, mmsc=http://omammsc.uplus.co.kr:9084/", 1)
	if plan := PlanAPN(ParseAPNProbe(ready)); !plan.Ready || plan.Apply {
		t.Errorf("ready: %+v", plan)
	}
	wrongMMSC := strings.Replace(probeNeedsMMS, "type=default,supl, mmsc=NULL", "type=*, mmsc=http://other", 1)
	if plan := PlanAPN(ParseAPNProbe(wrongMMSC)); !plan.Apply || plan.Type != "*" || !plan.SetMMSC {
		t.Errorf("wrong mmsc: %+v", plan)
	}
	other := strings.Replace(probeNeedsMMS, "45006", "45005", 1)
	if plan := PlanAPN(ParseAPNProbe(other)); plan.Apply || plan.Detail == "" {
		t.Errorf("other carrier: %+v", plan)
	}
	if plan := PlanAPN(ParseAPNProbe("@@pref\n@@all\n@@end")); plan.Apply || plan.Detail == "" {
		t.Errorf("none: %+v", plan)
	}
}

func TestAPNCommands(t *testing.T) {
	p := ParseAPNProbe(probeNeedsMMS)
	plan := PlanAPN(p)
	apply := APNApplyCommand("/data/adb/x", plan, p.Orig)
	for _, want := range []string{
		`printf '%s\n' 'id=3' 'type=default,supl' 'mmsc_null=1' > /data/adb/x/apn.orig`,
		`content update --uri content://telephony/carriers --where '_id=3' --bind 'type:s:default,supl,mms' --bind 'mmsc:s:http\://omammsc.uplus.co.kr\:9084'`,
		`'mmsc=http://omammsc.uplus.co.kr:9084' > /data/adb/x/apn.applied`,
	} {
		if !strings.Contains(apply, want) {
			t.Errorf("apply lacks %q:\n%s", want, apply)
		}
	}
	// orig is kept once per row.
	if strings.Contains(APNApplyCommand("/d", plan, APNRecord{ID: "3", Present: true}), "apn.orig") {
		t.Error("orig written twice")
	}
	restore := APNRestoreCommand("/d", APNRecord{ID: "3", Type: "default,supl", MMSCNull: true, Present: true})
	if !strings.Contains(restore, `--bind 'mmsc:n:'`) || !strings.Contains(restore, "rm -f /d/apn.orig /d/apn.applied") {
		t.Errorf("restore: %s", restore)
	}
	quoted := APNRestoreCommand("/d", APNRecord{ID: "3", Type: "a'b", MMSC: `x\y`, Present: true})
	if !strings.Contains(quoted, `'type:s:a'\''b'`) || !strings.Contains(quoted, `'mmsc:s:x\\y'`) {
		t.Errorf("quoting: %s", quoted)
	}
	applied := APNRecord{ID: "3", Type: "default,supl,mms", MMSC: LGUPlusMMSC, Present: true}
	if !applied.Matches(APNRow{ID: "3", Type: "default,supl,mms", MMSC: LGUPlusMMSC}) ||
		applied.Matches(APNRow{ID: "3", Type: "default", MMSC: LGUPlusMMSC}) {
		t.Error("matches")
	}
}
