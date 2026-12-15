//go:build companion

package companion

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/netmode"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeRadio is the SCR01's telephony as RadioTool and the shell see it.
type fakeRadio struct {
	mu        sync.Mutex
	sub, slot int
	all       int64
	power     int64
	saved     map[int]int
	list      string
	netType   string
	callState int
	reasonAPI bool
	// noop: the POWER map takes a mask but the modem never hears of it.
	noop bool
	// unsupported: setAllowedNetworkTypesForReason is missing.
	unsupported bool
	// stuck: the radio does not move whatever the modem is told.
	stuck bool
	// noWiden: a POWER mask wider than LTE alone fails.
	noWiden bool
	// imsOnNR: IMS stays registered on 5G SA whatever the radio is on.
	imsOnNR bool
	// imsUnknown: dumpsys secims shows no LGU VoLTE line.
	imsUnknown bool
	commands   []string
}

func newFakeRadio() *fakeRadio {
	return &fakeRadio{
		sub: 1, slot: 0, all: netmode.MaskAllR, power: netmode.MaskAllR,
		saved: map[int]int{1: 24}, list: "24,26", netType: "NR_SA", reasonAPI: true,
	}
}

// modemLocked is what the modem has: the saved mode filtered by the POWER mask.
func (f *fakeRadio) modemLocked() int {
	saved := f.saved[f.sub]
	if f.noop {
		return saved
	}
	lte, nr := f.power&4096 != 0, f.power&netmode.MaskNR != 0
	switch {
	case saved == 24 && !nr:
		return 11
	case saved == 24 && !lte:
		return 23
	}
	return saved
}

// moveLocked moves the radio as the modem was told; 24 alone stays where it is.
func (f *fakeRadio) moveLocked() {
	if f.stuck {
		return
	}
	switch f.modemLocked() {
	case 11:
		f.netType = "LTE"
	case 23:
		f.netType = "NR_SA"
	}
}

func (f *fakeRadio) stateLocked() string {
	return fmt.Sprintf("sub=%d\nslot=%d\nall=%d\npower=%d\neffective=%d\nmodem=%d\nreason_api=%s\n",
		f.sub, f.slot, f.all, f.power, f.power&f.all, f.modemLocked(), map[bool]string{true: "1", false: "0"}[f.reasonAPI])
}

func (f *fakeRadio) imsLocked() string {
	if f.imsUnknown {
		return ""
	}
	rat := 20
	if strings.HasPrefix(f.netType, "LTE") && !f.imsOnNR {
		rat = 14
	}
	return fmt.Sprintf("ims: [LGU VoLTE|REGISTERED] updateRegistration rat=%d\n", rat)
}

func (f *fakeRadio) waitLocked() string {
	return "type=" + f.netType + "\ncalls: " + strconv.Itoa(f.callState) + " \n" + f.imsLocked()
}

// toolLocked runs RadioTool's arguments.
func (f *fakeRadio) toolLocked(args []string) string {
	n := func(i int) int64 { v, _ := strconv.ParseInt(args[i], 10, 64); return v }
	switch args[0] {
	case "state":
		return f.stateLocked()
	case "hold":
		if f.unsupported {
			return "unsupported=setAllowedNetworkTypesForReason\n"
		}
		if f.noWiden && n(1)&^netmode.MaskLTE != 0 {
			return "error=IllegalStateException\n"
		}
		f.power = n(1) & f.all
		f.moveLocked()
		return "ok=true\n" + f.stateLocked()
	case "set":
		f.saved[int(n(2))] = int(n(1))
		f.moveLocked()
		return "ok=true\n" + f.stateLocked()
	}
	return "error=bad\n"
}

