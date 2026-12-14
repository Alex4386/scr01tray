package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type streamHandler func(ctx context.Context, request []byte, s *Stream) error

var streams = map[string]streamHandler{}

// Stream is one open stream. Its callback gets encoded StreamEvent messages, on a
// goroutine of its own, one at a time; once Close returns (from another goroutine), it
// is not called again.
//
// Two locks, so that neither Send nor Close ever waits on itself: mu guards closed and
// input and is never held during a callback, so Send never waits for a slow callback;
// deliverMu runs one callback at a time, and Close takes it only to wait for a callback
// in progress, never from inside one.
type Stream struct {
	cancel context.CancelFunc
	input  chan []byte

	mu     sync.Mutex
	closed bool

	// gone is set by Close; a delivery checks it under deliverMu.
	gone      atomic.Bool
	deliverMu sync.Mutex
	// deliverer is the goroutine inside the callback (goid), 0 when none: how Close
	// tells a call from the callback itself.
	deliverer atomic.Int64
	deliver   func([]byte)
}

var open struct {
	sync.Mutex
	byID map[int64]*Stream
}

var nextID atomic.Int64

// Open starts a stream and returns its id. An unknown method still opens one, which
// delivers the error, so a caller has one path for failures.
func Open(method string, request []byte, deliver func(event []byte)) int64 {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Stream{cancel: cancel, input: make(chan []byte, 64), deliver: deliver}
	id := nextID.Add(1)
	open.Lock()
	if open.byID == nil {
		open.byID = map[int64]*Stream{}
	}
	open.byID[id] = s
	open.Unlock()

	go func() {
		defer cancel()
		handler, ok := streams[method]
		var err error
		if !ok {
			err = errors.New("unknown stream " + method)
		} else {
			err = run(ctx, handler, request, s)
		}
		switch {
		case err == nil, errors.Is(err, io.EOF), ctx.Err() != nil, status.Code(err) == codes.Canceled:
			s.event(&pb.StreamEvent{Event: &pb.StreamEvent_End{End: true}})
		default:
			s.event(&pb.StreamEvent{Event: &pb.StreamEvent_Error{Error: err.Error()}})
		}
	}()
	return id
}

func run(ctx context.Context, handler streamHandler, request []byte, s *Stream) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("stream panicked: %v", recovered)
		}
	}()
	return handler(ctx, request, s)
}

// Send passes data to a stream that takes input. False when it is gone or full.
func Send(id int64, data []byte) bool {
	open.Lock()
	s := open.byID[id]
	open.Unlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.input <- data:
		return true
	default:
		return false
	}
}

// Close ends a stream. Safe from any goroutine and from the stream's own callback.
//
// From another goroutine it waits for a callback in progress, and none runs after it
// returns. That holds for every caller, also when two goroutines close the same id at
// once: the stream stays in the table until the wait is over, so a second Close finds
// it and waits too. From the callback it returns at once with reentrant true: that
// callback is the last, and the caller must not free what the callback uses until the
// callback returns. A callback must never wait for another thread that calls Close on
// the same stream: Close waits for the callback, so that is a deadlock by design.
//
// Closing an unknown or already closed id does nothing (reentrant false).
func Close(id int64) (reentrant bool) {
	open.Lock()
	s := open.byID[id]
	open.Unlock()
	if s == nil {
		return false
	}
	s.cancel()
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.input)
	}
	s.mu.Unlock()
	s.gone.Store(true)
	if me := goid(); me != 0 && s.deliverer.Load() == me {
		return true
	}
	// An empty critical section on purpose: it waits for a callback in progress, and
	// any later delivery sees gone.
	s.deliverMu.Lock()
	s.deliverMu.Unlock() //nolint:staticcheck // SA2001: the wait is the point
	open.Lock()
	if open.byID[id] == s {
		delete(open.byID, id)
	}
	open.Unlock()
	return false
}

// Deliver sends one of the method's messages.
func (s *Stream) Deliver(message proto.Message) {
	encoded, err := proto.Marshal(message)
	if err != nil {
		s.event(&pb.StreamEvent{Event: &pb.StreamEvent_Error{Error: err.Error()}})
		return
	}
	s.event(&pb.StreamEvent{Event: &pb.StreamEvent_Message{Message: encoded}})
}

// Input is what the client sent; it closes when the stream does.
func (s *Stream) Input() <-chan []byte { return s.input }

func (s *Stream) event(event *pb.StreamEvent) {
	encoded, _ := proto.Marshal(event)
	s.deliverMu.Lock()
	defer s.deliverMu.Unlock()
	if s.gone.Load() {
		return
	}
	s.deliverer.Store(goid())
	defer s.deliverer.Store(0)
	s.deliver(encoded)
}
