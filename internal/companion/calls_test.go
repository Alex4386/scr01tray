//go:build companion

package companion

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/netmode"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDialableNumber(t *testing.T) {
	for text, want := range map[string]string{
		"010-1234-5678":     "01012345678",
		" +82 10 1234 5678": "+821012345678",
		"(02) 123.4567":     "021234567",
		"*123#":             "*123#",
	} {
		if got, ok := DialableNumber(text); !ok || got != want {
			t.Errorf("%q: %q %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "+", "12+34", "call me", "010;rm"} {
		if _, ok := DialableNumber(text); ok {
			t.Errorf("%q passed", text)
		}
	}
}

func TestCallHubWakesWatchers(t *testing.T) {
	hub := newCallHub()
	first, changed := hub.now()
	if first.State != pb.Call_STATE_IDLE {
		t.Fatalf("starts %v", first.State)
	}
	hub.set(&pb.Call{State: pb.Call_STATE_RINGING, Number: "0101234", Incoming: true})
	select {
	case <-changed:
	default:
		t.Fatal("not woken")
	}
	if now, _ := hub.now(); now.State != pb.Call_STATE_RINGING || now.Number != "0101234" {
		t.Errorf("now %v", now)
	}
}

func TestWaitForCall(t *testing.T) {
	s := &Server{calls: newCallHub()}
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE, Number: "0101234"})
	}()
	if !s.waitForCall(context.Background(), 2*time.Second) {
		t.Error("an active call was not seen")
	}
	idle := &Server{calls: newCallHub()}
	if idle.waitForCall(context.Background(), 100*time.Millisecond) {
		t.Error("no call, yet seen")
	}
}

// fakeCalls is a phone with every permission, ringing.
type fakeCalls struct{ ringing bool }

func (fakeCalls) Available(context.Context) (bool, []string) { return true, nil }
func (fakeCalls) VoiceCapable(context.Context) bool          { return true }
func (fakeCalls) End(context.Context) (bool, error)          { return true, nil }
func (f fakeCalls) Answer(context.Context) (bool, error)     { return f.ringing, nil }
func (fakeCalls) Place(context.Context, string) error        { return nil }
func (fakeCalls) Log(context.Context, int) ([]*pb.CallLogEntry, error) {
	return nil, nil
}

func TestAnswerCall(t *testing.T) {
	for _, ringing := range []bool{true, false} {
		page := &fakePage{}
		server, err := Start(Config{
			Source: fakeSource{}, DataDir: t.TempDir(), Addresses: []string{"127.0.0.1:0"},
			VerifyPassword: page.verify, Calls: fakeCalls{ringing: ringing},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(server.Stop)
		conn := dial(t, server, server.Fingerprint(), adminPassword)
		reply, err := conn.Client.AnswerCall(t.Context(), &pb.AnswerCallRequest{})
		if err != nil || reply.Answered != ringing {
			t.Fatalf("ringing %v: %v %v", ringing, reply, err)
		}
		caps, err := companionclient.Capabilities(t.Context(), conn)
		if err != nil || caps.CallAudio || caps.CallAudioDetail == "" {
			t.Fatalf("capabilities without audio: %v %v", caps, err)
		}
	}
}

// callRig is a server with a network on 5G SA and a phone that dials when told.
type callRig struct {
	rig    *networkRig
	phone  *phone
	server *Server
	conn   *companionclient.Conn
}

func newCallRig(t *testing.T, setup func(f *fakeRadio)) *callRig {
	t.Helper()
	r := &callRig{rig: newNetworkRig(t, time.Hour, setup, nil), phone: &phone{}}
	r.server = startServer(t, Config{Calls: r.phone, Network: r.rig.net, Policy: r.rig.policy})
	r.phone.onPlace = func(number string) {
		r.android(&pb.Call{State: pb.Call_STATE_ACTIVE, Number: number, SinceMs: time.Now().UnixMilli()})
	}
	r.conn = dial(t, r.server, r.server.Fingerprint(), adminPassword)
	return r
}

// android reports a call as the host does.
func (r *callRig) android(call *pb.Call) {
	r.server.SetCall(call)
	r.rig.net.SetCall(call)
}

func (r *callRig) place(t *testing.T) chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		reply, err := r.conn.Client.PlaceCall(t.Context(), &pb.PlaceCallRequest{Number: "010-1234-5678"})
		if err == nil && !reply.LteHold {
			err = status.Error(codes.Unknown, "no LTE hold")
		}
		done <- err
	}()
	return done
}

func (r *callRig) state() pb.Call_State {
	call, _ := r.server.calls.now()
	return call.State
}