func (f *fakeRadio) shell(_ context.Context, command string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, command)
	if strings.HasPrefix(command, "if [") {
		if f.callState != 0 {
			return "busy=1\n", nil
		}
		command, _, _ = strings.Cut(strings.SplitN(command, "; then ", 2)[1], "; else echo busy=1; fi")
	}
	var out strings.Builder
	if strings.Contains(command, "multi_sim_data_call") {
		out.WriteString(f.stateLocked())
		fmt.Fprintf(&out, "sub_fallback=%d\nsaved=%d\nlist=%s\n", f.sub, f.saved[f.sub], f.list)
		out.WriteString(f.waitLocked())
		return out.String(), nil
	}
	if _, rest, ok := strings.Cut(command, netmode.ToolClass+" "); ok {
		args, _, _ := strings.Cut(rest, " 2>&1")
		out.WriteString(f.toolLocked(strings.Fields(args)))
	}
	if rest, ok := strings.CutPrefix(command, "settings put global preferred_network_mode "); ok {
		f.list = rest
		return "", nil
	}
	if rest, ok := strings.CutPrefix(command, "settings put global preferred_network_mode"); ok {
		var sub, mode int
		fmt.Sscanf(rest, "%d %d", &sub, &mode)
		f.saved[sub] = mode
	}
	if _, rest, ok := strings.Cut(command, `echo "saved=$(settings get global preferred_network_mode`); ok {
		sub, _ := strconv.Atoi(strings.TrimSuffix(rest, `)"`))
		saved, known := f.saved[sub]
		if !known {
			saved = -1
		}
		fmt.Fprintf(&out, "saved=%d\n", saved)
	}
	if strings.HasPrefix(command, `echo "type=`) && !strings.Contains(command, "app_process") {
		if strings.Contains(command, "calls: ") {
			return f.waitLocked(), nil
		}
		return "type=" + f.netType + "\n", nil
	}
	return out.String(), nil
}

func (f *fakeRadio) set(change func(f *fakeRadio)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeRadio) read(get func(f *fakeRadio) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return get(f)
}

func (f *fakeRadio) ranAppProcess() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if strings.Contains(c, "app_process") {
			return true
		}
	}
	return false
}

func shortNetworkTimes(t *testing.T, firstPass time.Duration) {
	saved := []time.Duration{networkFirstPass, networkPoll, prepareMax, releaseDelay, nudgeMax, networkCacheFor}
	networkFirstPass, networkPoll, prepareMax = firstPass, 5*time.Millisecond, time.Second
	releaseDelay, nudgeMax, networkCacheFor = 10*time.Millisecond, 300*time.Millisecond, time.Second
	t.Cleanup(func() {
		networkFirstPass, networkPoll, prepareMax = saved[0], saved[1], saved[2]
		releaseDelay, nudgeMax, networkCacheFor = saved[3], saved[4], saved[5]
	})
}

type networkRig struct {
	radio     *fakeRadio
	net       *Network
	dir       string
	policy    *PolicyStore
	preparing *journal
}

