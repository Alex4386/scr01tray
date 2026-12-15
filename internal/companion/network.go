//go:build companion

package companion

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/netmode"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Network timing; variables so tests can shorten them.
var (
	networkFirstPass = 3 * time.Second
	networkCacheFor  = 5 * time.Second
	// prepareMax bounds the wait for LTE, and VoLTE registered there, before an
	// outgoing call.
	prepareMax = 45 * time.Second
	// imsUnknownSettle: on LTE this long is enough when IMS's state can't be read.
	imsUnknownSettle = 5 * time.Second
	networkPoll      = time.Second
	// releaseDelay is how long after a call the hold is released.
	releaseDelay = 2 * time.Second
	// nudgeMax bounds the brief 5G-only hold that brings the SCR01 back to 5G SA.
	nudgeMax       = 15 * time.Second
	releaseRetry   = 30 * time.Second
	networkCommand = 20 * time.Second
)

// What the network mode says when it can't be used.
const (
	needsRootBuild     = "Needs the companion's root build"
	needsCompanionRoot = "Needs the companion with root"
	notDuringCall      = "Not during a call"
	couldNotRead       = "Couldn't read the network mode"
	couldNotMove       = "Couldn't move to LTE"
	volteNotOnLTE      = "VoLTE is not registered on LTE"
)

// NetworkConfig is what Network needs. Root work goes through Shell.
type NetworkConfig struct {
	Shell Shell
	Root  func(context.Context) bool
	// APK is the companion's APK: RadioTool's CLASSPATH. Empty means no RadioTool.
	APK     string
	DataDir string
	Policy  *PolicyStore
	// Access is what the radio is on as telephony.registry says it (for 5G NSA, which
	// gsm.network.type shows as LTE). Optional.
	Access func(context.Context) pb.RadioAccess
	// Preparing tells call audio to hold off while the network moves.
	Preparing func(bool)
}

// Network is the SCR01's network mode, and the hold on LTE for outgoing calls on
// 5G SA, where calls drop. It outlives servers.
type Network struct {
	cfg     NetworkConfig
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	stopped chan struct{}

	// op runs one change at a time.
	op sync.Mutex
	// tasks are the goroutines Stop waits for.
	tasks sync.WaitGroup

	mu      sync.Mutex
	probed  bool
	noRoot  bool
	state   netmode.ToolState
	stateAt time.Time
	// access is the last gsm.network.type seen.
	access pb.RadioAccess
	// reasonWorks: whether the in-memory hold moved the modem; nil until tried.
	reasonWorks *bool
	// hold is the hold on now, as in the marker file.
	hold *netmode.Marker
	// markerLoaded: root's marker file was read (ensureMarker).
	markerLoaded bool
	// inUse: the hold is for a call that has not ended yet.
	inUse bool
	// startedOn is where the current call began; startedGuess: from an old reading.
	startedOn     pb.RadioAccess
	startedGuess  bool
	lastCall      pb.Call_State
	preparing     bool
	prepareCancel context.CancelCauseFunc
	nudgeCancel   context.CancelFunc
	nudgeDone     chan struct{}
	releaseTimer  *time.Timer
	// trouble is the last thing that went wrong, for the detail.
	trouble string
}

// NewNetwork starts it: it first reads the mode, and undoes a hold a previous run
// left, 3 s later.
func NewNetwork(cfg NetworkConfig) *Network {
	if cfg.Shell == nil {
		cfg.Shell = RootShell
	}
	if cfg.Root == nil {
		cfg.Root = HasRoot
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Network{
		cfg: cfg, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), stopped: make(chan struct{}),
		lastCall: pb.Call_STATE_IDLE,
	}
	go n.loop()
	return n
}

// Recheck reads the mode and undoes a leftover hold soon, e.g. once root is granted.
func (n *Network) Recheck() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// Stop stops it. With no call up it undoes a hold first, as the companion may not
// run again soon; otherwise the marker stays and the next start undoes it.
func (n *Network) Stop() {
	n.mu.Lock()
	if n.prepareCancel != nil {
		n.prepareCancel(context.Canceled)
	}
	n.stopReleaseLocked()
	n.mu.Unlock()
	n.cancelNudge(true)
	n.releaseIfIdle()

	n.cancel()
	<-n.stopped
	n.mu.Lock()
	n.stopReleaseLocked()
	if n.nudgeCancel != nil {
		n.nudgeCancel()
	}
	n.mu.Unlock()
	n.tasks.Wait()
}

