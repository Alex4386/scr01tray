//go:build companion

package companion

import (
	"context"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/android"
	"github.com/Alex4386/scr01tray/internal/mhs"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// ClientsSource lists the hotspot's clients from Android.
type ClientsSource interface {
	Clients(ctx context.Context) (*pb.HotspotClients, error)
}

// UsageSource counts mobile data from Android: bytes per window, in order.
type UsageSource interface {
	Usage(ctx context.Context, windows []*pb.UsageWindowRequest) ([]int64, error)
}

func (s ShellSource) Clients(ctx context.Context) (*pb.HotspotClients, error) {
	output, err := s.Run(ctx, android.ClientsCommand)
	if output == "" && err != nil {
		return nil, err
	}
	return android.HotspotClients(output), nil
}

// androidReading is what Android said, each part when last read.
type androidReading struct {
	status  *pb.AndroidStatus
	clients *pb.HotspotClients
	// Usage, with the page's limits.
	monthly, threeDay *pb.UsagePeriod
}

// compose makes one reading for clients: each part from the page when it gave it this
// time, and from Android otherwise. The page refuses its signed-in parts while the
// SCR01's screen is on, and asks for the password; Android does neither.
func compose(page *mhs.Result, pageErr error, previous *pb.DeviceStatus, includeInfo bool, a androidReading, now time.Time) *pb.WatchDeviceResponse {
	var status *pb.DeviceStatus
	var issue *pb.Issue
	var fresh *pb.DeviceStatus // what the page read this time
	pageDetailed := false
	if pageErr == nil && page != nil {
		status, issue = mhs.Combine(page, previous, includeInfo)
		fresh = page.Status
		pageDetailed = page.DetailError == nil
	} else {
		status = &pb.DeviceStatus{}
		if previous != nil {
			status = proto.Clone(previous).(*pb.DeviceStatus)
		}
		status.SignalCurrent = false
		issue = mhs.AsError(pageErr).Issue()
	}

	radio := a.status.GetRadio()
	if (fresh == nil || fresh.SignalPercent == nil) && radio.GetPercent() > 0 {
		status.SignalPercent = radio.Percent
		status.SignalBars = min(radio.GetPercent()/25, 4)
		status.SignalFraction = float64(radio.GetPercent()) / 100
		status.SignalCurrent = true
		switch {
		case radio.GetFiveG():
			status.RadioTechnology = pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G
		case strings.Contains(radio.GetDataTechnology(), "LTE"):
			status.RadioTechnology = pb.RadioTechnology_RADIO_TECHNOLOGY_LTE
		}
	}
	if !fresh.GetRadioStatusKnown() && radio != nil && radio.InService != nil {
		status.RadioStatusKnown = true
		status.RadioConnected = radio.GetInService()
	}
	if !fresh.GetMonthlyUsage().GetAvailable() && a.monthly != nil {
		status.MonthlyUsage = a.monthly
		status.ThreeDayUsage = a.threeDay
	}

	covered := false
	if !pageDetailed {
		if battery := a.status.GetBattery(); battery != nil && battery.Level != nil {
			status.BatteryPercent = battery.Level
			covered = true
		}
		if telephony := a.status.GetTelephony(); telephony != nil && telephony.SimReady != nil {
			status.SimAvailable = telephony.SimReady
			covered = true
		}
		if operator := a.status.GetTelephony().GetOperatorName(); status.Carrier == "" && operator != "" {
			status.Carrier = carrierName(operator)
		}
		if a.clients != nil {
			status.Devices = a.clients.Devices
			status.ConnectedCount = proto.Int32(int32(len(a.clients.Devices)))
		}
		if covered {
			status.Detailed = true
			status.DetailsReadAt = proto.Int64(now.Unix())
		}
	}

	// What the page would not give, Android gave: its refusal is not the client's issue.
	if covered || pageDetailed {
		return &pb.WatchDeviceResponse{Status: status, Issue: mhs.StateIssue(status)}
	}
	if pageErr != nil && status.SignalPercent == nil {
		return &pb.WatchDeviceResponse{Issue: issue, Failed: true}
	}
	return &pb.WatchDeviceResponse{Status: status, Issue: issue}
}

// carrierName is the carrier as one name. Android can give the SIM's name and the
// network's together ("LG U+ | LGU+"); when the parts name the same carrier, the
// first is kept, and distinct parts stay joined.
func carrierName(operator string) string {
	var names []string
	seen := map[string]bool{}
	for _, part := range strings.Split(operator, "|") {
		part = strings.TrimSpace(part)
		key := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
				return r
			case r >= 'A' && r <= 'Z':
				return r + 'a' - 'A'
			case r > 127:
				return r
			}
			return -1
		}, part)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, part)
	}
	return strings.Join(names, " | ")
}
