package model

import pb "github.com/Alex4386/scr01tray/proto/scr01v1"

// The thresholds the rules use.
const (
	defaultBatteryLow = 20
	// Low battery is told again only after it rises this far past the threshold.
	batteryLowRearm = 5
	// Bars at or below which the signal is poor, and at or above which it is good again.
	signalPoorBars = 1
	signalGoodBars = 3
)

// Alerts says which notifications going from previous to current calls for, under
// settings, and what to remember for the next check. A part either reading lacks
// (no password yet, never read) says nothing about what changed; a part carried over
// from an earlier poll has not changed.
func Alerts(previous, current *pb.AlertReading, settings *pb.AlertSettings, state *pb.AlertState) ([]*pb.Alert, *pb.AlertState) {
	next := &pb.AlertState{}
	if state != nil {
		next.BatteryLowTold = state.BatteryLowTold
		next.SignalPoor = state.SignalPoor
	}
	if settings == nil {
		settings = &pb.AlertSettings{}
	}
	old, now := previous.GetStatus(), current.GetStatus()
	if old == nil || now == nil {
		return nil, next
	}
	var alerts []*pb.Alert
	add := func(alert *pb.Alert, on bool) {
		if on {
			alerts = append(alerts, alert)
		}
	}

	batteryAlerts(previous, current, settings, next, add)

	// SIM.
	if old.SimAvailable != nil && now.SimAvailable != nil {
		switch {
		case old.GetSimAvailable() && !now.GetSimAvailable():
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_SIM_REMOVED, Group: "sim"}, settings.Sim)
		case !old.GetSimAvailable() && now.GetSimAvailable():
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_SIM_INSERTED, Group: "sim"}, settings.Sim)
		}
	}

	// The mobile connection. Without a SIM, its removal says it all.
	simGone := now.SimAvailable != nil && !now.GetSimAvailable()
	switch {
	case old.RadioConnected && !now.RadioConnected && now.RadioStatusKnown && !simGone:
		add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_CONNECTION_LOST, Group: "radio"}, settings.Connection)
	case !old.RadioConnected && now.RadioConnected && old.RadioStatusKnown && now.RadioStatusKnown:
		add(&pb.Alert{
			Kind: pb.AlertKind_ALERT_KIND_CONNECTION_RESTORED, Group: "radio",
			Carrier: now.Carrier, Technology: now.RadioTechnology,
		}, settings.Connection)
	}

	// The signal, while connected: poor at one bar or none, good again at three.
	if now.RadioConnected && now.SignalPercent != nil {
		switch {
		case !next.SignalPoor && now.SignalBars <= signalPoorBars:
			next.SignalPoor = true
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_SIGNAL_POOR, Group: "signal", SignalBars: now.SignalBars, Technology: now.RadioTechnology}, settings.Signal)
		case next.SignalPoor && now.SignalBars >= signalGoodBars:
			next.SignalPoor = false
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_SIGNAL_GOOD, Group: "signal", SignalBars: now.SignalBars, Technology: now.RadioTechnology}, settings.Signal)
		}
	} else if !now.RadioConnected {
		// Lost is told by the connection; the signal starts over when it returns.
		next.SignalPoor = false
	}

	deviceAlerts(old, now, settings, add)

	// Data usage.
	for _, w := range []struct {
		window   pb.UsageWindow
		old, now *pb.UsagePeriod
	}{
		{pb.UsageWindow_USAGE_WINDOW_MONTH, old.MonthlyUsage, now.MonthlyUsage},
		{pb.UsageWindow_USAGE_WINDOW_THREE_DAYS, old.ThreeDayUsage, now.ThreeDayUsage},
	} {
		group := "usage-" + w.window.String()
		switch {
		case !w.old.GetOverLimit() && w.now.GetOverLimit():
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_USAGE_LIMIT, Group: group, Window: w.window, Usage: w.now}, settings.Usage)
		case !w.old.GetOverWarning() && w.now.GetOverWarning() && !w.now.GetOverLimit():
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_USAGE_WARNING, Group: group, Window: w.window, Usage: w.now}, settings.Usage)
		}
	}
	return alerts, next
}

