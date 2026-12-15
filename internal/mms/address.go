package mms

import "strings"

// EncodeAddress is a recipient as m-send-req carries it: the number as given (digits,
// a leading +) with /TYPE=PLMN, or an e-mail address as it is.
func EncodeAddress(address string) string {
	address = strings.TrimSpace(address)
	if strings.Contains(address, "@") {
		return address
	}
	var b strings.Builder
	for i, r := range address {
		if (r >= '0' && r <= '9') || (r == '+' && i == 0) {
			b.WriteRune(r)
		}
	}
	return b.String() + "/TYPE=PLMN"
}

// DecodeAddress strips the /TYPE=... suffix.
func DecodeAddress(address string) string {
	address = strings.TrimSpace(address)
	if i := strings.Index(strings.ToUpper(address), "/TYPE="); i >= 0 {
		address = address[:i]
	}
	return address
}
