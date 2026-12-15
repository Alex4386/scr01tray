package sip

import (
	"github.com/Alex4386/scr01tray/internal/model"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Registrar limits.
const (
	MaxBindings    = 8
	MinExpires     = 60
	MaxExpires     = 3600
	DefaultExpires = 300
)

// Source is where a message came from and where it arrived: replies and requests
// to a binding go back the same way, never to an address a message names.
type Source struct {
	Transport string // "UDP" or "TCP"
	Local     netip.AddrPort
	Remote    netip.AddrPort
	// Conn identifies the TCP connection (0 for UDP).
	Conn uint64
}

// Key groups sources by who is behind them: an IPv4 address, or an IPv6 /64.
func (s Source) Key() string { return SourceKey(s.Remote.Addr()) }

// SourceKey is Source.Key for an address.
func SourceKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return "unknown"
	}
	return prefix.String()
}

// Binding is one registered contact.
type Binding struct {
	ID        string
	Contact   string // the Contact URI, only used as the Request-URI of our INVITEs
	Source    Source
	UserAgent string // shortened and masked for display
	Expires   time.Time
	Remote    bool
}

// Registrar keeps the bindings of the one account.
type Registrar struct {
	mu       sync.Mutex
	bindings map[string]*Binding // by contact URI
	now      func() time.Time
}

func NewRegistrar() *Registrar {
	return &Registrar{bindings: map[string]*Binding{}, now: time.Now}
}

// SetClock is for tests.
func (r *Registrar) SetClock(now func() time.Time) { r.now = now }

// RegisterResult is what a REGISTER did.
type RegisterResult struct {
	Code int
	// Contacts are the Contact values for the 200 (each with its expires).
	Contacts []string
	// MinExpires is set for a 423.
	MinExpires int
}

// Register applies a REGISTER that passed authentication. remote says the source
// is not on the Wi‑Fi side.
func (r *Registrar) Register(request *Message, source Source, remote bool) RegisterResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.pruneLocked(now)
	defaultExpires := DefaultExpires
	if e := request.Get("Expires"); e != "" {
		n, err := strconv.Atoi(e)
		if err != nil || n < 0 {
			return RegisterResult{Code: 400}
		}
		defaultExpires = n
	}
	contacts := request.Values("Contact")
	for _, c := range contacts {
		a, err := ParseAddress(c)
		if err != nil {
			return RegisterResult{Code: 400}
		}
		if a.Star {
			if len(contacts) != 1 || defaultExpires != 0 {
				return RegisterResult{Code: 400}
			}
			r.bindings = map[string]*Binding{}
			return RegisterResult{Code: 200}
		}
		expires := defaultExpires
		if e, ok := a.Params["expires"]; ok {
			n, err := strconv.Atoi(e)
			if err != nil || n < 0 {
				return RegisterResult{Code: 400}
			}
			expires = n
		}
		if a.URI.Scheme != "sip" && a.URI.Scheme != "sips" {
			return RegisterResult{Code: 400}
		}
		key := a.URI.String()
		if expires == 0 {
			delete(r.bindings, key)
			continue
		}
		if expires < MinExpires {
			return RegisterResult{Code: 423, MinExpires: MinExpires}
		}
		expires = min(expires, MaxExpires)
		b := r.bindings[key]
		if b == nil {
			if len(r.bindings) >= MaxBindings {
				r.dropOldestLocked()
			}
			b = &Binding{ID: RandomToken(8), Contact: key}
			r.bindings[key] = b
		}
		b.Source, b.Remote = source, remote
		b.UserAgent = ShortUserAgent(request.Get("User-Agent"))
		b.Expires = now.Add(time.Duration(expires) * time.Second)
	}
	return RegisterResult{Code: 200, Contacts: r.contactsLocked(now)}
}

func (r *Registrar) dropOldestLocked() {
	var oldest *Binding
	for _, b := range r.bindings {
		if oldest == nil || b.Expires.Before(oldest.Expires) {
			oldest = b
		}
	}
	if oldest != nil {
		delete(r.bindings, oldest.Contact)
	}
}

func (r *Registrar) contactsLocked(now time.Time) []string {
	var out []string
	for _, b := range r.sortedLocked() {
		out = append(out, "<"+b.Contact+">;expires="+strconv.Itoa(int(b.Expires.Sub(now).Seconds()+0.5)))
	}
	return out
}

func (r *Registrar) pruneLocked(now time.Time) {
	for key, b := range r.bindings {
		if !now.Before(b.Expires) {
			delete(r.bindings, key)
		}
	}
}

func (r *Registrar) sortedLocked() []*Binding {
	list := make([]*Binding, 0, len(r.bindings))
	for _, b := range r.bindings {
		list = append(list, b)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Contact < list[j].Contact })
	return list
}

// Bindings are the live bindings, copied.
func (r *Registrar) Bindings() []Binding {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now())
	var out []Binding
	for _, b := range r.sortedLocked() {
		out = append(out, *b)
	}
	return out
}

// Remove forgets a binding by id; false when none has it.
func (r *Registrar) Remove(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, b := range r.bindings {
		if b.ID == id {
			delete(r.bindings, key)
			return true
		}
	}
	return false
}

// DropConn forgets the bindings that came over a TCP connection that closed.
func (r *Registrar) DropConn(conn uint64) {
	if conn == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, b := range r.bindings {
		if b.Source.Conn == conn {
			delete(r.bindings, key)
		}
	}
}

// Clear forgets every binding.
func (r *Registrar) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bindings = map[string]*Binding{}
}

// IsRegistered reports whether a source has a live binding.
func (r *Registrar) IsRegistered(source Source) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now())
	for _, b := range r.bindings {
		if b.Source.Remote == source.Remote && b.Source.Transport == source.Transport {
			return true
		}
	}
	return false
}

// ShortUserAgent is the first 24 characters of a User-Agent with digit runs masked.
func ShortUserAgent(ua string) string {
	ua = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, ua)
	if len(ua) > 24 {
		ua = ua[:24]
	}
	return model.MaskDigits(ua)
}
