package model

import (
	"strings"
	"testing"
)

func TestNormalizeRecipient(t *testing.T) {
	for in, want := range map[string]string{
		"010-1234-5678":    "01012345678",
		" (02) 123.4567 ":  "021234567",
		"+82 10 1234 5678": "+821012345678",
		"114":              "114",
	} {
		if got, err := NormalizeRecipient(in); err != nil || got != want {
			t.Errorf("%q: got %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "12", "*123#", "abc", "010+1234", "123456789012345678901", "+", "1#"} {
		if _, err := NormalizeRecipient(in); err != ErrNoRecipient {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestAddressKey(t *testing.T) {
	for in, want := range map[string]string{
		"010-1234-5678":   "01012345678",
		"+821012345678":   "01012345678",
		"+82 010 1234":    "0101234",
		"+1 555 123 4567": "15551234567",
		"LGU+":            "lgu+",
		"02-123-4567":     "021234567",
	} {
		if got := AddressKey(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestMeasureSMS(t *testing.T) {
	for _, test := range []struct {
		name, body, format string
		want               SMSLength
	}{
		{"empty", "", "", SMSLength{Parts: 1, UnitsLeft: 160}},
		{"gsm", "hello", "", SMSLength{Parts: 1, UnitsLeft: 155}},
		{"gsm full", strings.Repeat("a", 160), "", SMSLength{Parts: 1, UnitsLeft: 0}},
		{"gsm two parts", strings.Repeat("a", 161), "", SMSLength{Parts: 2, UnitsLeft: 145}},
		{"extension counts double", strings.Repeat("€", 80), "", SMSLength{Parts: 1, UnitsLeft: 0}},
		{"extension not split", strings.Repeat("a", 152) + "€" + strings.Repeat("a", 7), "", SMSLength{Parts: 2, UnitsLeft: 144}},
		{"korean", "안녕하세요", "", SMSLength{Parts: 1, UnitsLeft: 65, Unicode: true}},
		{"korean two parts", strings.Repeat("가", 71), "", SMSLength{Parts: 2, UnitsLeft: 63, Unicode: true}},
		{"emoji is two units", "😀", "", SMSLength{Parts: 1, UnitsLeft: 68, Unicode: true}},
		{"3gpp2 ascii", "a{b}", "3gpp2", SMSLength{Parts: 1, UnitsLeft: 156}},
		{"3gpp2 unicode", "é", "3gpp2", SMSLength{Parts: 1, UnitsLeft: 69, Unicode: true}},
		{"too long", strings.Repeat("가", 67*10+1), "", SMSLength{Parts: 11, UnitsLeft: 66, Unicode: true, TooLong: true}},
	} {
		if got := MeasureSMS(test.body, test.format); got != test.want {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}

func TestMaskDigits(t *testing.T) {
	for in, want := range map[string]string{
		"from 010-1234-5678 ok": "from *** ok",
		"imsi=450061234567890":  "imsi=***",
		"+82 10 1234 5678":      "+***",
		"pid 12345 port 1234":   "pid 12345 port 1234",
		"exit 5: 2026-12-14":    "exit 5: ***",
		"1234567":               "***",
		"123456":                "123456",
	} {
		if got := MaskDigits(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeRecipients(t *testing.T) {
	got, err := NormalizeRecipients([]string{"010-1111-2222", "+82 10 1111 2222", "01033334444"})
	if err != nil || len(got) != 2 || got[0] != "01011112222" || got[1] != "01033334444" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := NormalizeRecipients(nil); err != ErrNoRecipient {
		t.Errorf("none: %v", err)
	}
	if _, err := NormalizeRecipients([]string{"0101", "abc"}); err != ErrNoRecipient {
		t.Errorf("letters: %v", err)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = "0101234" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "00"
	}
	if _, err := NormalizeRecipients(many); err != ErrTooManyRecipients {
		t.Errorf("many: %v", err)
	}
}