func (n *Network) loop() {
	defer close(n.stopped)
	timer := time.NewTimer(networkFirstPass)
	defer timer.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-timer.C:
		case <-n.wake:
		}
		n.pass()
	}
}

func (n *Network) pass() {
	ctx := n.ctx
	if !n.cfg.Root(ctx) {
		n.mu.Lock()
		n.noRoot = true
		n.mu.Unlock()
		return
	}
	n.mu.Lock()
	n.noRoot = false
	n.mu.Unlock()
	if n.cfg.APK == "" {
		return
	}
	n.recover(ctx)
}

// Ready says whether SetMode can work, or why not. It is cheap.
func (n *Network) Ready() (bool, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.readyLocked()
}

func (n *Network) readyLocked() (bool, string) {
	switch {
	case n.cfg.APK == "":
		return false, needsRootBuild
	case n.noRoot:
		return false, needsRoot
	case !n.probed:
		return false, "Reading the network mode"
	case n.state.Error == "no subscription", n.state.SubID < 0:
		return false, "No SIM"
	case n.state.Failed():
		return false, couldNotRead
	}
	return true, ""
}

// run runs a command and reads its output.
func (n *Network) run(ctx context.Context, command string) netmode.ToolState {
	out, _ := n.cfg.Shell(ctx, command)
	return netmode.ParseTool(out)
}

// change runs a command that changes the network, on the network's own context: a
// client going away must not cut it in half.
func (n *Network) change(command string) netmode.ToolState {
	ctx, cancel := context.WithTimeout(n.ctx, networkCommand)
	defer cancel()
	return n.run(ctx, command)
}

func (n *Network) tool(args ...string) string { return netmode.ToolCommand(n.cfg.APK, args...) }

// probe reads everything and caches it.
func (n *Network) probe(ctx context.Context) (netmode.ToolState, error) {
	st := n.run(ctx, netmode.ProbeCommand(n.cfg.APK))
	n.mu.Lock()
	defer n.mu.Unlock()
	n.probed, n.state, n.stateAt = true, st, time.Now()
	n.noteAccessLocked(st)
	if !st.Failed() && !st.ReasonAPI {
		works := false
		n.reasonWorks = &works
	}
	if st.Failed() {
		return st, errors.New(couldNotRead)
	}
	return st, nil
}

// cached is the last probe when it is fresh, else a new one.
func (n *Network) cached(ctx context.Context) (netmode.ToolState, error) {
	n.mu.Lock()
	st, fresh := n.state, n.probed && time.Since(n.stateAt) < networkCacheFor
	n.mu.Unlock()
	if fresh {
		if st.Failed() {
			return st, errors.New(couldNotRead)
		}
		return st, nil
	}
	return n.probe(ctx)
}

func (n *Network) noteAccessLocked(st netmode.ToolState) {
	if st.NetworkType != "" {
		n.access = st.Access()
	}
}

func (n *Network) noteAccess(st netmode.ToolState) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.noteAccessLocked(st)
}

func (n *Network) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stateAt = time.Time{}
}

func (n *Network) displayAccess(ctx context.Context) pb.RadioAccess {
	if n.cfg.Access == nil {
		return pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED
	}
	return n.cfg.Access(ctx)
}

