package model

import (
	"strings"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Technology reads the device's signal label ("5G", "LTE", ...).
func Technology(label string) pb.RadioTechnology {
	upper := strings.ToUpper(label)
	switch {
	case strings.Contains(upper, "5G"), strings.Contains(upper, "NR"):
		return pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G
	case strings.Contains(upper, "LTE"):
		return pb.RadioTechnology_RADIO_TECHNOLOGY_LTE
	case strings.Contains(upper, "4G"):
		return pb.RadioTechnology_RADIO_TECHNOLOGY_FOUR_G
	}
	return pb.RadioTechnology_RADIO_TECHNOLOGY_UNSPECIFIED
}

// TechnologyFromWifiStatus is the fallback when the device gives no signal label:
// its `network:wifi_status:i` is 1 on LTE and 2 or more on 5G.
func TechnologyFromWifiStatus(status int, connected bool) pb.RadioTechnology {
	switch {
	case status == 0:
		return pb.RadioTechnology_RADIO_TECHNOLOGY_UNSPECIFIED
	case status == 1:
		return pb.RadioTechnology_RADIO_TECHNOLOGY_LTE
	case status >= 2:
		return pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G
	case connected:
		return pb.RadioTechnology_RADIO_TECHNOLOGY_FIVE_G
	}
	return pb.RadioTechnology_RADIO_TECHNOLOGY_UNSPECIFIED
}

// Bars is the 0-4 bar count, from the percentage when there is one.
func Bars(percent *int32, wifiStatus int, connected bool) int32 {
	if percent != nil {
		switch p := *percent; {
		case p <= 0:
			if connected {
				return 1
			}
			return 0
		case p < 25:
			return 1
		case p < 50:
			return 2
		case p < 75:
			return 3
		default:
			return 4
		}
	}
	switch {
	case wifiStatus == 0:
		return 0
	case wifiStatus == 1:
		return 2
	case wifiStatus >= 2:
		return 4
	case connected:
		return 3
	}
	return 0
}

// SignalFraction is 0-1 for a meter.
func SignalFraction(percent *int32, bars int32) float64 {
	if percent != nil {
		return clamp(float64(*percent)/100, 0, 1)
	}
	return float64(bars) / 4
}

// ClientSignalFraction reads a client's signal, which the device gives either as a
// 0-4 level or in dBm.
func ClientSignalFraction(level int) float64 {
	switch {
	case level < 0:
		// -90 dBm (poor) to -50 dBm (excellent)
		return clamp(float64(level+90)/40, 0, 1)
	case level <= 4:
		return float64(level) / 4
	}
	return clamp(float64(level)/100, 0, 1)
}

// IsWired says whether a client's connection type is a cable.
func IsWired(kind string) bool {
	lower := strings.ToLower(kind)
	return strings.Contains(lower, "usb") || strings.Contains(lower, "lan") || strings.Contains(lower, "ethernet")
}

func clamp(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