func TestPlaceCallPreparesOnSA(t *testing.T) {
	r := newCallRig(t, nil)
	watch := watchCalls(t, r.conn, &pb.WatchCallsRequest{})
	if err := <-r.place(t); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "active", func() bool { return watch.last().State == pb.Call_STATE_ACTIVE })
	if !watch.saw(pb.Call_STATE_PREPARING) {
		t.Fatal("no PREPARING")
	}
	for _, call := range watch.list() {
		if call.State == pb.Call_STATE_PREPARING && (call.DisplayNumber != "010-1234-5678" || call.Incoming) {
			t.Errorf("preparing: %v", call)
		}
	}
}

// The ACTIVE report gets a fresh id from StampCallID; SetCall answers the PREPARING
// one instead, which the host then keeps for later reports.
func TestPreparedCallKeepsItsID(t *testing.T) {
	r := newCallRig(t, nil)
	stamped, kept := make(chan string, 1), make(chan string, 1)
	r.phone.onPlace = func(number string) {
		call := &pb.Call{State: pb.Call_STATE_ACTIVE, Number: number, SinceMs: time.Now().UnixMilli()}
		StampCallID(&pb.Call{State: pb.Call_STATE_IDLE}, call)
		stamped <- call.Id
		kept <- r.server.SetCall(call)
		r.rig.net.SetCall(call)
	}
	watch := watchCalls(t, r.conn, &pb.WatchCallsRequest{})
	if err := <-r.place(t); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "active", func() bool { return watch.last().State == pb.Call_STATE_ACTIVE })
	prepared := ""
	for _, call := range watch.list() {
		if call.State == pb.Call_STATE_PREPARING {
			prepared = call.Id
		}
	}
	fresh, id := <-stamped, <-kept
	if prepared == "" || id != prepared || fresh == prepared || watch.last().Id != prepared {
		t.Fatalf("prepared %q, stamped %q, kept %q, shown %q", prepared, fresh, id, watch.last().Id)
	}
}

func TestPlaceCallNoPrepareOffSA(t *testing.T) {
	r := newCallRig(t, func(f *fakeRadio) { f.netType = "LTE" })
	watch := watchCalls(t, r.conn, &pb.WatchCallsRequest{})
	reply, err := r.conn.Client.PlaceCall(t.Context(), &pb.PlaceCallRequest{Number: "0101234"})
	if err != nil || reply.LteHold {
		t.Fatalf("%v %v", reply, err)
	}
	waitFor(t, "active", func() bool { return watch.last().State == pb.Call_STATE_ACTIVE })
	if watch.saw(pb.Call_STATE_PREPARING) {
		t.Fatal("PREPARING off 5G SA")
	}
}

func stuckPrepare(t *testing.T) *callRig {
	t.Helper()
	r := newCallRig(t, func(f *fakeRadio) { f.stuck = true })
	saved := prepareMax
	prepareMax = time.Minute
	t.Cleanup(func() { prepareMax = saved })
	return r
}

func TestEndCallDuringPrepare(t *testing.T) {
	r := stuckPrepare(t)
	done := r.place(t)
	waitFor(t, "preparing", func() bool { return r.state() == pb.Call_STATE_PREPARING })
	// Android says idle while preparing: not shown.
	r.android(&pb.Call{State: pb.Call_STATE_IDLE})
	if r.state() != pb.Call_STATE_PREPARING {
		t.Fatal("an IDLE from Android replaced PREPARING")
	}
	reply, err := r.conn.Client.EndCall(t.Context(), &pb.EndCallRequest{})
	if err != nil || !reply.Ended || r.phone.ended.Load() != 0 {
		t.Fatalf("%v %v", reply, err)
	}
	if err := <-done; status.Code(err) != codes.Canceled {
		t.Fatalf("want Canceled, got %v", err)
	}
	if r.state() != pb.Call_STATE_IDLE || r.rig.power() != netmode.MaskAllR {
		t.Fatalf("state %v power %d", r.state(), r.rig.power())
	}
}

func TestRingingDuringPrepare(t *testing.T) {
	r := stuckPrepare(t)
	done := r.place(t)
	waitFor(t, "preparing", func() bool { return r.state() == pb.Call_STATE_PREPARING })
	waitFor(t, "held", func() bool { return r.rig.power() == netmode.MaskLTE })
	r.rig.radio.set(func(f *fakeRadio) { f.callState = 1 })
	r.android(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true, SinceMs: 1})
	err := <-done
	if status.Code(err) != codes.Aborted || !strings.Contains(err.Error(), "A call came in") {
		t.Fatalf("want Aborted, got %v", err)
	}
	if r.state() != pb.Call_STATE_RINGING || r.rig.power() != netmode.MaskLTE {
		t.Fatalf("state %v power %d", r.state(), r.rig.power())
	}
}
