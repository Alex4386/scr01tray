//go:build client

package core

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// fakeDials replaces dialCompanion and closeCompanion for one test. Dials use the real
// Dial (it does no I/O) after hold, when set, returns for the address.
type fakeDials struct {
	mu     sync.Mutex
	dials  map[string]int
	closed []*companionclient.Conn
	// lockedAtClose: closeCompanion ran while the connections lock was held.
	lockedAtClose atomic.Bool
	hold          func(address string)
}

func useFakeDials(t *testing.T) *fakeDials {
	f := &fakeDials{dials: map[string]int{}}
	dial, closeConn := dialCompanion, closeCompanion
	t.Cleanup(func() {
		dialCompanion, closeCompanion = dial, closeConn
		// Forget this test's connections, so a rerun (-count) dials again.
		f.mu.Lock()
		defer f.mu.Unlock()
		connections.Lock()
		defer connections.Unlock()
		for address := range f.dials {
			delete(connections.byAddress, address)
		}
	})
	dialCompanion = func(login companionclient.Login) (*companionclient.Conn, error) {
		if f.hold != nil {
			f.hold(login.Address)
		}
		f.mu.Lock()
		f.dials[login.Address]++
		f.mu.Unlock()
		conn, err := companionclient.Dial(login)
		if err == nil {
			t.Cleanup(conn.Close)
		}
		return conn, err
	}
	closeCompanion = func(c *companionclient.Conn) {
		if connections.TryLock() {
			connections.Unlock()
		} else {
			f.lockedAtClose.Store(true)
		}
		f.mu.Lock()
		f.closed = append(f.closed, c)
		f.mu.Unlock()
	}
	return f
}

func (f *fakeDials) count(address string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dials[address]
}

// A slow dial for one address never holds up another.
func TestCompanionDialPerAddress(t *testing.T) {
	f := useFakeDials(t)
	release := make(chan struct{})
	entered := make(chan struct{})
	f.hold = func(address string) {
		if address == "dial-a.test:1" {
			close(entered)
			<-release
		}
	}
	a := &pb.CompanionLogin{Address: "dial-a.test:1", Password: "pw"}
	b := &pb.CompanionLogin{Address: "dial-b.test:1", Password: "pw"}

	results := make(chan *companionclient.Conn, 2)
	for range 2 {
		go func() {
			conn, err := companionClient(a)
			if err != nil {
				t.Error(err)
			}
			results <- conn
		}()
	}
	<-entered

	done := make(chan struct{})
	go func() {
		if _, err := companionClient(b); err != nil {
			t.Error(err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a dial for B waited for A's")
	}

	close(release)
	first, second := <-results, <-results
	if first != second || first == nil {
		t.Errorf("two connections for one address: %p %p", first, second)
	}
	if n := f.count("dial-a.test:1"); n != 1 {
		t.Errorf("%d dials for A, want 1", n)
	}
}

// Reuse rules: the same login reuses; a changed password dials again and closes the
// old connection outside the lock.
func TestCompanionDialReplace(t *testing.T) {
	f := useFakeDials(t)
	login := &pb.CompanionLogin{Address: "dial-c.test:1", Password: "pw"}
	first, err := companionClient(login)
	if err != nil {
		t.Fatal(err)
	}
	again, err := companionClient(login)
	if err != nil || again != first {
		t.Fatalf("not reused: %v", err)
	}
	changed := &pb.CompanionLogin{Address: "dial-c.test:1", Password: "new"}
	second, err := companionClient(changed)
	if err != nil || second == first {
		t.Fatalf("not replaced: %v", err)
	}
	if n := f.count("dial-c.test:1"); n != 2 {
		t.Errorf("%d dials, want 2", n)
	}
	f.mu.Lock()
	closed := append([]*companionclient.Conn(nil), f.closed...)
	f.mu.Unlock()
	if len(closed) != 1 || closed[0] != first {
		t.Errorf("closed %v, want the first connection", closed)
	}
	if f.lockedAtClose.Load() {
		t.Error("Close ran under the connections lock")
	}

	// A pin requirement without a pin never reuses.
	if _, err := companionClient(&pb.CompanionLogin{Address: "dial-c.test:1", Password: "new", RequirePin: true}); err != companionclient.ErrNotTrusted {
		t.Errorf("require pin: %v", err)
	}
}

// A failed dial is not kept, and the next call dials again.
func TestCompanionDialFailure(t *testing.T) {
	f := useFakeDials(t)
	if _, err := companionClient(&pb.CompanionLogin{Address: "dial-d.test:1"}); err != companionclient.ErrNoPassword {
		t.Fatalf("got %v", err)
	}
	if _, err := companionClient(&pb.CompanionLogin{Address: "dial-d.test:1", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	if n := f.count("dial-d.test:1"); n != 2 {
		t.Errorf("%d dials, want 2", n)
	}
	connections.Lock()
	pending := len(connections.dialing)
	connections.Unlock()
	if pending != 0 {
		t.Errorf("%d dials left pending", pending)
	}
}
