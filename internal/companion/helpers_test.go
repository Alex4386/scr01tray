//go:build companion

package companion

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/mhs"
	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// wrongPassword is what the SCR01's page answers to a wrong password.
var wrongPassword = mhs.WrongPasswordError()

// rawConn talks to the server with its certificate pinned but no sign-in at all.
func rawConn(t *testing.T, server *Server) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(server.Addresses()[0],
		grpc.WithTransportCredentials(credentials.NewTLS(pair.ClientTLS(server.Fingerprint(), nil))),
		grpc.WithPerRPCCredentials(pair.Token("made-up")),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// phone is a phone with every permission that counts answers and reports what a
// dial does through onPlace.
type phone struct {
	answered atomic.Int32
	ended    atomic.Int32
	onPlace  func(number string)
}

func (*phone) Available(context.Context) (bool, []string) { return true, nil }
func (*phone) VoiceCapable(context.Context) bool          { return true }
func (p *phone) End(context.Context) (bool, error)        { p.ended.Add(1); return true, nil }
func (p *phone) Answer(context.Context) (bool, error)     { p.answered.Add(1); return true, nil }
func (p *phone) Place(_ context.Context, number string) error {
	if p.onPlace != nil {
		go p.onPlace(number)
	}
	return nil
}
func (*phone) Log(context.Context, int) ([]*pb.CallLogEntry, error) { return nil, nil }

// startServer starts a server on loopback with config's Calls, Audio, Network and Policy.
func startServer(t *testing.T, config Config) *Server {
	t.Helper()
	page := &fakePage{}
	config.Source, config.Addresses, config.VerifyPassword = fakeSource{}, []string{"127.0.0.1:0"}, page.verify
	if config.DataDir == "" {
		config.DataDir = t.TempDir()
	}
	server, err := Start(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	return server
}

// watchStates collects the states a WatchCalls stream sends.
type watchStates struct {
	mu    sync.Mutex
	calls []*pb.Call
}

func (w *watchStates) add(call *pb.Call) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, call)
}

func (w *watchStates) list() []*pb.Call {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*pb.Call(nil), w.calls...)
}

func (w *watchStates) last() *pb.Call {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.calls) == 0 {
		return nil
	}
	return w.calls[len(w.calls)-1]
}

func (w *watchStates) saw(state pb.Call_State) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, call := range w.calls {
		if call.State == state {
			return true
		}
	}
	return false
}

func watchCalls(t *testing.T, conn *companionclient.Conn, request *pb.WatchCallsRequest) *watchStates {
	t.Helper()
	stream, err := conn.Client.WatchCalls(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	w := &watchStates{}
	w.add(first.Call)
	go func() {
		for {
			reply, err := stream.Recv()
			if err != nil {
				return
			}
			w.add(reply.Call)
		}
	}()
	return w
}
