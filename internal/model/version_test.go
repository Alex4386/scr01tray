package model

import "testing"

func TestNewer(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"0.2.0", "0.1.0", true},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.2.0", false},
		{"1.0", "0.9.9", true},
		{"0.10.0", "0.9.0", true},
		{"v0.2.0", "0.1.9", true},
		{"0.1.0", "dev", true},
		{"dev", "0.1.0", false},
		{"0.3.0", "0.3.0-beta.1", true},
		{"0.3.0-beta.1", "0.3.0", false},
		{"0.3.0-beta.2", "0.3.0-beta.1", true},
		{"0.3.0-beta.1", "0.2.0", true},
		{"0.3.0-beta.10", "0.3.0-beta.9", true},
		{"0.3.0-rc.1", "0.3.0-beta.10", true},
		{"0.3.0-alpha.2", "0.3.0-beta.1", false},
	}
	for _, c := range cases {
		if got := Newer(c.candidate, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.candidate, c.current, got)
		}
	}
}
