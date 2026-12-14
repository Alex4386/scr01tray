//go:build companion

package companion

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/push"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) get() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestClientStates(open map[string]bool) (*clientStates, *fakeClock) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	var mu sync.Mutex
	c := newClientStates(func(token string) bool { mu.Lock(); defer mu.Unlock(); return open[token] })
	c.now = clock.get
	return c, clock
}

func TestClientStates(t *testing.T) {
	open := map[string]bool{"s1": true, "s2": true}
	c, clock := newTestClientStates(open)

	if c.inForeground("phone") {
		t.Error("no watcher: foreground")
	}
	c.report("phone", "s1", true)
	if c.inForeground("phone") {
		t.Error("a report without a stream: foreground")
	}

	w := c.open("phone", "s1", true)
	if !c.inForeground("phone") {
		t.Error("stream opened in the foreground: not foreground")
	}
	c.report("phone", "s1", false)
	if c.inForeground("phone") {
		t.Error("background report: foreground")
	}
	c.report("phone", "s1", true)
	if !c.inForeground("phone") {
		t.Error("foreground again: not foreground")
	}

	// A report from another session does not count for this stream.
	c.report("phone", "s2", true)
	if c.inForeground("phone") {
		t.Error("report from another session counted")
	}
	c.report("phone", "s1", true)

	// Expiry.
	clock.add(foregroundValid - time.Second)
	if !c.inForeground("phone") {
		t.Error("expired early")
	}
	clock.add(2 * time.Second)
	if c.inForeground("phone") {
		t.Error("expired report counted")
	}
	c.report("phone", "s1", true)

	// Two streams of one client: one closing keeps the other.
	w2 := c.open("phone", "s1", true)
	c.close(w)
	if !c.inForeground("phone") {
		t.Error("second stream closed with the first")
	}
	c.close(w2)
	if c.inForeground("phone") {
		t.Error("no stream left: foreground")
	}

	// Signed out.
	w = c.open("phone", "s1", true)
	delete(open, "s1")
	if c.inForeground("phone") {
		t.Error("signed-out session counted")
	}
	c.forgetClosed()
	if _, ok := c.reports["phone"]; ok {
		t.Error("signed-out report kept")
	}
	c.close(w)

	// A stream opened in the background.
	w = c.open("mac", "s2", false)
	if c.inForeground("mac") {
		t.Error("background stream: foreground")
	}
	c.close(w)
}

func TestClientStatesBounded(t *testing.T) {
	open := map[string]bool{"s": true}
	c, clock := newTestClientStates(open)
	w := c.open("watched", "s", true)
	for i := range 64 {
		clock.add(time.Millisecond)
		c.report(fmt.Sprintf("id%d", i), "s", true)
	}
	if len(c.reports) != 64 {
		t.Fatalf("%d reports", len(c.reports))
	}
	// The oldest ("watched", reported when its stream opened) went first.
	if _, ok := c.reports["watched"]; ok {
		t.Error("oldest kept")
	}
	if _, ok := c.reports["id63"]; !ok {
		t.Error("newest dropped")
	}
	// Reports for ids with no stream go after 10 minutes.
	clock.add(clientReportKeep + time.Second)
	c.report("watched", "s", true)
	if len(c.reports) != 1 || !c.inForeground("watched") {
		t.Errorf("after expiry: %d reports", len(c.reports))
	}
	c.close(w)

	var none *clientStates
	none.close(none.open("x", "s", true))
	none.report("x", "s", true)
	none.forgetClosed()
	if none.inForeground("x") {
		t.Error("nil states: foreground")
	}
}

func TestPushSkipsClientsInTheForeground(t *testing.T) {
	logs := captureLog(t)
	relay := newFakeRelay(t)
	p := newTestPush(t, relay)
	key := make([]byte, push.KeySize)
	_ = p.Register(target("phone", relay.URL, key))
	_ = p.Register(target("ipad", relay.URL, key))
	p.SetForeground(func(id string) bool { return id == "phone" })

	p.CallChanged(ringingCall("call1"), pb.Call_STATE_IDLE, true)
	p.wait()
	if relay.count() != 1 {
		t.Fatalf("%d sends, want 1", relay.count())
	}
	relay.mu.Lock()
	handle := relay.got[0].Handle
	relay.mu.Unlock()
	if !strings.Contains(handle, "ipad") {
		t.Errorf("pushed %q", handle)
	}
	text := logs.String()
	if !strings.Contains(text, "push: "+targetID("phone")+" skipped: in the foreground") {
		t.Errorf("log: %s", text)
	}
	if strings.Contains(text, "phone ") || strings.Contains(text, "01012345678") {
		t.Errorf("the log names the client or the number: %s", text)
	}

	// The same call is decided once: no push for it later either.
	p.SetForeground(nil)
	p.CallChanged(ringingCall("call1"), pb.Call_STATE_IDLE, true)
	p.wait()
	if relay.count() != 1 {
		t.Fatalf("second decision for one call: %d sends", relay.count())
	}
	// nil resets to "nobody in the foreground".
	p.CallChanged(ringingCall("call2"), pb.Call_STATE_IDLE, true)
	p.wait()
	if relay.count() != 3 {
		t.Fatalf("%d sends, want 3", relay.count())
	}
}

