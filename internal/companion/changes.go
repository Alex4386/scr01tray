//go:build companion

package companion

import (
	"sync"
	"time"
)

// changes wakes the streams when Android says something changed (the app's
// listeners: signal, service, battery, SIM, a new SMS), so clients hear of it at once
// rather than at the next tick.
type changes struct {
	mu      sync.Mutex
	status  chan struct{}
	message chan struct{}
	// hinted are SMS rows the app said changed, newest last: a watcher reads them
	// by id on its next wake, besides the newest rows.
	hinted []int64
}

// maxHinted bounds the hinted ids kept.
const maxHinted = 64

func newChanges() *changes {
	return &changes{status: make(chan struct{}), message: make(chan struct{})}
}

// wake closes the channel the waiters hold and hands out a new one.
func (c *changes) wake(target *chan struct{}) {
	c.mu.Lock()
	close(*target)
	*target = make(chan struct{})
	c.mu.Unlock()
}

func (c *changes) statusChanged() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *changes) messagesChanged() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.message
}

// Android sends bursts (the signal moves several times a second): one read per
// settle, and never two closer than this.
const settle = 300 * time.Millisecond

// StatusChanged says the readings changed: streams read them again now.
func (s *Server) StatusChanged() { s.changes.wake(&s.changes.status) }

// MessagesChanged says a message arrived or changed; ids, when known, are its rows.
func (s *Server) MessagesChanged(ids ...int64) {
	s.changes.hint(ids)
	s.changes.wake(&s.changes.message)
}

// MessagingStateChanged says the default SMS app or the SMS role changed.
func (s *Server) MessagingStateChanged() {
	if m := s.config.Messaging; m != nil {
		m.Changed()
	}
	s.changes.wake(&s.changes.message)
}

func (c *changes) hint(ids []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		for i, seen := range c.hinted {
			if seen == id {
				c.hinted = append(c.hinted[:i], c.hinted[i+1:]...)
				break
			}
		}
		c.hinted = append(c.hinted, id)
	}
	if extra := len(c.hinted) - maxHinted; extra > 0 {
		c.hinted = append([]int64(nil), c.hinted[extra:]...)
	}
}

// hints are the ids hinted lately.
func (c *changes) hints() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.hinted...)
}
