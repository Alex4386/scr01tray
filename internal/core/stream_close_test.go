package core

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Test streams: test.flood delivers until it is closed; test.once delivers one message
// and waits for the end; test.input echoes what is sent.
func init() {
	streams["test.flood"] = func(ctx context.Context, _ []byte, s *Stream) error {
		for ctx.Err() == nil {
			s.Deliver(&pb.Empty{})
		}
		return nil
	}
	streams["test.once"] = func(ctx context.Context, _ []byte, s *Stream) error {
		s.Deliver(&pb.Empty{})
		<-ctx.Done()
		return nil
	}
	streams["test.twoDeliverers"] = func(ctx context.Context, _ []byte, s *Stream) error {
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					s.Deliver(&pb.Empty{})
				}
			}()
		}
		wg.Wait()
		return nil
	}
}

func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v", what, d)
	}
}

// The hang: a callback that closes its own stream (Swift's onTermination once did).
func TestCloseFromTheCallback(t *testing.T) {
	var calls atomic.Int32
	var reentrant atomic.Bool
	var id atomic.Int64
	returned := make(chan struct{})
	ready := make(chan struct{})
	within(t, 2*time.Second, "close from the callback", func() {
		id.Store(Open("test.flood", nil, func([]byte) {
			<-ready
			if calls.Add(1) == 1 {
				reentrant.Store(Close(id.Load()))
				close(returned)
			}
		}))
		close(ready)
		<-returned
	})
	if !reentrant.Load() {
		t.Error("reentrant false from the callback")
	}
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Errorf("%d callbacks, want 1", n)
	}
	if Send(id.Load(), []byte("x")) {
		t.Error("send after close")
	}
}

// From another goroutine: no callback runs once Close has returned.
func TestCloseStopsCallbacks(t *testing.T) {
	for range 200 {
		var calls atomic.Int64
		started := make(chan struct{})
		var once sync.Once
		id := Open("test.flood", nil, func([]byte) {
			calls.Add(1)
			once.Do(func() { close(started) })
		})
		<-started
		var reentrant bool
		within(t, 2*time.Second, "close", func() { reentrant = Close(id) })
		if reentrant {
			t.Fatal("reentrant from another goroutine")
		}
		after := calls.Load()
		time.Sleep(500 * time.Microsecond)
		if calls.Load() != after {
			t.Fatalf("callback after Close returned: %d then %d", after, calls.Load())
		}
	}
	// One longer look.
	var calls atomic.Int64
	id := Open("test.flood", nil, func([]byte) { calls.Add(1) })
	time.Sleep(5 * time.Millisecond)
	Close(id)
	after := calls.Load()
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != after {
		t.Errorf("callback after Close returned: %d then %d", after, calls.Load())
	}
}

// Send never waits for a callback.
func TestSendDuringASlowCallback(t *testing.T) {
	inside := make(chan struct{})
	release := make(chan struct{})
	id := Open("test.once", nil, func([]byte) {
		select {
		case <-inside:
		default:
			close(inside)
			<-release
		}
	})
	<-inside
	within(t, time.Second, "send", func() {
		if !Send(id, []byte("x")) {
			t.Error("send refused")
		}
	})
	close(release)
	within(t, 2*time.Second, "close", func() { Close(id) })
}

// Close waits for a callback in progress from another goroutine.
func TestCloseWaitsForTheCallback(t *testing.T) {
	inside := make(chan struct{})
	var finished atomic.Bool
	id := Open("test.once", nil, func([]byte) {
		close(inside)
		time.Sleep(50 * time.Millisecond)
		finished.Store(true)
	})
	<-inside
	Close(id)
	if !finished.Load() {
		t.Error("Close returned while the callback ran")
	}
}

// Two goroutines close the same id while a callback runs: neither returns before the
// callback does (the JNI wrapper frees the sink after Close returns).
func TestConcurrentClosesBothWait(t *testing.T) {
	for range 20 {
		inside := make(chan struct{})
		release := make(chan struct{})
		var finished atomic.Bool
		id := Open("test.once", nil, func([]byte) {
			close(inside)
			<-release
			finished.Store(true)
		})
		<-inside
		var wg sync.WaitGroup
		early := make(chan struct{}, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if Close(id) {
					t.Error("reentrant from another goroutine")
				}
				if !finished.Load() {
					early <- struct{}{}
				}
			}()
		}
		// Let both calls reach the wait.
		time.Sleep(5 * time.Millisecond)
		close(release)
		within(t, 2*time.Second, "both closes", wg.Wait)
		if len(early) > 0 {
			t.Fatal("a Close returned while the callback ran")
		}
		if Send(id, []byte("x")) {
			t.Fatal("send after close")
		}
	}
}

func TestCloseTwiceAndUnknown(t *testing.T) {
	id := Open("test.once", nil, func([]byte) {})
	if Close(id) {
		t.Error("reentrant")
	}
	if Close(id) {
		t.Error("second close reentrant")
	}
	if Close(-1) {
		t.Error("unknown id reentrant")
	}
	if Send(id, []byte("x")) {
		t.Error("send after close")
	}
}

// A second delivering goroutine that waits on the delivery lock while the callback
// closes the stream delivers nothing.
func TestCloseFromCallbackWithTwoDeliverers(t *testing.T) {
	for range 50 {
		var calls atomic.Int32
		var id atomic.Int64
		ready := make(chan struct{})
		closed := make(chan struct{})
		id.Store(Open("test.twoDeliverers", nil, func([]byte) {
			<-ready
			if calls.Add(1) == 1 {
				// Let the other goroutine queue up on the delivery lock.
				time.Sleep(time.Millisecond)
				if !Close(id.Load()) {
					t.Error("not reentrant")
				}
				close(closed)
			}
		}))
		close(ready)
		within(t, 2*time.Second, "close", func() { <-closed })
		time.Sleep(5 * time.Millisecond)
		if n := calls.Load(); n != 1 {
			t.Fatalf("%d callbacks, want 1", n)
		}
	}
}

func TestGoid(t *testing.T) {
	a := goid()
	if a <= 0 {
		t.Fatalf("goid %d", a)
	}
	if goid() != a {
		t.Error("goid changed on one goroutine")
	}
	other := make(chan int64)
	go func() { other <- goid() }()
	if b := <-other; b == a || b <= 0 {
		t.Errorf("other goroutine %d, this %d", b, a)
	}
}