// State is the network as the app shows it.
func (n *Network) State(ctx context.Context) *pb.CellularNetwork {
	cn := &pb.CellularNetwork{Mode: pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, Hold: pb.NetworkHold_NETWORK_HOLD_NONE}
	if n.cfg.APK == "" || !n.cfg.Root(ctx) {
		cn.Access = n.displayAccess(ctx)
		cn.Detail = needsRootBuild
		if n.cfg.APK != "" {
			cn.Detail = needsRoot
			n.mu.Lock()
			n.noRoot = true
			n.mu.Unlock()
		}
		return cn
	}
	n.mu.Lock()
	n.noRoot = false
	n.mu.Unlock()
	st, err := n.cached(ctx)

	n.mu.Lock()
	hold, busyNow, trouble := n.hold, busyState(n.lastCall) || n.preparing, n.trouble
	ready, detail := n.readyLocked()
	n.mu.Unlock()

	cn.Access = st.Access()
	if st.NetworkType == "" {
		cn.Access = n.displayAccess(ctx)
	} else if netmode.OnLTE(cn.Access) && n.displayAccess(ctx) == pb.RadioAccess_RADIO_ACCESS_NR_NSA {
		cn.Access = pb.RadioAccess_RADIO_ACCESS_NR_NSA
	}
	if err == nil || st.Saved >= 0 {
		cn.Mode = netmode.ModeOf(st.Saved)
		if st.Saved >= 0 {
			cn.RilMode = proto.Int32(int32(st.Saved))
		}
	}
	cn.ImsRegistered = st.IMS.Registered
	cn.ImsKnown = err == nil && st.IMS.Known
	if st.IMS.Known && st.IMS.Rat >= 0 {
		cn.ImsAccess = netmode.IMSAccess(st.IMS.Rat)
	}
	if hold != nil {
		cn.Hold = pb.NetworkHold_NETWORK_HOLD_LTE_FOR_CALL
		if hold.Hold == netmode.HoldNR {
			cn.Hold = pb.NetworkHold_NETWORK_HOLD_NR_NUDGE
		}
		cn.PersistentHold = hold.Kind == netmode.KindPersistent
	}
	idle := !busyNow && (!st.CallKnown || st.CallIdle)
	cn.CanSet = ready && idle && hold == nil
	switch {
	case !ready:
		cn.Detail = detail
	case trouble != "":
		cn.Detail = trouble
	case hold == nil && st.Holding():
		cn.Detail = "Another setting limits the network"
	}
	return cn
}

// SetMode saves a network mode. It does not wait for the radio to move.
func (n *Network) SetMode(ctx context.Context, mode pb.NetworkMode, confirm bool) (*pb.CellularNetwork, error) {
	ril, ok := netmode.RILMode(mode)
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "Not a network mode the SCR01 can be set to")
	}
	if ready, detail := n.Ready(); !ready {
		return nil, status.Error(codes.FailedPrecondition, detail)
	}
	n.mu.Lock()
	busyNow := busyState(n.lastCall) || n.preparing || n.hold != nil
	n.mu.Unlock()
	if busyNow {
		return nil, status.Error(codes.FailedPrecondition, notDuringCall)
	}
	if mode == pb.NetworkMode_NETWORK_MODE_NR_ONLY && !confirm {
		return nil, status.Error(codes.FailedPrecondition, "5G only needs confirming: calls can't fall back to LTE")
	}

	n.op.Lock()
	defer n.op.Unlock()
	st, err := n.probe(ctx)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, couldNotRead)
	}
	if st.CallKnown && !st.CallIdle {
		return nil, status.Error(codes.FailedPrecondition, notDuringCall)
	}
	t := n.change(netmode.GuardedCommand(n.tool("set", netmode.Arg(ril), netmode.Arg(st.SubID))))
	switch {
	case t.Busy:
		return nil, status.Error(codes.FailedPrecondition, notDuringCall)
	case t.Unsupported != "", t.Error != "", t.Ok != nil && !*t.Ok:
		if t.Ok != nil && st.Saved >= 0 {
			// Android saves the mode before the modem refuses it: put the old one back.
			_ = n.change(netmode.PutSavedCommand(st.SubID, st.Saved))
		}
		return nil, status.Error(codes.Aborted, "Couldn't set the network mode")
	}
	if command, ok := netmode.SetListCommand(st.Slot, ril, st.SavedList); ok {
		_ = n.change(command)
	}
	back, err := n.probe(ctx)
	if err != nil || back.Saved != ril {
		return nil, status.Error(codes.Aborted, "The SCR01 kept its network mode")
	}
	n.mu.Lock()
	n.trouble = ""
	n.mu.Unlock()
	return n.State(ctx), nil
}

