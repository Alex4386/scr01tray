//go:build companion

package companion

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/rtprelay"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// What Ready says while call audio is not there.
const (
	needsRoot      = "Needs root: allow the companion in KernelSU"
	waitingForCall = "Waiting for the call to end"
	nextCall       = "Call audio starts with the next call"
	settingUp      = "Setting up call audio"
)

// Call audio timing; variables so tests can shorten them.
var (
	firstPass   = 5 * time.Second
	helperRetry = 30 * time.Second
	helloWait   = 5 * time.Second
	joinWait    = 10 * time.Second
	// ringJoinWait bounds a join made while the call rings, or is active before media.
	ringJoinWait = 60 * time.Second
)

// errCallEnded ends a join whose call ended before media started: the stream ends OK.
var errCallEnded = errors.New("the call ended")

// AudioConfig is what the call audio engine needs.
type AudioConfig struct {
	Codecs voice.Codecs
	// Helper is libscr01pty.so, run as `helper voice` under su.
	Helper string
	// OverlayAPK is the voice overlay the app ships, copied to its data directory.
	OverlayAPK string
	Shell      Shell
	Root       func(context.Context) bool
	// StartHelper defaults to running Helper under su.
	StartHelper func(ctx context.Context, helper string) (*rtprelay.Client, error)
	// Every is how often the engine checks itself when nothing happens: 60 s.
	Every time.Duration
}

// CallAudio is the call audio engine: the voice helper, setting up the SCR01, and a
// voice.Session for each call it can take. It outlives servers.
type CallAudio struct {
	cfg     AudioConfig
	setup   *voiceSetup
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	stopped chan struct{}

	mu         sync.Mutex
	call       *pb.Call
	helper     *voiceHelper
	lastStart  time.Time
	helperErr  string
	noRoot     bool
	setupOK    bool
	setupInfo  string
	testOK     bool
	testInfo   string
	keepalive  []byte
	failed     string
	imsChanged bool
	// unarmed: the active call began without sipserverDebug, so the modem has its media.
	unarmed bool
	session *callSession
	// started closes when a session starts.
	started chan struct{}
	// changed closes on every SetCall.
	changed chan struct{}
	// preparing: the network moves for an outgoing call, so nothing is set up.
	preparing bool
	// waiting counts joins blocked on a ringing call.
	waiting int
}

// voiceHelper is one run of the helper.
type voiceHelper struct {
	client    *rtprelay.Client
	hello     chan struct{}
	helloOnce sync.Once
	helloSeen bool
	armed     bool
	// armErr is why the last arm failed, until one works.
	armErr string
}

func (h *voiceHelper) saidHello() { h.helloOnce.Do(func() { close(h.hello) }) }

// NewCallAudio starts the engine. It first checks itself 5 s later.
func NewCallAudio(cfg AudioConfig) *CallAudio {
	if cfg.StartHelper == nil {
		cfg.StartHelper = startVoiceHelper
	}
	if cfg.Every <= 0 {
		cfg.Every = time.Minute
	}
	if cfg.Root == nil {
		cfg.Root = HasRoot
	}
	if cfg.Shell == nil {
		cfg.Shell = RootShell
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &CallAudio{
		cfg:     cfg,
		setup:   &voiceSetup{shell: cfg.Shell, overlayAPK: cfg.OverlayAPK},
		ctx:     ctx,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		stopped: make(chan struct{}),
		call:    &pb.Call{State: pb.Call_STATE_IDLE},
		started: make(chan struct{}),
		changed: make(chan struct{}),
	}
	go a.supervise()
	return a
}

// Recheck runs a pass soon, e.g. once root is granted.
func (a *CallAudio) Recheck() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Stop stops the engine and closes the helper's stdin: the helper finishes any
// call, disarms and exits by itself.
func (a *CallAudio) Stop() {
	a.cancel()
	<-a.stopped
	a.mu.Lock()
	h, session := a.helper, a.session
	a.helper, a.session = nil, nil
	a.mu.Unlock()
	if session != nil {
		session.cancel()
		session.end(status.Error(codes.Unavailable, "the companion stopped"))
	}
	if h != nil {
		_ = h.client.Close()
	}
}

// Ready says whether CallAudio can be joined, or why not. It is cheap.
func (a *CallAudio) Ready() (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readyLocked()
}

func (a *CallAudio) readyLocked() (bool, string) {
	switch {
	case a.noRoot:
		return false, needsRoot
	case a.helper == nil && a.helperErr != "":
		return false, "Voice helper: " + a.helperErr
	case a.helper == nil:
		return false, settingUp
	case a.failed != "":
		return false, a.failed
	case !a.setupOK && a.setupInfo != "":
		return false, a.setupInfo
	case !a.testOK && a.testInfo != "":
		return false, a.testInfo
	case !a.helper.armed && a.helper.armErr == "resetprop missing":
		return false, "Needs KernelSU's or Magisk's resetprop"
	case !a.helper.armed && a.helper.armErr != "":
		return false, "Couldn't set up call audio: " + a.helper.armErr
	case !a.setupOK || !a.testOK || !a.helper.armed:
		return false, settingUp
	}
	return true, ""
}

func busy(call *pb.Call) bool { return busyState(call.GetState()) }

func busyState(state pb.Call_State) bool {
	return state == pb.Call_STATE_RINGING || state == pb.Call_STATE_ACTIVE
}

func (a *CallAudio) idle() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !busy(a.call) && !a.preparing
}

