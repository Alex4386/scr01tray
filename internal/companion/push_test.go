//go:build companion

package companion

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/push"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// fakeRelay answers /v1/send with status, and keeps what it got.
type fakeRelay struct {
	*httptest.Server
	status atomic.Int32
	mu     sync.Mutex
	got    []push.RelayRequest
	sigs   []string
	bodies [][]byte
}

func newFakeRelay(t *testing.T) *fakeRelay {
	r := &fakeRelay{}
	r.status.Store(http.StatusAccepted)
	r.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var in push.RelayRequest
		_ = json.Unmarshal(body, &in)
		r.mu.Lock()
		r.got = append(r.got, in)
		r.sigs = append(r.sigs, req.Header.Get(push.SignatureHeader))
		r.bodies = append(r.bodies, body)
		r.mu.Unlock()
		w.WriteHeader(int(r.status.Load()))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *fakeRelay) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func quickRetries(t *testing.T) {
	waits := pushRetryWaits
	pushRetryWaits = []time.Duration{5 * time.Millisecond, 5 * time.Millisecond}
	t.Cleanup(func() { pushRetryWaits = waits })
}

func newTestPush(t *testing.T, relay *fakeRelay) *PushSender {
	p, err := NewPushSender(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if relay != nil {
		p.client = relay.Client()
	}
	return p
}

func target(id string, relay string, key []byte) *pb.PushTarget {
	return &pb.PushTarget{ClientId: id, ClientName: "iPhone", Relay: relay, Handle: "handle-" + id + "-secret",
		SealKey: key, ExpiresMs: time.Now().Add(24 * time.Hour).UnixMilli()}
}

func ringingCall(id string) *pb.Call {
	return &pb.Call{Id: id, State: pb.Call_STATE_RINGING, Incoming: true, Number: "01012345678", DisplayNumber: "010-1234-5678"}
}

func TestPushKeyAndTargetsPersist(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPushSender(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, pushKeyFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", info, err)
	}
	key := make([]byte, 32)
	if err := p.Register(target("a", "https://relay.example", key)); err != nil {
		t.Fatal(err)
	}
	expired := target("old", "https://relay.example", key)
	if err := p.Register(expired); err != nil {
		t.Fatal(err)
	}
	// Expire it on disk.
	p.mu.Lock()
	p.targets[1].ExpiresMs = time.Now().Add(-time.Minute).UnixMilli()
	_ = p.persistLocked()
	p.mu.Unlock()
	if info, err := os.Stat(filepath.Join(dir, pushTargetsFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("targets file: %v %v", info, err)
	}

	again, err := NewPushSender(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.PublicKey() != p.PublicKey() {
		t.Error("a new key")
	}
	if targets := again.Targets(); len(targets) != 1 || targets[0].ClientId != "a" || targets[0].Handle != "" || targets[0].SealKey != nil {
		t.Errorf("targets: %v", targets)
	}
}

func TestPushNinthTargetReplacesTheOldest(t *testing.T) {
	p := newTestPush(t, nil)
	now := time.Now()
	for i := 0; i < maxPushTargets+1; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		p.now = func() time.Time { return at }
		if err := p.Register(target(strconv.Itoa(i), "https://relay.example", make([]byte, 32))); err != nil {
			t.Fatal(err)
		}
	}
	targets := p.Targets()
	if len(targets) != maxPushTargets {
		t.Fatalf("%d targets", len(targets))
	}
	for _, tg := range targets {
		if tg.ClientId == "0" {
			t.Error("the oldest is still there")
		}
	}
	// Registering again replaces, not adds.
	_ = p.Register(target("3", "https://relay.example", make([]byte, 32)))
	if len(p.Targets()) != maxPushTargets {
		t.Error("a second target for one client")
	}
}

func TestPushRegisterChecks(t *testing.T) {
	p := newTestPush(t, nil)
	good := func() *pb.PushTarget { return target("c", "https://relay.example", make([]byte, 32)) }
	for name, change := range map[string]func(*pb.PushTarget){
		"no client":     func(t *pb.PushTarget) { t.ClientId = "" },
		"long client":   func(t *pb.PushTarget) { t.ClientId = strings.Repeat("x", 65) },
		"control chars": func(t *pb.PushTarget) { t.ClientId = "a\nb" },
		"no handle":     func(t *pb.PushTarget) { t.Handle = "" },
		"short key":     func(t *pb.PushTarget) { t.SealKey = make([]byte, 16) },
		"expired":       func(t *pb.PushTarget) { t.ExpiresMs = time.Now().Add(-time.Second).UnixMilli() },
		"http relay":    func(t *pb.PushTarget) { t.Relay = "http://relay.example" },
		"no relay":      func(t *pb.PushTarget) { t.Relay = "" },
		"long name":     func(t *pb.PushTarget) { t.ClientName = strings.Repeat("n", 65) },
	} {
		tg := good()
		change(tg)
		if err := p.Register(tg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := p.Register(good()); err != nil {
		t.Error(err)
	}
	if err := p.Register(nil); err == nil {
		t.Error("nil accepted")
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	var buffer bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(b []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buffer.Write(b) }))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buffer
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestPushOnRing(t *testing.T) {
	logs := captureLog(t)
	relay := newFakeRelay(t)
	p := newTestPush(t, relay)
	keyA, _ := push.NewKey()
	keyB, _ := push.NewKey()
	_ = p.Register(target("a", relay.URL, keyA))
	_ = p.Register(target("b", relay.URL, keyB))

	p.CallChanged(ringingCall("call1"), pb.Call_STATE_IDLE, true)
	p.wait()
	if relay.count() != 2 {
		t.Fatalf("%d sends", relay.count())
	}
	// The same id again: no second push.
	p.CallChanged(ringingCall("call1"), pb.Call_STATE_IDLE, true)
	p.wait()
	if relay.count() != 2 {
		t.Fatalf("pushed twice: %d", relay.count())
	}

	public := ed25519.PublicKey(nil)
	if raw, err := base64.RawURLEncoding.DecodeString(p.PublicKey()); err == nil {
		public = raw
	}
	relay.mu.Lock()
	defer relay.mu.Unlock()
	opened := 0
	for i, in := range relay.got {
		if !in.High || !in.Once || in.Handle == "" {
			t.Errorf("request %+v", in)
		}
		// t=<unix>,s=<sig of ts.body>
		ts, sig, _ := strings.Cut(strings.TrimPrefix(relay.sigs[i], "t="), ",s=")
		raw, _ := base64.RawURLEncoding.DecodeString(sig)
		if !ed25519.Verify(public, append([]byte(ts+"."), relay.bodies[i]...), raw) {
			t.Error("signature does not verify")
		}
		sealed, _ := base64.RawURLEncoding.DecodeString(in.Sealed)
		for _, key := range [][]byte{keyA, keyB} {
			plain, err := push.Open(key, sealed)
			if err != nil {
				continue
			}
			message := &pb.CallPush{}
			if proto.Unmarshal(plain, message) != nil || message.CallId != "call1" || message.Number != "01012345678" || !message.CallAudio || message.SentMs == 0 {
				t.Errorf("push %v", message)
			}
			opened++
		}
	}
	if opened != 2 {
		t.Errorf("%d opened", opened)
	}
	text := logs.String()
	for _, secret := range []string{"01012345678", "010-1234-5678", "1234", "handle-", "secret"} {
		if strings.Contains(text, secret) {
			t.Errorf("the log has %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, "push: "+targetID("a")+" ok") {
		t.Errorf("log: %s", text)
	}
}

func TestPushOnlyForANewIncomingRing(t *testing.T) {
	relay := newFakeRelay(t)
	p := newTestPush(t, relay)
	_ = p.Register(target("a", relay.URL, make([]byte, 32)))
	outgoing := ringingCall("o")
	outgoing.Incoming = false
	active := ringingCall("x")
	active.State = pb.Call_STATE_ACTIVE
	for name, c := range map[string]struct {
		call     *pb.Call
		previous pb.Call_State
		carries  bool
	}{
		"call waiting":  {ringingCall("w"), pb.Call_STATE_ACTIVE, true},
		"outgoing":      {outgoing, pb.Call_STATE_IDLE, true},
		"no call audio": {ringingCall("n"), pb.Call_STATE_IDLE, false},
		"no id":         {ringingCall(""), pb.Call_STATE_IDLE, true},
		"not ringing":   {active, pb.Call_STATE_RINGING, true},
		"nil":           {nil, pb.Call_STATE_IDLE, true},
	} {
		p.CallChanged(c.call, c.previous, c.carries)
		p.wait()
		if relay.count() != 0 {
			t.Fatalf("%s: pushed", name)
		}
	}
	var none *PushSender
	none.CallChanged(ringingCall("z"), pb.Call_STATE_IDLE, true)
}

func TestPushRelayAnswers(t *testing.T) {
	quickRetries(t)
	for _, tc := range []struct {
		status  int
		sends   int
		kept    bool
		result  string
		ringing bool
	}{
		{http.StatusGone, 1, false, "", true},
		{http.StatusInternalServerError, 3, true, "unreachable", true},
		{http.StatusInternalServerError, 1, true, "unreachable", false},
		{http.StatusUnauthorized, 1, true, "refused", true},
		{http.StatusTooManyRequests, 1, true, "refused", true},
		{http.StatusBadRequest, 1, true, "refused", true},
	} {
		relay := newFakeRelay(t)
		relay.status.Store(int32(tc.status))
		p := newTestPush(t, relay)
		pushPersistGap = 0
		ringing := tc.ringing
		p.SetRinging(func(string) bool { return ringing })
		_ = p.Register(target("a", relay.URL, make([]byte, 32)))
		p.CallChanged(ringingCall("c"), pb.Call_STATE_UNSPECIFIED, true)
		p.wait()
		if relay.count() != tc.sends {
			t.Errorf("%d (ringing %t): %d sends, want %d", tc.status, tc.ringing, relay.count(), tc.sends)
		}
		targets := p.Targets()
		if (len(targets) == 1) != tc.kept {
			t.Errorf("%d: kept %v", tc.status, targets)
		}
		if tc.kept && targets[0].LastResult != tc.result {
			t.Errorf("%d: result %q", tc.status, targets[0].LastResult)
		}
		// What is on disk agrees.
		again, _ := NewPushSender(p.dataDir)
		if (len(again.Targets()) == 1) != tc.kept {
			t.Errorf("%d: on disk %v", tc.status, again.Targets())
		}
	}
	pushPersistGap = time.Minute
}

func TestPushRemoveAll(t *testing.T) {
	p := newTestPush(t, nil)
	_ = p.Register(target("a", "https://relay.example", make([]byte, 32)))
	_ = p.Register(target("b", "https://relay.example", make([]byte, 32)))
	if !p.Unregister("a") || p.Unregister("a") {
		t.Error("unregister")
	}
	p.RemoveAll()
	if len(p.Targets()) != 0 {
		t.Error("left")
	}
}

func TestStampCallID(t *testing.T) {
	ring := &pb.Call{State: pb.Call_STATE_RINGING, Incoming: true}
	StampCallID(nil, ring)
	if len(ring.Id) != 32 {
		t.Fatalf("ringing id %q", ring.Id)
	}
	active := &pb.Call{State: pb.Call_STATE_ACTIVE, Incoming: true}
	StampCallID(ring, active)
	if active.Id != ring.Id {
		t.Error("not kept from ringing to active")
	}
	held := &pb.Call{State: pb.Call_STATE_ACTIVE, Id: "from the app"}
	StampCallID(active, held)
	if held.Id != ring.Id {
		t.Error("not kept while active")
	}
	idle := &pb.Call{State: pb.Call_STATE_IDLE, Id: "x"}
	StampCallID(active, idle)
	if idle.Id != "" {
		t.Error("an id on idle")
	}
	next := &pb.Call{State: pb.Call_STATE_RINGING, Incoming: true}
	StampCallID(idle, next)
	if next.Id == "" || next.Id == ring.Id {
		t.Error("not a new id after idle")
	}
	StampCallID(nil, nil)
}

func TestSigningOutASessionRemovesItsPushTarget(t *testing.T) {
	p := newTestPush(t, nil)
	key := make([]byte, 32)
	s := &Server{sessions: &sessions{}, config: Config{Push: p}}
	phone := s.sessions.start("iPhone", false)
	mac := s.sessions.start("Mac", false)
	for _, id := range []string{"phone", "shared"} {
		if err := p.Register(target(id, "https://relay.example", key)); err != nil {
			t.Fatal(err)
		}
		s.sessions.bindPush(phone, id)
	}
	if err := p.Register(target("mac", "https://relay.example", key)); err != nil {
		t.Fatal(err)
	}
	s.sessions.bindPush(mac, "mac")
	s.sessions.bindPush(mac, "shared")

	var phoneID string
	for _, info := range s.Sessions() {
		if info.Name == "iPhone" {
			phoneID = info.ID
		}
	}
	s.SignOut(phoneID)
	left := map[string]bool{}
	for _, t := range p.Targets() {
		left[t.ClientId] = true
	}
	// "shared" is still registered through the Mac's session.
	if left["phone"] || !left["shared"] || !left["mac"] {
		t.Fatalf("after signing out the iPhone: %v", left)
	}
	s.SignOutAll()
	if n := len(p.Targets()); n != 0 {
		t.Fatalf("after Sign Out All: %d targets", n)
	}
}