// NeedsHold says whether an outgoing call should wait for LTE: on 5G SA, with a
// mode that has LTE and the policy on. Off 5G SA it runs no app_process.
func (n *Network) NeedsHold(ctx context.Context) (bool, error) {
	policy := n.cfg.Policy.Get()
	if n.cfg.APK == "" || !policy.GetLteForOutgoingCalls() || !n.cfg.Root(ctx) {
		return false, nil
	}
	// A new call: the brief 5G-only hold and the release after the last call wait.
	n.cancelNudge(true)
	n.mu.Lock()
	n.stopReleaseLocked()
	n.mu.Unlock()

	w := n.run(ctx, netmode.WaitCommand())
	n.noteAccess(w)
	if w.Access() != pb.RadioAccess_RADIO_ACCESS_NR_SA {
		n.mu.Lock()
		if n.hold != nil {
			// The last call's hold: it goes after this call.
			n.inUse = true
		}
		n.mu.Unlock()
		return false, nil
	}
	st, err := n.probe(ctx)
	if err != nil {
		return false, nil
	}
	if netmode.ModeOf(st.Saved) == pb.NetworkMode_NETWORK_MODE_NR_ONLY {
		return false, status.Error(codes.FailedPrecondition, "Calls need LTE: set the network to 5G and LTE")
	}
	return netmode.NeedsLTEHold(pb.RadioAccess_RADIO_ACCESS_NR_SA, st.Saved, policy), nil
}

// PrepareOutgoing holds the SCR01 on LTE and waits, up to prepareMax, for it and
// for IMS registered there. held is false when it could not move (the call is
// dialed anyway). When IMS does not register on LTE in time the hold is undone and
// it answers FailedPrecondition: LG U+ has no fallback without VoLTE. A call
// coming in (cause errIncoming) keeps the hold and answers Aborted; any other
// cancel undoes the hold.
func (n *Network) PrepareOutgoing(ctx context.Context) (held bool, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	n.mu.Lock()
	if n.preparing {
		n.mu.Unlock()
		return false, status.Error(codes.FailedPrecondition, "Already preparing a call")
	}
	n.preparing, n.prepareCancel = true, cancel
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.preparing, n.prepareCancel = false, nil
		n.mu.Unlock()
	}()

	held, err = n.holdLTE(ctx)
	if err != nil || !held {
		return false, err
	}
	n.mu.Lock()
	n.inUse, n.startedOn, n.startedGuess, n.trouble = true, pb.RadioAccess_RADIO_ACCESS_NR_SA, false, ""
	n.mu.Unlock()
	if n.cfg.Preparing != nil {
		n.cfg.Preparing(true)
		defer n.cfg.Preparing(false)
	}
	if err := n.waitForLTE(ctx); err != nil {
		if errors.Is(context.Cause(ctx), errIncoming) {
			// LTE is the right place to answer; released after that call.
			return true, status.Error(codes.Aborted, errIncoming.Error())
		}
		released, busyNow := n.releaseIfIdle()
		n.mu.Lock()
		n.inUse = !released && busyNow
		n.mu.Unlock()
		return false, err
	}
	return true, nil
}

// holdLTE puts the LTE hold on: in memory through the POWER reason, read back on
// the modem, else through the saved mode.
func (n *Network) holdLTE(ctx context.Context) (bool, error) {
	n.op.Lock()
	defer n.op.Unlock()
	n.ensureMarker(ctx)
	n.mu.Lock()
	existing, reasonWorks := n.hold, n.reasonWorks
	n.mu.Unlock()
	if existing != nil && existing.Hold == netmode.HoldLTE {
		return true, nil
	}
	if existing != nil {
		// A 5G-only hold whose release failed: undo it first, so its mask is not
		// taken as the one to restore.
		ok, busyNow := n.undo(*existing, true)
		if busyNow {
			return false, status.Error(codes.Aborted, errIncoming.Error())
		}
		if !ok {
			n.setTrouble(couldNotMove)
			return false, nil
		}
		n.clearMarker()
		n.forget()
	}
	st, err := n.cached(ctx)
	if err != nil || st.Saved < 0 {
		n.setTrouble(couldNotMove)
		return false, nil
	}
	if st.CallKnown && !st.CallIdle {
		return false, status.Error(codes.Aborted, errIncoming.Error())
	}
	sub := netmode.Arg(st.SubID)
	prev := st.Power
	if prev <= 0 {
		prev = st.All
	}
	if prev <= 0 {
		prev = netmode.MaskAllR
	}
	now := time.Now().UnixMilli()

	if st.ReasonAPI && (reasonWorks == nil || *reasonWorks) {
		m := netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE, SavedMode: st.Saved, SubID: st.SubID, PrevPower: prev, StartedMs: now}
		n.saveMarker(m)
		t := n.change(netmode.GuardedCommand(n.tool("hold", netmode.Arg(netmode.MaskLTE), sub)))
		if t.Busy {
			n.clearMarker()
			return false, status.Error(codes.Aborted, errIncoming.Error())
		}
		works := t.Unsupported == "" && t.Error == "" && (t.Ok == nil || *t.Ok) && t.HeldTo(netmode.MaskLTE)
		n.mu.Lock()
		n.reasonWorks = &works
		n.mu.Unlock()
		if works {
			n.setHold(m)
			return true, nil
		}
		// The map took it but the modem did not, or no such method: undo it.
		if !n.dropPowerHold(m, t, true) {
			// The mask may still be LTE only: released after the call or later.
			n.keepHold(m)
			return false, nil
		}
	}

	m := netmode.Marker{Kind: netmode.KindPersistent, Hold: netmode.HoldLTE, SavedMode: st.Saved, SubID: st.SubID,
		PrevPower: prev, SetMode: netmode.ModeLTEOnly, StartedMs: now}
	n.saveMarker(m)
	t := n.change(netmode.GuardedCommand(n.tool("set", netmode.Arg(netmode.ModeLTEOnly), sub)))
	if t.Busy {
		n.clearMarker()
		return false, status.Error(codes.Aborted, errIncoming.Error())
	}
	if t.Unsupported == "" && t.Error == "" && t.Modem >= 0 && !netmode.IncludesNR(t.Modem) {
		n.setHold(m)
		return true, nil
	}
	// Put the saved mode back and read it back; keep the marker until that works.
	if ok, _ := n.undo(m, true); !ok {
		n.keepHold(m)
		return false, nil
	}
	n.clearMarker()
	n.setTrouble(couldNotMove)
	return false, nil
}

