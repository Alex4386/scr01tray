//go:build companion

package companion

import (
	"context"
	"log"
	"sync"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Auto-answer timing; variables so tests can shorten them.
var (
	// autoAnswerGrace is how long, at the answer time, a client's audio join may
	// still take to arrive.
	autoAnswerGrace = 3 * time.Second
	autoAnswerPoll  = 100 * time.Millisecond
	answerTimeout   = 10 * time.Second
)

// autoAnswer answers a ringing call by itself after the policy's delay, only while
// a client that plays call audio watches and its audio join waits for the call.
type autoAnswer struct {
	s *Server

	mu sync.Mutex
	// since is the ringing call (its since_ms) the timer is for; 0 when none.
	since  int64
	at     int64
	client string
	timer  *time.Timer
	// done is the ringing call last answered or given up on.
	done int64
	// answered keeps the answer time with a call answered here until it stops
	// ringing: a client reads a ringing call without one as "given up" and leaves.
	answered       int64
	answeredAt     int64
	answeredClient string
	stopped        bool
}

// eligible says whether the call may be answered by itself, and by whom.
func (a *autoAnswer) eligible(call *pb.Call, previous pb.Call_State) (string, bool) {
	s := a.s
	if call.GetState() != pb.Call_STATE_RINGING || !call.GetIncoming() || previous != pb.Call_STATE_IDLE {
		return "", false
	}
	if s.config.Policy == nil || !s.config.Policy.Get().GetAutoAnswer() {
		return "", false
	}
	if s.config.Calls == nil || s.config.Audio == nil || !s.config.Audio.Carries() {
		return "", false
	}
	return s.calls.audioClient()
}

// update arms or cancels the timer for the current call.
func (a *autoAnswer) update() {
	if a == nil {
		return
	}
	call, previous := a.s.calls.snapshot()
	client, ok := a.eligible(call, previous)
	policy := a.s.config.Policy.Get()

	if a.arm(call, client, ok, policy) {
		// The answer time goes with the call from now on, or no longer.
		a.s.calls.touch()
	}
}

// arm sets or cancels the timer; true when what is sent with the call changed.
func (a *autoAnswer) arm(call *pb.Call, client string, ok bool, policy *pb.CallPolicy) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		return false
	}
	changed := false
	ringing := call.GetState() == pb.Call_STATE_RINGING
	if a.timer != nil && (!ringing || call.GetSinceMs() != a.since || !policy.GetAutoAnswer()) {
		a.cancelLocked()
		changed = true
	}
	if a.timer != nil || !ok || call.GetSinceMs() == a.done {
		return changed
	}
	since := call.GetSinceMs()
	a.since, a.at, a.client = since, since+int64(policy.GetAutoAnswerAfterMs()), client
	a.timer = time.AfterFunc(time.Until(time.UnixMilli(a.at)), func() { a.fire(since) })
	return true
}

func (a *autoAnswer) cancelLocked() {
	if a.timer != nil {
		a.timer.Stop()
	}
	a.timer, a.since, a.at, a.client = nil, 0, 0, ""
}

// forCall is the answer time and client sent with a call.
func (a *autoAnswer) forCall(call *pb.Call) (int64, string) {
	if a == nil || call.GetState() != pb.Call_STATE_RINGING {
		return 0, ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.answered != 0 && a.answered == call.GetSinceMs() {
		return a.answeredAt, a.answeredClient
	}
	if a.timer == nil || a.since != call.GetSinceMs() {
		return 0, ""
	}
	return a.at, a.client
}

// still re-checks everything but the waiting join.
func (a *autoAnswer) still(since int64) bool {
	call, previous := a.s.calls.snapshot()
	if call.GetSinceMs() != since {
		return false
	}
	_, ok := a.eligible(call, previous)
	return ok
}

func (a *autoAnswer) fire(since int64) {
	ok := a.still(since)
	if ok && a.s.config.Audio.Waiting() == 0 {
		// The client joins once it sees the call: give it a moment.
		ok = false
		deadline := time.Now().Add(autoAnswerGrace)
		for time.Now().Before(deadline) && a.still(since) {
			if a.s.config.Audio.Waiting() > 0 {
				ok = true
				break
			}
			time.Sleep(autoAnswerPoll)
		}
	}
	a.mu.Lock()
	current := a.since == since && a.timer != nil && !a.stopped
	at, client := a.at, a.client
	if current {
		a.timer, a.since, a.at, a.client = nil, 0, 0, ""
		a.done = since
		if ok {
			// Sent with the call while it still rings, so the joined client stays.
			a.answered, a.answeredAt, a.answeredClient = since, at, client
		}
	}
	a.mu.Unlock()
	if !current {
		return
	}
	if ok {
		ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
		answered, err := a.s.config.Calls.Answer(ctx)
		cancel()
		if err == nil && answered {
			// The call moving to active is published by itself.
			return
		}
		if err != nil {
			log.Printf("auto-answer: %v", err)
		}
		a.mu.Lock()
		if a.answered == since {
			a.answered, a.answeredAt, a.answeredClient = 0, 0, ""
		}
		a.mu.Unlock()
	}
	// Without an answer time, clients drop the countdown and leave.
	a.s.calls.touch()
}

func (a *autoAnswer) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	a.cancelLocked()
}
