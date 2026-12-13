package mhs

import (
	"encoding/json"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Replies as an SCR01 (LG U+, firmware SCR01KDU1AVK2) sent them, identifiers replaced.
const (
	publicReply   = `{"sys:carrier:s":"LG U+ | LGU+","sys:engbin:b":false,"sys:sys_type:s":"System","sys:lang:s":"ko","sys:debug_mode:b":false}`
	signInReply   = `{"signin:wifi_connection:s":1,"signin:device_name:s":"SCR01","signin:default_password:b":false,"signin:first_time_to_access:b":false,"communication:mode:i":0,"communication:hs_mode:b":true,"signin:update_software:s":"SCR01KDU1AVK2"}`
	usageReply    = `{"data_usage:o":{"one_month:o":{"data_usage_cycle:s":"(12.01~12.31)","maximum:s":"15.00","hs_value:s":"0.24","hs_a_value:s":"0.00","total_value:s":"0.24","warning_value:s":"14.00","limit_value:s":"14.00","warning_status:b":false,"limit_status:b":false,"data_usage_counter:i":0},"three_day:o":{"data_usage_cycle:s":"(12.10~12.12)","maximum:s":"15.00","hs_yesterday:s":"0.00","hs_today:s":"0.24","hs_a_yesterday:s":"0.00","hs_a_today:s":"0.00","total_value:s":"0.24","warning_value:s":"14.00","warning_status:b":false,"data_usage_counter:i":0}}}`
	strengthReply = `{"sys:strength:o":{"signal_percent:s":"50","signal_strength:s":"5G"}}`
	devicesReply  = `{"network:connected_devices:o":{"device_list:a":[{"name:s":"Mac","ipv4:s":"192.168.1.10","mac:s":"aa:bb:cc:dd:ee:ff","type:s":"Wi-Fi","time:s":"26. 12. 12. 13:40","duration:s":"00:17:14"},{"name:s":"PC","ipv4:s":"192.168.1.11","mac:s":"aa:bb:cc:dd:ee:00","type:s":"Ethernet","time:s":"26. 12. 12. 13:49","duration:s":"00:08:12"}]}}`
	batteryReply  = `{"radio:conn_status:i":0,"network:wifi_status:i":0,"network:rep_ipaddr:o":{},"sys:uptime:i":0,"sys:battery:i":12}`
	wifiReply     = `{"wifi:ap:o":{"ssid:s":"SCR01-TEST","band:i":1,"enabled:b":true,"authentication:s":"WPA2-PSK/WPA3-SAE (AES)","channel:s":"Auto (1)","password_indication:s":"pa;ss","privacy_seperator:b":false,"ssid_stealth:b":false,"pmf:b":true}}`
)

func decode(t *testing.T, text string) object {
	t.Helper()
	var payload object
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestReadingFromDeviceReplies(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.Local)
	r := newReading()
	for _, reply := range []string{publicReply, signInReply, strengthReply, usageReply, devicesReply, wifiReply} {
		r.merge(decode(t, reply))
	}
	// The battery's reply carries stale extras: only the asked key is merged.
	r.merge(onlyKeys(decode(t, batteryReply), batteryBody))
	s := r.finish(now)

	if s.Carrier != "LG U+ | LGU+" || s.DeviceName != "SCR01" || s.SoftwareVersion != "SCR01KDU1AVK2" {
		t.Errorf("basics: %q %q %q", s.Carrier, s.DeviceName, s.SoftwareVersion)
	}
	if s.GetSignalPercent() != 50 || s.SignalBars != 3 || s.RadioTechnology != pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G {
		t.Errorf("signal: %d%% %d bars %v", s.GetSignalPercent(), s.SignalBars, s.RadioTechnology)
	}
	if s.RadioStatusKnown {
		t.Error("the battery reply's radio:conn_status:i must not be merged")
	}
	if !s.RadioConnected {
		t.Error("the sign-in page says connected")
	}
	if s.GetBatteryPercent() != 12 {
		t.Errorf("battery %d", s.GetBatteryPercent())
	}
	if s.CommunicationMode != pb.CommunicationMode_COMMUNICATION_MODE_STANDARD || !s.CommunicationModeLocked {
		t.Errorf("mode %v locked %v", s.CommunicationMode, s.CommunicationModeLocked)
	}

	month := s.MonthlyUsage
	if month.Cycle != "12.01~12.31" || month.UsedGb != 0.24 || month.MaximumGb != 15 || month.OverWarning {
		t.Errorf("month: %+v", month)
	}
	if month.GetRemainingGb() != 14.76 {
		t.Errorf("remaining %v", month.GetRemainingGb())
	}
	// 11.58 days into a 31-day cycle.
	if p := month.GetProjectedGb(); p < 0.6 || p > 0.7 {
		t.Errorf("projected %v", p)
	}
	days := s.ThreeDayUsage
	if days.GetTodayGb() != 0.24 || days.GetYesterdayGb() != 0 || days.GetEarlierGb() != 0 {
		t.Errorf("three days: %+v", days)
	}

	if len(s.Devices) != 2 || s.Devices[0].Wired || !s.Devices[1].Wired {
		t.Errorf("devices: %+v", s.Devices)
	}
	if s.Wifi.BandLabel != "2.4 GHz" || s.Wifi.QrPayload != `WIFI:T:WPA;S:SCR01-TEST;P:pa\;ss;;` {
		t.Errorf("wifi: %q %q", s.Wifi.BandLabel, s.Wifi.QrPayload)
	}
}

func TestCombineKeepsEarlierReadings(t *testing.T) {
	now := time.Now()
	previous := newReading()
	previous.merge(decode(t, usageReply))
	previous.merge(decode(t, wifiReply))
	previous.status.Detailed = true
	old := previous.finish(now)

	// Signed in, the usage answer can come back empty; info was not asked for.
	fresh := newReading()
	fresh.merge(decode(t, strengthReply))
	fresh.status.Detailed = true
	status, issue := Combine(&Result{Status: fresh.finish(now)}, old, false)
	if !status.MonthlyUsage.GetAvailable() || status.Wifi == nil {
		t.Error("usage and Wi-Fi should carry over")
	}
	if issue != nil {
		t.Errorf("issue %v", issue)
	}

	// The screen is on: the last detailed status stays, with the issue.
	basic := newReading()
	basic.merge(decode(t, publicReply))
	screen := newError(pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE, "")
	status, issue = Combine(&Result{Status: basic.finish(now), DetailError: screen}, old, true)
	if !status.Detailed || status.Carrier != "LG U+ | LGU+" || issue.Kind != pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE {
		t.Errorf("screen on: detail %v carrier %q issue %v", status.Detailed, status.Carrier, issue)
	}
	if status.SignalCurrent {
		t.Error("a carried-over signal is not current")
	}

	// The signal and usage came before the sign-in was refused: they are this
	// poll's, and the rest stays as last read.
	partial := newReading()
	partial.merge(decode(t, publicReply))
	partial.merge(object{"sys:strength:o": object{"signal_percent:s": "20%", "signal_strength:s": "LTE"}})
	status, _ = Combine(&Result{Status: partial.finish(now), DetailError: screen}, old, true)
	if status.GetSignalPercent() != 20 || !status.SignalCurrent || status.SignalBars != 1 || !status.Detailed || status.Wifi == nil {
		t.Errorf("partial: signal %v current %v bars %d detailed %v wifi %v",
			status.SignalPercent, status.SignalCurrent, status.SignalBars, status.Detailed, status.Wifi != nil)
	}
}

func TestNoSIMIsTheIssue(t *testing.T) {
	r := newReading()
	r.merge(object{"sys:is_sim_available:b": false})
	r.status.Detailed = true
	_, issue := Combine(&Result{Status: r.finish(time.Now())}, nil, true)
	if issue.GetKind() != pb.IssueKind_ISSUE_KIND_NO_SIM {
		t.Errorf("issue %v", issue)
	}
}

func TestErrorCodes(t *testing.T) {
	cases := map[string]pb.IssueKind{
		"400.002": pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE,
		"400.004": pb.IssueKind_ISSUE_KIND_PUK_LOCKED,
		"400.007": pb.IssueKind_ISSUE_KIND_PASSWORD_RESET,
		"500.000": pb.IssueKind_ISSUE_KIND_OTHER,
	}
	for code, kind := range cases {
		if got := errorForCode(code, "").Kind; got != kind {
			t.Errorf("%s: %v", code, got)
		}
	}
	if !errorForCode("400.006", "").signedOut {
		t.Error("400.006 is signed out")
	}
}

func TestUnreachableReasonIsShort(t *testing.T) {
	client, err := New("https://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Fetch(t.Context(), "", false, time.Now())
	e := AsError(err)
	if e.Kind != pb.IssueKind_ISSUE_KIND_UNREACHABLE || e.Message != "Connection refused" {
		t.Errorf("%v %q", e.Kind, e.Message)
	}
}
