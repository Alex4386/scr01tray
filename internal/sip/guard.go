package sip

import (
	"container/list"
	"sync"
	"time"
)

// Guard limits, per source (Source.Key) and in all.
const (
	// GuardFreeTries failed sign-ins from a source before it waits.
	GuardFreeTries = 5
	guardFirstWait = time.Minute
	guardMaxWait   = 15 * time.Minute
	guardForget    = time.Hour
	// guardCeiling failures from every source together in guardWindow hold everyone.
	guardCeiling = 30
	guardWindow  = 10 * time.Minute
	// GuardRate is how many messages a second a source may send.
	GuardRate = 50
	// guardMaxSources sources are remembered; past it the least recently seen one
	// that is not held back goes.
	guardMaxSources = 4096
)

// Guard counts failed sign-ins and the request rate per source. While a source is
// held back, everything from it is dropped without an answer.
type Guard struct {
	mu      sync.Mutex
	now     func() time.Time
	sources map[string]*guardSource
	// order: the sources, most recently seen first.
	order    list.List
	failures []time.Time
	hour     []time.Time
}

type guardSource struct {
	key      string
	elem     *list.Element
	failures int
	last     time.Time
	until    time.Time
	second   time.Time
	count    int
}

func NewGuard() *Guard { return &Guard{now: time.Now, sources: map[string]*guardSource{}} }

// SetClock is for tests.
func (g *Guard) SetClock(now func() time.Time) { g.now = now }

func (g *Guard) source(key string, now time.Time) *guardSource {
	if s := g.sources[key]; s != nil {
		g.order.MoveToFront(s.elem)
		return s
	}
	if len(g.sources) >= guardMaxSources {
		g.evictLocked(now)
	}
	s := &guardSource{key: key}
	s.elem = g.order.PushFront(s)
	g.sources[key] = s
	return s
}

// evictLocked drops the least recently seen source, preferring one not held back
// (a few looked at from the back, never the whole map).
func (g *Guard) evictLocked(now time.Time) {
	victim := g.order.Back()
	for e, n := victim, 0; e != nil && n < 64; e, n = e.Prev(), n+1 {
		if !now.Before(e.Value.(*guardSource).until) {
			victim = e
			break
		}
	}
	if victim != nil {
		g.order.Remove(victim)
		delete(g.sources, victim.Value.(*guardSource).key)
	}
}

// Admit says whether a message from the source is taken: not held back, under the
// rate.
func (g *Guard) Admit(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := g.source(key, now)
	if now.Before(s.until) || g.heldLocked(now) {
		return false
	}
	if now.Sub(s.second) >= time.Second {
		s.second, s.count = now, 0
	}
	s.count++
	if s.count == 1 {
		s.last = maxTime(s.last, now)
	}
	return s.count <= GuardRate
}

func (g *Guard) heldLocked(now time.Time) bool {
	cut := 0
	for cut < len(g.failures) && now.Sub(g.failures[cut]) >= guardWindow {
		cut++
	}
	g.failures = g.failures[cut:]
	return len(g.failures) >= guardCeiling
}

// Fail counts a failed sign-in.
func (g *Guard) Fail(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	s := g.source(key, now)
	if now.Sub(s.last) > guardForget {
		s.failures = 0
	}
	s.failures++
	s.last = now
	if s.failures >= GuardFreeTries {
		wait := guardFirstWait << min(s.failures-GuardFreeTries, 10)
		s.until = now.Add(min(wait, guardMaxWait))
	}
	g.failures = append(g.failures, now)
	g.hour = append(g.hour, now)
}

// Succeed forgets a source's failures.
func (g *Guard) Succeed(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := g.sources[key]; s != nil {
		s.failures, s.until = 0, time.Time{}
	}
}

// FailuresLastHour is every source's failures in the last hour.
func (g *Guard) FailuresLastHour() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	cut := 0
	for cut < len(g.hour) && now.Sub(g.hour[cut]) >= time.Hour {
		cut++
	}
	g.hour = g.hour[cut:]
	return len(g.hour)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
