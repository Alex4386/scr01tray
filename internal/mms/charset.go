package mms

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/unicode"
)

// Charsets by IANA MIBenum, as MMS carries them.
const (
	charsetASCII   = 3
	charsetLatin1  = 4
	charsetKSC5601 = 36
	charsetEUCKR   = 38
	charsetUTF8    = 106
	charsetUTF16BE = 1013
	charsetUTF16LE = 1014
	charsetUTF16   = 1015
)

// CharsetUTF8 is what we write.
const CharsetUTF8 = charsetUTF8

func charsetDecoder(charset int) encoding.Encoding {
	switch charset {
	case charsetEUCKR, charsetKSC5601:
		return korean.EUCKR
	case charsetLatin1:
		return charmap.ISO8859_1
	case charsetUTF16:
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	case charsetUTF16BE:
		return unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM)
	case charsetUTF16LE:
		return unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)
	}
	return nil
}

// decodeText turns text in a charset into UTF-8. Without a charset (0) or with an
// unknown one: UTF-8 when it is valid, else EUC-KR (Korean phones), else UTF-8 with
// replacement characters.
func decodeText(data []byte, charset int) string {
	if dec := charsetDecoder(charset); dec != nil {
		if out, err := dec.NewDecoder().Bytes(data); err == nil {
			return strings.ToValidUTF8(string(out), "�")
		}
	}
	if utf8.Valid(data) {
		return string(data)
	}
	if charset != charsetUTF8 && charset != charsetASCII {
		if out, err := korean.EUCKR.NewDecoder().Bytes(data); err == nil && utf8.Valid(out) {
			return string(out)
		}
	}
	return strings.ToValidUTF8(string(data), "�")
}

// charsetByName maps a charset parameter given as text.
func charsetByName(name string) int {
	switch lowerASCII(strings.TrimSpace(name)) {
	case "utf-8", "utf8":
		return charsetUTF8
	case "us-ascii", "ascii":
		return charsetASCII
	case "iso-8859-1", "latin1":
		return charsetLatin1
	case "euc-kr", "cp949", "ks_c_5601-1987", "ksc5601":
		return charsetEUCKR
	case "utf-16":
		return charsetUTF16
	case "utf-16be":
		return charsetUTF16BE
	case "utf-16le":
		return charsetUTF16LE
	}
	return 0
}
