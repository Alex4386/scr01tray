package mms

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Part is one body part of an MMS, sent or received.
type Part struct {
	ContentType string
	// MIBenum; 0 when the part has none.
	Charset  int
	Name     string
	Filename string
	// With the angle brackets, as sent ("<image1>").
	ContentID       string
	ContentLocation string
	Data            []byte
}

// IsText says whether the part is plain text.
func (p *Part) IsText() bool { return lowerASCII(p.ContentType) == MediaText }

// IsSMIL says whether the part is the presentation.
func (p *Part) IsSMIL() bool { return lowerASCII(p.ContentType) == MediaSMIL }

// Text is the part's text in UTF-8.
func (p *Part) Text() string { return decodeText(p.Data, p.Charset) }

// Attachment is a file to send.
type Attachment struct {
	ContentType string
	Name        string
	Data        []byte
}

// SendReq is what an m-send-req carries.
type SendReq struct {
	TransactionID string
	Date          time.Time
	// Numbers (digits, an optional leading +), or e-mail addresses.
	To          []string
	Subject     string
	Text        string
	Attachments []Attachment
}

// MaxRecipients is the most numbers one MMS goes to.
const MaxRecipients = 20

// Expiry of what we send: 7 days, as AOSP Messaging asks.
const sendExpirySeconds = 7 * 24 * 60 * 60

var (
	ErrNoRecipients = errors.New("mms: no recipients")
	ErrEmpty        = errors.New("mms: nothing to send")
)

// AllowedMedia are the attachment types we send.
var AllowedMedia = map[string]string{
	MediaJPEG: ".jpg", MediaPNG: ".png", MediaGIF: ".gif", MediaVCard: ".vcf", MediaXVCard: ".vcf",
}

// NewTransactionID is a random transaction id (letters and digits).
func NewTransactionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "T" + hex.EncodeToString(b[:])
}

// Parts are the body parts in the order they are sent: SMIL first, then the text, then
// the attachments, with names, Content-IDs and Content-Locations filled in.
func (req *SendReq) Parts() []Part {
	var text *Part
	if strings.TrimSpace(req.Text) != "" {
		text = &Part{
			ContentType: MediaText, Charset: charsetUTF8, Name: "text_0.txt",
			ContentID: "<text_0>", ContentLocation: "text_0.txt", Data: []byte(req.Text),
		}
	}
	used := map[string]bool{"smil.xml": true, "text_0.txt": true}
	var media []Part
	for i, a := range req.Attachments {
		ct := lowerASCII(strings.TrimSpace(a.ContentType))
		name := sendName(a.Name, ct, i+1, used)
		used[name] = true
		base := strings.TrimSuffix(name, path.Ext(name))
		media = append(media, Part{
			ContentType: ct, Name: name, ContentID: "<" + base + ">", ContentLocation: name, Data: a.Data,
		})
	}
	parts := []Part{{
		ContentType: MediaSMIL, Charset: charsetUTF8, Name: "smil.xml", ContentID: "<smil>",
		ContentLocation: "smil.xml", Data: []byte(smil(text, media)),
	}}
	if text != nil {
		parts = append(parts, *text)
	}
	return append(parts, media...)
}

// sendName is an attachment's name as sent: printable ASCII without separators, with
// the type's extension; otherwise attachment<n> with it. Unique within the message.
func sendName(name, contentType string, n int, used map[string]bool) string {
	ext := AllowedMedia[contentType]
	if ext == "" {
		ext = ".bin"
	}
	clean := strings.Map(func(r rune) rune {
		switch {
		case r > 0x7E || r < 0x21, r == '/', r == '\\', r == '"', r == '<', r == '>', r == '&', r == '\'':
			return -1
		}
		return r
	}, path.Base(strings.ReplaceAll(name, "\\", "/")))
	base := strings.Trim(strings.TrimSuffix(clean, path.Ext(clean)), ".")
	switch {
	case base == "" || len(clean) > 60:
		clean = ""
	case strings.EqualFold(path.Ext(clean), ext) || (ext == ".jpg" && strings.EqualFold(path.Ext(clean), ".jpeg")):
		clean = base + strings.ToLower(path.Ext(clean))
	default:
		clean = base + ext
	}
	if clean == "" || used[clean] {
		prefix := "attachment"
		if strings.HasPrefix(contentType, "image/") {
			prefix = "image"
		}
		for i := n; ; i++ {
			clean = prefix + strconv.Itoa(i) + ext
			if !used[clean] {
				break
			}
		}
	}
	return clean
}

