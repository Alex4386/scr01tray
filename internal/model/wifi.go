package model

import (
	"strconv"
	"strings"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// WifiAccessPoint fills in what clients show from what the device reports.
func WifiAccessPoint(ssid, password, security, channel string, enabled, hidden bool) *pb.WifiAccessPoint {
	ap := &pb.WifiAccessPoint{
		Ssid:     ssid,
		Password: password,
		Security: security,
		Channel:  channel,
		Enabled:  enabled,
		Hidden:   hidden,
		Open:     isOpen(security),
	}
	ap.BandLabel = bandLabel(channel)
	ap.QrPayload = qrPayload(ap)
	return ap
}

func isOpen(security string) bool {
	lower := strings.ToLower(security)
	return lower == "" || lower == "-" || strings.Contains(lower, "open") || strings.Contains(lower, "none")
}

// The channel is "Auto (1)" or "36": the number decides the band.
func bandLabel(channel string) string {
	fields := strings.FieldsFunc(channel, func(r rune) bool { return r < '0' || r > '9' })
	if len(fields) == 0 {
		return ""
	}
	number, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil || number <= 0 {
		return ""
	}
	if number <= 14 {
		return "2.4 GHz"
	}
	return "5 GHz"
}

// The WIFI: payload phones read from a QR code to join a network.
func qrPayload(ap *pb.WifiAccessPoint) string {
	upper := strings.ToUpper(ap.Security)
	kind := "WPA"
	switch {
	case ap.Open:
		kind = "nopass"
	case strings.Contains(upper, "WPA3") && !strings.Contains(upper, "WPA2"):
		kind = "SAE"
	}
	var b strings.Builder
	b.WriteString("WIFI:T:" + kind + ";S:" + escape(ap.Ssid) + ";")
	if !ap.Open {
		b.WriteString("P:" + escape(ap.Password) + ";")
	}
	if ap.Hidden {
		b.WriteString("H:true;")
	}
	b.WriteString(";")
	return b.String()
}

func escape(text string) string {
	var b strings.Builder
	for _, r := range text {
		if strings.ContainsRune(`\;,:"`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