// charging reports whether a battery is on power and charging (or full), and whether
// that is known at all: only ADB and the companion say.
func charging(b *pb.Battery) (on, known bool) {
	switch b.GetCharge() {
	case pb.Battery_CHARGE_CHARGING, pb.Battery_CHARGE_FULL:
		return true, true
	case pb.Battery_CHARGE_DISCHARGING, pb.Battery_CHARGE_NOT_CHARGING:
		return false, true
	}
	return false, false
}

func batteryAlerts(previous, current *pb.AlertReading, settings *pb.AlertSettings, next *pb.AlertState, add func(*pb.Alert, bool)) {
	old, now := previous.GetStatus(), current.GetStatus()
	wasCharging, knewCharge := charging(previous.GetBattery())
	isCharging, knowsCharge := charging(current.GetBattery())
	var percent *int32
	if now.BatteryPercent != nil {
		p := now.GetBatteryPercent()
		percent = &p
	}

	if knewCharge && knowsCharge {
		switch {
		case !wasCharging && isCharging:
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_CHARGING_STARTED, Group: "charging", BatteryPercent: percent}, settings.ChargingStarted)
		case wasCharging && !isCharging:
			add(&pb.Alert{
				Kind: pb.AlertKind_ALERT_KIND_CHARGING_STOPPED, Group: "charging", BatteryPercent: percent,
				Unplugged: current.GetBattery().GetPowerSource() == "",
			}, settings.ChargingStopped)
		}
	}

	// Full: Android says so; with the web API alone, it reaches 100%.
	full := false
	if knewCharge && knowsCharge {
		full = previous.GetBattery().GetCharge() != pb.Battery_CHARGE_FULL && current.GetBattery().GetCharge() == pb.Battery_CHARGE_FULL
	} else if old.BatteryPercent != nil && now.BatteryPercent != nil {
		full = old.GetBatteryPercent() < 100 && now.GetBatteryPercent() >= 100
	}
	if full {
		add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_FULLY_CHARGED, Group: "battery", BatteryPercent: percent}, settings.FullyCharged)
	}

	// Low: once on the way down, not while charging; again after charging or rising
	// past the threshold.
	threshold := settings.BatteryLowPercent
	if threshold <= 0 {
		threshold = defaultBatteryLow
	}
	if percent == nil {
		return
	}
	if isCharging || *percent >= threshold+batteryLowRearm {
		next.BatteryLowTold = false
	}
	falling := old.BatteryPercent != nil && *percent < old.GetBatteryPercent()
	if !next.BatteryLowTold && !isCharging && falling && *percent <= threshold {
		next.BatteryLowTold = true
		add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_BATTERY_LOW, Group: "battery", BatteryPercent: percent}, settings.BatteryLow)
	}
}

// deviceAlerts compares the connected devices by MAC address. A reading without the
// device list (connected_count unset) says nothing about them.
func deviceAlerts(old, now *pb.DeviceStatus, settings *pb.AlertSettings, add func(*pb.Alert, bool)) {
	if old.ConnectedCount == nil || now.ConnectedCount == nil {
		return
	}
	key := func(d *pb.ConnectedDevice) string {
		if d.MacAddress != "" {
			return d.MacAddress
		}
		return d.Ipv4
	}
	before := map[string]*pb.ConnectedDevice{}
	for _, d := range old.Devices {
		before[key(d)] = d
	}
	after := map[string]*pb.ConnectedDevice{}
	for _, d := range now.Devices {
		after[key(d)] = d
	}
	for _, d := range now.Devices {
		if k := key(d); k != "" && before[k] == nil {
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_DEVICE_CONNECTED, Group: "device-" + k, Device: d}, settings.DeviceConnected)
		}
	}
	for _, d := range old.Devices {
		if k := key(d); k != "" && after[k] == nil {
			add(&pb.Alert{Kind: pb.AlertKind_ALERT_KIND_DEVICE_DISCONNECTED, Group: "device-" + k, Device: d}, settings.DeviceDisconnected)
		}
	}
}