// dropPowerHold undoes a POWER hold that did not work, and says whether the mask is
// back as it was. guarded: only while no call is up.
func (n *Network) dropPowerHold(m netmode.Marker, t netmode.ToolState, guarded bool) bool {
	if t.Ok == nil && (t.Unsupported != "" || t.Error != "") {
		// The tool failed before the set ran: nothing changed.
		n.clearMarker()
		return true
	}
	if ok, _ := n.undo(m, guarded); ok {
		n.clearMarker()
		return true
	}
	return false
}

// keepHold keeps a hold that could not be undone, so a later release or recover
// undoes it.
func (n *Network) keepHold(m netmode.Marker) {
	n.setHold(m)
	n.setTrouble(couldNotMove)
	time.AfterFunc(releaseRetry, n.Recheck)
}

// waitForLTE waits until the SCR01 is on LTE and IMS is registered on LTE. An
// older registration on 5G SA does not count: a call dialed then has no VoLTE.
// When IMS's state can't be read at all, on LTE for imsUnknownSettle is enough:
// only a known state refuses the call. On timeout it answers FailedPrecondition.
func (n *Network) waitForLTE(ctx context.Context) error {
	deadline := time.Now().Add(prepareMax)
	var onLTE time.Time
	for {
		w := n.run(ctx, netmode.WaitCommand())
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n.noteAccess(w)
		if netmode.OnLTE(w.Access()) {
			if onLTE.IsZero() {
				onLTE = time.Now()
			}
			if w.IMS.RegisteredOnLTE() {
				return nil
			}
			if !w.IMS.Known && time.Since(onLTE) >= imsUnknownSettle {
				log.Printf("network: on LTE, IMS state unreadable: dialing")
				return nil
			}
		} else {
			onLTE = time.Time{}
		}
		if !time.Now().Before(deadline) {
			log.Printf("network: no VoLTE on LTE after %v: on %v, IMS %s", prepareMax, w.Access(), w.IMS.Line)
			return status.Error(codes.FailedPrecondition, volteNotOnLTE)
		}
		if !sleep(ctx, networkPoll) {
			return ctx.Err()
		}
	}
}

// Abort undoes the hold after a dial that never started.
func (n *Network) Abort() {
	released, busyNow := n.releaseIfIdle()
	n.mu.Lock()
	n.inUse = !released && busyNow
	n.mu.Unlock()
}

// releaseIfIdle undoes the hold unless a call is up. busy says a call kept it.
func (n *Network) releaseIfIdle() (released, busyNow bool) {
	n.op.Lock()
	defer n.op.Unlock()
	n.mu.Lock()
	m := n.hold
	n.mu.Unlock()
	if m == nil {
		return true, false
	}
	ok, busyNow := n.undo(*m, true)
	if ok {
		n.clearMarker()
		n.forget()
	}
	return ok, busyNow
}

