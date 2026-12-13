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
// goroutine of its own; once Close returns, it is not called again.
type Stream struct {
	cancel  context.CancelFunc
	input   chan []byte
	mu      sync.Mutex
	closed  bool
	deliver func([]byte)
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

// Close ends a stream. No callback runs after it returns. It must not be called from
// the stream's own callback.
func Close(id int64) {
	open.Lock()
	s := open.byID[id]
	delete(open.byID, id)
	open.Unlock()
	if s == nil {
		return
	}
	s.cancel()
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.input)
	}
	s.mu.Unlock()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.deliver(encoded)
	}
}
