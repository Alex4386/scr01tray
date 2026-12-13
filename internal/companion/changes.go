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
}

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

// MessagesChanged says a message arrived.
func (s *Server) MessagesChanged() { s.changes.wake(&s.changes.message) }
