package mms

import (
	"testing"
	"time"

	"golang.org/x/text/encoding/korean"
)

func cstr(s string) []byte { return append([]byte(s), 0) }

func pdu(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestDecodeNotificationInd(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	euckr, _ := korean.EUCKR.NewEncoder().String("안녕")
	from := pdu([]byte{tokenAddressPresent}, cstr("+821012345678/TYPE=PLMN"))
	for _, test := range []struct {
		name string
		pdu  []byte
		want func(t *testing.T, got map[string]any)
		err  error
	}{
		{
			name: "full",
			pdu: pdu(
				[]byte{fieldMessageType, notificationInd},
				[]byte{fieldTransactionID}, cstr("T1234"),
				[]byte{0x8D, 0x92}, // version 1.2, skipped
				[]byte{fieldFrom, byte(len(from))}, from,
				[]byte{fieldSubject, byte(1 + len(euckr) + 1), 0x80 | charsetEUCKR}, cstr(euckr),
				[]byte{0x8A, 0x80}, // class personal, skipped
				[]byte{fieldMessageSize, 2, 0x30, 0x39},
				[]byte{fieldExpiry, 3, 0x81, 1, 60},
				[]byte{fieldContentLocation}, cstr("http://mmsc.example/abc"),
			),
			want: func(t *testing.T, got map[string]any) {
				want := map[string]any{
					"tid": "T1234", "from": "+821012345678", "subject": "안녕", "size": int64(12345),
					"expiry": now.Add(time.Minute).UnixMilli(), "location": "http://mmsc.example/abc",
				}
				for k, v := range want {
					if got[k] != v {
						t.Errorf("%s: got %v, want %v", k, got[k], v)
					}
				}
			},
		},
		{
			name: "absolute expiry, plain subject, insert-address",
			pdu: pdu(
				[]byte{fieldMessageType, notificationInd},
				[]byte{fieldFrom, 1, 0x81},
				[]byte{fieldSubject}, cstr("hello"),
				[]byte{fieldExpiry, 6, tokenAbsolute, 4, 0x6B, 0x49, 0xD2, 0x00},
				[]byte{'X', '-', 'A'}, []byte{0}, cstr("b"),
			),
			want: func(t *testing.T, got map[string]any) {
				if got["from"] != "" || got["subject"] != "hello" || got["expiry"] != int64(0x6B49D200)*1000 {
					t.Errorf("got %v", got)
				}
			},
		},
		{name: "retrieve-conf", pdu: []byte{fieldMessageType, 0x84}, err: ErrNotNotification},
		{name: "no type", pdu: pdu([]byte{fieldTransactionID}, cstr("x")), err: ErrNotNotification},
		{name: "truncated", pdu: []byte{fieldMessageType, notificationInd, fieldTransactionID, 'a'}, err: ErrTruncated},
		{name: "truncated length", pdu: []byte{fieldMessageType, notificationInd, fieldFrom, 9, 0x80}, err: ErrTruncated},
	} {
		n, err := decodeNotification(test.pdu, now)
		if test.err != nil {
			if err != test.err {
				t.Errorf("%s: got %v, want %v", test.name, err, test.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		test.want(t, map[string]any{
			"tid": n.TransactionId, "from": n.Sender, "subject": n.Subject, "size": n.Size,
			"expiry": n.ExpiryMs, "location": n.ContentLocation,
		})
	}
}