// SetPreparing holds off setup while the network moves for an outgoing call.
func (a *CallAudio) SetPreparing(on bool) {
	a.mu.Lock()
	was := a.preparing
	a.preparing = on
	a.mu.Unlock()
	if was && !on {
		a.Recheck()
	}
}

// Waiting is how many joins wait for the ringing call to be answered.
func (a *CallAudio) Waiting() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.waiting
}

// Carries says whether the current or next call's audio can be joined: a session
// runs, or call audio is ready and armed.
func (a *CallAudio) Carries() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session != nil {
		return true
	}
	ready, _ := a.readyLocked()
	return ready && !a.unarmed
}

// SetCall is the call as Android reports it: media starts when it becomes active
// with sipserverDebug armed, and stops when the call ends.
func (a *CallAudio) SetCall(call *pb.Call) {
	if call == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	wasBusy := busy(a.call)
	a.call = proto.Clone(call).(*pb.Call)
	close(a.changed)
	a.changed = make(chan struct{})
	if call.State == pb.Call_STATE_ACTIVE {
		if h := a.helper; h != nil && h.helloSeen && !h.armed {
			a.unarmed = true
		}
		a.startMediaLocked()
		return
	}
	if call.State == pb.Call_STATE_RINGING && a.session != nil {
		// Call waiting: Android says ringing while the active call goes on.
		return
	}
	a.unarmed = false
	a.stopMediaLocked()
	if wasBusy && !busy(call) {
		// Work put off during the call.
		a.Recheck()
	}
}

