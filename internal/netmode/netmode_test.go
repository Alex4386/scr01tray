package netmode

import (
	"strings"
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

func TestModes(t *testing.T) {
	for ril, want := range map[int]pb.NetworkMode{
		24: pb.NetworkMode_NETWORK_MODE_NR_LTE,
		11: pb.NetworkMode_NETWORK_MODE_LTE_ONLY,
		23: pb.NetworkMode_NETWORK_MODE_NR_ONLY,
		9:  pb.NetworkMode_NETWORK_MODE_OTHER,
		-1: pb.NetworkMode_NETWORK_MODE_UNSPECIFIED,
	} {
		if got := ModeOf(ril); got != want {
			t.Errorf("ModeOf(%d) = %v", ril, got)
		}
		if ril == 24 || ril == 11 || ril == 23 {
			if back, ok := RILMode(want); !ok || back != ril {
				t.Errorf("RILMode(%v) = %d %v", want, back, ok)
			}
		}
	}
	for _, mode := range []pb.NetworkMode{pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, pb.NetworkMode_NETWORK_MODE_OTHER} {
		if _, ok := RILMode(mode); ok {
			t.Errorf("RILMode(%v) ok", mode)
		}
	}
}

func TestIncludes(t *testing.T) {
	for _, c := range []struct {
		ril     int
		lte, nr bool
	}{{11, true, false}, {9, true, false}, {23, false, true}, {24, true, true}, {33, true, true}, {3, false, false}, {-1, false, false}} {
		if IncludesLTE(c.ril) != c.lte || IncludesNR(c.ril) != c.nr {
			t.Errorf("%d: lte %v nr %v", c.ril, IncludesLTE(c.ril), IncludesNR(c.ril))
		}
	}
}

func TestAccessFromNetworkType(t *testing.T) {
	for prop, want := range map[string]pb.RadioAccess{
		"NR_SA":       pb.RadioAccess_RADIO_ACCESS_NR_SA,
		"NR":          pb.RadioAccess_RADIO_ACCESS_NR_SA,
		"LTE,Unknown": pb.RadioAccess_RADIO_ACCESS_LTE,
		"LTE_CA":      pb.RadioAccess_RADIO_ACCESS_LTE_CA,
		"":            pb.RadioAccess_RADIO_ACCESS_NONE,
		"Unknown":     pb.RadioAccess_RADIO_ACCESS_NONE,
		"HSPA":        pb.RadioAccess_RADIO_ACCESS_OTHER,
	} {
		if got := AccessFromNetworkType(prop); got != want {
			t.Errorf("%q: %v", prop, got)
		}
	}
}

func TestParseIMS(t *testing.T) {
	for _, c := range []struct {
		name, text string
		registered bool
		rat        int
	}{
		{"state", "12-13 14:10:01.100 [LGU VoLTE|REGISTERED] updateRegistration: reason x rat=20", true, 20},
		{"onRegistered", "12-13 14:10:02.200 [LGU VoLTE|REGISTERING] onRegistered: service=[mmtel] RAT = 13", true, 13},
		{"task", "RegisterTask(s): LGU VoLTE (REGISTERED, rat = 14, pdn = 11)", true, 14},
		{"deregistering", "RegisterTask(s): LGU VoLTE (DEREGISTERING, rat = 20)", false, 20},
		{"last wins", "[LGU VoLTE|REGISTERED] x rat=20\nRegisterTask(s): LGU VoLTE (REGISTERING, rat = 14)", false, 14},
		{"task without rat", "RegisterTask(s): LGU VoLTE (IDLE)", false, -1},
	} {
		ims := ParseIMS(c.text)
		if !ims.Known || ims.Registered != c.registered || ims.Rat != c.rat {
			t.Errorf("%s: %+v", c.name, ims)
		}
		if strings.Contains(ims.Line, "LGU") || strings.Contains(ims.Line, ":") {
			t.Errorf("%s: line has more than state and rat: %q", c.name, ims.Line)
		}
	}
	if ims := ParseIMS("nothing here"); ims.Known {
		t.Errorf("known: %+v", ims)
	}
}

func TestIMSAccess(t *testing.T) {
	for rat, want := range map[int]pb.RadioAccess{
		13: pb.RadioAccess_RADIO_ACCESS_LTE, 14: pb.RadioAccess_RADIO_ACCESS_LTE,
		19: pb.RadioAccess_RADIO_ACCESS_LTE_CA, 20: pb.RadioAccess_RADIO_ACCESS_NR_SA,
		18: pb.RadioAccess_RADIO_ACCESS_OTHER,
	} {
		if got := IMSAccess(rat); got != want {
			t.Errorf("%d: %v", rat, got)
		}
	}
}

func TestRegisteredOnLTE(t *testing.T) {
	for text, want := range map[string]bool{
		"[LGU VoLTE|REGISTERED] x rat=14":                    true,
		"RegisterTask(s): LGU VoLTE (REGISTERED, rat = 19)":  true,
		"[LGU VoLTE|REGISTERING] onRegistered: x RAT = 13":   true,
		"[LGU VoLTE|REGISTERED] x rat=20":                    false,
		"RegisterTask(s): LGU VoLTE (REGISTERING, rat = 14)": false,
		"RegisterTask(s): LGU VoLTE (REGISTERED)":            false,
		"nothing here": false,
		"[LGU VoLTE|REGISTERED] x rat=14\n[LGU VoLTE|DEREGISTERED] x rat=14": false,
	} {
		if got := ParseIMS(text).RegisteredOnLTE(); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestParseTool(t *testing.T) {
	out := `ok=true
sub=1
slot=0
all=916479
power=266240
effective=266240
modem=11
reason_api=1
sub_fallback=1
saved=24
list=24,26
type=LTE,Unknown
calls: 0 0
ims: [LGU VoLTE|REGISTERED] x rat=14
something we don't know=7`
	st := ParseTool(out)
	if st.Ok == nil || !*st.Ok || st.SubID != 1 || st.Slot != 0 || st.All != 916479 || st.Power != 266240 ||
		st.Effective != 266240 || st.Modem != 11 || !st.ReasonAPI || st.Saved != 24 || st.SavedList != "24,26" ||
		st.Access() != pb.RadioAccess_RADIO_ACCESS_LTE || !st.CallKnown || !st.CallIdle || !st.IMS.Registered || st.IMS.Rat != 14 {
		t.Fatalf("%+v", st)
	}
	if st.Failed() || !st.Holding() || !st.HeldTo(MaskLTE) {
		t.Errorf("failed %v holding %v held %v", st.Failed(), st.Holding(), st.HeldTo(MaskLTE))
	}

	if st := ParseTool("unsupported=setAllowedNetworkTypesForReason"); st.Unsupported == "" || !st.Failed() {
		t.Errorf("unsupported: %+v", st)
	}
	if st := ParseTool("error=no subscription"); st.Error != "no subscription" || !st.Failed() {
		t.Errorf("error: %+v", st)
	}
	if st := ParseTool("busy=1"); !st.Busy {
		t.Errorf("busy: %+v", st)
	}
	if st := ParseTool("calls: 0 2"); !st.CallKnown || st.CallIdle {
		t.Errorf("calls: %+v", st)
	}
	if st := ParseTool("calls: "); st.CallKnown {
		t.Errorf("no calls: %+v", st)
	}
	if st := ParseTool("sub_fallback=3\nsaved=null"); st.SubID != 3 || st.Saved != -1 {
		t.Errorf("fallback: %+v", st)
	}
	if st := ParseTool("ok=false"); st.Ok == nil || *st.Ok {
		t.Errorf("ok=false: %+v", st)
	}
}

func TestHeldTo(t *testing.T) {
	base := ToolState{All: MaskAllR, Power: MaskLTE, Modem: 11}
	if !base.HeldTo(MaskLTE) || !base.Holding() {
		t.Error("held")
	}
	noop := base
	noop.Modem = 24
	if noop.HeldTo(MaskLTE) {
		t.Error("map set but modem on 24 counts as held")
	}
	unknown := base
	unknown.Modem = -1
	if unknown.HeldTo(MaskLTE) {
		t.Error("unknown modem counts as held")
	}
	nr := ToolState{All: MaskAllR, Power: MaskNR, Modem: 23}
	if !nr.HeldTo(MaskNR) || nr.HeldTo(MaskLTE) {
		t.Error("nr")
	}
	all := ToolState{All: MaskAllR, Power: MaskAllR, Modem: 24}
	if all.Holding() || all.HeldTo(MaskLTE) {
		t.Error("all")
	}
}

func TestSetListCommand(t *testing.T) {
	if cmd, ok := SetListCommand(0, 11, "24,26"); !ok || cmd != "settings put global preferred_network_mode 11,26" {
		t.Errorf("%q %v", cmd, ok)
	}
	if cmd, ok := SetListCommand(1, 11, "24, 26"); !ok || cmd != "settings put global preferred_network_mode 24,11" {
		t.Errorf("%q %v", cmd, ok)
	}
	for _, c := range []struct {
		slot    int
		current string
	}{{0, "24"}, {0, "null"}, {0, ""}, {2, "24,26"}, {0, "24,x"}, {-1, "24"}} {
		if _, ok := SetListCommand(c.slot, 24, c.current); ok {
			t.Errorf("%d %q passed", c.slot, c.current)
		}
	}
}

func TestMarker(t *testing.T) {
	m := Marker{Kind: KindPower, Hold: HoldLTE, SavedMode: 24, SubID: 1, PrevPower: 1234, SetMode: 0, StartedMs: 99}
	data, err := EncodeMarker(m)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeMarker(data)
	if err != nil || back != m {
		t.Fatalf("%+v %v", back, err)
	}
	if m.Mask() != MaskLTE || (Marker{Hold: HoldNR}).Mask() != MaskNR {
		t.Error("mask")
	}
	if _, err := DecodeMarker([]byte("nope")); err == nil {
		t.Error("bad marker decoded")
	}
}

func TestNeedsLTEHold(t *testing.T) {
	on := DefaultPolicy()
	sa := pb.RadioAccess_RADIO_ACCESS_NR_SA
	if !NeedsLTEHold(sa, 24, on) {
		t.Error("SA with 24")
	}
	if NeedsLTEHold(sa, 23, on) || NeedsLTEHold(pb.RadioAccess_RADIO_ACCESS_LTE, 24, on) || NeedsLTEHold(sa, -1, on) {
		t.Error("held where it should not")
	}
	off := DefaultPolicy()
	off.LteForOutgoingCalls = false
	if NeedsLTEHold(sa, 24, off) || NeedsLTEHold(sa, 24, nil) {
		t.Error("policy off")
	}
}

func TestPolicy(t *testing.T) {
	p := DefaultPolicy()
	if !p.LteForOutgoingCalls || !p.BackToSaAfterCall || p.AutoAnswer || p.AutoAnswerAfterMs != 3000 {
		t.Errorf("%v", p)
	}
	if ClampAutoAnswer(-5) != 0 || ClampAutoAnswer(40000) != 30000 || ClampAutoAnswer(1000) != 1000 {
		t.Error("clamp")
	}
}

func TestCommands(t *testing.T) {
	cmd := GuardedCommand("X")
	if !strings.HasPrefix(cmd, "if [ \"$(dumpsys telephony.registry") || !strings.Contains(cmd, "then X; else echo busy=1; fi") {
		t.Errorf("guard: %s", cmd)
	}
	tool := ToolCommand("/data/app/x'y/base.apk", "hold", Arg(MaskLTE), Arg(1))
	if !strings.Contains(tool, `CLASSPATH='/data/app/x'\''y/base.apk' app_process /system/bin `+ToolClass+" hold 266240 1 2>&1") {
		t.Errorf("tool: %s", tool)
	}
	probe := ProbeCommand("/a.apk")
	for _, part := range []string{" state 2>&1", "multi_sim_data_call", "preferred_network_mode$sub", "gsm.network.type", "calls: ", "ims: "} {
		if !strings.Contains(probe, part) {
			t.Errorf("probe lacks %q", part)
		}
	}
	if strings.Contains(WaitCommand(), "app_process") {
		t.Error("wait runs app_process")
	}
	if !strings.Contains(WaitCommand(), "grep -F 'LGU VoLTE'") {
		t.Error("IMS lines not limited to the LGU VoLTE profile")
	}
}
