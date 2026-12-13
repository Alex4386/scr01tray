package mhs

import (
	"strconv"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// reading gathers one poll's answers before they become a DeviceStatus. It keeps the
// device's raw codes, which decide the bars and technology once everything is in.
type reading struct {
	status         *pb.DeviceStatus
	signalLabel    string
	wifiStatus     int
	radioStatus    int
	monthly        *model.UsageRaw
	threeDay       *model.UsageRaw
	hasDevices     bool
	communication  int
	hasCommunation bool
}

func newReading() *reading {
	return &reading{status: &pb.DeviceStatus{}, wifiStatus: -1, radioStatus: -1}
}

func (r *reading) merge(payload object) {
	s := r.status
	setString := func(key string, target *string) {
		if value := str(payload[key]); value != "" {
			*target = value
		}
	}
	setString("sys:model:s", &s.Model)
	setString("sys:model_name:s", &s.ModelName)
	setString("signin:device_name:s", &s.DeviceName)
	setString("sys:serial_no:s", &s.SerialNumber)
	setString("sys:sw_version:s", &s.SoftwareVersion)
	if s.SoftwareVersion == "" {
		setString("signin:update_software:s", &s.SoftwareVersion)
	}
	setString("sys:sys_type:s", &s.SystemType)
	setString("sys:carrier:s", &s.Carrier)
	setString("sys:wan:s", &s.WanAddress)
	setString("network:macaddr:s", &s.MacAddress)
	setString("radio:imei:s", &s.Imei)

	if value, ok := payload["sys:uptime:i"]; ok {
		if n := integer(value, -1); n >= 0 {
			s.UptimeSeconds = ptr(int64(n))
		}
	}
	if value, ok := payload["sys:battery:i"]; ok {
		if n := integer(value, -1); n >= 0 {
			s.BatteryPercent = ptr(int32(n))
		}
	}
	if value, ok := payload["sys:cur_device:i"]; ok {
		if n := integer(value, -1); n >= 0 {
			s.ConnectedCount = ptr(int32(n))
		}
	}
	if value, ok := payload["sys:max_device:i"]; ok {
		if n := integer(value, -1); n >= 0 {
			s.MaxDevices = ptr(int32(n))
		}
	}
	if value, ok := payload["sys:is_sim_available:b"]; ok {
		s.SimAvailable = ptr(boolean(value))
	}
	if value, ok := payload["radio:conn_status:i"]; ok {
		r.radioStatus = integer(value, -1)
	}
	if value, ok := payload["network:wifi_status:i"]; ok {
		r.wifiStatus = integer(value, -1)
	}
	if value, ok := payload["communication:mode:i"]; ok {
		r.communication = integer(value, -1)
		r.hasCommunation = true
	}
	if value, ok := payload["communication:hs_mode:b"].(bool); ok {
		s.CommunicationModeLocked = value
	}
	// Before a sign-in, the sign-in page's connection flag is all there is.
	if value, ok := payload["signin:wifi_connection:s"]; ok && r.radioStatus < 0 {
		r.wifiStatus = integer(value, 0)
	}

	if ip, ok := payload["network:rep_ipaddr:o"].(object); ok {
		if value := str(ip["ipv4:s"]); value != "" {
			s.LanIpv4 = value
		}
		if value := str(ip["ipv6:s"]); value != "" {
			s.LanIpv6 = value
		}
	}
	if radio, ok := payload["radio:status:o"].(object); ok {
		if value := str(radio["imei:s"]); value != "" {
			s.Imei = value
		}
		if value := str(radio["phone_num:s"]); value != "" {
			s.PhoneNumber = value
		}
	}
	if roaming, ok := payload["communication:roaming:o"].(object); ok {
		if value, ok := roaming["roaming_services:b"]; ok {
			s.RoamingEnabled = ptr(boolean(value))
		}
		s.RoamingCarrier = str(roaming["roaming_carrier:s"])
	}
	if connected, ok := payload["network:connected_devices:o"].(object); ok {
		if list, ok := connected["device_list:a"].([]any); ok {
			r.hasDevices = true
			s.Devices = s.Devices[:0]
			for _, item := range list {
				if entry, ok := item.(object); ok {
					s.Devices = append(s.Devices, connectedDevice(entry))
				}
			}
		}
	}
	if ap, ok := payload["wifi:ap:o"].(object); ok {
		s.Wifi = model.WifiAccessPoint(
			str(ap["ssid:s"]), str(ap["password_indication:s"]), str(ap["authentication:s"]),
			str(ap["channel:s"]), boolean(ap["enabled:b"]), boolean(ap["ssid_stealth:b"]),
		)
	}
	if strength, ok := payload["sys:strength:o"].(object); ok {
		percent := strings.TrimSpace(strings.ReplaceAll(str(strength["signal_percent:s"]), "%", ""))
		if n, err := strconv.Atoi(percent); err == nil {
			s.SignalPercent = ptr(int32(n))
		}
		if label := str(strength["signal_strength:s"]); label != "" {
			r.signalLabel = label
		}
	}
	if usage, ok := payload["data_usage:o"].(object); ok {
		if month, ok := usage["one_month:o"].(object); ok {
			raw := usageRaw(month, "total_value:s", "hs_value:s")
			r.monthly = &raw
		}
		if days, ok := usage["three_day:o"].(object); ok {
			raw := usageRaw(days, "total_value:s", "hs_today:s")
			_, hasToday := days["hs_today:s"]
			_, hasYesterday := days["hs_yesterday:s"]
			if hasToday || hasYesterday {
				raw.TodayGB = ptr(gigabytes(days["hs_today:s"]) + gigabytes(days["hs_a_today:s"]))
				raw.YesterdayGB = ptr(gigabytes(days["hs_yesterday:s"]) + gigabytes(days["hs_a_yesterday:s"]))
			}
			r.threeDay = &raw
		}
	}
}

// finish works out the derived fields once all answers are in.
func (r *reading) finish(now time.Time) *pb.DeviceStatus {
	s := r.status
	if r.radioStatus >= 0 {
		s.RadioStatusKnown = true
		s.RadioConnected = r.radioStatus == 1
	} else if r.wifiStatus >= 0 {
		s.RadioConnected = r.wifiStatus != 0
	}
	s.RadioTechnology = model.Technology(r.signalLabel)
	if s.RadioTechnology == pb.RadioTechnology_RADIO_TECHNOLOGY_UNSPECIFIED {
		s.RadioTechnology = model.TechnologyFromWifiStatus(r.wifiStatus, s.RadioConnected)
	}
	s.SignalCurrent = s.SignalPercent != nil
	s.SignalBars = model.Bars(s.SignalPercent, r.wifiStatus, s.RadioConnected)
	s.SignalFraction = model.SignalFraction(s.SignalPercent, s.SignalBars)
	if r.hasCommunation {
		switch r.communication {
		case 0:
			s.CommunicationMode = pb.CommunicationMode_COMMUNICATION_MODE_STANDARD
		case 1:
			s.CommunicationMode = pb.CommunicationMode_COMMUNICATION_MODE_PLUS_AREA
		}
	}
	if r.monthly != nil {
		s.MonthlyUsage = model.Usage(*r.monthly, now)
	}
	if r.threeDay != nil {
		s.ThreeDayUsage = model.Usage(*r.threeDay, now)
	}
	return s
}

func connectedDevice(entry object) *pb.ConnectedDevice {
	device := &pb.ConnectedDevice{
		Name:           str(entry["name:s"]),
		Ipv4:           str(entry["ipv4:s"]),
		MacAddress:     str(entry["mac:s"]),
		Type:           str(entry["type:s"]),
		ConnectedSince: str(entry["time:s"]),
		Duration:       str(entry["duration:s"]),
	}
	device.Wired = model.IsWired(device.Type)
	if value, ok := entry["rssi:i"]; ok {
		if level := integer(value, minInt); level != minInt {
			device.SignalFraction = ptr(model.ClientSignalFraction(level))
		}
	}
	return device
}

func usageRaw(entry object, usedKeys ...string) model.UsageRaw {
	raw := model.UsageRaw{
		Cycle:          str(entry["data_usage_cycle:s"]),
		MaximumGB:      gigabytes(entry["maximum:s"]),
		WarningGB:      gigabytes(entry["warning_value:s"]),
		LimitExceeded:  boolean(entry["limit_status:b"]),
		WarningReached: boolean(entry["warning_status:b"]),
	}
	for _, key := range usedKeys {
		if value, ok := entry[key]; ok {
			raw.UsedGB = gigabytes(value)
			break
		}
	}
	return raw
}

// MARK: JSON values, which the device sends as strings, numbers or booleans.

const minInt = -1 << 31

func str(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func integer(value any, fallback int) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return fallback
}

func gigabytes(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case string:
		cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ToUpper(v), "GB", ""))
		if f, err := strconv.ParseFloat(cleaned, 64); err == nil {
			return f
		}
	}
	return 0
}

func boolean(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return v == "true" || v == "1"
	}
	return false
}

func ptr[T any](value T) *T { return &value }
