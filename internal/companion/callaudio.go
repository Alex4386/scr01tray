//go:build companion

package companion

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	"github.com/Alex4386/scr01tray/internal/rtprelay"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// What Ready says while call audio is not there.
const (
	needsRoot = "Needs root: allow the companion in KernelSU"
	// What call audio says without root: the clients show it as it is.
	noRootVoLTE      = "No root: VoLTE setup not applied. Grant root to SCR01 Tray Companion in KernelSU."
	noRootBuildVoLTE = "No root in this build: VoLTE setup not applied. Install the companion's root build."
	waitingForCall   = "Waiting for the call to end"
	// callAudioNotRunning: a root build whose call audio engine is not started.
	callAudioNotRunning = "Call audio is not running"
	nextCall            = "Call audio starts with the next call"
	settingUp           = "Setting up call audio"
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
	// SMSOverlayAPK is its SMS variant (config_sms_capable too), bound while WantSMS.
	SMSOverlayAPK string
	WantSMS       func() bool
	// AfterSetup runs right after the voice setup in each pass, while the phone is
	// idle: the SMS steps (Messaging.AfterSetup). overlayDetail is why the SMS
	// overlay is not bound, when it is not.
	AfterSetup func(ctx context.Context, idle func() bool, voiceOK bool, overlayDetail string)
	Shell      Shell
	Root       func(context.Context) bool
	// StartHelper defaults to running Helper under su.
	StartHelper func(ctx context.Context, helper string) (*rtprelay.Client, error)
	// Every is how often the engine checks itself when nothing happens: 60 s.
	Every time.Duration
	// VoLTESetup says whether VoLTE Calls is on (CallPolicy.volte_setup). Off: the
	// voice setup is only checked, never applied. Nil means on.
	VoLTESetup func() bool
	// Call is the call when the engine starts, if any. It is set before the first
	// pass, so that pass never sets up during it.
	Call *pb.Call
}

// CallAudio is the call audio engine: the voice helper, setting up the SCR01, and a
// voice.Session for each call it can take. It outlives servers.
type CallAudio struct {
	cfg   AudioConfig
	setup *voiceSetup
	// setupLock (one slot) is held by a pass's voice setup and by ReregisterIms, so
	// the two never run together.
	setupLock chan struct{}
	// reregistering: a ReregisterIms runs.
	reregistering atomic.Bool
	// lastIMSRestart and lastPhoneRestart are when ReregisterIms last restarted
	// Samsung IMS and the phone process. Held under setupLock.
	lastIMSRestart, lastPhoneRestart time.Time
	ctx                              context.Context
	cancel                           context.CancelFunc
	wake                             chan struct{}
	stopped                          chan struct{}

	mu        sync.Mutex
	call      *pb.Call
	helper    *voiceHelper
	lastStart time.Time
	helperErr string
	noRoot    bool
	setupOK   bool
	setupInfo string
	testOK    bool
	testInfo  string
	keepalive *voice.Frame
	failed    string
	// lastPass, lastSetup, lastProbe and lastRoot are what was logged last: only
	// changes are logged.
	lastPass  string
	lastSetup string
	lastProbe string
	lastRoot  string
	// noMediaLogged: why media did not start was logged for this call.
	noMediaLogged bool
	imsChanged    bool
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
	// volteOff: VoLTE Calls was off at the last PolicyChanged.
	volteOff bool
	// passOff: the last pass only checked (VoLTE Calls off). Only pass uses it.
	passOff bool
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
		ctx:     ctx,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		stopped: make(chan struct{}),
		call:    &pb.Call{State: pb.Call_STATE_IDLE},
		started: make(chan struct{}),
		changed: make(chan struct{}),

		setupLock: make(chan struct{}, 1),
	}
	if cfg.Call != nil {
		a.call = proto.Clone(cfg.Call).(*pb.Call)
	}
	a.volteOff = !a.volteSetupOn()
	a.setup = &voiceSetup{shell: a.watchProbe(cfg.Shell), overlayAPK: cfg.OverlayAPK,
		smsOverlayAPK: cfg.SMSOverlayAPK, wantSMS: cfg.WantSMS}
	go a.supervise()
	return a
}

