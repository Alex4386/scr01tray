// Package mms reads MMS PDUs (OMA MMS Encapsulation over WSP). This build only reads
// the notification an MMSC pushes (m-notification-ind), so the companion can keep it
// until a later build downloads the message.
package mms

import (
	"bytes"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"golang.org/x/text/encoding/korean"
)

// Header fields (well-known, with the high bit set) and values read here.
const (
	fieldContentLocation = 0x83
	fieldExpiry          = 0x88
	fieldFrom            = 0x89
	fieldMessageType     = 0x8C
	fieldMessageSize     = 0x8E
	fieldSubject         = 0x96
	fieldTransactionID   = 0x98

	notificationInd = 0x82

	tokenAbsolute       = 0x80
	tokenAddressPresent = 0x80

	charsetASCII = 3
	charsetEUCKR = 38
	charsetUTF8  = 106
)

var (
	ErrNotNotification = errors.New("mms: not an m-notification-ind")
	ErrTruncated       = errors.New("mms: truncated pdu")
)

// DecodeNotificationInd reads an m-notification-ind's transaction id, sender,
// subject, expiry, size and content location.
func DecodeNotificationInd(pdu []byte) (*pb.MmsNotification, error) {
	return decodeNotification(pdu, time.Now())
}

func decodeNotification(pdu []byte, now time.Time) (*pb.MmsNotification, error) {
	r := &reader{data: pdu}
	n := &pb.MmsNotification{}
	sawType := false
	for !r.done() {
		field, err := r.byte()
		if err != nil {
			return nil, err
		}
		if field < 0x80 {
			// An application header: a token-text name and a text value.
			if _, err := r.text(); err != nil {
				return nil, err
			}
			if _, err := r.text(); err != nil {
				return nil, err
			}
			continue
		}
		switch field {
		case fieldMessageType:
			value, err := r.byte()
			if err != nil {
				return nil, err
			}
			if value != notificationInd {
				return nil, ErrNotNotification
			}
			sawType = true
		case fieldTransactionID:
			if n.TransactionId, err = r.text(); err != nil {
				return nil, err
			}
		case fieldContentLocation:
			if n.ContentLocation, err = r.text(); err != nil {
				return nil, err
			}
		case fieldSubject:
			if n.Subject, err = r.encodedString(); err != nil {
				return nil, err
			}
		case fieldMessageSize:
			size, err := r.longInteger()
			if err != nil {
				return nil, err
			}
			n.Size = int64(size)
		case fieldFrom:
			if n.Sender, err = r.from(); err != nil {
				return nil, err
			}
		case fieldExpiry:
			if n.ExpiryMs, err = r.expiry(now); err != nil {
				return nil, err
			}
		default:
			if err := r.skipValue(); err != nil {
				return nil, err
			}
		}
	}
	if !sawType {
		return nil, ErrNotNotification
	}
	return n, nil
}

type reader struct {
	data []byte
	pos  int
}

func (r *reader) done() bool { return r.pos >= len(r.data) }

