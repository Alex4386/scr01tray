package model

import (
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

var everyAlert = &pb.AlertSettings{
	BatteryLow: true, ChargingStarted: true, ChargingStopped: true, FullyCharged: true,
	DeviceConnected: true, DeviceDisconnected: true, Connection: true, Signal: true, Sim: true, Usage: true,
}

func reading(edit func(*pb.DeviceStatus), charge pb.Battery_Charge, power string) *pb.AlertReading {
	status := &pb.DeviceStatus{
		Detailed: true, RadioConnected: true, RadioStatusKnown: true,
		SimAvailable: ptr(true), BatteryPercent: ptr(int32(50)),
		SignalPercent: ptr(int32(75)), SignalBars: 3, ConnectedCount: ptr(int32(1)),
		Devices:      []*pb.ConnectedDevice{{Name: "laptop", MacAddress: "aa"}},
		MonthlyUsage: &pb.UsagePeriod{Available: true}, ThreeDayUsage: &pb.UsagePeriod{Available: true},
	}
	if edit != nil {
		edit(status)
	}
	r := &pb.AlertReading{Status: status}
	if charge != pb.Battery_CHARGE_UNSPECIFIED {
		r.Battery = &pb.Battery{Charge: charge, PowerSource: power}
	}
	return r
}

func kinds(alerts []*pb.Alert) []pb.AlertKind {
	var k []pb.AlertKind
	for _, a := range alerts {
		k = append(k, a.Kind)
	}
	return k
}

func expect(t *testing.T, name string, got []*pb.Alert, want ...pb.AlertKind) {
	t.Helper()
	g := kinds(got)
	if len(g) != len(want) {
		t.Fatalf("%s: got %v, want %v", name, g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("%s: got %v, want %v", name, g, want)
		}
	}
}

func TestBatteryLowOnceUntilCharged(t *testing.T) {
	at := func(p int32, charge pb.Battery_Charge) *pb.AlertReading {
		return reading(func(s *pb.DeviceStatus) { s.BatteryPercent = ptr(p) }, charge, "")
	}
	state := &pb.AlertState{}
	alerts, state := Alerts(at(21, 0), at(20, 0), everyAlert, state)
	expect(t, "falling to 20", alerts, pb.AlertKind_ALERT_KIND_BATTERY_LOW)
	alerts, state = Alerts(at(20, 0), at(19, 0), everyAlert, state)
	expect(t, "still falling", alerts)
	alerts, state = Alerts(at(19, 0), at(21, 0), everyAlert, state)
	expect(t, "wobbling up", alerts)
	alerts, state = Alerts(at(21, 0), at(20, 0), everyAlert, state)
	expect(t, "back to 20 without charging", alerts)
	alerts, state = Alerts(at(20, 0), at(25, 0), everyAlert, state)
	expect(t, "risen past it", alerts)
	alerts, _ = Alerts(at(21, 0), at(20, 0), everyAlert, state)
	expect(t, "falling again", alerts, pb.AlertKind_ALERT_KIND_BATTERY_LOW)

	alerts, _ = Alerts(at(21, pb.Battery_CHARGE_CHARGING), at(20, pb.Battery_CHARGE_CHARGING), everyAlert, &pb.AlertState{})
	expect(t, "falling while charging", alerts)

	custom := &pb.AlertSettings{BatteryLow: true, BatteryLowPercent: 10}
	alerts, _ = Alerts(at(21, 0), at(20, 0), custom, &pb.AlertState{})
	expect(t, "threshold 10 at 20", alerts)
}

func TestCharging(t *testing.T) {
	r := func(charge pb.Battery_Charge, power string) *pb.AlertReading { return reading(nil, charge, power) }
	alerts, _ := Alerts(r(pb.Battery_CHARGE_DISCHARGING, ""), r(pb.Battery_CHARGE_CHARGING, "USB"), everyAlert, nil)
	expect(t, "plugged in", alerts, pb.AlertKind_ALERT_KIND_CHARGING_STARTED)

	alerts, _ = Alerts(r(pb.Battery_CHARGE_CHARGING, "USB"), r(pb.Battery_CHARGE_DISCHARGING, ""), everyAlert, nil)
	expect(t, "unplugged", alerts, pb.AlertKind_ALERT_KIND_CHARGING_STOPPED)
	if !alerts[0].Unplugged {
		t.Fatal("unplugged not said")
	}
	alerts, _ = Alerts(r(pb.Battery_CHARGE_CHARGING, "USB"), r(pb.Battery_CHARGE_NOT_CHARGING, "USB"), everyAlert, nil)
	expect(t, "plugged, stopped", alerts, pb.AlertKind_ALERT_KIND_CHARGING_STOPPED)
	if alerts[0].Unplugged {
		t.Fatal("plugged in said unplugged")
	}

	alerts, _ = Alerts(r(pb.Battery_CHARGE_CHARGING, "AC"), r(pb.Battery_CHARGE_FULL, "AC"), everyAlert, nil)
	expect(t, "full", alerts, pb.AlertKind_ALERT_KIND_FULLY_CHARGED)

	// The web API alone: no charging, full when it reaches 100%.
	at := func(p int32) *pb.AlertReading {
		return reading(func(s *pb.DeviceStatus) { s.BatteryPercent = ptr(p) }, 0, "")
	}
	alerts, _ = Alerts(at(99), at(100), everyAlert, nil)
	expect(t, "web API at 100", alerts, pb.AlertKind_ALERT_KIND_FULLY_CHARGED)
	alerts, _ = Alerts(r(pb.Battery_CHARGE_DISCHARGING, ""), reading(nil, 0, ""), everyAlert, nil)
	expect(t, "ADB gone", alerts)
}

func TestDevices(t *testing.T) {
	two := reading(func(s *pb.DeviceStatus) {
		s.ConnectedCount = ptr(int32(2))
		s.Devices = append(s.Devices, &pb.ConnectedDevice{Name: "phone", MacAddress: "bb"})
	}, 0, "")
	one := reading(nil, 0, "")
	alerts, _ := Alerts(one, two, everyAlert, nil)
	expect(t, "phone joins", alerts, pb.AlertKind_ALERT_KIND_DEVICE_CONNECTED)
	if alerts[0].Device.GetName() != "phone" || alerts[0].Group != "device-bb" {
		t.Fatalf("device alert: %v", alerts[0])
	}
	alerts, _ = Alerts(two, one, everyAlert, nil)
	expect(t, "phone leaves", alerts, pb.AlertKind_ALERT_KIND_DEVICE_DISCONNECTED)

	noList := reading(func(s *pb.DeviceStatus) { s.ConnectedCount = nil; s.Devices = nil }, 0, "")
	alerts, _ = Alerts(noList, two, everyAlert, nil)
	expect(t, "first list", alerts)
}

func TestConnectionAndSignal(t *testing.T) {
	bars := func(b int32) *pb.AlertReading {
		return reading(func(s *pb.DeviceStatus) { s.SignalBars = b }, 0, "")
	}
	state := &pb.AlertState{}
	alerts, state := Alerts(bars(3), bars(1), everyAlert, state)
	expect(t, "poor", alerts, pb.AlertKind_ALERT_KIND_SIGNAL_POOR)
	alerts, state = Alerts(bars(1), bars(2), everyAlert, state)
	expect(t, "two bars", alerts)
	alerts, state = Alerts(bars(2), bars(1), everyAlert, state)
	expect(t, "poor again, already told", alerts)
	alerts, _ = Alerts(bars(1), bars(3), everyAlert, state)
	expect(t, "good again", alerts, pb.AlertKind_ALERT_KIND_SIGNAL_GOOD)

	offline := reading(func(s *pb.DeviceStatus) { s.RadioConnected = false }, 0, "")
	alerts, _ = Alerts(bars(3), offline, everyAlert, nil)
	expect(t, "lost", alerts, pb.AlertKind_ALERT_KIND_CONNECTION_LOST)
	alerts, _ = Alerts(offline, bars(3), everyAlert, nil)
	expect(t, "back", alerts, pb.AlertKind_ALERT_KIND_CONNECTION_RESTORED)

	noSIM := reading(func(s *pb.DeviceStatus) { s.RadioConnected = false; s.SimAvailable = ptr(false) }, 0, "")
	alerts, _ = Alerts(bars(3), noSIM, everyAlert, nil)
	expect(t, "SIM pulled", alerts, pb.AlertKind_ALERT_KIND_SIM_REMOVED)
}

func TestUsageAndSettings(t *testing.T) {
	over := func(warning, limit bool) *pb.AlertReading {
		return reading(func(s *pb.DeviceStatus) { s.MonthlyUsage = &pb.UsagePeriod{OverWarning: warning, OverLimit: limit} }, 0, "")
	}
	alerts, _ := Alerts(over(false, false), over(true, false), everyAlert, nil)
	expect(t, "warning", alerts, pb.AlertKind_ALERT_KIND_USAGE_WARNING)
	alerts, _ = Alerts(over(true, false), over(true, true), everyAlert, nil)
	expect(t, "limit", alerts, pb.AlertKind_ALERT_KIND_USAGE_LIMIT)
	alerts, _ = Alerts(over(false, false), over(true, false), &pb.AlertSettings{}, nil)
	expect(t, "turned off", alerts)

	alerts, _ = Alerts(&pb.AlertReading{}, over(true, true), everyAlert, nil)
	expect(t, "first reading", alerts)

	// Without the password, the usage still comes; the device list does not.
	signedOut := reading(func(s *pb.DeviceStatus) { s.Detailed = false; s.ConnectedCount = nil; s.Devices = nil }, 0, "")
	alerts, _ = Alerts(reading(nil, 0, ""), signedOut, everyAlert, nil)
	expect(t, "password gone", alerts)
}