// Through gRPC: WatchCalls with foreground, then ReportClientState.
func TestReportClientStateThroughGRPC(t *testing.T) {
	server := startServer(t, Config{Calls: &phone{}})
	conn, err := companionclient.Dial(companionclient.Login{
		Address: server.Addresses()[0], Fingerprint: server.Fingerprint(), Password: adminPassword, ClientName: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)

	caps, err := companionclient.Capabilities(t.Context(), conn)
	if err != nil || !caps.ClientState {
		t.Fatalf("capabilities: %v %v", caps, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	stream, err := conn.Client.WatchCalls(ctx, &pb.WatchCallsRequest{ClientId: "phone", Foreground: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if !server.InForeground("phone") {
		t.Error("stream in the foreground: not foreground")
	}

	reply, err := conn.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{ClientId: "phone", Foreground: false})
	if err != nil || reply.ValidForMs != foregroundValid.Milliseconds() {
		t.Fatalf("report: %v %v", reply, err)
	}
	if server.InForeground("phone") {
		t.Error("background report: foreground")
	}
	if _, err := conn.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{ClientId: "phone", Foreground: true}); err != nil {
		t.Fatal(err)
	}
	if !server.InForeground("phone") {
		t.Error("foreground report: not foreground")
	}

	if _, err := conn.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("empty client id: %v", err)
	}

	// Another session (another device) can't make this client foreground.
	other, err := companionclient.Dial(companionclient.Login{
		Address: server.Addresses()[0], Fingerprint: server.Fingerprint(), Password: adminPassword, ClientName: "other",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	if _, err := other.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{ClientId: "phone", Foreground: true}); err != nil {
		t.Fatal(err)
	}
	if server.InForeground("phone") {
		t.Error("another session's report counted")
	}
	if _, err := conn.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{ClientId: "phone", Foreground: true}); err != nil {
		t.Fatal(err)
	}

	// The stream ends: not foreground.
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for server.InForeground("phone") {
		if time.Now().After(deadline) {
			t.Fatal("still foreground after the stream ended")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Sign Out All drops the reports.
	server.SignOutAll()
	server.clients.mu.Lock()
	left := len(server.clients.reports)
	server.clients.mu.Unlock()
	if left != 0 {
		t.Errorf("%d reports after Sign Out All", left)
	}
}

// Another signed-in client opens a calls stream in the foreground with the iPhone's
// client id: that must not hold back the iPhone's push. Only the session that
// registered the push target speaks for the id.
func TestAnotherSessionCannotSilenceAPush(t *testing.T) {
	server := startServer(t, Config{Calls: &phone{}, Push: newTestPush(t, nil)})
	dial := func(name string) *companionclient.Conn {
		conn, err := companionclient.Dial(companionclient.Login{
			Address: server.Addresses()[0], Fingerprint: server.Fingerprint(), Password: adminPassword, ClientName: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(conn.Close)
		return conn
	}
	victim := dial("iPhone")
	other := dial("other")

	key := make([]byte, push.KeySize)
	if _, err := victim.Client.RegisterPushTarget(t.Context(), &pb.RegisterPushTargetRequest{
		Target: target("phone", "https://relay.example", key),
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := other.Client.WatchCalls(ctx, &pb.WatchCallsRequest{ClientId: "phone", Foreground: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Client.ReportClientState(t.Context(), &pb.ReportClientStateRequest{ClientId: "phone", Foreground: true}); err != nil {
		t.Fatal(err)
	}
	if server.InForeground("phone") {
		t.Fatal("another session's stream made the iPhone foreground")
	}

	// The iPhone's own stream still counts.
	own, err := victim.Client.WatchCalls(ctx, &pb.WatchCallsRequest{ClientId: "phone", Foreground: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := own.Recv(); err != nil {
		t.Fatal(err)
	}
	if !server.InForeground("phone") {
		t.Error("the iPhone's own foreground stream: not foreground")
	}
}
