package model

import "testing"

func TestFormatPhoneNumber(t *testing.T) {
	for number, want := range map[string]string{
		"01012345678":    "010-1234-5678",
		"0212345678":     "02-1234-5678",
		"021234567":      "02-123-4567",
		"0311234567":     "031-123-4567",
		"15881234":       "1588-1234",
		"+821012345678":  "+82 10-1234-5678",
		"+8201012345678": "+82 10-1234-5678",
		"*123#":          "*123#",
		"":               "",
		"12345":          "12345",
	} {
		if got := FormatPhoneNumber(number); got != want {
			t.Errorf("%q: %q, want %q", number, got, want)
		}
	}
}
