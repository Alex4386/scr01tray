//go:build companion

package companion

import (
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/mhs"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

func androidSide() androidReading {
	return androidReading{
		status: &pb.AndroidStatus{
			Radio:     &pb.RadioMetrics{Percent: proto.Int32(75), FiveG: true, InService: proto.Bool(true)},
			Battery:   &pb.Battery{Level: proto.Int32(41), Charge: pb.Battery_CHARGE_CHARGING},
			Telephony: &pb.Telephony{SimReady: proto.Bool(true), OperatorName: "LG U+"},
		},
		clients: &pb.HotspotClients{Devices: []*pb.ConnectedDevice{{Name: "laptop", MacAddress: "aa"}}},
		monthly: &pb.UsagePeriod{Available: true, UsedGb: 3},
	}
}

func TestScreenOnAndroidFillsEverything(t *testing.T) {
	// The page answered only what needs no sign-in, then refused: its screen is on.
	page := &mhs.Result{
		Status:      &pb.DeviceStatus{Carrier: "LG U+ | LGU+"},
		DetailError: &mhs.Error{Kind: pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE},
	}
	got := compose(page, nil, nil, true, androidSide(), time.Now())
	s := got.Status
	if got.Failed || got.Issue != nil {
		t.Fatalf("issue %v failed %v", got.Issue, got.Failed)
	}
	if s.GetSignalPercent() != 75 || s.SignalBars != 3 || !s.SignalCurrent || s.RadioTechnology != pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G {
		t.Errorf("signal %v bars %d", s.SignalPercent, s.SignalBars)
	}
	if s.GetBatteryPercent() != 41 || !s.GetSimAvailable() || s.GetConnectedCount() != 1 || !s.Detailed || s.DetailsReadAt == nil {
		t.Errorf("details: battery %v sim %v count %v detailed %v", s.BatteryPercent, s.SimAvailable, s.ConnectedCount, s.Detailed)
	}
	if s.MonthlyUsage.GetUsedGb() != 3 || !s.RadioConnected || s.Carrier != "LG U+ | LGU+" {
		t.Errorf("usage %v connected %v carrier %q", s.MonthlyUsage, s.RadioConnected, s.Carrier)
	}
}

func TestThePageWinsWhenItAnswers(t *testing.T) {
	page := &mhs.Result{Status: &pb.DeviceStatus{
		SignalPercent: proto.Int32(52), SignalCurrent: true, BatteryPercent: proto.Int32(90),
		SimAvailable: proto.Bool(true), Detailed: true,
		MonthlyUsage: &pb.UsagePeriod{Available: true, UsedGb: 7},
	}}
	s := compose(page, nil, nil, true, androidSide(), time.Now()).Status
	if s.GetSignalPercent() != 52 || s.GetBatteryPercent() != 90 || s.MonthlyUsage.GetUsedGb() != 7 {
		t.Errorf("signal %v battery %v usage %v", s.SignalPercent, s.BatteryPercent, s.MonthlyUsage.GetUsedGb())
	}
}

func TestPageUnreachableStillReads(t *testing.T) {
	got := compose(nil, &mhs.Error{Kind: pb.IssueKind_ISSUE_KIND_UNREACHABLE}, nil, true, androidSide(), time.Now())
	if got.Failed || got.Status.GetBatteryPercent() != 41 || got.Issue != nil {
		t.Errorf("%v", got)
	}
}

func TestCarrierName(t *testing.T) {
	for in, want := range map[string]string{
		"LG U+ | LGU+": "LG U+",
		"LG U+":        "LG U+",
		"SKTelecom|KT": "SKTelecom | KT",
		" | olleh ":    "olleh",
		"":             "",
	} {
		if got := carrierName(in); got != want {
			t.Errorf("carrierName(%q) = %q, want %q", in, got, want)
		}
	}
}
