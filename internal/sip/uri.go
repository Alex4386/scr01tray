package sip

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"sort"
	"strconv"
	"strings"
)

// URI is a sip:, sips: or tel: URI.
type URI struct {
	Scheme string
	User   string
	Host   string
	Port   int
	Params map[string]string
}

// ParseURI reads a URI; headers (after ?) are dropped, a password is refused.
func ParseURI(s string) (URI, error) {
	s = strings.TrimSpace(s)
	scheme, rest, ok := strings.Cut(s, ":")
	scheme = strings.ToLower(scheme)
	if !ok || rest == "" {
		return URI{}, ErrMalformed
	}
	u := URI{Scheme: scheme, Params: map[string]string{}}
	rest, _, _ = strings.Cut(rest, "?")
	if scheme == "sip" || scheme == "sips" {
		// The user part may hold ;user-params: split at @ first.
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			user := rest[:at]
			if strings.Contains(user, ":") || user == "" {
				return URI{}, ErrMalformed
			}
			u.User, rest = unescape(user), rest[at+1:]
		}
	}
	main, params, _ := strings.Cut(rest, ";")
	if params != "" {
		if err := parseParams(params, u.Params); err != nil {
			return URI{}, err
		}
	}
	switch scheme {
	case "tel":
		u.User = main
		if u.User == "" {
			return URI{}, ErrMalformed
		}
		return u, nil
	case "sip", "sips":
	default:
		return URI{}, ErrMalformed
	}
	hostport := main
	host, port, err := splitHostPort(hostport)
	if err != nil {
		return URI{}, err
	}
	u.Host, u.Port = host, port
	return u, nil
}

// splitHostPort splits host[:port], [v6][:port] included.
func splitHostPort(hostport string) (string, int, error) {
	if hostport == "" {
		return "", 0, ErrMalformed
	}
	if strings.HasPrefix(hostport, "[") {
		end := strings.IndexByte(hostport, ']')
		if end < 0 {
			return "", 0, ErrMalformed
		}
		host, rest := hostport[1:end], hostport[end+1:]
		if rest == "" {
			return host, 0, nil
		}
		port, err := strconv.Atoi(strings.TrimPrefix(rest, ":"))
		if err != nil || !strings.HasPrefix(rest, ":") || port <= 0 || port > 65535 {
			return "", 0, ErrMalformed
		}
		return host, port, nil
	}
	host, portText, ok := strings.Cut(hostport, ":")
	if !ok {
		return host, 0, nil
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 || host == "" {
		return "", 0, ErrMalformed
	}
	return host, port, nil
}

func unescape(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// String is the URI back, params in a stable order.
func (u URI) String() string {
	var b strings.Builder
	b.WriteString(u.Scheme)
	b.WriteByte(':')
	if u.Scheme == "tel" {
		b.WriteString(u.User)
	} else {
		if u.User != "" {
			b.WriteString(escapeUser(u.User))
			b.WriteByte('@')
		}
		if strings.Contains(u.Host, ":") {
			b.WriteString("[" + u.Host + "]")
		} else {
			b.WriteString(u.Host)
		}
		if u.Port != 0 {
			b.WriteString(":" + strconv.Itoa(u.Port))
		}
	}
	writeParams(&b, u.Params)
	return b.String()
}

func escapeUser(user string) string {
	var b strings.Builder
	for i := 0; i < len(user); i++ {
		c := user[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("-_.!~*'()&=+$,;?/", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}

func writeParams(b *strings.Builder, params map[string]string) {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(";" + k)
		if v := params[k]; v != "" {
			b.WriteString("=" + v)
		}
	}
}

// parseParams reads ;-separated name[=value] pairs into params, names lower-cased.
func parseParams(s string, params map[string]string) error {
	for _, part := range splitOutsideQuotes(s, ';') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if len(params) >= maxParams {
			return ErrMalformed
		}
		name, value, _ := strings.Cut(part, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		if !token(name) {
			return ErrMalformed
		}
		params[name] = strings.TrimSpace(value)
	}
	return nil
}

func splitOutsideQuotes(s string, sep byte) []string {
	var parts []string
	quoted, start := false, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && quoted:
			i++
		case s[i] == '"':
			quoted = !quoted
		case s[i] == sep && !quoted:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// Address is a name-addr or addr-spec with its header params (From, To, Contact).
type Address struct {
	Display string
	URI     URI
	// Raw is the URI text as given.
	Raw    string
	Params map[string]string
	// Star is a Contact of "*".
	Star bool
}

// ParseAddress reads From, To, Contact and the like.
func ParseAddress(value string) (Address, error) {
	value = strings.TrimSpace(value)
	a := Address{Params: map[string]string{}}
	if value == "*" {
		a.Star = true
		return a, nil
	}
	var rest string
	if lt := strings.IndexByte(value, '<'); lt >= 0 {
		gt := strings.IndexByte(value[lt:], '>')
		if gt < 0 {
			return Address{}, ErrMalformed
		}
		a.Display = strings.Trim(strings.TrimSpace(value[:lt]), `"`)
		a.Raw = value[lt+1 : lt+gt]
		rest = value[lt+gt+1:]
	} else {
		raw, params, _ := strings.Cut(value, ";")
		a.Raw, rest = raw, ";"+params
	}
	u, err := ParseURI(a.Raw)
	if err != nil {
		return Address{}, err
	}
	a.URI = u
	if err := parseParams(strings.TrimPrefix(strings.TrimSpace(rest), ";"), a.Params); err != nil {
		return Address{}, err
	}
	return a, nil
}

// String is the address as a name-addr.
func (a Address) String() string {
	if a.Star {
		return "*"
	}
	var b strings.Builder
	if a.Display != "" {
		b.WriteString(`"` + strings.NewReplacer(`"`, "", `\`, "").Replace(a.Display) + `" `)
	}
	raw := a.Raw
	if raw == "" {
		raw = a.URI.String()
	}
	b.WriteString("<" + raw + ">")
	writeParams(&b, a.Params)
	return b.String()
}

// Via is one Via header.
type Via struct {
	Transport string
	Host      string
	Port      int
	Params    map[string]string
}

// ParseVia reads one Via value.
func ParseVia(value string) (Via, error) {
	proto, rest, ok := strings.Cut(strings.TrimSpace(value), " ")
	if !ok {
		return Via{}, ErrMalformed
	}
	parts := strings.Split(proto, "/")
	if len(parts) != 3 || !strings.EqualFold(parts[0], "SIP") || parts[1] != "2.0" {
		return Via{}, ErrMalformed
	}
	v := Via{Transport: strings.ToUpper(parts[2]), Params: map[string]string{}}
	sentBy, params, _ := strings.Cut(strings.TrimSpace(rest), ";")
	host, port, err := splitHostPort(strings.TrimSpace(sentBy))
	if err != nil {
		return Via{}, err
	}
	v.Host, v.Port = host, port
	if err := parseParams(params, v.Params); err != nil {
		return Via{}, err
	}
	return v, nil
}

// Branch is the Via's branch.
func (v Via) Branch() string { return v.Params["branch"] }

// NewBranch is a fresh RFC 3261 branch.
func NewBranch() string { return "z9hG4bK" + RandomToken(12) }

// NewTag is a fresh From/To tag.
func NewTag() string { return RandomToken(8) }

// NewCallID is a fresh Call-ID.
func NewCallID() string { return RandomToken(16) }

// RandomToken is n random bytes in hex.
func RandomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HostPort is host:port with v6 bracketed.
func HostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}