// ComposeSendReq encodes an m-send-req: From as the insert-address token, To per
// recipient, the subject in UTF-8 when given, multipart.related with SMIL first.
// The caller checks the size against the carrier's limit.
func ComposeSendReq(req *SendReq) ([]byte, error) {
	if len(req.To) == 0 {
		return nil, ErrNoRecipients
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Attachments) == 0 && strings.TrimSpace(req.Subject) == "" {
		return nil, ErrEmpty
	}
	if req.TransactionID == "" {
		req.TransactionID = NewTransactionID()
	}
	w := &writer{}
	w.octet(fieldMessageType)
	w.octet(TypeSendReq)
	w.octet(fieldTransactionID)
	w.text(req.TransactionID)
	w.octet(fieldMMSVersion)
	w.octet(version12)
	if !req.Date.IsZero() {
		w.octet(fieldDate)
		w.longInteger(uint64(req.Date.Unix()))
	}
	w.octet(fieldFrom)
	w.octet(1)
	w.octet(tokenInsertAddress)
	for _, to := range req.To {
		w.octet(fieldTo)
		w.encodedString(EncodeAddress(to), charsetUTF8)
	}
	if subject := strings.TrimSpace(req.Subject); subject != "" {
		w.octet(fieldSubject)
		w.encodedString(subject, charsetUTF8)
	}
	w.octet(fieldMessageClass)
	w.octet(classPersonal)
	w.octet(fieldExpiry)
	w.withLength(func(v *writer) {
		v.octet(tokenRelative)
		v.longInteger(sendExpirySeconds)
	})
	w.octet(fieldPriority)
	w.octet(priorityNormal)
	w.octet(fieldDeliveryReport)
	w.octet(no)
	w.octet(fieldReadReport)
	w.octet(no)
	writeBody(w, req.Parts())
	return w.buf, nil
}

// writeBody writes Content-Type (multipart.related, start <smil>, type
// application/smil) as the last header, then the parts.
func writeBody(w *writer, parts []Part) {
	w.octet(fieldContentType)
	w.withLength(func(v *writer) {
		v.shortInteger(mediaCode(MediaRelated))
		if len(parts) > 0 {
			v.octet(paramStartDep)
			v.text(parts[0].ContentID)
			v.octet(paramTypeMR)
			v.text(parts[0].ContentType)
		}
	})
	w.uintvar(uint64(len(parts)))
	for _, part := range parts {
		headers := &writer{}
		headers.withLength(func(v *writer) {
			if code := mediaCode(part.ContentType); code >= 0 {
				v.shortInteger(code)
			} else {
				v.text(part.ContentType)
			}
			name := part.Name
			if name == "" {
				name = part.ContentLocation
			}
			v.octet(paramNameDep)
			v.text(name)
			if part.Charset != 0 {
				v.octet(paramCharset)
				v.integer(uint64(part.Charset))
			}
		})
		if part.ContentID != "" {
			headers.octet(partContentID)
			headers.quoted(part.ContentID)
		}
		if part.ContentLocation != "" {
			headers.octet(partContentLocation)
			headers.text(part.ContentLocation)
		}
		w.uintvar(uint64(len(headers.buf)))
		w.uintvar(uint64(len(part.Data)))
		w.bytes(headers.buf)
		w.bytes(part.Data)
	}
}

// CleanName makes a received part's name safe to show and save: no path, no control
// characters, at most 100 bytes.
func CleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if strings.Trim(name, ".") == "" {
		return ""
	}
	for len(name) > 100 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}
