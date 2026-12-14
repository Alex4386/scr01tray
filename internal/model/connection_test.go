package model

import (
	"slices"
	"testing"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

const (
	kindRouter    = pb.ConnectionKind_CONNECTION_KIND_ROUTER
	kindCompanion = pb.ConnectionKind_CONNECTION_KIND_COMPANION
)

func routerEntry(id string, enabled bool, names ...string) *pb.SavedConnection {
	return &pb.SavedConnection{Id: id, Name: id, Kind: kindRouter, Enabled: enabled, RouterAddress: DefaultRouterAddress, WifiNames: names}
}

func companionEntry(id string, enabled bool) *pb.SavedConnection {
	return &pb.SavedConnection{Id: id, Name: id, Kind: kindCompanion, Enabled: enabled, CompanionAddress: "scr01.example.ts.net:50551"}
}

func settingsOf(entries ...*pb.SavedConnection) *pb.ConnectionSettings {
	return &pb.ConnectionSettings{Connections: entries, Version: 1}
}

var (
	onWiFi       = func(ssid string) *pb.WiFiState { return &pb.WiFiState{Readable: true, Ssid: ssid, LocalLink: true} }
	unreadable   = &pb.WiFiState{LocalLink: true}
	cellularOnly = &pb.WiFiState{Readable: true}
	notOnWiFi    = &pb.WiFiState{Readable: true, LocalLink: true}
)

func probe(id string, outcome pb.ProbeOutcome) *pb.ConnectionProbe {
	return &pb.ConnectionProbe{Id: id, Outcome: outcome}
}

const (
	scr01    = pb.ProbeOutcome_PROBE_OUTCOME_SCR01
	notSCR01 = pb.ProbeOutcome_PROBE_OUTCOME_NOT_SCR01
	noAnswer = pb.ProbeOutcome_PROBE_OUTCOME_NO_ANSWER
)

func TestChooseConnection(t *testing.T) {
	both := func(names ...string) *pb.ConnectionSettings {
		return settingsOf(routerEntry("r", true, names...), companionEntry("c", true))
	}
	local := func(names ...string) *pb.ConnectionSettings {
		return settingsOf(routerEntry("r", true, names...), companionEntry("c", false))
	}
	remote := settingsOf(routerEntry("r", false, "SCR01"), companionEntry("c", true))

	type want struct {
		id       string
		reason   pb.ChoiceReason
		probes   []string
		location bool
		incomp   bool
	}
	cases := []struct {
		name string
		req  *pb.ChooseConnectionRequest
		want want
	}{
		{"paused", &pb.ChooseConnectionRequest{Settings: both(), Wifi: onWiFi("x"), Paused: true},
			want{reason: pb.ChoiceReason_CHOICE_REASON_PAUSED}},
		{"empty list", &pb.ChooseConnectionRequest{Settings: settingsOf(), Wifi: onWiFi("x")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOTHING_ENABLED}},
		{"both off", &pb.ChooseConnectionRequest{Settings: settingsOf(routerEntry("r", false), companionEntry("c", false)), Wifi: onWiFi("x")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOTHING_ENABLED}},

		// Local Network only.
		{"local, no names, any network", &pb.ChooseConnectionRequest{Settings: local(), Wifi: onWiFi("Cafe")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANY_NETWORK}},
		{"local, no names, unreadable", &pb.ChooseConnectionRequest{Settings: local(), Wifi: unreadable},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANY_NETWORK}},
		{"local, ssid matches", &pb.ChooseConnectionRequest{Settings: local("SCR01-AB"), Wifi: onWiFi("scr01-ab")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI}},
		{"local, ssid matches NFC", &pb.ChooseConnectionRequest{Settings: local("Café"), Wifi: onWiFi(" Café ")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI}},
		{"local, other ssid", &pb.ChooseConnectionRequest{Settings: local("SCR01"), Wifi: onWiFi("Home")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI}},
		{"local, unreadable", &pb.ChooseConnectionRequest{Settings: local("SCR01"), Wifi: unreadable},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r"}, location: true}},
		{"local, unreadable, probe scr01", &pb.ChooseConnectionRequest{Settings: local("SCR01"), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r", scr01)}},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANSWERED, location: true}},
		{"local, unreadable, no answer", &pb.ChooseConnectionRequest{Settings: local("SCR01"), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r", noAnswer)}},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI, location: true}},
		{"local, cellular only", &pb.ChooseConnectionRequest{Settings: local(), Wifi: cellularOnly},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI}},

		// Remote Companion App only: never a probe.
		{"remote, ssid", &pb.ChooseConnectionRequest{Settings: remote, Wifi: onWiFi("SCR01")},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION}},
		{"remote, unreadable", &pb.ChooseConnectionRequest{Settings: remote, Wifi: unreadable},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION}},
		{"remote, cellular", &pb.ChooseConnectionRequest{Settings: remote, Wifi: cellularOnly},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION}},
		{"remote, nil wifi", &pb.ChooseConnectionRequest{Settings: remote},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION}},

		// Both on.
		{"both, cellular", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: cellularOnly},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE}},
		{"both, ssid matches", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: onWiFi("SCR01")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI}},
		{"both, other ssid", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: onWiFi("Home")},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE}},
		{"both, unreadable", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r"}, location: true}},
		{"both, unreadable, scr01", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r", scr01)}},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANSWERED, location: true}},
		{"both, unreadable, not scr01", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r", notSCR01)}},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE, location: true}},
		{"both, unreadable, no answer", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r", noAnswer)}},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE, location: true}},
		{"both, not on wifi, local link", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: notOnWiFi},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r"}}},
		{"both, readable, no names: probe", &pb.ChooseConnectionRequest{Settings: both(), Wifi: onWiFi("Home")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r"}}},
		{"both, companion invalid", &pb.ChooseConnectionRequest{
			Settings: settingsOf(routerEntry("r", true, "SCR01"), &pb.SavedConnection{Id: "c", Kind: kindCompanion, Enabled: true}),
			Wifi:     onWiFi("Home")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI, incomp: true}},
		{"remote only, companion invalid", &pb.ChooseConnectionRequest{
			Settings: settingsOf(routerEntry("r", false), &pb.SavedConnection{Id: "c", Kind: kindCompanion, Enabled: true}),
			Wifi:     onWiFi("Home")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOTHING_ENABLED, incomp: true}},

		// The router in use.
		{"current live router kept", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable, CurrentId: "r", CurrentLive: true},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_IN_USE, location: true}},
		{"current router not live", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: unreadable, CurrentId: "r"},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r"}, location: true}},
		{"current live router, other ssid", &pb.ChooseConnectionRequest{Settings: both("SCR01"), Wifi: onWiFi("Home"), CurrentId: "r", CurrentLive: true},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE}},
		{"current live router, cellular", &pb.ChooseConnectionRequest{Settings: both(), Wifi: cellularOnly, CurrentId: "r", CurrentLive: true},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_REMOTE}},

		// Connect Through.
		{"selected router elsewhere", &pb.ChooseConnectionRequest{Settings: &pb.ConnectionSettings{
			Connections: both("SCR01").Connections, SelectedId: "r"}, Wifi: onWiFi("Home")},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NOT_ON_SCR01_WIFI}},
		{"selected router unreadable", &pb.ChooseConnectionRequest{Settings: &pb.ConnectionSettings{
			Connections: both("SCR01").Connections, SelectedId: "r"}, Wifi: unreadable},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_SELECTED, location: true}},
		{"selected companion on scr01 wifi", &pb.ChooseConnectionRequest{Settings: &pb.ConnectionSettings{
			Connections: both("SCR01").Connections, SelectedId: "c"}, Wifi: onWiFi("SCR01")},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_SELECTED}},
		{"selected disabled falls back", &pb.ChooseConnectionRequest{Settings: &pb.ConnectionSettings{
			Connections: settingsOf(routerEntry("r", true, "SCR01"), companionEntry("c", false)).Connections, SelectedId: "c"}, Wifi: onWiFi("SCR01")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI}},
		{"selected missing falls back", &pb.ChooseConnectionRequest{Settings: &pb.ConnectionSettings{
			Connections: remote.Connections, SelectedId: "gone"}, Wifi: onWiFi("x")},
			want{id: "c", reason: pb.ChoiceReason_CHOICE_REASON_ONLY_COMPANION}},

		// Several routers.
		{"first named router wins", &pb.ChooseConnectionRequest{Settings: settingsOf(
			routerEntry("r1", true, "Other"), routerEntry("r2", true, "SCR01"), routerEntry("r3", true, "SCR01")), Wifi: onWiFi("SCR01")},
			want{id: "r2", reason: pb.ChoiceReason_CHOICE_REASON_ON_SCR01_WIFI}},
		{"invalid router skipped", &pb.ChooseConnectionRequest{Settings: settingsOf(
			&pb.SavedConnection{Id: "bad", Kind: kindRouter, Enabled: true, RouterAddress: "ftp://x"}, routerEntry("r", true)), Wifi: onWiFi("x")},
			want{id: "r", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANY_NETWORK}},
		{"all unprobed at once", &pb.ChooseConnectionRequest{Settings: settingsOf(
			routerEntry("r1", true, "A"), routerEntry("r2", true, "B"), companionEntry("c", true)), Wifi: unreadable, Probes: []*pb.ConnectionProbe{probe("r1", noAnswer)}},
			want{reason: pb.ChoiceReason_CHOICE_REASON_NEEDS_PROBE, probes: []string{"r2"}, location: true}},
		{"second router answered", &pb.ChooseConnectionRequest{Settings: settingsOf(
			routerEntry("r1", true, "A"), routerEntry("r2", true, "B"), companionEntry("c", true)), Wifi: unreadable,
			Probes: []*pb.ConnectionProbe{probe("r1", noAnswer), probe("r2", scr01)}},
			want{id: "r2", reason: pb.ChoiceReason_CHOICE_REASON_ROUTER_ANSWERED, location: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ChooseConnection(tc.req)
			if got.GetConnectionId() != tc.want.id || got.GetReason() != tc.want.reason ||
				!slices.Equal(got.GetProbeIds(), tc.want.probes) ||
				got.GetLocationWouldHelp() != tc.want.location || got.GetCompanionIncomplete() != tc.want.incomp {
				t.Errorf("got id=%q reason=%v probes=%v location=%v incomplete=%v, want %+v",
					got.GetConnectionId(), got.GetReason(), got.GetProbeIds(), got.GetLocationWouldHelp(), got.GetCompanionIncomplete(), tc.want)
			}
			if got.GetConnectionId() != "" {
				wantKind := kindRouter
				if tc.want.id == "c" {
					wantKind = kindCompanion
				}
				if got.GetKind() != wantKind {
					t.Errorf("kind %v", got.GetKind())
				}
			}
		})
	}
}

