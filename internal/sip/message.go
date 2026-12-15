// Package sip is the companion's SIP logic with no I/O of its own: messages (RFC 3261),
// URIs, digest authentication (RFC 7616), the registrar's bindings, SDP offer/answer
// (RFC 3264, RFC 4867 for AMR-WB), the dial policy, the call state machine and what
// the IMS leg's SDP said. The companion package runs it over its sockets.
//
// Nothing here logs. Callers never log numbers, URIs, user names, Call-IDs, nonces or
// addresses.
package sip

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Size limits for what comes from the network.
const (
	// MaxUDPMessage is the largest datagram taken: anything bigger is dropped.
	MaxUDPMessage = 16 << 10
	// MaxTCPMessage is the largest message on a stream.
	MaxTCPMessage = 64 << 10
	maxHeaders    = 96
	maxLine       = 4096
	maxParams     = 32
)

var (
	ErrMalformed = errors.New("sip: malformed message")
	ErrTooLarge  = errors.New("sip: message too large")
	// ErrUnsafe: a value we were about to send holds a CR, LF or NUL.
	ErrUnsafe = errors.New("sip: unsafe header value")
)

// Header is one header line, its name canonical.
type Header struct {
	Name  string
	Value string
}

// Message is a request (Method set) or a response (StatusCode set).
type Message struct {
	Method     string
	RequestURI string
	StatusCode int
	Reason     string
	Headers    []Header
	Body       []byte
}

// IsRequest reports a request.
func (m *Message) IsRequest() bool { return m.Method != "" }

// compact are the compact header forms (RFC 3261 section 7.3.3 and others).
var compact = map[string]string{
	"i": "Call-ID", "m": "Contact", "e": "Content-Encoding", "l": "Content-Length",
	"c": "Content-Type", "f": "From", "s": "Subject", "k": "Supported", "t": "To",
	"v": "Via", "o": "Event", "u": "Allow-Events", "r": "Refer-To", "b": "Referred-By",
	"x": "Session-Expires", "y": "Identity", "j": "Reject-Contact", "a": "Accept-Contact",
	"d": "Request-Disposition",
}

// canonical are the names whose usual spelling is not plain title case.
var canonical = map[string]string{
	"call-id": "Call-ID", "cseq": "CSeq", "www-authenticate": "WWW-Authenticate",
	"p-asserted-identity": "P-Asserted-Identity", "mime-version": "MIME-Version",
	"rack": "RAck", "rseq": "RSeq",
}

// CanonicalName is a header name in its usual spelling; compact forms are expanded.
func CanonicalName(name string) string {
	if long, ok := compact[strings.ToLower(name)]; ok && len(name) == 1 {
		return long
	}
	lower := strings.ToLower(name)
	if c, ok := canonical[lower]; ok {
		return c
	}
	b := []byte(lower)
	upper := true
	for i, c := range b {
		if upper && c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
		upper = c == '-'
	}
	return string(b)
}

// multi are headers whose comma-separated values are separate entries.
var multi = map[string]bool{
	"Via": true, "Contact": true, "Route": true, "Record-Route": true,
}