func newNetworkRig(t *testing.T, firstPass time.Duration, setup func(f *fakeRadio), marker *netmode.Marker) *networkRig {
	t.Helper()
	shortNetworkTimes(t, firstPass)
	rig := &networkRig{radio: newFakeRadio(), dir: t.TempDir(), preparing: &journal{}}
	if setup != nil {
		setup(rig.radio)
	}
	if marker != nil {
		data, _ := netmode.EncodeMarker(*marker)
		_ = os.MkdirAll(filepath.Dir(rootMarker(rig.dir)), 0o700)
		if err := os.WriteFile(rootMarker(rig.dir), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rig.policy = NewPolicyStore(rig.dir)
	rig.net = NewNetwork(NetworkConfig{
		Shell:     markerShell(rig.dir, rig.radio.shell),
		Root:      func(context.Context) bool { return true },
		APK:       "/data/app/companion/base.apk",
		DataDir:   rig.dir,
		Policy:    rig.policy,
		Preparing: func(on bool) { rig.preparing.add(strconv.FormatBool(on)) },
	})
	t.Cleanup(rig.net.Stop)
	return rig
}

func (r *networkRig) markerExists() bool {
	_, err := os.Stat(rootMarker(r.dir))
	return err == nil
}

func (r *networkRig) power() int64 {
	r.radio.mu.Lock()
	defer r.radio.mu.Unlock()
	return r.radio.power
}

func (r *networkRig) saved() int {
	r.radio.mu.Lock()
	defer r.radio.mu.Unlock()
	return r.radio.saved[r.radio.sub]
}

// outgoing runs what PlaceCall does around a dial that starts and ends.
func (r *networkRig) outgoing(t *testing.T) bool {
	t.Helper()
	need, err := r.net.NeedsHold(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	held := false
	if need {
		held, err = r.net.PrepareOutgoing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
	}
	r.radio.set(func(f *fakeRadio) { f.callState = 2 })
	r.net.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	r.radio.set(func(f *fakeRadio) { f.callState = 0 })
	r.net.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	return held
}

func TestNetworkNoHoldOffSA(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.netType = "LTE" }, nil)
	need, err := rig.net.NeedsHold(t.Context())
	if err != nil || need {
		t.Fatalf("%v %v", need, err)
	}
	if rig.radio.ranAppProcess() {
		t.Error("app_process ran off 5G SA")
	}
}

func TestNetworkHoldAndRelease(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, nil, nil)
	if !rig.outgoing(t) {
		t.Fatal("not held")
	}
	if rig.preparing.index("true") < 0 || rig.preparing.index("false") < rig.preparing.index("true") {
		t.Errorf("preparing: %v", rig.preparing.list())
	}
	waitFor(t, "release and back to SA", func() bool {
		return rig.power() == netmode.MaskAllR && !rig.markerExists() &&
			rig.radio.read(func(f *fakeRadio) bool { return f.netType == "NR_SA" })
	})
	if rig.saved() != 24 {
		t.Errorf("saved %d", rig.saved())
	}
}

func TestNetworkHoldNoopFallsBackToPersistent(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.noop = true }, nil)
	need, err := rig.net.NeedsHold(t.Context())
	if err != nil || !need {
		t.Fatalf("%v %v", need, err)
	}
	held, err := rig.net.PrepareOutgoing(t.Context())
	if err != nil || !held {
		t.Fatalf("%v %v", held, err)
	}
	if rig.saved() != 11 || rig.power() != netmode.MaskAllR {
		t.Fatalf("saved %d power %d", rig.saved(), rig.power())
	}
	data, _ := os.ReadFile(rootMarker(rig.dir))
	if m, _ := netmode.DecodeMarker(data); m.Kind != netmode.KindPersistent || m.SetMode != 11 || m.SavedMode != 24 {
		t.Fatalf("marker %+v", m)
	}
	if network := rig.net.State(t.Context()); network.Hold != pb.NetworkHold_NETWORK_HOLD_LTE_FOR_CALL || !network.PersistentHold || network.CanSet {
		t.Errorf("state %v", network)
	}
	rig.radio.set(func(f *fakeRadio) { f.callState = 2 })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	rig.radio.set(func(f *fakeRadio) { f.callState = 0 })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	waitFor(t, "restored", func() bool { return rig.saved() == 24 && !rig.markerExists() })
	time.Sleep(50 * time.Millisecond)
	if rig.radio.read(func(f *fakeRadio) bool {
		for _, c := range f.commands {
			if strings.Contains(c, netmode.ToolClass+" set 23") {
				return true
			}
		}
		return false
	}) {
		t.Error("the 5G-only nudge saved mode 23")
	}
}