// watchProbe logs what each voice probe found when it differs from the last one.
func (a *CallAudio) watchProbe(shell Shell) Shell {
	return func(ctx context.Context, command string) (string, error) {
		output, err := shell(ctx, command)
		if command == voice.ProbeCommand && (err == nil || output != "") {
			a.logChange(&a.lastProbe, "call audio: probe "+probeLine(voice.ParseProbe(output)))
		}
		return output, err
	}
}

// probeLine is a probe in one line: switches, overlay and registration, no IDs.
func probeLine(p voice.Probe) string {
	return fmt.Sprintf("overlay=%t variant=%s smscap=%t ims=%t volte=%t imsRunning=%t registered=%t",
		p.VoiceCapable, overlayVariant(p.BoundSHA), p.SMSCapable, p.IMSEnabled, p.VoLTEEnabled,
		p.IMSPid != "", p.Registered)
}

func overlayVariant(sha string) string {
	switch sha {
	case "":
		return "unknown"
	case voice.StockCinnamonSHA:
		return "stock"
	case voice.OurCinnamonSHA:
		return "ours"
	case voice.OurSMSCinnamonSHA:
		return "ours-sms"
	}
	return "other"
}

// logChange logs line when it differs from *last.
func (a *CallAudio) logChange(last *string, line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if *last != line {
		*last = line
		log.Print(line)
	}
}

// noRootDetail is why call audio is off without root.
func noRootDetail() string {
	if !rootBuild {
		return noRootBuildVoLTE
	}
	return noRootVoLTE
}

// NoCallAudioDetail is why there is no call audio engine at all: a build without
// root, or (root build) one not started.
func NoCallAudioDetail() string {
	if !rootBuild {
		return noRootBuildVoLTE
	}
	return callAudioNotRunning
}

// volteSetupOn says whether VoLTE Calls is on.
func (a *CallAudio) volteSetupOn() bool {
	return a.cfg.VoLTESetup == nil || a.cfg.VoLTESetup()
}

// PolicyChanged is called after the call policy changes. When VoLTE Calls was turned
// on, the setup runs at once; turned off, the next pass only checks.
func (a *CallAudio) PolicyChanged() {
	on := a.volteSetupOn()
	a.mu.Lock()
	changed := a.volteOff == on
	a.volteOff = !on
	a.mu.Unlock()
	if changed {
		a.Recheck()
	}
}

// lockSetup waits for the voice setup's slot; false when ctx ends first.
func (a *CallAudio) lockSetup(ctx context.Context) bool {
	select {
	case a.setupLock <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *CallAudio) unlockSetup() { <-a.setupLock }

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

// VoiceSetup says whether the voice setup (overlay, Samsung IMS's switches) is done,
// or why not: the gate for moving to LTE for a call. Unlike Ready it ignores the
// call audio bridge (helper, codec, arming), which only the Mac's audio needs.
// Before the first pass, and when the switch file can't be read, it says ready:
// the wait for VoLTE on LTE is the real gate then.
func (a *CallAudio) VoiceSetup() (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.noRoot:
		return false, noRootDetail()
	case a.setupOK, a.setupInfo == "", a.setupInfo == imsNoSwitch:
		return true, ""
	}
	return false, a.setupInfo
}