// Parse reads one message. data must be the whole message (a datagram, or a stream
// message framed by its Content-Length).
func Parse(data []byte) (*Message, error) {
	if len(data) > MaxTCPMessage {
		return nil, ErrTooLarge
	}
	head, body, found := bytes.Cut(data, []byte("\r\n\r\n"))
	if !found {
		head, body, found = bytes.Cut(data, []byte("\n\n"))
		if !found {
			return nil, ErrMalformed
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	if len(lines) == 0 || len(lines[0]) > maxLine {
		return nil, ErrMalformed
	}
	m := &Message{}
	if err := m.parseStart(lines[0]); err != nil {
		return nil, err
	}
	var unfolded []string
	for _, line := range lines[1:] {
		if len(line) > maxLine {
			return nil, ErrMalformed
		}
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(unfolded) == 0 {
				return nil, ErrMalformed
			}
			last := unfolded[len(unfolded)-1] + " " + strings.TrimSpace(line)
			if len(last) > maxLine {
				return nil, ErrMalformed
			}
			unfolded[len(unfolded)-1] = last
			continue
		}
		unfolded = append(unfolded, line)
	}
	for _, line := range unfolded {
		name, value, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || !token(name) {
			return nil, ErrMalformed
		}
		name = CanonicalName(name)
		value = strings.TrimSpace(value)
		if strings.ContainsRune(value, 0) {
			return nil, ErrMalformed
		}
		if multi[name] {
			for _, part := range SplitList(value) {
				m.Headers = append(m.Headers, Header{name, part})
			}
		} else {
			m.Headers = append(m.Headers, Header{name, value})
		}
		if len(m.Headers) > maxHeaders {
			return nil, ErrMalformed
		}
	}
	if cl := m.Get("Content-Length"); cl != "" {
		n, err := strconv.Atoi(cl)
		if err != nil || n < 0 || n > len(body) {
			return nil, ErrMalformed
		}
		body = body[:n]
	}
	m.Body = append([]byte(nil), body...)
	if err := m.checkRequired(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Message) parseStart(line string) error {
	line = strings.TrimSpace(line)
	if rest, ok := strings.CutPrefix(line, "SIP/2.0 "); ok {
		code, reason, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(code)
		if err != nil || len(code) != 3 || n < 100 || n > 699 {
			return ErrMalformed
		}
		m.StatusCode, m.Reason = n, reason
		return nil
	}
	parts := strings.Split(line, " ")
	if len(parts) != 3 || parts[2] != "SIP/2.0" || !token(parts[0]) || parts[1] == "" {
		return ErrMalformed
	}
	m.Method, m.RequestURI = parts[0], parts[1]
	return nil
}

func (m *Message) checkRequired() error {
	if m.Get("Via") == "" || m.Get("From") == "" || m.Get("To") == "" || m.Get("Call-ID") == "" {
		return ErrMalformed
	}
	_, method, err := m.CSeq()
	if err != nil {
		return err
	}
	if m.IsRequest() && method != m.Method {
		return ErrMalformed
	}
	if mf := m.Get("Max-Forwards"); mf != "" {
		if n, err := strconv.Atoi(mf); err != nil || n < 0 || n > 255 {
			return ErrMalformed
		}
	}
	return nil
}

// token: RFC 3261's token characters.
func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("-.!%*_+`'~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// SplitList splits a header value at commas outside quotes and angle brackets.
func SplitList(value string) []string {
	var parts []string
	depth, quoted, start := 0, false, 0
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '<':
			depth++
		case c == '>':
			if depth > 0 {
				depth--
			}
		case c == ',' && depth == 0:
			if part := strings.TrimSpace(value[start:i]); part != "" {
				parts = append(parts, part)
			}
			start = i + 1
		}
	}
	if part := strings.TrimSpace(value[start:]); part != "" {
		parts = append(parts, part)
	}
	return parts
}

// Get is a header's first value; "" when absent.
func (m *Message) Get(name string) string {
	name = CanonicalName(name)
	for _, h := range m.Headers {
		if h.Name == name {
			return h.Value
		}
	}
	return ""
}

// Values are all of a header's values, in order.
func (m *Message) Values(name string) []string {
	name = CanonicalName(name)
	var values []string
	for _, h := range m.Headers {
		if h.Name == name {
			values = append(values, h.Value)
		}
	}
	return values
}

// Set replaces a header's values with one.
func (m *Message) Set(name, value string) {
	m.Del(name)
	m.Add(name, value)
}

// Add appends a header.
func (m *Message) Add(name, value string) {
	m.Headers = append(m.Headers, Header{CanonicalName(name), value})
}

// Del removes a header.
func (m *Message) Del(name string) {
	name = CanonicalName(name)
	kept := m.Headers[:0]
	for _, h := range m.Headers {
		if h.Name != name {
			kept = append(kept, h)
		}
	}
	m.Headers = kept
}

// CSeq is the CSeq header's number and method.
func (m *Message) CSeq() (uint32, string, error) {
	num, method, ok := strings.Cut(strings.TrimSpace(m.Get("CSeq")), " ")
	n, err := strconv.ParseUint(num, 10, 32)
	method = strings.TrimSpace(method)
	if !ok || err != nil || !token(method) {
		return 0, "", ErrMalformed
	}
	return uint32(n), method, nil
}

// CallID is the Call-ID.
func (m *Message) CallID() string { return m.Get("Call-ID") }

// FromTag and ToTag are the tags of From and To.
func (m *Message) FromTag() string { return headerTag(m.Get("From")) }
func (m *Message) ToTag() string   { return headerTag(m.Get("To")) }

func headerTag(value string) string {
	a, err := ParseAddress(value)
	if err != nil {
		return ""
	}
	return a.Params["tag"]
}

// TopVia is the first Via.
func (m *Message) TopVia() (Via, error) { return ParseVia(m.Get("Via")) }

// Bytes is the message on the wire; Content-Length is set from the body.
func (m *Message) Bytes() []byte {
	var b bytes.Buffer
	if m.IsRequest() {
		fmt.Fprintf(&b, "%s %s SIP/2.0\r\n", m.Method, m.RequestURI)
	} else {
		fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", m.StatusCode, m.Reason)
	}
	for _, h := range m.Headers {
		if h.Name == "Content-Length" {
			continue
		}
		fmt.Fprintf(&b, "%s: %s\r\n", h.Name, h.Value)
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(m.Body))
	b.Write(m.Body)
	return b.Bytes()
}

// Validate refuses a message we built that could inject headers or lines: CR, LF or
// NUL in the start line or any header, or a header name that is not a token.
func (m *Message) Validate() error {
	unsafe := func(s string) bool { return strings.ContainsAny(s, "\r\n\x00") }
	if unsafe(m.Method) || unsafe(m.RequestURI) || unsafe(m.Reason) {
		return ErrUnsafe
	}
	if m.IsRequest() && (!token(m.Method) || m.RequestURI == "" || strings.Contains(m.RequestURI, " ")) {
		return ErrUnsafe
	}
	for _, h := range m.Headers {
		if !token(h.Name) || unsafe(h.Value) {
			return ErrUnsafe
		}
	}
	return nil
}

// Clone is a deep copy.
func (m *Message) Clone() *Message {
	c := *m
	c.Headers = append([]Header(nil), m.Headers...)
	c.Body = append([]byte(nil), m.Body...)
	return &c
}

// Reasons are the reason phrases we send.
var Reasons = map[int]string{
	100: "Trying", 180: "Ringing", 183: "Session Progress", 200: "OK", 202: "Accepted",
	380: "Alternative Service", 400: "Bad Request", 401: "Unauthorized", 403: "Forbidden",
	404: "Not Found", 405: "Method Not Allowed", 407: "Proxy Authentication Required",
	408: "Request Timeout", 415: "Unsupported Media Type", 420: "Bad Extension",
	423: "Interval Too Brief", 480: "Temporarily Unavailable",
	481: "Call/Transaction Does Not Exist", 482: "Loop Detected", 483: "Too Many Hops",
	484: "Address Incomplete", 486: "Busy Here", 487: "Request Terminated",
	488: "Not Acceptable Here", 491: "Request Pending", 500: "Server Internal Error",
	501: "Not Implemented", 503: "Service Unavailable", 504: "Server Time-out",
	603: "Decline",
}

// NewResponse is a response to request: Via, From, To, Call-ID and CSeq copied, and
// To's tag set to toTag when To has none (not for 100).
func NewResponse(request *Message, code int, toTag string) *Message {
	reason := Reasons[code]
	if reason == "" {
		reason = "Unknown"
	}
	r := &Message{StatusCode: code, Reason: reason}
	for _, v := range request.Values("Via") {
		r.Add("Via", v)
	}
	r.Add("From", request.Get("From"))
	to := request.Get("To")
	if code != 100 && toTag != "" && request.ToTag() == "" {
		to += ";tag=" + toTag
	}
	r.Add("To", to)
	r.Add("Call-ID", request.CallID())
	r.Add("CSeq", request.Get("CSeq"))
	if code == 100 {
		if ts := request.Get("Timestamp"); ts != "" {
			r.Add("Timestamp", ts)
		}
	}
	return r
}