func TestNetworkFailedUndoKeepsHold(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.noop = true; f.noWiden = true }, nil)
	if need, _ := rig.net.NeedsHold(t.Context()); !need {
		t.Fatal("no hold needed")
	}
	held, err := rig.net.PrepareOutgoing(t.Context())
	if held || err != nil {
		t.Fatalf("%v %v", held, err)
	}
	// The mask is still LTE only: the marker stays, and no saved mode stacks on it.
	if rig.power() != netmode.MaskLTE || !rig.markerExists() || rig.saved() != 24 {
		t.Fatalf("power %d marker %v saved %d", rig.power(), rig.markerExists(), rig.saved())
	}
	rig.radio.set(func(f *fakeRadio) { f.noWiden = false })
	rig.radio.set(func(f *fakeRadio) { f.callState = 2 })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	rig.radio.set(func(f *fakeRadio) { f.callState = 0 })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	waitFor(t, "released after the call", func() bool { return rig.power() == netmode.MaskAllR && !rig.markerExists() })
}

func TestNetworkHoldUnsupported(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.unsupported = true }, nil)
	need, _ := rig.net.NeedsHold(t.Context())
	held, err := rig.net.PrepareOutgoing(t.Context())
	if !need || err != nil || !held || rig.saved() != 11 {
		t.Fatalf("%v %v %v saved %d", need, held, err, rig.saved())
	}
}

func TestNetworkNoVoLTEOnLTERestores(t *testing.T) {
	// On LTE, but IMS only ever registered on 5G SA: no VoLTE call, the mode goes back.
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.imsOnNR = true }, nil)
	saved := prepareMax
	prepareMax = 200 * time.Millisecond
	t.Cleanup(func() { prepareMax = saved })
	if need, _ := rig.net.NeedsHold(t.Context()); !need {
		t.Fatal("no hold needed")
	}
	held, err := rig.net.PrepareOutgoing(t.Context())
	if held || status.Code(err) != codes.FailedPrecondition || status.Convert(err).Message() != volteNotOnLTE {
		t.Fatalf("%v %v", held, err)
	}
	if rig.power() != netmode.MaskAllR || rig.markerExists() || rig.saved() != 24 {
		t.Errorf("not restored: power %d marker %v saved %d", rig.power(), rig.markerExists(), rig.saved())
	}
	if network := rig.net.State(t.Context()); network.Hold != pb.NetworkHold_NETWORK_HOLD_NONE {
		t.Errorf("hold %v", network.Hold)
	}
}

func TestNetworkIMSUnknownDials(t *testing.T) {
	// IMS's state can't be read: on LTE for a while is enough, the call is dialed.
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.imsUnknown = true }, nil)
	saved := []time.Duration{prepareMax, imsUnknownSettle}
	prepareMax, imsUnknownSettle = time.Minute, 50*time.Millisecond
	t.Cleanup(func() { prepareMax, imsUnknownSettle = saved[0], saved[1] })
	if need, _ := rig.net.NeedsHold(t.Context()); !need {
		t.Fatal("no hold needed")
	}
	held, err := rig.net.PrepareOutgoing(t.Context())
	if !held || err != nil {
		t.Fatalf("%v %v", held, err)
	}
}

func TestNetworkNROnlyRefused(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.saved[1] = 23 }, nil)
	if _, err := rig.net.NeedsHold(t.Context()); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "5G and LTE") {
		t.Fatalf("NeedsHold: %v", err)
	}
	rig.net.Recheck()
	waitFor(t, "ready", func() bool { ok, _ := rig.net.Ready(); return ok })
	if _, err := rig.net.SetMode(t.Context(), pb.NetworkMode_NETWORK_MODE_NR_ONLY, false); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unconfirmed 5G only: %v", err)
	}
	if _, err := rig.net.SetMode(t.Context(), pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, true); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unspecified: %v", err)
	}
}

func TestNetworkCancelDuringPrepareReleases(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.stuck = true }, nil)
	saved := prepareMax
	prepareMax = time.Minute
	t.Cleanup(func() { prepareMax = saved })
	ctx, cancel := context.WithCancel(t.Context())
	if need, _ := rig.net.NeedsHold(ctx); !need {
		t.Fatal("no hold needed")
	}
	go func() {
		waitFor(t, "held", func() bool { return rig.power() == netmode.MaskLTE })
		cancel()
	}()
	held, err := rig.net.PrepareOutgoing(ctx)
	if held || err == nil {
		t.Fatalf("%v %v", held, err)
	}
	if rig.power() != netmode.MaskAllR || rig.markerExists() {
		t.Errorf("not released: power %d marker %v", rig.power(), rig.markerExists())
	}
}

