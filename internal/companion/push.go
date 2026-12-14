//go:build companion

package companion

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode"

	"github.com/Alex4386/scr01tray/internal/push"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Files the push sender keeps in the data dir, 0600.
const (
	pushKeyFile     = "push.key"
	pushTargetsFile = "push-targets.pb"
)

// Push limits and timing; variables so tests can shorten them.
var (
	maxPushTargets = 8
	pushRetryWaits = []time.Duration{time.Second, 2 * time.Second}
	pushedKeep     = 10 * time.Minute
	pushPersistGap = time.Minute
)

// PushSender rings clients' iPhones when a call comes in: for each registered
// target, a CallPush sealed with the target's key and signed with the companion's
// Ed25519 key, through the inaba push relay. It outlives servers.
type PushSender struct {
	dataDir string
	key     ed25519.PrivateKey
	client  *http.Client
	now     func() time.Time
	// ringing says whether the call with that id still rings: retries stop when not.
	ringing func(id string) bool
	// foreground says whether the client with that id is in the foreground with a
	// live calls stream: it is not pushed (the stream shows the call).
	foreground func(clientID string) bool

	mu          sync.Mutex
	targets     []*pb.PushTarget
	pushed      map[string]time.Time
	lastPersist time.Time
	dirty       bool
	wg          sync.WaitGroup
}

// NewPushSender loads the key (made on first use) and the targets from dataDir.
func NewPushSender(dataDir string) (*PushSender, error) {
	key, err := loadPushKey(dataDir)
	if err != nil {
		return nil, err
	}
	p := &PushSender{
		dataDir: dataDir, key: key, now: time.Now, pushed: map[string]time.Time{},
		client:     &http.Client{Timeout: 8 * time.Second},
		ringing:    func(string) bool { return true },
		foreground: notForeground,
	}
	if data, err := os.ReadFile(filepath.Join(dataDir, pushTargetsFile)); err == nil {
		loaded := &pb.PushTargets{}
		if proto.Unmarshal(data, loaded) == nil {
			now := p.now().UnixMilli()
			for _, t := range loaded.Targets {
				if t.ExpiresMs > now {
					p.targets = append(p.targets, t)
				}
			}
		}
	}
	return p, nil
}

// SetRinging is how the sender learns whether a call still rings.
func (p *PushSender) SetRinging(ringing func(id string) bool) {
	p.mu.Lock()
	p.ringing = ringing
	p.mu.Unlock()
}

func loadPushKey(dataDir string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dataDir, pushKeyFile)
	if seed, err := os.ReadFile(path); err == nil && len(seed) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(seed), nil
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, key.Seed()); err != nil {
		return nil, err
	}
	return key, nil
}

func notForeground(string) bool { return false }

// SetForeground is how the sender learns which clients are in the foreground with a
// live calls stream (Server.InForeground); nil: none. It is called without the
// sender's lock held, so it may take other locks.
func (p *PushSender) SetForeground(foreground func(clientID string) bool) {
	if foreground == nil {
		foreground = notForeground
	}
	p.mu.Lock()
	p.foreground = foreground
	p.mu.Unlock()
}

// PublicKey is the companion's Ed25519 public key, base64url without padding: what a
// client registers its push token with at the relay.
func (p *PushSender) PublicKey() string {
	return base64.RawURLEncoding.EncodeToString(p.key.Public().(ed25519.PublicKey))
}

// targetID names a target in logs: the first 6 hex of SHA-256(client_id).
func targetID(clientID string) string {
	sum := sha256.Sum256([]byte(clientID))
	return hex.EncodeToString(sum[:3])
}

func printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// checkTarget says what is wrong with a target a client registers.
func checkTarget(t *pb.PushTarget, now time.Time) error {
	switch {
	case t == nil:
		return errors.New("no target")
	case len(t.ClientId) == 0 || len(t.ClientId) > 64 || !printable(t.ClientId):
		return errors.New("client_id is 1 to 64 printable characters")
	case len(t.Handle) == 0 || len(t.Handle) > 1024:
		return errors.New("handle is 1 to 1024 characters")
	case len(t.SealKey) != push.KeySize:
		return errors.New("seal_key is 32 bytes")
	case t.ExpiresMs <= now.UnixMilli():
		return errors.New("expires_ms has passed")
	case len(t.ClientName) > 64:
		return errors.New("client_name is at most 64 characters")
	}
	return push.CheckRelay(t.Relay)
}

// Register adds a target, or replaces the client's. A ninth replaces the oldest.
func (p *PushSender) Register(t *pb.PushTarget) error {
	if err := checkTarget(t, p.now()); err != nil {
		return err
	}
	t = proto.Clone(t).(*pb.PushTarget)
	t.RegisteredMs, t.LastSentMs, t.LastResult = p.now().UnixMilli(), 0, ""
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.targets[:0]
	for _, old := range p.targets {
		if old.ClientId != t.ClientId {
			kept = append(kept, old)
		}
	}
	p.targets = kept
	if len(p.targets) >= maxPushTargets {
		sort.Slice(p.targets, func(i, j int) bool { return p.targets[i].RegisteredMs < p.targets[j].RegisteredMs })
		p.targets = p.targets[len(p.targets)-maxPushTargets+1:]
	}
	p.targets = append(p.targets, t)
	log.Printf("push: %s registered", targetID(t.ClientId))
	return p.persistLocked()
}

// Unregister removes the client's target.
func (p *PushSender) Unregister(clientID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	removed := p.removeLocked(clientID)
	if removed {
		_ = p.persistLocked()
	}
	return removed
}