// undo restores what a hold changed, and reads it back. guarded: only while no call
// is up (releasing the 5G-only nudge may run while ringing: it only widens).
func (n *Network) undo(m netmode.Marker, guarded bool) (ok, busyNow bool) {
	sub := netmode.Arg(m.SubID)
	var command string
	if m.Kind == netmode.KindPersistent {
		command = n.tool("set", netmode.Arg(m.SavedMode), sub) + "; " + netmode.SavedCommand(m.SubID)
	} else {
		command = n.tool("hold", netmode.Arg(m.PrevPower), sub)
	}
	if guarded {
		command = netmode.GuardedCommand(command)
	}
	t := n.change(command)
	if t.Busy {
		return false, true
	}
	if m.Kind == netmode.KindPersistent {
		return t.Saved == m.SavedMode, false
	}
	return t.Error == "" && t.Unsupported == "" && t.Power >= 0 && (t.All <= 0 || t.Power == m.PrevPower&t.All), false
}

// recover undoes a hold nobody uses: left by a previous run, or one whose release
// failed. Only with no call up, as the SCR01 itself says.
func (n *Network) recover(ctx context.Context) {
	n.op.Lock()
	defer n.op.Unlock()
	n.ensureMarker(ctx)
	st, err := n.probe(ctx)
	// Read after op: a call may have taken the hold while this waited for it.
	n.mu.Lock()
	m := n.hold
	skip := m == nil || n.inUse || n.preparing || n.nudgeCancel != nil || n.releaseTimer != nil ||
		busyState(n.lastCall)
	n.mu.Unlock()
	if skip {
		return
	}
	if err != nil || !st.CallKnown {
		// Couldn't read: try again later. A call up is undone after it instead.
		time.AfterFunc(releaseRetry, n.Recheck)
		return
	}
	if !st.CallIdle {
		return
	}
	switch m.Kind {
	case netmode.KindPower:
		// Someone else changed it since, or the phone restarted: nothing of ours is left.
		if st.SubID != m.SubID || st.Power != m.Mask()&st.All {
			n.clearMarker()
			return
		}
		if ok, _ := n.undo(*m, true); ok {
			n.clearMarker()
		}
	case netmode.KindPersistent:
		saved := st.Saved
		if m.SubID != st.SubID {
			saved = n.run(ctx, netmode.SavedCommand(m.SubID)).Saved
		}
		if saved != m.SetMode {
			// The user chose another mode since.
			n.clearMarker()
			return
		}
		if m.SubID == st.SubID {
			if ok, _ := n.undo(*m, true); ok {
				n.clearMarker()
			}
			return
		}
		command := netmode.PutSavedCommand(m.SubID, m.SavedMode) + "; " + netmode.SavedCommand(m.SubID)
		if t := n.change(netmode.GuardedCommand(command)); !t.Busy && t.Saved == m.SavedMode {
			n.clearMarker()
		}
	default:
		n.clearMarker()
	}
	n.forget()
}

// SetCall is the call as Android reports it.
func (n *Network) SetCall(call *pb.Call) {
	if call == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	// Under mu: Stop takes mu after cancel and before it waits for the tasks.
	if n.ctx.Err() != nil {
		return
	}
	previous := n.lastCall
	n.lastCall = call.GetState()
	switch call.GetState() {
	case pb.Call_STATE_RINGING:
		if n.prepareCancel != nil {
			n.prepareCancel(errIncoming)
		}
		// The 5G-only nudge goes at once: it only widens what is allowed.
		if n.nudgeCancel != nil {
			n.nudgeCancel()
		}
		n.stopReleaseLocked()
		if n.startedOn == pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED {
			n.startedOn, n.startedGuess = n.access, true
			n.tasks.Add(1)
			go func() {
				defer n.tasks.Done()
				n.refreshStart()
			}()
		}
	case pb.Call_STATE_ACTIVE:
		if n.nudgeCancel != nil {
			n.nudgeCancel()
		}
		n.stopReleaseLocked()
		if n.startedOn == pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED {
			n.startedOn = n.access
		}
	case pb.Call_STATE_IDLE:
		if busyState(previous) {
			n.stopReleaseLocked()
			n.tasks.Add(1)
			n.releaseTimer = time.AfterFunc(releaseDelay, func() {
				defer n.tasks.Done()
				n.afterCall()
			})
		}
	}
}