func TestNetworkRingingDuringPrepareKeepsHold(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, func(f *fakeRadio) { f.stuck = true }, nil)
	saved := prepareMax
	prepareMax = time.Minute
	t.Cleanup(func() { prepareMax = saved })
	if need, _ := rig.net.NeedsHold(t.Context()); !need {
		t.Fatal("no hold needed")
	}
	go func() {
		waitFor(t, "held", func() bool { return rig.power() == netmode.MaskLTE })
		rig.radio.set(func(f *fakeRadio) { f.callState = 1 })
		rig.net.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true})
	}()
	held, err := rig.net.PrepareOutgoing(t.Context())
	if status.Code(err) != codes.Aborted {
		t.Fatalf("%v %v", held, err)
	}
	if rig.power() != netmode.MaskLTE || !rig.markerExists() {
		t.Fatal("hold dropped while ringing")
	}
	// The incoming call ends: the hold goes.
	rig.radio.set(func(f *fakeRadio) { f.callState = 0; f.stuck = false })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	waitFor(t, "released", func() bool { return rig.power() == netmode.MaskAllR && !rig.markerExists() })
}

func TestNetworkGuardBusy(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, nil, nil)
	if need, _ := rig.net.NeedsHold(t.Context()); !need {
		t.Fatal("no hold needed")
	}
	rig.radio.set(func(f *fakeRadio) { f.callState = 1 })
	held, err := rig.net.PrepareOutgoing(t.Context())
	if status.Code(err) != codes.Aborted || held {
		t.Fatalf("%v %v", held, err)
	}
	if rig.power() != netmode.MaskAllR || rig.markerExists() {
		t.Error("changed during a call")
	}
}

func TestNetworkRecoversAtStart(t *testing.T) {
	marker := &netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE, SavedMode: 24, SubID: 1, PrevPower: netmode.MaskAllR}
	rig := newNetworkRig(t, 10*time.Millisecond, func(f *fakeRadio) { f.power = netmode.MaskLTE }, marker)
	waitFor(t, "recovered", func() bool { return rig.power() == netmode.MaskAllR && !rig.markerExists() })
	if ok, detail := rig.net.Ready(); !ok {
		t.Errorf("not ready: %s", detail)
	}
}

func TestNetworkNoRecoveryDuringCall(t *testing.T) {
	marker := &netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE, SavedMode: 24, SubID: 1, PrevPower: netmode.MaskAllR}
	rig := newNetworkRig(t, 10*time.Millisecond, func(f *fakeRadio) { f.power = netmode.MaskLTE; f.callState = 2 }, marker)
	waitFor(t, "probed", func() bool { ok, _ := rig.net.Ready(); return ok })
	if rig.power() != netmode.MaskLTE || !rig.markerExists() {
		t.Fatal("recovered during a call")
	}
}

func TestNetworkPersistentRecoverySkipsUserChoice(t *testing.T) {
	marker := &netmode.Marker{Kind: netmode.KindPersistent, Hold: netmode.HoldLTE, SavedMode: 24, SubID: 1, PrevPower: netmode.MaskAllR, SetMode: 11}
	rig := newNetworkRig(t, 10*time.Millisecond, func(f *fakeRadio) { f.saved[1] = 9 }, marker)
	waitFor(t, "marker gone", func() bool { return !rig.markerExists() })
	if rig.saved() != 9 {
		t.Errorf("the user's mode was overwritten: %d", rig.saved())
	}

	// Still ours: restored.
	marker.SubID = 2
	rig2 := newNetworkRig(t, 10*time.Millisecond, func(f *fakeRadio) { f.saved[2] = 11 }, marker)
	waitFor(t, "other sub restored", func() bool {
		return !rig2.markerExists() && rig2.radio.read(func(f *fakeRadio) bool { return f.saved[2] == 24 })
	})
}

