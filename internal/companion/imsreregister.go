//go:build companion

package companion

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/netmode"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ReregisterIms waits; variables so tests can shorten them. Kick, IMS restart and
// phone restart together, plus the wait for the setup's slot, stay under the
// clients' 180 s timeout (core.longCalls).
var (
	// reregisterKickWait is how long IMS gets to register after the kick.
	reregisterKickWait = 20 * time.Second
	// reregisterRestartWait is how long it gets after a restart (IMS or phone).
	reregisterRestartWait = 40 * time.Second
	reregisterPollEvery   = 2 * time.Second
	// reregisterLockWait is how long it waits for a running setup pass.
	reregisterLockWait = 30 * time.Second
	// restartCooldown: Samsung IMS, or the phone process, is restarted at most once
	// in this time, however often Re-register is pressed.
	restartCooldown = 5 * time.Minute
)

const (
	volteCallsOff        = "VoLTE Calls is off"
	reregisterRunning    = "Re-registering already"
	callDuringReregister = "A call came in: stopped"
	volteOffDuring       = "VoLTE Calls was turned off: stopped"
	setupBusy            = "The SCR01's phone setup is running: try again in a minute"
	couldNotCheckSetup   = "Couldn't check the SCR01's phone setup"
)

// reregisterResult is what Reregister did.
type reregisterResult struct {
	registered      bool
	known           bool
	detail          string
	restartedIMS    bool
	restartedPhone  bool
	canRestartPhone bool
}

// imsRegistered reads whether IMS is registered now. known is false when it couldn't
// be read.
type imsRegistered func(ctx context.Context) (registered, known bool)

