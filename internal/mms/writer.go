package mms

// writer encodes WSP values, the counterpart of reader (AOSP PduComposer's rules).
type writer struct {
	buf []byte
}

func (w *writer) octet(b byte) { w.buf = append(w.buf, b) }

func (w *writer) bytes(b []byte) { w.buf = append(w.buf, b...) }

// shortInteger: 0-127 with the high bit set.
func (w *writer) shortInteger(v int) { w.octet(byte(v&0x7F) | 0x80) }

func appendUintvar(buf []byte, v uint64) []byte {
	var tmp [10]byte
	i := len(tmp) - 1
	tmp[i] = byte(v & 0x7F)
	v >>= 7
	for v > 0 {
		i--
		tmp[i] = byte(v&0x7F) | 0x80
		v >>= 7
	}
	return append(buf, tmp[i:]...)
}

func (w *writer) uintvar(v uint64) { w.buf = appendUintvar(w.buf, v) }

// valueLength: 0-30 in one octet, else 31 and a uintvar.
func (w *writer) valueLength(n int) {
	if n < 31 {
		w.octet(byte(n))
		return
	}
	w.octet(31)
	w.uintvar(uint64(n))
}

// longInteger: a short length and the big-endian octets (at least one).
func (w *writer) longInteger(v uint64) {
	var tmp [8]byte
	n := 0
	for x := v; x > 0; x >>= 8 {
		n++
	}
	if n == 0 {
		n = 1
	}
	for i := 0; i < n; i++ {
		tmp[i] = byte(v >> (8 * (n - 1 - i)))
	}
	w.octet(byte(n))
	w.bytes(tmp[:n])
}

// integer: a short integer below 128, else a long integer.
func (w *writer) integer(v uint64) {
	if v < 128 {
		w.shortInteger(int(v))
		return
	}
	w.longInteger(v)
}

// text: the bytes and a NUL; a text starting at 0x80 or above gets the 0x7F quote.
// A NUL inside is dropped (it would end the text).
func (w *writer) text(s string) {
	if len(s) > 0 && s[0] >= 0x80 {
		w.octet(0x7F)
	}
	for i := 0; i < len(s); i++ {
		if s[i] != 0 {
			w.octet(s[i])
		}
	}
	w.octet(0)
}

// quoted: '"', the text, NUL.
func (w *writer) quoted(s string) {
	w.octet('"')
	for i := 0; i < len(s); i++ {
		if s[i] != 0 {
			w.octet(s[i])
		}
	}
	w.octet(0)
}

// encodedString: value length, charset, text (AOSP always writes this form).
func (w *writer) encodedString(s string, charset int) {
	inner := &writer{}
	inner.integer(uint64(charset))
	inner.text(s)
	w.valueLength(len(inner.buf))
	w.bytes(inner.buf)
}

// withLength writes what fill writes, preceded by its value length.
func (w *writer) withLength(fill func(*writer)) {
	inner := &writer{}
	fill(inner)
	w.valueLength(len(inner.buf))
	w.bytes(inner.buf)
}