func (a *CallAudio) readyLocked() (bool, string) {
	switch {
	case a.noRoot:
		return false, noRootDetail()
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
	if call.State != a.call.GetState() {
		h := a.helper
		log.Printf("call audio: call %s->%s incoming=%t armed=%t hello=%t unarmed=%t session=%t",
			stateName(a.call.GetState()), stateName(call.State), call.Incoming,
			h != nil && h.armed, h != nil && h.helloSeen, a.unarmed, a.session != nil)
	}
	if !busy(call) {
		a.noMediaLogged = false
	}
	a.call = proto.Clone(call).(*pb.Call)
	a.wakeLocked()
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

// wakeLocked wakes the joins waiting on a change.
func (a *CallAudio) wakeLocked() {
	close(a.changed)
	a.changed = make(chan struct{})
}

func stateName(state pb.Call_State) string {
	return strings.TrimPrefix(state.String(), "STATE_")
}

func (a *CallAudio) startMediaLocked() {
	h := a.helper
	if a.session != nil || a.call.GetState() != pb.Call_STATE_ACTIVE {
		return
	}
	if h == nil || !h.armed || a.unarmed {
		if !a.noMediaLogged {
			a.noMediaLogged = true
			log.Printf("call audio: no media: helper=%t armed=%t unarmed=%t state=%s",
				h != nil, h != nil && h.armed, a.unarmed, stateName(a.call.GetState()))
		}
		return
	}
	if err := h.client.MediaOn(); err != nil {
		log.Printf("call audio: media on failed: %s", errnoName(err))
		// The join gets this at once instead of waiting for media that won't come.
		a.failed = "Couldn't start call audio"
		a.wakeLocked()
		return
	}
	log.Printf("call audio: media on")
	ctx, cancel := context.WithCancel(a.ctx)
	cs := &callSession{cancel: cancel, helper: h, mixer: voice.NewMixer(),
		down: make(chan voice.Datagram, 256), listeners: map[*listener]struct{}{}}
	cs.session = voice.NewSession(helperLink{client: h.client, down: cs.down}, a.cfg.Codecs, cs.mixer, cs.pcm, cs.setStatus)
	if a.keepalive != nil {
		cs.session.SetKeepalive(*a.keepalive)
	}
	cs.session.SetStats(func(line string) { log.Printf("call audio: %s", model.MaskDigits(line)) })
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
		case rtprelay.KindStats:
			text := string(event.Payload)
			if len(text) > 400 {
				text = text[:400]
			}
			log.Printf("voice helper: stats %s", model.MaskDigits(text))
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
			log.Printf("voice helper: %s", model.MaskDigits(text))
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
		a.logChange(&a.lastRoot, "call audio: no root: VoLTE setup not applied")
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
	// Without the helper (it failed to start, or waits for its retry) the device
	// steps still run: Enable SMS, and turning it off, must not depend on it.
	a.logChange(&a.lastRoot, "call audio: root ok")
	h := a.ensureHelper(ctx)
	if !a.idle() {
		return
	}

	a.mu.Lock()
	failed, kick := a.failed != "", a.imsChanged
	a.imsChanged = false
	a.mu.Unlock()
	if failed && h != nil {
		// Start over: tested and armed again below, or left disarmed.
		_ = h.client.Disarm()
		a.mu.Lock()
		a.failed, a.testOK, h.armed = "", false, false
		a.mu.Unlock()
	}

	if !a.lockSetup(ctx) {
		return
	}
	on := a.volteSetupOn()
	var ok bool
	var info string
	if on {
		if a.passOff {
			a.setup.resume()
		}
		ok, info = a.setup.run(ctx, a.idle)
	} else {
		// VoLTE Calls is off: look, change nothing, undo nothing.
		ok, info = a.setup.check(ctx)
	}
	a.passOff = !on
	if info == waitingForCall {
		a.unlockSetup()
		// A call came during the setup: what the last pass found still holds, so
		// the call is not taken for one without call audio.
		return
	}
	if on && kick && a.idle() {
		a.setup.kick(ctx)
	}
	a.unlockSetup()
	a.logChange(&a.lastSetup, fmt.Sprintf("call audio: setup ok=%t info=%q helper=%t", ok, info, h != nil))
	a.mu.Lock()
	a.setupOK, a.setupInfo = ok, info
	tested := a.testOK
	a.mu.Unlock()
	// The SMS steps come last, after arming: they can take minutes (an IMS
	// restart and registration), and call audio must be ready before them.
	defer a.afterSetup(ctx, ok)
	if h == nil {
		return
	}
	if !tested {
		keepalive, err := a.selfTest()
		a.mu.Lock()
		if err != nil {
			a.testInfo = "AMR-WB codec unavailable: " + err.Error()
		} else {
			a.testOK, a.testInfo, a.keepalive = true, "", &keepalive
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	tested, keepalive, armed, alive := a.testOK, a.keepalive, h.armed, a.helper == h
	if line := fmt.Sprintf("call audio: tested=%t armed=%t", tested, armed); line != a.lastPass {
		a.lastPass = line
		log.Print(line)
	}
	a.mu.Unlock()
	if !alive || !a.idle() {
		return
	}
	if tested && keepalive != nil {
		// Octet-aligned between calls; a session repacks it for its stream.
		_ = h.client.KeepAlive(voice.PackOctetAligned(voice.NoRequest, []voice.Frame{*keepalive}))
	}
	switch {
	case ok && tested && !armed:
		_ = h.client.Arm()
	case !(ok && tested) && armed:
		_ = h.client.Disarm()
	}
}

// afterSetup runs the SMS steps (Messaging.AfterSetup) while idle.
// They hold the setup's slot: they can restart Samsung IMS or the phone process, so
// they never run together with ReregisterIms.
func (a *CallAudio) afterSetup(ctx context.Context, voiceOK bool) {
	if a.cfg.AfterSetup == nil || !a.idle() {
		return
	}
	if !a.lockSetup(ctx) {
		return
	}
	defer a.unlockSetup()
	a.cfg.AfterSetup(ctx, a.idle, voiceOK, a.setup.smsDetail)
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
func (a *CallAudio) selfTest() (voice.Frame, error) {
	if a.cfg.Codecs == nil {
		return voice.Frame{}, errors.New("none in this build")
	}
	enc, err := a.cfg.Codecs.Encoder(voice.BitRates[2])
	if err != nil {
		return voice.Frame{}, err
	}
	defer enc.Close()
	silence := make([]byte, voice.FramePCMBytes)
	var last *voice.Frame
	for i := 0; i < 15; i++ {
		outs, err := enc.Process(silence)
		if err != nil {
			return voice.Frame{}, err
		}
		for _, out := range outs {
			frames, err := voice.ParseStorage(out)
			if err != nil {
				return voice.Frame{}, err
			}
			if len(frames) > 0 {
				last = &frames[len(frames)-1]
			}
		}
	}
	if last == nil {
		return voice.Frame{}, errors.New("the encoder gave nothing")
	}
	dec, err := a.cfg.Codecs.Decoder()
	if err != nil {
		return voice.Frame{}, err
	}
	defer dec.Close()
	if _, err := dec.Process(last.Storage()); err != nil {
		return voice.Frame{}, err
	}
	frame := *last
	frame.Data = append([]byte(nil), last.Data...)
	return frame, nil
}

// join adds a listener to the call's audio. With no call yet it waits up to
// joinWait for one; once the call rings or is active, up to ringJoinWait for media.
// errCallEnded when the call it waited for ended.
func (a *CallAudio) join(ctx context.Context) (l *listener, err error) {
	a.mu.Lock()
	ready, detail := a.readyLocked()
	log.Printf("call audio: join state=%s ready=%t detail=%q", stateName(a.call.GetState()), ready, detail)
	a.mu.Unlock()
	defer func() {
		switch {
		case err == nil:
			log.Printf("call audio: join: joined")
		case errors.Is(err, errCallEnded):
			log.Printf("call audio: join: ended")
		default:
			log.Printf("call audio: join: %s %q", status.Code(err), status.Convert(err).Message())
		}
	}()
	return a.joinLoop(ctx)
}

func (a *CallAudio) joinLoop(ctx context.Context) (*listener, error) {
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

// SetKeepalive: the stream's format is known, so the helper's keepalive follows it.
func (l helperLink) SetKeepalive(payload []byte) error { return l.client.KeepAlive(payload) }

// errnoName is an error's errno name (EADDRINUSE) when it has one, else its text,
// digits masked.
func errnoName(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if name := errnoNames[errno]; name != "" {
			return name
		}
	}
	return model.MaskDigits(err.Error())
}

var errnoNames = map[syscall.Errno]string{
	syscall.EPIPE: "EPIPE", syscall.EBADF: "EBADF", syscall.EIO: "EIO", syscall.EAGAIN: "EAGAIN",
	syscall.EINVAL: "EINVAL", syscall.ENOSPC: "ENOSPC",
}

// SIPLeg is a SIP call's hold on the VoLTE call's audio (voice.IMSPort for its bridge).
type SIPLeg interface {
	voice.IMSPort
	// Connect sends the call's downlink (packets, and PCM while the PCM path is on)
	// to the bridge.
	Connect(b *voice.Bridge)
	// Detach lets go of the call's audio.
	Detach()
	// Ended is closed when the call's audio ends.
	Ended() <-chan struct{}
}

// sipLeg is the SIP leg on a callSession. Its fields are guarded by the session's mu.
type sipLeg struct {
	cs      *callSession
	input   *voice.MixerInput
	bridge  *voice.Bridge
	pcmOn   bool
	ended   chan struct{}
	endOnce sync.Once
}

// AttachSIP waits for the call's media (until ctx ends) and attaches a SIP leg. It
// does not count as a waiting join (auto-answer reads Waiting as a client listening),
// and only one SIP leg is attached at a time.
func (a *CallAudio) AttachSIP(ctx context.Context) (SIPLeg, error) {
	for {
		a.mu.Lock()
		if cs := a.session; cs != nil {
			a.mu.Unlock()
			return cs.attachSIP()
		}
		ready, detail := a.readyLocked()
		started, changed := a.started, a.changed
		a.mu.Unlock()
		if !ready {
			return nil, status.Error(codes.FailedPrecondition, detail)
		}
		select {
		case <-started:
		case <-changed:
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
}

func (cs *callSession) attachSIP() (SIPLeg, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.ended {
		return nil, errCallEnded
	}
	if cs.sip != nil {
		return nil, status.Error(codes.FailedPrecondition, "a SIP leg is already attached")
	}
	leg := &sipLeg{cs: cs, input: cs.mixer.Input(), ended: make(chan struct{})}
	cs.sip = leg
	return leg, nil
}

func (l *sipLeg) Format() voice.PayloadFormat { return l.cs.session.Format() }

func (l *sipLeg) SetPCM(on bool) {
	cs := l.cs
	cs.mu.Lock()
	if cs.sip != l {
		cs.mu.Unlock()
		return
	}
	l.pcmOn = on
	listening := cs.listeningLocked()
	cs.mu.Unlock()
	cs.session.SetListening(listening)
}

func (l *sipLeg) WritePCM(pcm []byte) { l.input.Write(pcm) }

func (l *sipLeg) QueueUplink(payload []byte) { l.cs.session.QueueUplink(payload) }

func (l *sipLeg) Clients() int {
	l.cs.mu.Lock()
	defer l.cs.mu.Unlock()
	return len(l.cs.listeners)
}

func (l *sipLeg) Connect(b *voice.Bridge) {
	cs := l.cs
	cs.mu.Lock()
	attached := cs.sip == l
	if attached {
		l.bridge = b
	}
	cs.mu.Unlock()
	if attached {
		cs.session.SetTap(b.Tap)
	}
}

func (l *sipLeg) Detach() {
	cs := l.cs
	l.input.Close()
	cs.mu.Lock()
	mine := cs.sip == l
	if mine {
		cs.sip = nil
	}
	listening := cs.listeningLocked()
	cs.mu.Unlock()
	if mine {
		cs.session.SetTap(nil)
		cs.session.SetListening(listening)
	}
	l.endOnce.Do(func() { close(l.ended) })
}

func (l *sipLeg) Ended() <-chan struct{} { return l.ended }