// Reregister makes Samsung IMS register again: the setup's kick, then a restart of
// Samsung IMS, then, with restartPhone, of the phone process. It never kills anything
// else, kills only while no call is up (checked in the same root shell), and restarts
// each at most once per restartCooldown. on says whether VoLTE Calls is on (nil: the
// engine's setting). The caller has checked root, VoLTE Calls and that no call is up.
func (a *CallAudio) Reregister(ctx context.Context, registered imsRegistered, on func() bool, restartPhone bool) (reregisterResult, error) {
	if !a.reregistering.CompareAndSwap(false, true) {
		return reregisterResult{}, status.Error(codes.Aborted, reregisterRunning)
	}
	defer a.reregistering.Store(false)
	lockCtx, cancel := context.WithTimeout(ctx, reregisterLockWait)
	locked := a.lockSetup(lockCtx)
	cancel()
	if !locked {
		if ctx.Err() != nil {
			return reregisterResult{}, status.FromContextError(ctx.Err()).Err()
		}
		return reregisterResult{}, status.Error(codes.Unavailable, setupBusy)
	}
	defer a.unlockSetup()
	// After it, a pass sees what changed.
	defer a.Recheck()
	if registered == nil {
		registered = a.voiceRegistered
	}
	if on == nil {
		on = a.volteSetupOn
	}
	// Turned off while this waited for the setup.
	if !on() {
		return reregisterResult{}, status.Error(codes.FailedPrecondition, volteCallsOff)
	}
	if !a.idle() {
		return reregisterResult{}, status.Error(codes.FailedPrecondition, notDuringCall)
	}
	v := a.setup
	var result reregisterResult
	// stopped is why it must stop before a restart, or "".
	stopped := func() string {
		switch {
		case !a.idle():
			return callDuringReregister
		case !on():
			return volteOffDuring
		case ctx.Err() != nil:
			return "Stopped before IMS registered"
		}
		return ""
	}
	finish := func(registeredNow bool, detail string) (reregisterResult, error) {
		result.registered, result.known, result.detail = registeredNow, true, detail
		return result, nil
	}

	// 1. The kick the setup uses.
	probe, err := v.probe(ctx)
	if err != nil {
		return result, status.Error(codes.Unavailable, couldNotCheckSetup)
	}
	pid := probe.IMSPid
	if pid != "" {
		v.kickIMS(ctx, pid)
		if a.waitRegistered(ctx, registered, reregisterKickWait, nil) {
			return finish(true, "IMS registered")
		}
	}
	if why := stopped(); why != "" {
		result.detail = why
		return result, nil
	}

	// 2. Samsung IMS, restarted: it is persistent, so Android starts it again.
	imsCooling := !a.lastIMSRestart.IsZero() && time.Since(a.lastIMSRestart) < restartCooldown
	if pid != "" && !imsCooling {
		after, err := v.probe(ctx)
		if err != nil {
			result.detail = couldNotCheckSetup
			return result, nil
		}
		if after.IMSPid != "" {
			if why := stopped(); why != "" {
				result.detail = why
				return result, nil
			}
			out, err := v.shell(ctx, netmode.GuardedCommand(voice.IMSRestartCommand(after.IMSPid)))
			switch {
			case netmode.ParseTool(out).Busy:
				result.detail = callDuringReregister
				return result, nil
			case err != nil:
				log.Printf("ims reregister: Samsung IMS restart failed")
			default:
				result.restartedIMS = true
				a.lastIMSRestart = time.Now()
				log.Printf("ims reregister: Samsung IMS restarted")
				current := after.IMSPid
				registeredNow := a.waitRegistered(ctx, registered, reregisterRestartWait, &current)
				after.IMSPid = current
				if registeredNow {
					return finish(true, "IMS registered after restarting Samsung IMS")
				}
			}
		}
		pid = after.IMSPid
	}
	if why := stopped(); why != "" {
		result.detail = why
		return result, nil
	}

	// 3. The phone process, only when asked.
	phoneCooling := !a.lastPhoneRestart.IsZero() && time.Since(a.lastPhoneRestart) < restartCooldown
	if restartPhone && !phoneCooling {
		out, err := v.shell(ctx, netmode.GuardedCommand(voice.PhoneRestartCommand))
		switch {
		case netmode.ParseTool(out).Busy:
			result.detail = callDuringReregister
			return result, nil
		case err != nil:
			log.Printf("ims reregister: phone restart failed")
		default:
			result.restartedPhone = true
			a.lastPhoneRestart = time.Now()
			log.Printf("ims reregister: phone restarted")
			current := pid
			if a.waitRegistered(ctx, registered, reregisterRestartWait, &current) {
				return finish(true, "IMS registered after restarting the phone service")
			}
		}
	}
	if why := stopped(); why != "" {
		result.detail = why
		return result, nil
	}
	ok, known := registered(ctx)
	if known && ok {
		return finish(true, "IMS registered")
	}
	result.known = known
	switch {
	case result.restartedPhone:
		result.detail = "IMS is still not registered after restarting the phone service"
	case restartPhone && phoneCooling:
		result.detail = "IMS is still not registered. The phone service was restarted a moment ago: try again in a few minutes"
	case pid == "":
		result.detail = imsNotRunning
	case result.restartedIMS:
		result.detail = "IMS is still not registered after restarting Samsung IMS"
	case imsCooling:
		result.detail = "IMS is still not registered. Samsung IMS was restarted a moment ago, so it was only nudged"
	default:
		result.detail = "IMS is still not registered"
	}
	// The phone service is the next step once Samsung IMS was restarted, now or a
	// moment ago.
	result.canRestartPhone = !result.restartedPhone && !phoneCooling && pid != "" && (result.restartedIMS || imsCooling)
	return result, nil
}

// waitRegistered polls until IMS is registered, for at most wait (wall clock). With
// pid, a new Samsung IMS (a pid other than *pid) is kicked once, as the setup does.
// Polls are cheap reads: pidof and the IMS lines, no app_process.
func (a *CallAudio) waitRegistered(ctx context.Context, registered imsRegistered, wait time.Duration, pid *string) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if !sleep(ctx, min(reregisterPollEvery, time.Until(deadline))) || !a.idle() {
			return false
		}
		if pid != nil {
			if now := a.imsPid(ctx); now != "" && now != *pid {
				*pid = now
				a.setup.kickIMS(ctx, now)
			}
		}
		if ok, known := registered(ctx); known && ok {
			return true
		}
	}
	return false
}

