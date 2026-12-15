package sip

import (
	"strings"
	"sync"
	"time"
)

// EmergencyWarning goes with the 380 for an emergency number.
const EmergencyWarning = `399 scr01 "Use a phone for emergency calls"`

// Dial is what the dial policy decided for an INVITE's target.
type Dial struct {
	// Number is what Android dials (only digits, + not kept), set when Code is 0.
	Number string
	// Code is the SIP status refusing it, 0 to go ahead.
	Code    int
	Warning string
}

// emergency are short numbers that reach emergency or public safety services, in
// Korea and the common international ones. They are refused with 380 whatever
// Android would do with them.
var emergency = map[string]bool{
	"112": true, "119": true, "110": true, "111": true, "113": true, "117": true, "118": true,
	"122": true, "125": true, "127": true, "182": true,
	"911": true, "999": true, "000": true, "08": true,
}

// premium are domestic prefixes refused always, checked on the national number
// (after +82 became 0):
//   - 060: information service (premium-rate) numbers in the Korean numbering plan
//     (Ministry of Science and ICT, 전기통신번호관리세칙, 정보제공서비스 060-xxx-xxxx).
//
// The other charged ARS block, 700-xxxx, never passes: a domestic number must start
// with 0[1-9] or be an 8-digit 15xx-19xx number. Not checked against the current
// edition of the rules online.
var premium = []string{"060"}

// Policy decides whether an INVITE's target may be dialled. It is an allowlist: a
// national or international number of digits, nothing else (no * or #: through
// Android's call intent they are MMI codes, e.g. **21*number# forwards every call).
type Policy struct {
	AllowInternational bool
}

// separators are what people put in numbers.
var separators = strings.NewReplacer("-", "", ".", "", " ", "", "(", "", ")", "")

// Target is the number in a Request-URI: a tel: URI's number or a sip: URI's user
// part, user parameters dropped.
func Target(requestURI string) (string, bool) {
	u, err := ParseURI(requestURI)
	if err != nil {
		return "", false
	}
	user, _, _ := strings.Cut(u.User, ";")
	return user, user != ""
}

// Check runs the policy on the number part of a Request-URI.
func (p Policy) Check(user string) Dial {
	n := separators.Replace(unescape(user))
	if emergency[n] || emergency[strings.TrimPrefix(n, "+82")] {
		return Dial{Code: 380, Warning: EmergencyWarning}
	}
	if !dialable(n) {
		return Dial{Code: 484}
	}
	international := false
	switch {
	case strings.HasPrefix(n, "+82"):
		n = "0" + strings.TrimPrefix(strings.TrimPrefix(n, "+82"), "0")
	case strings.HasPrefix(n, "+"):
		international = true
	case strings.HasPrefix(n, "00"):
		international = true
	}
	if international {
		if !p.AllowInternational {
			return Dial{Code: 403, Warning: `399 scr01 "International calls are off"`}
		}
		return Dial{Number: n}
	}
	for _, prefix := range premium {
		if strings.HasPrefix(n, prefix) {
			return Dial{Code: 403, Warning: `399 scr01 "Premium-rate numbers are refused"`}
		}
	}
	switch {
	case len(n) >= 9 && n[0] == '0' && n[1] >= '1' && n[1] <= '9':
	case len(n) == 8 && n[0] == '1' && n[1] >= '5' && n[1] <= '9':
	default:
		return Dial{Code: 484}
	}
	return Dial{Number: n}
}

// dialable: an optional + and 8 to 15 digits.
func dialable(n string) bool {
	digits := strings.TrimPrefix(n, "+")
	if len(digits) < 8 || len(digits) > 15 {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// Window counts events in the last hour.
type Window struct {
	mu     sync.Mutex
	events []time.Time
	now    func() time.Time
}

// NewWindow counts over the last hour.
func NewWindow() *Window { return &Window{now: time.Now} }

// SetClock is for tests.
func (w *Window) SetClock(now func() time.Time) { w.now = now }

func (w *Window) pruneLocked() time.Time {
	now := w.now()
	cut := 0
	for cut < len(w.events) && now.Sub(w.events[cut]) >= time.Hour {
		cut++
	}
	w.events = w.events[cut:]
	return now
}

// Count is how many in the last hour.
func (w *Window) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked()
	return len(w.events)
}

// Take adds one unless limit are already in the window.
func (w *Window) Take(limit int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.pruneLocked()
	if len(w.events) >= limit {
		return false
	}
	w.events = append(w.events, now)
	return true
}

// Add adds one.
func (w *Window) Add() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, w.pruneLocked())
}