// refreshStart reads where a ringing call found the SCR01: the last reading may be old.
func (n *Network) refreshStart() {
	n.mu.Lock()
	usable := n.cfg.APK != "" && n.probed && !n.noRoot
	n.mu.Unlock()
	if !usable {
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
	defer cancel()
	w := n.run(ctx, netmode.TypeCommand())
	if w.NetworkType == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.noteAccessLocked(w)
	if n.startedGuess && busyState(n.lastCall) {
		n.startedOn, n.startedGuess = w.Access(), false
	}
}

func (n *Network) stopReleaseLocked() {
	if n.releaseTimer != nil {
		if n.releaseTimer.Stop() {
			n.tasks.Done()
		}
		n.releaseTimer = nil
	}
}

// afterCall releases the hold once the call has ended, then brings the SCR01 back
// to 5G SA if the call began there.
func (n *Network) afterCall() {
	n.mu.Lock()
	n.releaseTimer = nil
	if busyState(n.lastCall) || n.preparing || n.ctx.Err() != nil {
		n.mu.Unlock()
		return
	}
	startedOn := n.startedOn
	n.startedOn, n.startedGuess = pb.RadioAccess_RADIO_ACCESS_UNSPECIFIED, false
	n.mu.Unlock()

	released, busyNow := n.releaseIfIdle()
	n.mu.Lock()
	n.inUse = !released && busyNow
	n.mu.Unlock()
	if !released {
		if !busyNow {
			time.AfterFunc(releaseRetry, n.Recheck)
		}
		return
	}
	if !n.cfg.Policy.Get().GetBackToSaAfterCall() || startedOn != pb.RadioAccess_RADIO_ACCESS_NR_SA {
		return
	}
	n.nudge()
}

// nudge holds the SCR01 on 5G only until it is back on 5G SA (24 alone leaves it on
// LTE after a call), then releases.
func (n *Network) nudge() {
	n.mu.Lock()
	if n.cfg.APK == "" || n.noRoot || n.nudgeCancel != nil || busyState(n.lastCall) || n.preparing {
		n.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(n.ctx)
	done := make(chan struct{})
	n.nudgeCancel, n.nudgeDone = cancel, done
	reasonWorks := n.reasonWorks
	n.mu.Unlock()
	defer func() {
		cancel()
		n.mu.Lock()
		n.nudgeCancel, n.nudgeDone = nil, nil
		n.mu.Unlock()
		close(done)
	}()

	m, ok := n.holdNR(ctx, reasonWorks)
	if !ok {
		return
	}
	deadline := time.Now().Add(nudgeMax)
	for time.Now().Before(deadline) {
		w := n.run(ctx, netmode.WaitCommand())
		if ctx.Err() != nil {
			break
		}
		n.noteAccess(w)
		if w.Access() == pb.RadioAccess_RADIO_ACCESS_NR_SA {
			break
		}
		if !sleep(ctx, networkPoll) {
			break
		}
	}
	n.op.Lock()
	defer n.op.Unlock()
	if ok, _ := n.undo(m, false); ok {
		n.clearMarker()
	} else {
		time.AfterFunc(releaseRetry, n.Recheck)
	}
	n.forget()
}

// holdNR puts the 5G-only hold on, guarded: never while a call is up. Only in
// memory: a saved 5G-only mode would outlive a crash or reboot, and with no 5G SA
// there the SCR01 would have no service at all.
func (n *Network) holdNR(ctx context.Context, reasonWorks *bool) (netmode.Marker, bool) {
	n.op.Lock()
	defer n.op.Unlock()
	n.ensureMarker(ctx)
	st, err := n.probe(ctx)
	if err != nil || ctx.Err() != nil || !netmode.IncludesNR(st.Saved) || !netmode.IncludesLTE(st.Saved) ||
		st.Access() == pb.RadioAccess_RADIO_ACCESS_NR_SA || !st.CallKnown || !st.CallIdle ||
		!st.ReasonAPI || (reasonWorks != nil && !*reasonWorks) {
		return netmode.Marker{}, false
	}
	prev := st.Power
	if prev <= 0 {
		prev = st.All
	}
	if prev <= 0 {
		prev = netmode.MaskAllR
	}
	m := netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldNR, SavedMode: st.Saved, SubID: st.SubID,
		PrevPower: prev, StartedMs: time.Now().UnixMilli()}
	n.saveMarker(m)
	t := n.change(netmode.GuardedCommand(n.tool("hold", netmode.Arg(netmode.MaskNR), netmode.Arg(st.SubID))))
	if t.Busy {
		n.clearMarker()
		return m, false
	}
	if t.Unsupported == "" && t.Error == "" && t.HeldTo(netmode.MaskNR) {
		n.setHold(m)
		return m, true
	}
	works := false
	n.mu.Lock()
	n.reasonWorks = &works
	n.mu.Unlock()
	// Undoing it only widens what is allowed: fine while ringing.
	if !n.dropPowerHold(m, t, false) {
		n.keepHold(m)
	}
	return m, false
}

// cancelNudge ends the 5G-only hold; with wait, once it is released.
func (n *Network) cancelNudge(wait bool) {
	n.mu.Lock()
	cancel, done := n.nudgeCancel, n.nudgeDone
	n.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if wait {
		<-done
	}
}

func (n *Network) setTrouble(trouble string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.trouble = trouble
}

func (n *Network) setHold(m netmode.Marker) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.hold = &m
}