// Remote Companion App only never asks for a probe, whatever the Wi‑Fi.
func TestRemoteOnlyNeverProbes(t *testing.T) {
	for _, wifi := range []*pb.WiFiState{nil, unreadable, cellularOnly, notOnWiFi, onWiFi("SCR01"), onWiFi("Home")} {
		for _, names := range [][]string{nil, {"SCR01"}} {
			req := &pb.ChooseConnectionRequest{Settings: settingsOf(routerEntry("r", false, names...), companionEntry("c", true)), Wifi: wifi}
			if got := ChooseConnection(req); len(got.GetProbeIds()) > 0 || got.GetConnectionId() != "c" {
				t.Errorf("%v %v: %v", wifi, names, got)
			}
		}
	}
}

func TestSameWiFiName(t *testing.T) {
	if !SameWiFiName(" SCR01 ", "scr01") || !SameWiFiName("Café", "Café") {
		t.Error("should match")
	}
	if SameWiFiName("", "") || SameWiFiName("SCR01", "SCR02") {
		t.Error("should not match")
	}
}

func TestNormalizeConnections(t *testing.T) {
	in := &pb.ConnectionSettings{
		SelectedId: "gone",
		Connections: []*pb.SavedConnection{
			{Kind: kindRouter, RouterAddress: "192.168.1.1", WifiNames: []string{" SCR01 ", "", "scr01", "Café"}},
			{Id: "r2", Kind: kindRouter, RouterAddress: "not a url://"},
			{Id: "c1", Name: "Local Network 2", Kind: kindCompanion, CompanionAddress: "Example.TS.net"},
			{Id: "c2", Kind: kindCompanion, CompanionAddress: "bad host/"},
			{Id: "x", Kind: pb.ConnectionKind_CONNECTION_KIND_UNSPECIFIED},
			{Id: "c1", Kind: kindCompanion, CompanionAddress: "[fd7a::1]:1"},
		},
	}
	out, invalid := NormalizeConnections(in)
	if out.GetVersion() != 1 || out.GetSelectedId() != "" {
		t.Errorf("version %d selected %q", out.GetVersion(), out.GetSelectedId())
	}
	c := out.GetConnections()
	if len(c) != 5 {
		t.Fatalf("%d entries", len(c))
	}
	if len(c[0].GetId()) != 36 || c[0].GetName() != "Local Network" || c[0].GetRouterAddress() != "https://192.168.1.1" ||
		!slices.Equal(c[0].GetWifiNames(), []string{"SCR01", "Café"}) {
		t.Errorf("first %v", c[0])
	}
	// "Local Network 2" is taken by c1, so the second router gets " 3".
	if c[1].GetName() != "Local Network 3" || c[1].GetRouterAddress() != "not a url://" {
		t.Errorf("second %v", c[1])
	}
	if c[2].GetName() != "Local Network 2" || c[2].GetCompanionAddress() != "example.ts.net:50551" {
		t.Errorf("third %v", c[2])
	}
	if c[3].GetName() != "Remote Companion" || c[3].GetCompanionAddress() != "bad host/" {
		t.Errorf("fourth %v", c[3])
	}
	if c[4].GetId() == "c1" || c[4].GetName() != "Remote Companion 2" || c[4].GetCompanionAddress() != "[fd7a::1]:1" {
		t.Errorf("duplicate id kept: %v", c[4])
	}
	if !slices.Equal(invalid, []string{"r2", "c2"}) {
		t.Errorf("invalid %v", invalid)
	}

	in.SelectedId = "c1"
	if out, _ := NormalizeConnections(in); out.GetSelectedId() != "c1" {
		t.Errorf("selected cleared: %q", out.GetSelectedId())
	}
}

