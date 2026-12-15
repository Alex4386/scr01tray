package model

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf16"
)

// MaxSMSParts is the longest text the companion sends: 10 parts.
const MaxSMSParts = 10

// ErrNoRecipient is NormalizeRecipient's error, as a form shows it.
var ErrNoRecipient = errors.New("Enter a phone number")

// NormalizeRecipient reads a phone number as typed: spaces, '-', '.', '(' and ')'
// dropped, a leading '+' kept, then 3 to 20 digits. '*' and '#' are refused.
func NormalizeRecipient(text string) (string, error) {
	var b strings.Builder
	for i, r := range strings.TrimSpace(text) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", ErrNoRecipient
		}
	}
	number := b.String()
	digits := len(strings.TrimPrefix(number, "+"))
	if digits < 3 || digits > 20 {
		return "", ErrNoRecipient
	}
	return number, nil
}

// MaxRecipients is the most numbers one message goes to (an MMS group).
const MaxRecipients = 20

// ErrTooManyRecipients is NormalizeRecipients' error past MaxRecipients.
var ErrTooManyRecipients = errors.New("Up to 20 recipients")

// NormalizeRecipients reads each number as NormalizeRecipient does and keeps each
// once (by AddressKey), in order. At least one, at most MaxRecipients.
func NormalizeRecipients(texts []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, text := range texts {
		number, err := NormalizeRecipient(text)
		if err != nil {
			return nil, err
		}
		key := AddressKey(number)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, number)
	}
	if len(out) == 0 {
		return nil, ErrNoRecipient
	}
	if len(out) > MaxRecipients {
		return nil, ErrTooManyRecipients
	}
	return out, nil
}

// AddressKey matches a number however it is written: its digits, with +82 as a
// leading 0. An address without digits (a sender name) is its lowercased text.
func AddressKey(address string) string {
	trimmed := strings.TrimSpace(address)
	var digits strings.Builder
	for _, r := range trimmed {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	key := digits.String()
	if key == "" {
		return strings.ToLower(trimmed)
	}
	if strings.HasPrefix(trimmed, "+82") {
		key = "0" + strings.TrimPrefix(strings.TrimPrefix(key, "82"), "0")
	}
	return key
}

// SMSLength is how a text goes out: in how many parts, and what is left in the last.
type SMSLength struct {
	Parts     int
	UnitsLeft int
	Unicode   bool
	TooLong   bool
}

// The GSM 7-bit default alphabet (3GPP TS 23.038) and its extension table, whose
// characters take two septets.
const (
	gsmBasic     = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
	gsmExtension = "\f^{}\\[~]|€"
)

var gsmCost = func() map[rune]int {
	cost := map[rune]int{}
	for _, r := range gsmBasic {
		cost[r] = 1
	}
	for _, r := range gsmExtension {
		cost[r] = 2
	}
	return cost
}()

// MeasureSMS counts the parts a body needs. format is "3gpp" (empty) or "3gpp2".
// 3GPP: GSM 7-bit (160, or 153 per part), else UCS-2 (70, or 67 per part).
// 3GPP2: ASCII (160 or 153), else Unicode (70 or 67).
func MeasureSMS(body, format string) SMSLength {
	costs := make([]int, 0, len(body))
	unicode := false
	for _, r := range body {
		var cost int
		if format == "3gpp2" {
			if r < 0x80 {
				cost = 1
			}
		} else {
			cost = gsmCost[r]
		}
		if cost == 0 {
			unicode = true
			break
		}
		costs = append(costs, cost)
	}
	single, multi := 160, 153
	if unicode {
		single, multi = 70, 67
		costs = costs[:0]
		for _, r := range body {
			// UTF-16 code units; a pair is not split between parts.
			costs = append(costs, len(utf16.Encode([]rune{r})))
		}
	}
	total := 0
	for _, cost := range costs {
		total += cost
	}
	length := SMSLength{Unicode: unicode}
	if total <= single {
		length.Parts, length.UnitsLeft = 1, single-total
		return length
	}
	parts, used := 1, 0
	for _, cost := range costs {
		if used+cost > multi {
			parts++
			used = 0
		}
		used += cost
	}
	length.Parts, length.UnitsLeft = parts, multi-used
	length.TooLong = parts > MaxSMSParts
	return length
}

// digitRun is 7 or more digits, also when split by '-' or spaces.
var digitRun = regexp.MustCompile(`\d(?:[ -]*\d){6,}`)

// MaskDigits hides runs of 7 or more digits (phone numbers, IMSI, IMEI) as "***".
// Every log line that can carry shell output or a number goes through it.
func MaskDigits(s string) string {
	return digitRun.ReplaceAllString(s, "***")
}
