package mms

import (
	"strings"
	"time"
)

// Limits for what the network sends us.
const (
	MaxPDUBytes     = 8 << 20
	maxParts        = 32
	maxNesting      = 2
	maxAddresses    = 64
	maxHeaderFields = 256
)

// Message is a decoded PDU's headers and parts (m-retrieve-conf, m-send-conf, and the
// other types' headers).
type Message struct {
	Type           int
	TransactionID  string
	MessageID      string
	Version        int
	Date           int64 // seconds
	From           string
	To, Cc         []string
	Subject        string
	SubjectCharset int
	MessageClass   int
	Priority       int
	ResponseStatus int
	ResponseText   string
	RetrieveStatus int
	RetrieveText   string
	Status         int
	ContentType    ContentType
	Parts          []Part
}

// parseHeaders reads header fields until Content-Type (which it reads too) or the end.
// It returns with r at the body.
func parseHeaders(r *reader, now time.Time) (*Message, error) {
	m := &Message{}
	for fields := 0; !r.done(); fields++ {
		if fields > maxHeaderFields {
			return nil, ErrMalformed
		}
		field, err := r.byte()
		if err != nil {
			return nil, err
		}
		if field < 0x80 {
			// An application header: token text name (its first octet already read)
			// and a text value.
			r.pos--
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
			v, err := r.byte()
			if err != nil {
				return nil, err
			}
			m.Type = int(v)
		case fieldTransactionID:
			if m.TransactionID, err = r.text(); err != nil {
				return nil, err
			}
		case fieldMessageID:
			if m.MessageID, err = r.text(); err != nil {
				return nil, err
			}
		case fieldMMSVersion:
			v, err := r.shortInteger()
			if err != nil {
				return nil, err
			}
			m.Version = int(v)
		case fieldDate:
			v, err := r.longInteger()
			if err != nil {
				return nil, err
			}
			m.Date = int64(v)
		case fieldFrom:
			if m.From, err = r.from(); err != nil {
				return nil, err
			}
		case fieldTo, fieldCc, fieldBcc:
			address, err := r.encodedString()
			if err != nil {
				return nil, err
			}
			address = DecodeAddress(address)
			if address == "" || len(m.To)+len(m.Cc) >= maxAddresses {
				continue
			}
			if field == fieldTo {
				m.To = append(m.To, address)
			} else if field == fieldCc {
				m.Cc = append(m.Cc, address)
			}
		case fieldSubject:
			if m.Subject, m.SubjectCharset, err = r.encodedStringCharset(); err != nil {
				return nil, err
			}
		case fieldMessageClass:
			v, err := r.peek()
			if err != nil {
				return nil, err
			}
			if v >= 0x80 {
				r.pos++
				m.MessageClass = int(v)
			} else if _, err := r.text(); err != nil {
				return nil, err
			}
		case fieldPriority, fieldResponseStatus, fieldRetrieveStatus, fieldStatus:
			v, err := r.byte()
			if err != nil {
				return nil, err
			}
			switch field {
			case fieldPriority:
				m.Priority = int(v)
			case fieldResponseStatus:
				m.ResponseStatus = int(v)
			case fieldRetrieveStatus:
				m.RetrieveStatus = int(v)
			default:
				m.Status = int(v)
			}
		case fieldResponseText:
			if m.ResponseText, err = r.encodedString(); err != nil {
				return nil, err
			}
		case fieldRetrieveText:
			if m.RetrieveText, err = r.encodedString(); err != nil {
				return nil, err
			}
		case fieldContentType:
			if m.ContentType, err = r.contentType(); err != nil {
				return nil, err
			}
			return m, nil
		default:
			if err := r.skipValue(); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

// DecodeRetrieveConf reads an m-retrieve-conf (what a download brings): headers and the
// parts, flattened (nested multiparts at most 2 deep), at most 32 parts.
func DecodeRetrieveConf(pdu []byte) (*Message, error) {
	if len(pdu) > MaxPDUBytes {
		return nil, ErrMalformed
	}
	r := &reader{data: pdu}
	m, err := parseHeaders(r, time.Now())
	if err != nil {
		return nil, err
	}
	if m.Type != TypeRetrieveConf {
		return nil, ErrMalformed
	}
	if r.done() {
		return m, nil
	}
	if isMultipart(m.ContentType.Media) {
		if err := readMultipart(r, &m.Parts, 0); err != nil {
			return nil, err
		}
	} else {
		m.Parts = append(m.Parts, Part{
			ContentType: m.ContentType.Media, Charset: m.ContentType.Charset,
			Name: CleanName(m.ContentType.Name), Data: r.data[r.pos:],
		})
	}
	return m, nil
}

// readMultipart reads a WSP multipart body into parts.
func readMultipart(r *reader, parts *[]Part, depth int) error {
	count, err := r.uintvar()
	if err != nil {
		return err
	}
	if count > maxParts {
		return ErrMalformed
	}
	for i := uint64(0); i < count; i++ {
		headersLength, err := r.uintvar()
		if err != nil {
			return err
		}
		dataLength, err := r.uintvar()
		if err != nil {
			return err
		}
		if headersLength > uint64(r.left()) {
			return ErrTruncated
		}
		headers, _ := r.take(int(headersLength))
		if dataLength > uint64(r.left()) {
			return ErrTruncated
		}
		data, _ := r.take(int(dataLength))
		part, err := readPartHeaders(headers)
		if err != nil {
			return err
		}
		if isMultipart(part.ContentType) {
			if depth+1 >= maxNesting {
				continue
			}
			if err := readMultipart(&reader{data: data}, parts, depth+1); err != nil {
				return err
			}
			continue
		}
		if len(*parts) >= maxParts {
			return ErrMalformed
		}
		part.Data = data
		*parts = append(*parts, part)
	}
	return nil
}

func readPartHeaders(headers []byte) (Part, error) {
	h := &reader{data: headers}
	ct, err := h.contentType()
	if err != nil {
		return Part{}, err
	}
	part := Part{ContentType: ct.Media, Charset: ct.Charset, Name: ct.Name, Filename: ct.Filename}
	for !h.done() {
		field, err := h.peek()
		if err != nil {
			break
		}
		if field < 0x80 {
			// Application header: name and value texts.
			name, err := h.text()
			if err != nil {
				break
			}
			value, err := h.text()
			if err != nil {
				break
			}
			switch lowerASCII(name) {
			case "content-id":
				part.ContentID = value
			case "content-location":
				part.ContentLocation = value
			}
			continue
		}
		h.pos++
		switch field {
		case partContentID:
			if part.ContentID, err = h.text(); err != nil {
				return part, nil
			}
		case partContentLocation:
			if part.ContentLocation, err = h.encodedText(); err != nil {
				return part, nil
			}
		case partContentDisposition, partContentDispositionD:
			length, err := h.valueLength()
			if err != nil {
				return part, nil
			}
			body, _ := h.take(length)
			d := &reader{data: body}
			if b, err := d.peek(); err == nil {
				if b >= 0x80 {
					d.pos++
				} else if _, err := d.text(); err != nil {
					break
				}
				var dct ContentType
				d.parameters(&dct)
				if dct.Filename != "" {
					part.Filename = dct.Filename
				}
				if dct.Name != "" && part.Name == "" {
					part.Name = dct.Name
				}
			}
		default:
			if err := h.skipValue(); err != nil {
				return part, nil
			}
		}
	}
	part.ContentID = strings.TrimSpace(part.ContentID)
	part.Name = CleanName(part.Name)
	part.Filename = CleanName(part.Filename)
	part.ContentLocation = CleanName(part.ContentLocation)
	return part, nil
}

// DisplayName is the best name a received part has.
func (p *Part) DisplayName() string {
	for _, name := range []string{p.Filename, p.Name, p.ContentLocation} {
		if name != "" {
			return name
		}
	}
	return ""
}