func (r *reader) byte() (byte, error) {
	if r.done() {
		return 0, ErrTruncated
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *reader) peek() (byte, error) {
	if r.done() {
		return 0, ErrTruncated
	}
	return r.data[r.pos], nil
}

func (r *reader) take(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.data) {
		return nil, ErrTruncated
	}
	out := r.data[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}

// uintvar: 7 bits per octet, the high bit set on all but the last.
func (r *reader) uintvar() (uint64, error) {
	var value uint64
	for i := 0; i < 5; i++ {
		b, err := r.byte()
		if err != nil {
			return 0, err
		}
		value = value<<7 | uint64(b&0x7F)
		if b&0x80 == 0 {
			return value, nil
		}
	}
	return 0, ErrTruncated
}

// valueLength: a short length (0-30), or 31 then a uintvar.
func (r *reader) valueLength() (int, error) {
	b, err := r.byte()
	if err != nil {
		return 0, err
	}
	switch {
	case b <= 30:
		return int(b), nil
	case b == 31:
		n, err := r.uintvar()
		if err != nil || n > uint64(len(r.data)) {
			return 0, ErrTruncated
		}
		return int(n), nil
	}
	return 0, ErrTruncated
}

// text: a NUL-terminated string, with an optional leading quote (0x7F or '"').
func (r *reader) text() (string, error) {
	end := bytes.IndexByte(r.data[r.pos:], 0)
	if end < 0 {
		return "", ErrTruncated
	}
	raw := r.data[r.pos : r.pos+end]
	r.pos += end + 1
	if len(raw) > 0 && (raw[0] == 0x7F || raw[0] == '"') {
		raw = raw[1:]
	}
	return string(raw), nil
}

// longInteger: a short length, then that many octets, big-endian. A short integer
// (high bit set) is read too.
func (r *reader) longInteger() (uint64, error) {
	b, err := r.peek()
	if err != nil {
		return 0, err
	}
	if b >= 0x80 {
		r.pos++
		return uint64(b & 0x7F), nil
	}
	if b > 30 {
		return 0, ErrTruncated
	}
	r.pos++
	octets, err := r.take(int(b))
	if err != nil || len(octets) > 8 {
		return 0, ErrTruncated
	}
	var value uint64
	for _, o := range octets {
		value = value<<8 | uint64(o)
	}
	return value, nil
}

// encodedString: a text, or a value length, a charset and a text in that charset.
func (r *reader) encodedString() (string, error) {
	b, err := r.peek()
	if err != nil {
		return "", err
	}
	if b > 31 {
		return r.text()
	}
	length, err := r.valueLength()
	if err != nil {
		return "", err
	}
	body, err := r.take(length)
	if err != nil {
		return "", err
	}
	inner := &reader{data: body}
	charset, err := inner.longInteger()
	if err != nil {
		return "", err
	}
	text, err := inner.text()
	if err != nil {
		// Some senders leave the NUL out.
		text = string(body[inner.pos:])
	}
	return decodeCharset(text, charset), nil
}

func decodeCharset(text string, charset uint64) string {
	switch charset {
	case charsetEUCKR:
		if decoded, err := korean.EUCKR.NewDecoder().String(text); err == nil {
			return decoded
		}
	case charsetUTF8, charsetASCII:
	}
	if !utf8.ValidString(text) {
		return strings.ToValidUTF8(text, "�")
	}
	return text
}

// from: a value length, then the address-present token and an encoded string, or
// the insert-address token (no sender given).
func (r *reader) from() (string, error) {
	length, err := r.valueLength()
	if err != nil {
		return "", err
	}
	body, err := r.take(length)
	if err != nil {
		return "", err
	}
	if len(body) == 0 || body[0] != tokenAddressPresent {
		return "", nil
	}
	inner := &reader{data: body[1:]}
	address, err := inner.encodedString()
	if err != nil {
		return "", err
	}
	// "+821012345678/TYPE=PLMN"
	if i := strings.Index(strings.ToUpper(address), "/TYPE="); i >= 0 {
		address = address[:i]
	}
	return address, nil
}

// expiry: a value length, then an absolute date (seconds) or a delta from now.
func (r *reader) expiry(now time.Time) (int64, error) {
	length, err := r.valueLength()
	if err != nil {
		return 0, err
	}
	body, err := r.take(length)
	if err != nil {
		return 0, err
	}
	if len(body) == 0 {
		return 0, ErrTruncated
	}
	inner := &reader{data: body[1:]}
	seconds, err := inner.longInteger()
	if err != nil {
		return 0, err
	}
	if body[0] == tokenAbsolute {
		return int64(seconds) * 1000, nil
	}
	return now.Add(time.Duration(seconds) * time.Second).UnixMilli(), nil
}

// skipValue passes over a header value whose field is not read here.
func (r *reader) skipValue() error {
	b, err := r.peek()
	if err != nil {
		return err
	}
	switch {
	case b <= 31:
		length, err := r.valueLength()
		if err != nil {
			return err
		}
		_, err = r.take(length)
		return err
	case b < 0x80:
		_, err := r.text()
		return err
	default:
		r.pos++
		return nil
	}
}