func TestMigrateConnections(t *testing.T) {
	pins := map[string]string{"192.168.1.1": "AA11", "10.0.0.1": "BB22", "scr01.example.ts.net:50551": "CC33"}

	t.Run("router mode", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{
			ConnectionMode: "router", HostAddress: "192.168.1.1", WifiWhitelist: []string{"SCR01", " "}, UsesGateway: true,
			Pins: pins, RouterId: "r", CompanionId: "c"})
		c := out.GetConnections()
		if len(c) != 1 || c[0].GetId() != "r" || !c[0].GetEnabled() || c[0].GetRouterAddress() != "https://192.168.1.1" ||
			!slices.Equal(c[0].GetWifiNames(), []string{"SCR01"}) || !c[0].GetUseGateway() || c[0].GetFingerprint() != "aa11" ||
			c[0].GetName() != "Local Network" || out.GetSelectedId() != "" || out.GetVersion() != 1 {
			t.Errorf("%v", out)
		}
	})
	t.Run("empty mode is router, default host", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{RouterId: "r", CompanionId: "c", Pins: pins})
		c := out.GetConnections()
		if len(c) != 1 || !c[0].GetEnabled() || c[0].GetRouterAddress() != DefaultRouterAddress || c[0].GetFingerprint() != "aa11" {
			t.Errorf("%v", out)
		}
	})
	t.Run("router mode with a remote address", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{
			ConnectionMode: "router", HostAddress: "https://10.0.0.1", RemoteAddress: "scr01.example.ts.net", Pins: pins, RouterId: "r", CompanionId: "c"})
		c := out.GetConnections()
		if len(c) != 2 || !c[0].GetEnabled() || c[0].GetFingerprint() != "bb22" || c[1].GetEnabled() ||
			c[1].GetCompanionAddress() != "scr01.example.ts.net:50551" || c[1].GetFingerprint() != "cc33" {
			t.Errorf("%v", out)
		}
	})
	t.Run("remote mode", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{
			ConnectionMode: "remote", RemoteAddress: "scr01.example.ts.net:50551", Pins: pins, RouterId: "r", CompanionId: "c"})
		c := out.GetConnections()
		if len(c) != 2 || c[0].GetEnabled() || !c[1].GetEnabled() || c[1].GetId() != "c" || c[1].GetName() != "Remote Companion" ||
			c[1].GetCompanionAddress() != "scr01.example.ts.net:50551" || c[1].GetFingerprint() != "cc33" {
			t.Errorf("%v", out)
		}
		got := ChooseConnection(&pb.ChooseConnectionRequest{Settings: out, Wifi: onWiFi("SCR01")})
		if got.GetConnectionId() != "c" {
			t.Errorf("chose %v", got)
		}
	})
	t.Run("remote mode without an address", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{ConnectionMode: "remote", RouterId: "r", CompanionId: "c"})
		c := out.GetConnections()
		if len(c) != 2 || !c[1].GetEnabled() || c[1].GetCompanionAddress() != "" {
			t.Errorf("%v", out)
		}
		got := ChooseConnection(&pb.ChooseConnectionRequest{Settings: out, Wifi: onWiFi("x")})
		if got.GetConnectionId() != "" || !got.GetCompanionIncomplete() {
			t.Errorf("chose %v", got)
		}
	})
	t.Run("remote mode with an invalid address", func(t *testing.T) {
		out := MigrateConnections(&pb.LegacyConnectionSettings{ConnectionMode: "remote", RemoteAddress: "bad host/", RouterId: "r", CompanionId: "c"})
		c := out.GetConnections()
		if len(c) != 2 || !c[1].GetEnabled() || c[1].GetCompanionAddress() != "bad host/" {
			t.Errorf("%v", out)
		}
		if _, invalid := NormalizeConnections(out); !slices.Equal(invalid, []string{"c"}) {
			t.Errorf("invalid %v", invalid)
		}
	})
}

func TestNormalizeCompanionAddressWithPort(t *testing.T) {
	for _, tc := range []struct {
		text string
		port int
		want string
	}{
		{"scr01.example.ts.net", 0, "scr01.example.ts.net:50551"},
		{"scr01.example.ts.net", 7000, "scr01.example.ts.net:7000"},
		{"scr01.example.ts.net:443", 7000, "scr01.example.ts.net:443"},
		{"fd7a::1", 7000, "[fd7a::1]:7000"},
		{"[fd7a::1]:9", 7000, "[fd7a::1]:9"},
		{"10.0.0.1", 70000, "10.0.0.1:50551"},
	} {
		if got, _, _, _, ok := NormalizeCompanionAddressWithPort(tc.text, tc.port); !ok || got != tc.want {
			t.Errorf("%q %d: %q %v", tc.text, tc.port, got, ok)
		}
	}
}