func TestNetworkNudgeCancelledByRinging(t *testing.T) {
	rig := newNetworkRig(t, time.Hour, nil, nil)
	saved := nudgeMax
	nudgeMax = time.Minute
	t.Cleanup(func() { nudgeMax = saved })
	if !rig.outgoing(t) {
		t.Fatal("not held")
	}
	// The SCR01 does not return to SA: the nudge waits.
	rig.radio.set(func(f *fakeRadio) { f.stuck = true })
	waitFor(t, "nudge", func() bool { return rig.power() == netmode.MaskNR })
	rig.radio.set(func(f *fakeRadio) { f.callState = 1 })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true})
	waitFor(t, "nudge released while ringing", func() bool { return rig.power() == netmode.MaskAllR && !rig.markerExists() })
}

func TestNetworkSetMode(t *testing.T) {
	rig := newNetworkRig(t, 10*time.Millisecond, nil, nil)
	waitFor(t, "ready", func() bool { ok, _ := rig.net.Ready(); return ok })
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	if _, err := rig.net.SetMode(t.Context(), pb.NetworkMode_NETWORK_MODE_LTE_ONLY, false); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("during a call: %v", err)
	}
	rig.net.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	waitFor(t, "after the call", func() bool { return rig.net.State(t.Context()).CanSet })
	network, err := rig.net.SetMode(t.Context(), pb.NetworkMode_NETWORK_MODE_LTE_ONLY, false)
	if err != nil || network.Mode != pb.NetworkMode_NETWORK_MODE_LTE_ONLY || network.GetRilMode() != 11 {
		t.Fatalf("%v %v", network, err)
	}
	if rig.radio.read(func(f *fakeRadio) bool { return f.list != "11,26" }) {
		t.Error("list not rewritten")
	}
	if _, err := rig.net.SetMode(t.Context(), pb.NetworkMode_NETWORK_MODE_NR_ONLY, true); err != nil || rig.saved() != 23 {
		t.Fatalf("confirmed 5G only: %v %d", err, rig.saved())
	}
}

func TestNetworkForeignPowerMask(t *testing.T) {
	foreign := netmode.MaskAllR &^ 1
	rig := newNetworkRig(t, 10*time.Millisecond, func(f *fakeRadio) { f.power = foreign }, nil)
	waitFor(t, "ready", func() bool { ok, _ := rig.net.Ready(); return ok })
	if detail := rig.net.State(t.Context()).Detail; !strings.Contains(detail, "Another setting") {
		t.Errorf("detail %q", detail)
	}
	if !rig.outgoing(t) {
		t.Fatal("not held")
	}
	waitFor(t, "foreign mask restored", func() bool { return rig.power() == foreign && !rig.markerExists() })
}

func TestNetworkWithoutRoot(t *testing.T) {
	shortNetworkTimes(t, time.Hour)
	n := NewNetwork(NetworkConfig{
		Shell: func(context.Context, string) (string, error) { t.Error("shell without root"); return "", nil },
		Root:  func(context.Context) bool { return false },
		APK:   "/a.apk",
		Access: func(context.Context) pb.RadioAccess {
			return pb.RadioAccess_RADIO_ACCESS_NR_NSA
		},
	})
	t.Cleanup(n.Stop)
	network := n.State(t.Context())
	if network.Access != pb.RadioAccess_RADIO_ACCESS_NR_NSA || network.Detail != needsRoot || network.CanSet {
		t.Errorf("%v", network)
	}
	if need, err := n.NeedsHold(t.Context()); need || err != nil {
		t.Errorf("%v %v", need, err)
	}
}
