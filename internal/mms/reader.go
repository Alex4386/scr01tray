package mms

import (
	"bytes"
	"errors"
)

var (
	ErrNotNotification = errors.New("mms: not an m-notification-ind")
	ErrTruncated       = errors.New("mms: truncated pdu")
	ErrMalformed       = errors.New("mms: malformed pdu")
)

// reader reads WSP-encoded values (WAP-230-WSP section 8.4.2) from a PDU. Every length
// is checked against what is left: the PDUs come from the network.
type reader struct {
	data []byte
	pos  int
}

func (r *reader) done() bool { return r.pos >= len(r.data) }

func (r *reader) left() int { return len(r.data) - r.pos }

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
	if n < 0 || n > r.left() {
		return nil, ErrTruncated
	}
	out := r.data[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}

// uintvar: 7 bits per octet, the high bit set on all but the last; at most 5 octets.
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
	return 0, ErrMalformed
}

// valueLength: a short length (0-30), or 31 then a uintvar. Never more than is left.
func (r *reader) valueLength() (int, error) {
	b, err := r.byte()
	if err != nil {
		return 0, err
	}
	switch {
	case b <= 30:
		if int(b) > r.left() {
			return 0, ErrTruncated
		}
		return int(b), nil
	case b == 31:
		n, err := r.uintvar()
		if err != nil {
			return 0, err
		}
		if n > uint64(r.left()) {
			return 0, ErrTruncated
		}
		return int(n), nil
	}
	return 0, ErrMalformed
}

// text: a NUL-terminated string, with an optional leading quote (0x7F, or '"' for a
// quoted string). Without a NUL, the rest of the data (some senders leave it out at
// the end of a value).
func (r *reader) text() (string, error) {
	if r.done() {
		return "", ErrTruncated
	}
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

// shortInteger: one octet with the high bit set.
func (r *reader) shortInteger() (uint64, error) {
	b, err := r.byte()
	if err != nil {
		return 0, err
	}
	if b < 0x80 {
		return 0, ErrMalformed
	}
	return uint64(b & 0x7F), nil
}

// longInteger: a short length, then that many octets, big-endian. A short integer
// (high bit set) is read too (Integer-value).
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
		return 0, ErrMalformed
	}
	r.pos++
	octets, err := r.take(int(b))
	if err != nil {
		return 0, err
	}
	if len(octets) > 8 {
		return 0, ErrMalformed
	}
	var value uint64
	for _, o := range octets {
		value = value<<8 | uint64(o)
	}
	return value, nil
}

// encodedString: a text, or a value length, a charset and a text in that charset.
func (r *reader) encodedString() (string, error) {
	s, _, err := r.encodedStringCharset()
	return s, err
}

func (r *reader) encodedStringCharset() (string, int, error) {
	b, err := r.peek()
	if err != nil {
		return "", 0, err
	}
	if b > 31 {
		text, err := r.text()
		return decodeText([]byte(text), 0), 0, err
	}
	length, err := r.valueLength()
	if err != nil {
		return "", 0, err
	}
	body, err := r.take(length)
	if err != nil {
		return "", 0, err
	}
	inner := &reader{data: body}
	charset, err := inner.longInteger()
	if err != nil {
		return "", 0, err
	}
	text, err := inner.text()
	if err != nil {
		// Some senders leave the NUL out.
		text = string(body[inner.pos:])
	}
	return decodeText([]byte(text), int(charset)), int(charset), nil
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

// contentType reads a Content-type-value: a well-known short integer, a text, or the
// general form (value length, media, parameters).
func (r *reader) contentType() (ContentType, error) {
	b, err := r.peek()
	if err != nil {
		return ContentType{}, err
	}
	switch {
	case b >= 0x80:
		r.pos++
		return ContentType{Media: wellKnownMedia(uint64(b & 0x7F))}, nil
	case b > 31:
		text, err := r.text()
		return ContentType{Media: lowerASCII(text)}, err
	}
	length, err := r.valueLength()
	if err != nil {
		return ContentType{}, err
	}
	body, err := r.take(length)
	if err != nil {
		return ContentType{}, err
	}
	inner := &reader{data: body}
	ct := ContentType{}
	first, err := inner.peek()
	if err != nil {
		return ContentType{}, err
	}
	if first > 31 && first < 0x80 {
		text, err := inner.text()
		if err != nil {
			return ContentType{}, err
		}
		ct.Media = lowerASCII(text)
	} else {
		code, err := inner.longInteger()
		if err != nil {
			return ContentType{}, err
		}
		ct.Media = wellKnownMedia(code)
	}
	inner.parameters(&ct)
	return ct, nil
}

// parameters reads Content-Type parameters until the end; one it can't read ends
// the list (the value length already bounds it).
func (r *reader) parameters(ct *ContentType) {
	for !r.done() {
		b, err := r.peek()
		if err != nil {
			return
		}
		if b > 31 && b < 0x80 {
			// Untyped: token text, then an integer or a text.
			name, err := r.text()
			if err != nil {
				return
			}
			value, err := r.untypedValue()
			if err != nil {
				return
			}
			switch lowerASCII(name) {
			case "charset":
				if ct.Charset == 0 {
					ct.Charset = charsetByName(value)
				}
			case "name":
				ct.Name = value
			case "filename":
				ct.Filename = value
			case "type":
				ct.Type = value
			case "start":
				ct.Start = value
			}
			continue
		}
		code, err := r.longInteger()
		if err != nil {
			return
		}
		switch code | 0x80 {
		case paramCharset:
			v, err := r.peek()
			if err != nil {
				return
			}
			if v > 31 && v < 0x80 {
				name, err := r.text()
				if err != nil {
					return
				}
				ct.Charset = charsetByName(name)
			} else {
				charset, err := r.longInteger()
				if err != nil {
					return
				}
				ct.Charset = int(charset)
			}
		case paramType, paramTypeMR:
			v, err := r.peek()
			if err != nil {
				return
			}
			if v >= 0x80 {
				r.pos++
				ct.Type = wellKnownMedia(uint64(v & 0x7F))
			} else if ct.Type, err = r.text(); err != nil {
				return
			}
		case paramStart, paramStartDep:
			if ct.Start, err = r.text(); err != nil {
				return
			}
		case paramName, paramNameDep:
			if ct.Name, err = r.encodedText(); err != nil {
				return
			}
		case paramFilename, paramFilenameDep:
			if ct.Filename, err = r.encodedText(); err != nil {
				return
			}
		default:
			if err := r.skipValue(); err != nil {
				return
			}
		}
	}
}

// untypedValue: an Integer-value or a Text-value, as text.
func (r *reader) untypedValue() (string, error) {
	b, err := r.peek()
	if err != nil {
		return "", err
	}
	if b >= 0x80 || b <= 30 {
		n, err := r.longInteger()
		if err != nil {
			return "", err
		}
		return uitoa(n), nil
	}
	return r.text()
}

// encodedText: a text that may be UTF-8 or EUC-KR, as names often are.
func (r *reader) encodedText() (string, error) {
	text, err := r.text()
	if err != nil {
		return "", err
	}
	return decodeText([]byte(text), 0), nil
}

func uitoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