func (p *PushSender) removeLocked(clientID string) bool {
	for i, t := range p.targets {
		if t.ClientId == clientID {
			p.targets = append(p.targets[:i], p.targets[i+1:]...)
			return true
		}
	}
	return false
}

// RemoveAll forgets every target (Sign Out All).
func (p *PushSender) RemoveAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.targets = nil
	_ = p.persistLocked()
}

// Targets are copies without handle and seal key, for the companion's screen.
func (p *PushSender) Targets() []*pb.PushTarget {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*pb.PushTarget, 0, len(p.targets))
	for _, t := range p.targets {
		c := proto.Clone(t).(*pb.PushTarget)
		c.Handle, c.SealKey = "", nil
		out = append(out, c)
	}
	return out
}

func (p *PushSender) persistLocked() error {
	data, err := proto.Marshal(&pb.PushTargets{Targets: p.targets})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.dataDir, 0o700); err != nil {
		return err
	}
	p.lastPersist, p.dirty = p.now(), false
	return writeFileAtomic(filepath.Join(p.dataDir, pushTargetsFile), data)
}

// CallChanged pushes a call that starts ringing to every target, once per call id:
// an incoming call, not call waiting (previous idle), and only when the companion
// carries its audio (carries), since answering on an iPhone without it would answer
// into silence. It does not wait for the network.
func (p *PushSender) CallChanged(call *pb.Call, previous pb.Call_State, carries bool) {
	if p == nil || call == nil || call.State != pb.Call_STATE_RINGING || !call.Incoming || call.Id == "" || !carries {
		return
	}
	if previous != pb.Call_STATE_IDLE && previous != pb.Call_STATE_UNSPECIFIED {
		return
	}
	now := p.now()
	p.mu.Lock()
	for id, at := range p.pushed {
		if now.Sub(at) > pushedKeep {
			delete(p.pushed, id)
		}
	}
	if _, done := p.pushed[call.Id]; done {
		p.mu.Unlock()
		return
	}
	p.pushed[call.Id] = now
	var targets []*pb.PushTarget
	for _, t := range p.targets {
		if t.ExpiresMs > now.UnixMilli() {
			targets = append(targets, proto.Clone(t).(*pb.PushTarget))
		}
	}
	ringing := p.ringing
	foreground := p.foreground
	p.mu.Unlock()
	// After p.mu: foreground takes the server's locks. The call id stays in pushed
	// either way: one decision per call.
	sending := targets[:0]
	for _, t := range targets {
		if foreground != nil && foreground(t.ClientId) {
			log.Printf("push: %s skipped: in the foreground", targetID(t.ClientId))
			continue
		}
		sending = append(sending, t)
	}
	targets = sending
	message := &pb.CallPush{
		CallId: call.Id, Number: call.Number, DisplayNumber: call.DisplayNumber,
		SinceMs: call.SinceMs, CallAudio: carries,
	}
	for _, t := range targets {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.sendOne(t, message, ringing)
		}()
	}
}

// wait waits for the pushes in flight (tests).
func (p *PushSender) wait() { p.wg.Wait() }

func (p *PushSender) sendOne(t *pb.PushTarget, message *pb.CallPush, ringing func(string) bool) {
	tid := targetID(t.ClientId)
	attempts := len(pushRetryWaits) + 1
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			time.Sleep(pushRetryWaits[attempt-1])
			if !ringing(message.CallId) {
				log.Printf("push: %s stopped: the call no longer rings", tid)
				p.record(t.ClientId, "unreachable")
				return
			}
		}
		err = p.sendOnce(t, message)
		if err == nil || !push.Temporary(err) {
			break
		}
	}
	result := "ok"
	switch {
	case err == nil:
		log.Printf("push: %s ok", tid)
	case errors.Is(err, push.ErrGone):
		result = "gone"
		log.Printf("push: %s gone, removed", tid)
	case errors.Is(err, push.ErrUnauthorized):
		result = "refused"
		log.Printf("push: %s refused (401)", tid)
	case errors.Is(err, push.ErrRateLimited):
		result = "refused"
		log.Printf("push: %s rate limited", tid)
	case errors.Is(err, push.ErrRejected):
		result = "refused"
		log.Printf("push: %s refused (400)", tid)
	case push.Temporary(err):
		result = "unreachable"
		log.Printf("push: %s unreachable after %d tries", tid, attempts)
	default:
		result = "refused"
		log.Printf("push: %s not sent", tid)
	}
	p.record(t.ClientId, result)
}

func (p *PushSender) sendOnce(t *pb.PushTarget, message *pb.CallPush) error {
	m := proto.Clone(message).(*pb.CallPush)
	m.SentMs = p.now().UnixMilli()
	plain, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	sealed, err := push.Seal(t.SealKey, plain)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return push.Send(ctx, p.client, t.Relay, p.key, push.RelayRequest{
		Handle: t.Handle, Sealed: base64.RawURLEncoding.EncodeToString(sealed), High: true, Once: true,
	})
}

// record keeps how the last push to a target went; a gone target is removed. The
// file is written on removal, and otherwise at most once a minute.
func (p *PushSender) record(clientID, result string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if result == "gone" {
		if p.removeLocked(clientID) {
			_ = p.persistLocked()
		}
		return
	}
	for _, t := range p.targets {
		if t.ClientId == clientID {
			t.LastSentMs, t.LastResult = p.now().UnixMilli(), result
			p.dirty = true
		}
	}
	if p.dirty && p.now().Sub(p.lastPersist) >= pushPersistGap {
		_ = p.persistLocked()
	}
}