func (a *CallAudio) startMediaLocked() {
	h := a.helper
	if a.session != nil || h == nil || !h.armed || a.unarmed || a.call.GetState() != pb.Call_STATE_ACTIVE {
		return
	}
	if err := h.client.MediaOn(); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	cs := &callSession{cancel: cancel, helper: h, mixer: voice.NewMixer(),
		down: make(chan voice.Datagram, 256), listeners: map[*listener]struct{}{}}
	cs.session = voice.NewSession(helperLink{client: h.client, down: cs.down}, a.cfg.Codecs, cs.mixer, cs.pcm, cs.setStatus)
	a.session = cs
	close(a.started)
	a.started = make(chan struct{})
	go func() {
		err := cs.session.Run(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.session != cs {
			return
		}
		// It ended by itself: the helper went away mid-call.
		a.session = nil
		if err != nil {
			a.failed = "Call audio stopped during the call"
		}
		cs.end(status.Error(codes.Unavailable, "call audio stopped"))
	}()
}

func (a *CallAudio) stopMediaLocked() {
	cs := a.session
	if cs == nil {
		return
	}
	a.session = nil
	cs.cancel()
	if a.helper == cs.helper {
		_ = cs.helper.client.MediaOff()
	}
	cs.end(nil)
}

// events handles one helper's frames until it exits.
func (a *CallAudio) events(h *voiceHelper) {
	defer h.saidHello()
	for event := range h.client.Events() {
		switch event.Kind {
		case rtprelay.KindHello:
			hello := rtprelay.ParseHello(event.Payload)
			a.mu.Lock()
			h.helloSeen, h.armed = true, hello.Armed
			a.armedLocked(h)
			a.mu.Unlock()
			h.saidHello()
		case rtprelay.KindProp:
			a.mu.Lock()
			h.armed = len(event.Payload) == 1 && event.Payload[0] == 1
			if h.armed {
				h.armErr = ""
			}
			a.armedLocked(h)
			a.mu.Unlock()
		case rtprelay.KindIMS:
			a.mu.Lock()
			a.imsChanged = true
			a.mu.Unlock()
			a.Recheck()
		case rtprelay.KindPacket:
			a.mu.Lock()
			if cs := a.session; cs != nil && cs.helper == h {
				select {
				case cs.down <- voice.Datagram{Port: event.Port, Packet: event.Payload}:
				default:
				}
			}
			a.mu.Unlock()
		case rtprelay.KindError:
			text := string(event.Payload)
			if len(text) > 200 {
				text = text[:200]
			}
			log.Printf("voice helper: %s", text)
			// A call being up is no failure: arming waits for the next pass.
			if reason, ok := strings.CutPrefix(text, "arm: "); ok && reason != "a call is up" {
				a.mu.Lock()
				h.armErr = reason
				a.mu.Unlock()
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if cs := a.session; cs != nil && cs.helper == h {
		close(cs.down)
	}
	if a.helper == h {
		a.helper = nil
		a.helperErr = "it stopped"
	}
}

// armedLocked starts media for an active call once armed; an active call that is
// known not armed started with the modem taking its media.
func (a *CallAudio) armedLocked(h *voiceHelper) {
	if a.helper != h || a.call.GetState() != pb.Call_STATE_ACTIVE {
		return
	}
	if !h.armed && a.session == nil {
		a.unarmed = true
		return
	}
	a.startMediaLocked()
}

func (a *CallAudio) supervise() {
	defer close(a.stopped)
	timer := time.NewTimer(firstPass)
	defer timer.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-timer.C:
		case <-a.wake:
		}
		a.pass()
		timer.Reset(a.cfg.Every)
	}
}

// pass keeps the helper running and, while no call is up, the SCR01 set up, the
// codecs tested and sipserverDebug armed.
func (a *CallAudio) pass() {
	ctx := a.ctx
	if !a.cfg.Root(ctx) {
		a.mu.Lock()
		a.noRoot = true
		if busy(a.call) {
			// The helper is root already: a failed su check must not cut a call's audio.
			a.mu.Unlock()
			return
		}
		h := a.helper
		a.helper = nil
		a.mu.Unlock()
		if h != nil {
			_ = h.client.Disarm()
			_ = h.client.Close()
		}
		return
	}
	h := a.ensureHelper(ctx)
	if h == nil || !a.idle() {
		return
	}

	a.mu.Lock()
	failed, kick := a.failed != "", a.imsChanged
	a.imsChanged = false
	a.mu.Unlock()
	if failed {
		// Start over: tested and armed again below, or left disarmed.
		_ = h.client.Disarm()
		a.mu.Lock()
		a.failed, a.testOK, h.armed = "", false, false
		a.mu.Unlock()
	}

	ok, info := a.setup.run(ctx, a.idle)
	if kick && a.idle() {
		a.setup.kick(ctx)
	}
	a.mu.Lock()
	a.setupOK, a.setupInfo = ok, info
	tested := a.testOK
	a.mu.Unlock()
	if !tested {
		keepalive, err := a.selfTest()
		a.mu.Lock()
		if err != nil {
			a.testInfo = "AMR-WB codec unavailable: " + err.Error()
		} else {
			a.testOK, a.testInfo, a.keepalive = true, "", keepalive
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	tested, keepalive, armed, alive := a.testOK, a.keepalive, h.armed, a.helper == h
	a.mu.Unlock()
	if !alive || !a.idle() {
		return
	}
	if tested {
		_ = h.client.KeepAlive(keepalive)
	}
	switch {
	case ok && tested && !armed:
		_ = h.client.Arm()
	case !(ok && tested) && armed:
		_ = h.client.Disarm()
	}
}

// ensureHelper starts the helper when none runs, at most once per helperRetry, and
// waits a little for its hello. Starting it during a call is safe: it changes
// nothing until told to.
func (a *CallAudio) ensureHelper(ctx context.Context) *voiceHelper {
	a.mu.Lock()
	a.noRoot = false
	h := a.helper
	start := h == nil && time.Since(a.lastStart) >= helperRetry
	if start {
		a.lastStart = time.Now()
	}
	a.mu.Unlock()
	if !start {
		return h
	}
	client, err := a.cfg.StartHelper(ctx, a.cfg.Helper)
	a.mu.Lock()
	if err != nil {
		a.helperErr = err.Error()
		a.mu.Unlock()
		return nil
	}
	h = &voiceHelper{client: client, hello: make(chan struct{})}
	a.helper, a.helperErr = h, ""
	a.testOK, a.testInfo, a.keepalive = false, "", nil
	a.mu.Unlock()
	go a.events(h)
	timer := time.NewTimer(helloWait)
	defer timer.Stop()
	select {
	case <-h.hello:
	case <-timer.C:
	case <-ctx.Done():
	}
	return h
}

// selfTest encodes silence and decodes it once. The last frame of silence becomes
// the helper's keepalive, so a call with no one listening still has an uplink.
func (a *CallAudio) selfTest() ([]byte, error) {
	if a.cfg.Codecs == nil {
		return nil, errors.New("none in this build")
	}
	enc, err := a.cfg.Codecs.Encoder(voice.BitRates[2])
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	silence := make([]byte, voice.FramePCMBytes)
	var last *voice.Frame
	for i := 0; i < 15; i++ {
		outs, err := enc.Process(silence)
		if err != nil {
			return nil, err
		}
		for _, out := range outs {
			frames, err := voice.ParseStorage(out)
			if err != nil {
				return nil, err
			}
			if len(frames) > 0 {
				last = &frames[len(frames)-1]
			}
		}
	}
	if last == nil {
		return nil, errors.New("the encoder gave nothing")
	}
	dec, err := a.cfg.Codecs.Decoder()
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	if _, err := dec.Process(last.Storage()); err != nil {
		return nil, err
	}
	return voice.PackOctetAligned(voice.NoRequest, []voice.Frame{*last}), nil
}

// join adds a listener to the call's audio. With no call yet it waits up to
// joinWait for one; once the call rings or is active, up to ringJoinWait for media.
// errCallEnded when the call it waited for ended.
func (a *CallAudio) join(ctx context.Context) (*listener, error) {
	deadline := time.Now().Add(joinWait)
	sawCall := false
	for {
		a.mu.Lock()
		if cs := a.session; cs != nil {
			a.mu.Unlock()
			return cs.add(), nil
		}
		ready, detail := a.readyLocked()
		unarmed, started, changed, state := a.unarmed, a.started, a.changed, a.call.GetState()
		switch {
		case !ready:
			a.mu.Unlock()
			return nil, status.Error(codes.FailedPrecondition, detail)
		case unarmed:
			a.mu.Unlock()
			return nil, status.Error(codes.FailedPrecondition, nextCall)
		case busy(a.call):
			if !sawCall {
				sawCall = true
				deadline = time.Now().Add(ringJoinWait)
			}
		case sawCall:
			a.mu.Unlock()
			return nil, errCallEnded
		}
		ringing := state == pb.Call_STATE_RINGING
		if ringing {
			a.waiting++
		}
		a.mu.Unlock()

		err := a.waitJoin(ctx, deadline, started, changed)
		if ringing {
			a.mu.Lock()
			a.waiting--
			a.mu.Unlock()
		}
		if err != nil {
			return nil, err
		}
	}
}

// waitJoin waits for media, a call change, the deadline or ctx.
func (a *CallAudio) waitJoin(ctx context.Context, deadline time.Time, started, changed <-chan struct{}) error {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-started:
	case <-changed:
	case <-timer.C:
		return status.Error(codes.FailedPrecondition, "no call")
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
	return nil
}

// helperLink is a voice.Link over the helper.
type helperLink struct {
	client *rtprelay.Client
	down   chan voice.Datagram
}

func (l helperLink) Downlink() <-chan voice.Datagram { return l.down }

func (l helperLink) Uplink(port uint16, payload []byte) error { return l.client.Uplink(port, payload) }
