package model

import (
	"testing"
	"time"
)

func TestCycleIntervalWrapsTheYear(t *testing.T) {
	now := time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC)
	start, end, ok := CycleInterval("12.20~01.19", now)
	if !ok || start.Year() != 2026 || start.Month() != 12 || end.Year() != 2027 || end.Day() != 20 {
		t.Errorf("%v %v %v", start, end, ok)
	}
}

func TestNoProjectionInTheFirstHours(t *testing.T) {
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, time.Local)
	if p := Usage(UsageRaw{Cycle: "(12.01~12.31)", UsedGB: 1, MaximumGB: 15}, now); p.ProjectedGb != nil {
		t.Errorf("projected %v", *p.ProjectedGb)
	}
}

func TestNormalizeAddress(t *testing.T) {
	for input, want := range map[string]string{
		"192.168.1.1":          "https://192.168.1.1",
		" https://scr01.local": "https://scr01.local",
		"http://10.0.0.1:8080": "http://10.0.0.1:8080",
	} {
		if got, _, ok := NormalizeAddress(input); !ok || got != want {
			t.Errorf("%q: %q %v", input, got, ok)
		}
	}
	for _, input := range []string{"", "ftp://x", "https://"} {
		if _, _, ok := NormalizeAddress(input); ok {
			t.Errorf("%q should be invalid", input)
		}
	}
}

func TestLocalHosts(t *testing.T) {
	for host, want := range map[string]bool{
		"192.168.1.1": true, "10.1.2.3": true, "172.20.0.1": true, "172.32.0.1": false,
		"169.254.1.1": true, "scr01.local": true, "8.8.8.8": false, "example.com": false,
	} {
		if IsLocalNetworkHost(host) != want {
			t.Errorf("%s: want %v", host, want)
		}
	}
}

func TestNormalizeCompanionAddress(t *testing.T) {
	for _, test := range []struct {
		text, address, host string
		port                int
		local               bool
	}{
		{"192.168.1.1", "192.168.1.1:50551", "192.168.1.1", 50551, true},
		{" 192.168.1.1:443 ", "192.168.1.1:443", "192.168.1.1", 443, true},
		{"100.101.102.103", "100.101.102.103:50551", "100.101.102.103", 50551, false},
		{"fd7a:115c:a1e0::1", "[fd7a:115c:a1e0::1]:50551", "fd7a:115c:a1e0::1", 50551, false},
		{"[fd7a:115c:a1e0::1]:4000", "[fd7a:115c:a1e0::1]:4000", "fd7a:115c:a1e0::1", 4000, false},
		{"[fe80::1]", "[fe80::1]:50551", "fe80::1", 50551, true},
		{"SCR01.tail1234.ts.net.", "scr01.tail1234.ts.net:50551", "scr01.tail1234.ts.net", 50551, false},
		{"https://scr01.local:50552", "scr01.local:50552", "scr01.local", 50552, true},
		{"grpc://Example.com", "example.com:50551", "example.com", 50551, false},
	} {
		address, host, port, local, ok := NormalizeCompanionAddress(test.text)
		if !ok || address != test.address || host != test.host || port != test.port || local != test.local {
			t.Errorf("%q: got %q %q %d %v %v", test.text, address, host, port, local, ok)
		}
	}
	for _, text := range []string{
		"", "   ", "host:0", "host:65536", "host:port", "host:-1", "host/path", "host?x=1",
		"user@host", "http://host", "[::1", "[::1]x", "[1.2.3.4]:80", "a:b:c", "bad_name", "-a.com",
		"a..b", "host:+80",
	} {
		if _, _, _, _, ok := NormalizeCompanionAddress(text); ok {
			t.Errorf("%q: want invalid", text)
		}
	}
}
