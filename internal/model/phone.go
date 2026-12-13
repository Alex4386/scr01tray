package model

import "strings"

// FormatPhoneNumber writes a Korean number the way people do: 010-1234-5678,
// 02-123-4567, 031-123-4567, 1588-1234, and +82 10-1234-5678. Anything else, and
// numbers with * or #, as they are.
func FormatPhoneNumber(number string) string {
	if strings.ContainsAny(number, "*#") {
		return number
	}
	if rest, ok := strings.CutPrefix(number, "+82"); ok {
		rest = strings.TrimPrefix(rest, "0")
		if formatted := formatNational("0" + rest); formatted != "0"+rest {
			return "+82 " + strings.TrimPrefix(formatted, "0")
		}
		return number
	}
	return formatNational(number)
}

func formatNational(n string) string {
	for _, r := range n {
		if r < '0' || r > '9' {
			return n
		}
	}
	switch {
	case len(n) == 8 && (strings.HasPrefix(n, "15") || strings.HasPrefix(n, "16") || strings.HasPrefix(n, "18")):
		return n[:4] + "-" + n[4:]
	case strings.HasPrefix(n, "02") && (len(n) == 9 || len(n) == 10):
		return n[:2] + "-" + n[2:len(n)-4] + "-" + n[len(n)-4:]
	case strings.HasPrefix(n, "0") && (len(n) == 10 || len(n) == 11):
		return n[:3] + "-" + n[3:len(n)-4] + "-" + n[len(n)-4:]
	}
	return n
}
