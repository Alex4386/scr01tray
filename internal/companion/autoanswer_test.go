//go:build companion

package companion

import (
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

type autoRig struct {
	engine *engine
	phone  *phone
	server *Server
	policy *PolicyStore
}

func newAutoRig(t *testing.T, on bool, delay int32) *autoRig {
	t.Helper()
	saved := autoAnswerGrace
	autoAnswerGrace = 200 * time.Millisecond
	t.Cleanup(func() { autoAnswerGrace = saved })
	e := newEngine(t, false, nil)
	e.ready(t)
	policy := NewPolicyStore(t.TempDir())
	if _, err := policy.Set(&pb.CallPolicy{AutoAnswer: on, AutoAnswerAfterMs: delay}); err != nil {
		t.Fatal(err)
	}
	p := &phone{}
	server := startServer(t, Config{Calls: p, Audio: e.audio, Policy: policy})
	return &autoRig{engine: e, phone: p, server: server, policy: policy}
}

// ring reports a ringing call, as the host does, to the server and the engine.
func (r *autoRig) ring(state pb.Call_State) *pb.Call {
	call := &pb.Call{State: state, Incoming: state == pb.Call_STATE_RINGING, SinceMs: time.Now().UnixMilli()}
	r.server.SetCall(call)
	r.engine.audio.SetCall(call)
	return call
}

func (r *autoRig) joinAudio(t *testing.T) {
	t.Helper()
	conn := dial(t, r.server, r.server.Fingerprint(), adminPassword)
	stream, err := conn.Client.CallAudio(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				return
			}
		}
	}()
	waitFor(t, "a waiting join", func() bool { return r.engine.audio.Waiting() > 0 })
}

func TestAutoAnswer(t *testing.T) {
	r := newAutoRig(t, true, 300)
	// The join must arrive within the grace on a slow runner too; fire stops
	// waiting as soon as it is there.
	autoAnswerGrace = 5 * time.Second
	conn := dial(t, r.server, r.server.Fingerprint(), adminPassword)
	watch := watchCalls(t, conn, &pb.WatchCallsRequest{CallAudio: true, ClientId: "mac"})
	call := r.ring(pb.Call_STATE_RINGING)
	waitFor(t, "the answer time", func() bool {
		last := watch.last()
		return last.State == pb.Call_STATE_RINGING && last.AutoAnswerAtMs == call.SinceMs+300 &&
			last.AutoAnswerClient == "mac" && last.CallAudio
	})
	r.joinAudio(t)
	waitFor(t, "answered", func() bool { return r.phone.answered.Load() == 1 })
	// Still ringing just after the answer: the joined client must not read it as given up.
	r.server.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true, SinceMs: call.SinceMs, Number: "1"})
	waitFor(t, "republished", func() bool { return watch.last().Number == "1" })
	if last := watch.last(); last.AutoAnswerAtMs != call.SinceMs+300 || last.AutoAnswerClient != "mac" {
		t.Fatalf("answer time dropped while ringing: %v", last)
	}
	r.ring(pb.Call_STATE_ACTIVE)
	waitFor(t, "countdown dropped", func() bool {
		last := watch.last()
		return last.State == pb.Call_STATE_ACTIVE && last.AutoAnswerAtMs == 0
	})
}

func TestAutoAnswerNeedsAJoin(t *testing.T) {
	r := newAutoRig(t, true, 0)
	conn := dial(t, r.server, r.server.Fingerprint(), adminPassword)
	watch := watchCalls(t, conn, &pb.WatchCallsRequest{CallAudio: true, ClientId: "mac"})
	r.ring(pb.Call_STATE_RINGING)
	// Armed, then given up on: nobody joined. The armed state is short and the
	// stream may merge it into the next one, so look at every call seen.
	waitFor(t, "armed", func() bool {
		for _, call := range watch.list() {
			if call.AutoAnswerAtMs > 0 {
				return true
			}
		}
		return false
	})
	waitFor(t, "given up", func() bool { return watch.last().AutoAnswerAtMs == 0 })
	time.Sleep(50 * time.Millisecond)
	if r.phone.answered.Load() != 0 {
		t.Fatal("answered with nobody listening")
	}
}

func TestAutoAnswerNot(t *testing.T) {
	for _, c := range []struct {
		name    string
		on      bool
		watcher bool
		before  pb.Call_State
		end     bool
		delay   int32
	}{
		{name: "no watcher", on: true, delay: 150},
		{name: "policy off", on: false, watcher: true, delay: 150},
		{name: "call waiting", on: true, watcher: true, before: pb.Call_STATE_ACTIVE, delay: 150},
		// The join and the end must land before the answer time: give them time.
		{name: "ended first", on: true, watcher: true, end: true, delay: 1000},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newAutoRig(t, c.on, c.delay)
			conn := dial(t, r.server, r.server.Fingerprint(), adminPassword)
			var watch *watchStates
			if c.watcher {
				watch = watchCalls(t, conn, &pb.WatchCallsRequest{CallAudio: true, ClientId: "mac"})
			} else {
				watch = watchCalls(t, conn, &pb.WatchCallsRequest{ClientId: "phone"})
			}
			if c.before != pb.Call_STATE_UNSPECIFIED {
				r.ring(c.before)
			}
			ringing := r.ring(pb.Call_STATE_RINGING)
			if c.before == pb.Call_STATE_UNSPECIFIED {
				r.joinAudio(t)
			}
			if c.end {
				r.ring(pb.Call_STATE_IDLE)
			}
			time.Sleep(time.Until(time.UnixMilli(ringing.SinceMs+int64(c.delay))) + 250*time.Millisecond)
			if r.phone.answered.Load() != 0 {
				t.Fatal("answered")
			}
			for _, call := range watch.list() {
				if call.AutoAnswerAtMs != 0 && !c.end {
					t.Fatalf("an answer time was sent: %v", call)
				}
			}
		})
	}
}

func TestAutoAnswerTurnedOffWhileRinging(t *testing.T) {
	// Turning it off must land before the answer time: give it time.
	r := newAutoRig(t, true, 1000)
	conn := dial(t, r.server, r.server.Fingerprint(), adminPassword)
	watch := watchCalls(t, conn, &pb.WatchCallsRequest{CallAudio: true, ClientId: "mac"})
	call := r.ring(pb.Call_STATE_RINGING)
	r.joinAudio(t)
	waitFor(t, "armed", func() bool { return watch.last().AutoAnswerAtMs > 0 })
	if _, err := conn.Client.SetCallPolicy(t.Context(), &pb.SetCallPolicyRequest{Policy: &pb.CallPolicy{AutoAnswer: false}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "disarmed", func() bool { return watch.last().AutoAnswerAtMs == 0 })
	time.Sleep(time.Until(time.UnixMilli(call.SinceMs+1000)) + 250*time.Millisecond)
	if r.phone.answered.Load() != 0 {
		t.Fatal("answered after turning it off")
	}
}
