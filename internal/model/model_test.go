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
