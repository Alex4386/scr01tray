//go:build companion

package companion

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Sign-in attempt limits, per source address: what slows down guessing the admin
// password, on the Wi‑Fi and (with "Allow remote connections") from anywhere.
const (
	// freeTries wrong passwords from one source before it has to wait.
	freeTries = 5
	// From the freeTries-th failure on: 1, 2, 4, 8, then 15 minutes per try.
	firstWait = time.Minute
	maxWait   = 15 * time.Minute
	// A source with no failure for this long is forgotten.
	forgetAfter = time.Hour
	// Every source outside the Wi‑Fi together: this many failures in remoteWindow
	// hold all of them back. The Wi‑Fi side is never held by it.
	remoteCeiling = 20
	remoteWindow  = 10 * time.Minute
	// Every Wi‑Fi source together, so that many addresses on the hotspot do not
	// each get their own tries: about one guess a minute over a day, as before
	// sources were counted apart. Remote failures do not count here, so guessing
	// from the internet cannot lock out the Wi‑Fi.
	lanCeiling = 10
	lanWindow  = 10 * time.Minute
	// What a second sign-in from a source waits while its first is checked.
	inFlightWait = 2 * time.Second
)

// Outcome is how one sign-in ended, for Limiter.End.
type Outcome int

const (
	OutcomeOK Outcome = iota
	OutcomeFailed
	// Neither: e.g. the companion could not check at all. Not counted.
	OutcomeNotCounted
)

// Limiter counts failed sign-ins per source. It outlives a server, so a restart
// (hotspot change, the remote switch) does not reset the counts.
type Limiter struct {
	mu       sync.Mutex
	now      func() time.Time
	sources  map[string]*attempts
	inFlight map[string]bool
	remote   []time.Time
	lan      []time.Time
}

type attempts struct {
	failures int
	last     time.Time
	until    time.Time
}

func NewLimiter() *Limiter {
	return &Limiter{now: time.Now, sources: map[string]*attempts{}, inFlight: map[string]bool{}}
}

// sourceKey groups addresses by who is behind them: an IPv4 address (v4-mapped too),
// an IPv6 /64 (one subscriber's whole prefix), or "unknown".
func sourceKey(addr net.Addr) string {
	ip := addrIP(addr)
	if ip == nil {
		return "unknown"
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// addrIP is the IP of a TCP address; nil when there is none.
func addrIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP
	case nil:
		return nil
	default:
		if host, _, err := net.SplitHostPort(a.String()); err == nil {
			return net.ParseIP(host)
		}
	}
	return nil
}

// Begin says whether a sign-in from addr may go ahead: nil (the source is then in
// flight until End), or RESOURCE_EXHAUSTED with a RetryInfo. lan says the client is
// on the SCR01's Wi‑Fi or USB side (wifiPeer), which the caller decides.
func (l *Limiter) Begin(addr net.Addr, lan bool) (key string, err error) {
	key = sourceKey(addr)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.prune(now)
	if l.inFlight[key] {
		return key, limited("a sign-in from this address is being checked", inFlightWait)
	}
	if a := l.sources[key]; a != nil && now.Before(a.until) {
		wait := a.until.Sub(now)
		log.Printf("sign-in held back: %s source, %d failures, %v", sourceKind(lan), a.failures, wait.Round(time.Second))
		return key, limited(fmt.Sprintf("too many sign-in attempts: try again in %s", minutes(wait)), wait)
	}
	shared, ceiling, window := l.remote, remoteCeiling, remoteWindow
	if lan {
		shared, ceiling, window = l.lan, lanCeiling, lanWindow
	}
	if len(shared) >= ceiling {
		wait := shared[0].Add(window).Sub(now)
		log.Printf("sign-in held back: all %s sources, %d failures in %v", sourceKind(lan), len(shared), window)
		return key, limited(fmt.Sprintf("too many sign-in attempts: try again in %s", minutes(wait)), wait)
	}
	l.inFlight[key] = true
	return key, nil
}

// End records how the sign-in Begin let through ended.
func (l *Limiter) End(key string, lan bool, outcome Outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.inFlight, key)
	now := l.now()
	switch outcome {
	case OutcomeOK:
		delete(l.sources, key)
	case OutcomeFailed:
		a := l.sources[key]
		if a == nil {
			a = &attempts{}
			l.sources[key] = a
		}
		a.failures++
		a.last = now
		if a.failures >= freeTries {
			a.until = now.Add(waitAfter(a.failures))
		}
		if lan {
			l.lan = append(l.lan, now)
		} else {
			l.remote = append(l.remote, now)
		}
	}
}

// waitAfter is how long a source waits after its n-th failure (n >= freeTries).
func waitAfter(failures int) time.Duration {
	wait := firstWait
	for i := freeTries; i < failures && wait < maxWait; i++ {
		wait *= 2
	}
	return min(wait, maxWait)
}

func (l *Limiter) prune(now time.Time) {
	for key, a := range l.sources {
		if now.Sub(a.last) > forgetAfter && !now.Before(a.until) {
			delete(l.sources, key)
		}
	}
	l.remote = recent(l.remote, now, remoteWindow)
	l.lan = recent(l.lan, now, lanWindow)
}

// recent keeps the times less than window before now.
func recent(times []time.Time, now time.Time, window time.Duration) []time.Time {
	kept := times[:0]
	for _, at := range times {
		if now.Sub(at) < window {
			kept = append(kept, at)
		}
	}
	return kept
}

func limited(message string, wait time.Duration) error {
	s, err := status.New(codes.ResourceExhausted, message).
		WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(wait)})
	if err != nil {
		return status.Error(codes.ResourceExhausted, message)
	}
	return s.Err()
}

func minutes(d time.Duration) string {
	if d = d.Round(time.Second); d < time.Minute {
		return fmt.Sprintf("%d s", max(1, int(d.Round(time.Second)/time.Second)))
	}
	return fmt.Sprintf("%d min", int((d+time.Minute-1)/time.Minute))
}

func sourceKind(lan bool) string {
	if lan {
		return "Wi‑Fi"
	}
	return "remote"
}