// markerFile keeps the hold marker in root's state dir, not the app's data: a
// reinstall wipes that, and the next install must still undo a hold left on.
const markerFile = voice.StateDir + "/" + netmode.MarkerFile

func markerReadCommand() string {
	return `echo "uid=$(id -u)"; echo @@marker; cat ` + markerFile + ` 2>/dev/null; true`
}

func markerWriteCommand(data []byte) string {
	return "mkdir -p " + voice.StateDir + " && printf %s " + voice.Quote(string(data)) + " > " + markerFile + ".tmp && " +
		"mv -f " + markerFile + ".tmp " + markerFile
}

func markerRemoveCommand() string { return "rm -f " + markerFile }

// legacyMarkerPath is where companions before kept the marker (the app's data).
func (n *Network) legacyMarkerPath() string {
	if n.cfg.DataDir == "" {
		return ""
	}
	return filepath.Join(n.cfg.DataDir, netmode.MarkerFile)
}

// saveMarker writes the marker before the change it covers.
func (n *Network) saveMarker(m netmode.Marker) {
	data, err := netmode.EncodeMarker(m)
	if err == nil {
		_, err = n.cfg.Shell(context.Background(), markerWriteCommand(data))
	}
	if err != nil {
		log.Printf("network hold marker: %v", err)
	}
}

func (n *Network) clearMarker() {
	n.mu.Lock()
	n.hold = nil
	n.mu.Unlock()
	if _, err := n.cfg.Shell(context.Background(), markerRemoveCommand()); err != nil {
		log.Printf("network hold marker: %v", err)
	}
}

// ensureMarker reads the marker once, when root can: a hold a previous run (or
// install) left is then undone by recover. Run with op held.
func (n *Network) ensureMarker(ctx context.Context) {
	n.mu.Lock()
	loaded := n.markerLoaded
	n.mu.Unlock()
	if loaded {
		return
	}
	m, ok, known := n.loadMarker(ctx)
	if !known {
		return
	}
	n.mu.Lock()
	n.markerLoaded = true
	if ok && n.hold == nil {
		n.hold = &m
	}
	n.mu.Unlock()
}

// loadMarker reads root's marker, or moves one from the app's data there. known is
// false while root can't read it.
func (n *Network) loadMarker(ctx context.Context) (m netmode.Marker, ok, known bool) {
	output, err := n.cfg.Shell(ctx, markerReadCommand())
	head, data, found := strings.Cut(output, "@@marker\n")
	if err != nil || !found || strings.TrimSpace(head) != "uid=0" {
		return netmode.Marker{}, false, false
	}
	if strings.TrimSpace(data) != "" {
		m, err := netmode.DecodeMarker([]byte(data))
		if err != nil {
			n.clearMarker()
			return netmode.Marker{}, false, true
		}
		return m, true, true
	}
	legacy := n.legacyMarkerPath()
	if legacy == "" {
		return netmode.Marker{}, false, true
	}
	old, err := os.ReadFile(legacy)
	if err != nil {
		return netmode.Marker{}, false, true
	}
	_ = os.Remove(legacy)
	if m, err = netmode.DecodeMarker(old); err != nil {
		return netmode.Marker{}, false, true
	}
	n.saveMarker(m)
	return m, true, true
}
