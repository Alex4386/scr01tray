//go:build client && companion && terminal

package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companion"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

type source struct{}

func (source) Status(context.Context) (*pb.AndroidStatus, error) { return &pb.AndroidStatus{}, nil }
func (source) Messages(context.Context, int) ([]*pb.SmsMessage, error) {
	return []*pb.SmsMessage{{Id: 7}}, nil
}

// A terminal through the same calls the Swift app makes.
func TestTerminalThroughCore(t *testing.T) {
	server, err := companion.Start(companion.Config{
		Source:    source{},
		DataDir:   t.TempDir(),
		Addresses: []string{"127.0.0.1:0"},
		VerifyPassword: func(_ context.Context, _, password string) error {
			if password != "admin" {
				return errors.New("wrong")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	// No pin yet: the first connection learns it.
	login := &pb.CompanionLogin{Address: server.Addresses()[0], Password: "admin"}

	caps := &pb.CallResult{}
	request, _ := proto.Marshal(&pb.CompanionCallRequest{Login: login})
	_ = proto.Unmarshal(Call("companion.capabilities", request), caps)
	answer := &pb.CompanionCapabilitiesResponse{}
	if err := proto.Unmarshal(caps.GetOk(), answer); err != nil || answer.Fingerprint != server.Fingerprint() {
		t.Fatalf("capabilities: %v %v", caps, err)
	}
	login.Fingerprint = answer.Fingerprint

	// A unary call first.
	request, _ = proto.Marshal(&pb.CompanionCallRequest{Login: login, Limit: 5})
	result := &pb.CallResult{}
	_ = proto.Unmarshal(Call("companion.messages", request), result)
	list := &pb.ListMessagesResponse{}
	if err := proto.Unmarshal(result.GetOk(), list); err != nil || len(list.Messages) != 1 {
		t.Fatalf("messages: %v %v", result, err)
	}

	request, _ = proto.Marshal(&pb.CompanionCallRequest{Login: login, Rows: 40, Columns: 120})
	events := make(chan *pb.StreamEvent, 100)
	id := Open("companion.terminal", request, func(data []byte) {
		event := &pb.StreamEvent{}
		_ = proto.Unmarshal(data, event)
		events <- event
	})
	defer Close(id)
	input, _ := proto.Marshal(&pb.OpenTerminalRequest{Input: &pb.OpenTerminalRequest_Data{Data: []byte("stty size; exit 0\n")}})
	if !Send(id, input) {
		t.Fatal("send refused")
	}

	var output strings.Builder
	timeout := time.After(10 * time.Second)
	for {
		select {
		case event := <-events:
			switch e := event.Event.(type) {
			case *pb.StreamEvent_Message:
				reply := &pb.OpenTerminalResponse{}
				_ = proto.Unmarshal(e.Message, reply)
				output.Write(reply.GetData())
			case *pb.StreamEvent_Error:
				t.Fatalf("error %s; output %q", e.Error, output.String())
			case *pb.StreamEvent_End:
				if !strings.Contains(output.String(), "40 120") {
					t.Errorf("output %q", output.String())
				}
				return
			}
		case <-timeout:
			t.Fatalf("timed out; output %q", output.String())
		}
	}
}

func TestUnknownStreamDeliversError(t *testing.T) {
	events := make(chan *pb.StreamEvent, 1)
	id := Open("nope", nil, func(data []byte) {
		event := &pb.StreamEvent{}
		_ = proto.Unmarshal(data, event)
		events <- event
	})
	defer Close(id)
	if event := <-events; event.GetError() == "" {
		t.Errorf("%v", event)
	}
}

// Concurrent first calls on a fresh login sign in once: one dial per address, and one
// SignIn in flight per connection (a second is refused by the companion's limiter).
func TestParallelFirstCallsSignInOnce(t *testing.T) {
	var verified atomic.Int32
	server, err := companion.Start(companion.Config{
		Source:    source{},
		DataDir:   t.TempDir(),
		Addresses: []string{"127.0.0.1:0"},
		VerifyPassword: func(_ context.Context, _, password string) error {
			verified.Add(1)
			time.Sleep(50 * time.Millisecond)
			if password != "admin" {
				return errors.New("wrong")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	login := &pb.CompanionLogin{Address: server.Addresses()[0], Fingerprint: server.Fingerprint(), Password: "admin"}
	request, _ := proto.Marshal(&pb.CompanionCallRequest{Login: login})

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result := &pb.CallResult{}
			_ = proto.Unmarshal(Call("companion.status", request), result)
			if result.GetError() != "" {
				t.Errorf("status: %s", result.GetError())
			}
		}()
	}
	wg.Wait()
	if n := verified.Load(); n != 1 {
		t.Errorf("%d sign-ins, want 1", n)
	}
}
