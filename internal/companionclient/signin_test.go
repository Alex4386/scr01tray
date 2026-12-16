package companionclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// fakeCompanion answers SignIn and GetStatus; it checks sessions as the companion does.
type fakeCompanion struct {
	pb.UnimplementedCompanionServiceServer

	signIns atomic.Int32
	// signIn runs inside SignIn when set (to hold it).
	signIn func(ctx context.Context, n int32)
	// refused runs before GetStatus answers Unauthenticated when set.
	refused func()
	// fail answers SignIn n with an error when set.
	fail func(n int32) error

	mu    sync.Mutex
	valid map[string]bool
}

func (f *fakeCompanion) SignIn(ctx context.Context, _ *pb.SignInRequest) (*pb.SignInResponse, error) {
	n := f.signIns.Add(1)
	if f.signIn != nil {
		f.signIn(ctx, n)
	}
	if ctx.Err() != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if f.fail != nil {
		if err := f.fail(n); err != nil {
			return nil, err
		}
	}
	session := fmt.Sprintf("s%d", n)
	f.mu.Lock()
	f.valid[session] = true
	f.mu.Unlock()
	return &pb.SignInResponse{Session: session}, nil
}

func (f *fakeCompanion) GetStatus(ctx context.Context, _ *pb.GetStatusRequest) (*pb.GetStatusResponse, error) {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	f.mu.Lock()
	ok := len(values) == 1 && len(values[0]) > 7 && f.valid[values[0][7:]]
	f.mu.Unlock()
	if !ok {
		if f.refused != nil {
			f.refused()
		}
		return nil, status.Error(codes.Unauthenticated, "not signed in")
	}
	return &pb.GetStatusResponse{}, nil
}

// restart forgets every session, as a restarted companion does.
func (f *fakeCompanion) restart() {
	f.mu.Lock()
	f.valid = map[string]bool{}
	f.mu.Unlock()
}

// waitForWaiter waits until a call has joined the sign-in in flight.
func waitForWaiter(t *testing.T, c *Conn) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		joined := c.signing != nil && c.signing.waiters > 0
		c.mu.Unlock()
		if joined {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out: no call joined the sign-in")
		}
		time.Sleep(time.Millisecond)
	}
}

func serveFake(t *testing.T, f *fakeCompanion) *Conn {
	t.Helper()
	f.valid = map[string]bool{}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS13,
	})))
	pb.RegisterCompanionServiceServer(server, f)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := Dial(Login{Address: listener.Addr().String(), Password: "admin", ClientName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func status1(ctx context.Context, c *Conn) error {
	_, err := c.Client.GetStatus(ctx, &pb.GetStatusRequest{})
	return err
}

// Concurrent first calls send one SignIn.
func TestConcurrentFirstCallsSignInOnce(t *testing.T) {
	f := &fakeCompanion{signIn: func(context.Context, int32) { time.Sleep(50 * time.Millisecond) }}
	c := serveFake(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := status1(ctx, c); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := f.signIns.Load(); n != 1 {
		t.Errorf("%d sign-ins, want 1", n)
	}
}

// The leader's cancellation is not handed to a waiter, which signs in itself.
func TestLeaderCancelledWaiterSignsIn(t *testing.T) {
	entered := make(chan struct{})
	f := &fakeCompanion{signIn: func(ctx context.Context, n int32) {
		if n == 1 {
			close(entered)
			<-ctx.Done()
		}
	}}
	c := serveFake(t, f)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() { leaderDone <- status1(leaderCtx, c) }()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	waiterDone := make(chan error, 1)
	go func() { waiterDone <- status1(ctx, c) }()
	waitForWaiter(t, c)
	cancelLeader()

	if err := <-leaderDone; status.Code(err) != codes.Canceled {
		t.Errorf("leader: %v", err)
	}
	if err := <-waiterDone; err != nil {
		t.Errorf("waiter: %v", err)
	}
	if n := f.signIns.Load(); n != 2 {
		t.Errorf("%d sign-ins, want 2", n)
	}
}

// Two calls refused after a companion restart sign in once more, not twice.
func TestRestartSignsInOnceMore(t *testing.T) {
	f := &fakeCompanion{}
	c := serveFake(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := status1(ctx, c); err != nil {
		t.Fatal(err)
	}
	f.restart()

	// Both calls are refused with the old session before either signs in again.
	var arrived sync.WaitGroup
	arrived.Add(2)
	release := make(chan struct{})
	var refusals atomic.Int32
	f.refused = func() {
		if refusals.Add(1) <= 2 {
			arrived.Done()
			<-release
		}
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := status1(ctx, c); err != nil {
				t.Error(err)
			}
		}()
	}
	arrived.Wait()
	close(release)
	wg.Wait()
	if n := f.signIns.Load(); n != 2 {
		t.Errorf("%d sign-ins, want 2 (one at the start, one after the restart)", n)
	}
}

// A failed sign-in wakes the waiters with its error, and the next call tries again.
func TestFailedSignInIsShared(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	f := &fakeCompanion{signIn: func(_ context.Context, n int32) {
		if n == 1 {
			close(entered)
			<-release
		}
	}}
	f.fail = func(n int32) error {
		if n == 1 {
			return status.Error(codes.Unauthenticated, "wrong password")
		}
		return nil
	}
	c := serveFake(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- status1(ctx, c) }()
	}
	<-entered
	waitForWaiter(t, c)
	close(release)
	for range 2 {
		if err := <-results; status.Code(err) != codes.Unauthenticated {
			t.Errorf("got %v, want the sign-in's error", err)
		}
	}
	if n := f.signIns.Load(); n != 1 {
		t.Errorf("%d sign-ins, want 1", n)
	}
	if err := status1(ctx, c); err != nil {
		t.Errorf("next call: %v", err)
	}
	if n := f.signIns.Load(); n != 2 {
		t.Errorf("%d sign-ins, want 2", n)
	}
}