// imsPid is Samsung IMS's pid now, or "".
func (a *CallAudio) imsPid(ctx context.Context) string {
	out, _ := a.setup.shell(ctx, voice.IMSPidCommand)
	if fields := strings.Fields(out); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

// voiceRegistered is the voice probe's registered count, for when there is no
// network mode to ask.
func (a *CallAudio) voiceRegistered(ctx context.Context) (bool, bool) {
	probe, err := a.setup.probe(ctx)
	if err != nil {
		return false, false
	}
	return probe.Registered, true
}

func (s *Server) ReregisterIms(ctx context.Context, request *pb.ReregisterImsRequest) (*pb.ReregisterImsResponse, error) {
	return ReregisterIMS(ctx, s.config.Audio, s.config.Network, s.config.Policy, request.GetRestartPhone())
}

// ReregisterIMS is the ReregisterIms RPC, for the companion's own screen too. network
// may be nil.
func ReregisterIMS(ctx context.Context, audio *CallAudio, network *Network, policy *PolicyStore, restartPhone bool) (*pb.ReregisterImsResponse, error) {
	if audio == nil {
		return nil, status.Error(codes.FailedPrecondition, NoCallAudioDetail())
	}
	if policy == nil {
		return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	if !audio.cfg.Root(ctx) {
		return nil, status.Error(codes.FailedPrecondition, noRootDetail())
	}
	if !netmode.VoLTESetup(policy.Get()) {
		return nil, status.Error(codes.FailedPrecondition, volteCallsOff)
	}
	if !audio.idle() {
		return nil, status.Error(codes.FailedPrecondition, notDuringCall)
	}
	var registered imsRegistered
	if network != nil {
		registered = func(ctx context.Context) (bool, bool) {
			// The cheap read polled while waiting: no app_process.
			if st := network.run(ctx, netmode.WaitCommand()); st.IMS.Known {
				return st.IMS.Registered, true
			}
			return audio.voiceRegistered(ctx)
		}
	}
	on := func() bool { return netmode.VoLTESetup(policy.Get()) }
	result, err := audio.Reregister(ctx, registered, on, restartPhone)
	if err != nil {
		return nil, err
	}
	response := &pb.ReregisterImsResponse{
		Registered: result.registered, Detail: result.detail,
		RestartedIms: result.restartedIMS, RestartedPhone: result.restartedPhone,
		CanRestartPhone: result.canRestartPhone,
	}
	if network != nil {
		network.forget()
		response.Network = network.State(ctx)
	} else {
		response.Network = &pb.CellularNetwork{
			Mode: pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, Hold: pb.NetworkHold_NETWORK_HOLD_NONE,
			ImsRegistered: result.registered, ImsKnown: result.known, Detail: networkUnavailable(),
		}
	}
	return response, nil
}

// VoiceState is VoLTE Calls and IMS for the companion's own screen. audio and network
// may be nil.
func VoiceState(ctx context.Context, audio *CallAudio, network *Network, policy *PolicyStore) *pb.HostVoiceState {
	state := &pb.HostVoiceState{Policy: policy.Get()}
	if network != nil {
		state.Network = network.State(ctx)
	} else {
		state.Network = &pb.CellularNetwork{
			Mode: pb.NetworkMode_NETWORK_MODE_UNSPECIFIED, Hold: pb.NetworkHold_NETWORK_HOLD_NONE,
			Detail: networkUnavailable(),
		}
	}
	if audio == nil {
		state.SetupDetail = NoCallAudioDetail()
		return state
	}
	state.SetupReady, state.SetupDetail = audio.VoiceSetup()
	state.Reregistering = audio.reregistering.Load()
	state.CanReregister = audio.cfg.Root(ctx) && audio.idle() && netmode.VoLTESetup(state.Policy)
	return state
}
