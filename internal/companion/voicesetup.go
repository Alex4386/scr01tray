//go:build companion

package companion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

// Voice setup waits; variables so tests can shorten them.
var (
	overlaySettle = 3 * time.Second
	phoneRestart  = 20 * time.Second
	imsPollEvery  = 2 * time.Second
	imsRestartMax = 40 * time.Second
	// switchEvery bounds overlay changes made for Enable SMS (not for voice): one per
	// 10 minutes, so a device that does not take a variant never loops restarting
	// its phone.
	switchEvery = 10 * time.Minute
	// fixBackoff is how long a Samsung IMS that still has VoLTE off after our fix is
	// left alone, after the first, second and third fix. IMS can write its carrier
	// defaults back; each fix drops its registration, so after the last one it is
	// left alone until its switches read on again.
	fixBackoff = []time.Duration{5 * time.Minute, 15 * time.Minute, 60 * time.Minute}
)

const (
	notSetUpForCalls = "Android on the SCR01 is not set up for calls"
	// imsNoSwitch: the switch file could not be read, or lacks a line. Not proof
	// that VoLTE is off, so it does not block calls (CallAudio.VoiceSetup).
	imsNoSwitch   = "Samsung IMS's settings have no VoLTE switch"
	imsNotRunning = "Samsung IMS is not running on the SCR01"
	// volteSetupOff: VoLTE Calls is off, so the setup is not applied or kept.
	volteSetupOff = "VoLTE Calls is off: the VoLTE setup is not kept"
)

// voiceSetup makes Android on the SCR01 ready for VoLTE calls, as far as root can at
// runtime: the voice overlay, and Samsung IMS's switches. All of it resets at boot.
type voiceSetup struct {
	shell      Shell
	overlayAPK string
	// smsOverlayAPK is the overlay's SMS variant, bound while wantSMS says so.
	smsOverlayAPK string
	wantSMS       func() bool
	// fixedIMSPid is the Samsung IMS that started after our switch fix, at fixedAt:
	// if it still has VoLTE off, restarting it again soon would only loop.
	fixedIMSPid string
	fixedAt     time.Time
	// fixTries counts fixes since the switches last read on.
	fixTries int
	// kickedIMSPid is the Samsung IMS last kicked. Each new one is kicked once, even
	// when its switches already read on: the file outlives a reboot, the kick does not.
	kickedIMSPid string
	// kickFailed: the last kick failed, and it was logged.
	kickFailed bool
	// phoneRestartPending: an overlay was bound, and the phone process has not been
	// restarted yet to read it (a call cut the setup short).
	phoneRestartPending bool
	// lastSwitch is when the overlay last changed for Enable SMS.
	lastSwitch time.Time
	// smsDetail is why the overlay's SMS variant is not bound, for the SMS state.
	smsDetail string
	// persistAt is when persist last checked.
	persistAt time.Time
	// persistTried is the persist steps tried for the phone process persistPhone:
	// each is tried once per phone process, so one that does not stick (a carrier
	// config set reloads IMS's config) is not repeated every persistEvery.
	persistTried map[string]bool
	persistPhone string
	// ccUnreadLogged: the unreadable carrier config keys were logged.
	ccUnreadLogged bool
}

// wantedOverlay is the overlay variant to bind, and its SHA.
func (v *voiceSetup) wantedOverlay() (apk, sha string) {
	if v.wantSMS != nil && v.wantSMS() {
		if overlayIsOurs(v.smsOverlayAPK, voice.OurSMSCinnamonSHA) {
			return v.smsOverlayAPK, voice.OurSMSCinnamonSHA
		}
		v.smsDetail = "This companion has no SMS overlay: update it"
	}
	return v.overlayAPK, voice.OurCinnamonSHA
}

// variantChange says whether the bound overlay is the wrong one of ours (or stock
// while the SMS one is wanted). Decided by what is bound, never by the lookup alone:
// a stock image that is already SMS capable is left as it is.
func variantChange(probe voice.Probe, wantSHA string) bool {
	if wantSHA == voice.OurSMSCinnamonSHA {
		return probe.BoundSHA != voice.OurSMSCinnamonSHA
	}
	return probe.BoundSHA == voice.OurSMSCinnamonSHA
}

// run sets up what is missing. Each step checks idle() first and does nothing that
// is already done.
func (v *voiceSetup) run(ctx context.Context, idle func() bool) (bool, string) {
	if !idle() {
		return false, waitingForCall
	}
	v.persist(ctx, idle)
	probe, err := v.probe(ctx)
	if err != nil {
		return false, "Couldn't check the SCR01's phone setup"
	}
	v.smsDetail = ""
	apk, sha := v.wantedOverlay()
	switch {
	case !probe.VoiceCapable:
		switching := probe.BoundSHA == voice.OtherOverlay(sha)
		if ok, detail := v.overlay(ctx, idle, apk, sha, switching); !ok {
			return false, detail
		}
		if probe, err = v.probe(ctx); err != nil {
			return false, "Couldn't check the SCR01's phone setup"
		}
	case variantChange(probe, sha):
		// Voice works already: a failed switch is only Enable SMS's problem.
		if since := time.Since(v.lastSwitch); !v.lastSwitch.IsZero() && since < switchEvery {
			v.smsDetail = "Waiting to switch the overlay again"
			break
		}
		v.lastSwitch = time.Now()
		switching := probe.BoundSHA == voice.OtherOverlay(sha)
		ok, detail := v.overlay(ctx, idle, apk, sha, switching)
		if detail == waitingForCall {
			// Cut short by a call: try again after it, not 10 minutes later.
			v.lastSwitch = time.Time{}
			return false, waitingForCall
		}
		if !ok {
			v.smsDetail = detail
		}
		if probe, err = v.probe(ctx); err != nil {
			return false, "Couldn't check the SCR01's phone setup"
		}
	}
	if v.phoneRestartPending && probe.VoiceCapable {
		if ok, detail := v.restartPhone(ctx, idle); !ok {
			return false, detail
		}
	}
	if !probe.SwitchesOff() && !probe.SwitchesMissing() {
		v.fixTries = 0
	}
	if probe.SwitchesOff() && v.fixDue(probe.IMSPid) {
		if !idle() {
			return false, waitingForCall
		}
		if _, err := v.shell(ctx, voice.IMSSwitchFixCommand(probe.IMSPid)); err != nil {
			return false, "Couldn't turn on VoLTE in Samsung IMS"
		}
		v.fixTries++
		old, seen := probe.IMSPid, probe.IMSPid
		for waited := time.Duration(0); waited < imsRestartMax; waited += imsPollEvery {
			if !sleep(ctx, imsPollEvery) {
				// Counts as fixed: the next try waits its turn.
				v.fixedIMSPid, v.fixedAt = seen, time.Now()
				return false, waitingForCall
			}
			if p, err := v.probe(ctx); err == nil && p.IMSPid != "" {
				seen = p.IMSPid
				if seen != old {
					break
				}
			}
		}
		// Whether or not a new IMS came up in time: a slow one is not restarted again
		// at the next pass.
		v.fixedIMSPid, v.fixedAt = seen, time.Now()
		if v.fixTries >= len(fixBackoff) {
			log.Printf("voice setup: Samsung IMS fixed %d times: left alone until its switches read on", v.fixTries)
		}
		if probe, err = v.probe(ctx); err != nil {
			return false, "Couldn't check the SCR01's phone setup"
		}
	}
	if probe.IMSPid != "" && probe.IMSPid != v.kickedIMSPid {
		if !idle() {
			return false, waitingForCall
		}
		v.kickIMS(ctx, probe.IMSPid)
		if probe, err = v.probe(ctx); err != nil {
			return false, "Couldn't check the SCR01's phone setup"
		}
	}
	return verdict(probe)
}

// verdict says whether what probe found is ready for VoLTE calls, or why not.
func verdict(probe voice.Probe) (bool, string) {
	switch {
	case !probe.VoiceCapable:
		return false, notSetUpForCalls
	case probe.IMSPid == "":
		return false, imsNotRunning
	case probe.SwitchesMissing():
		return false, imsNoSwitch
	case !probe.IMSEnabled || !probe.VoLTEEnabled:
		return false, "Samsung IMS has VoLTE turned off"
	}
	return true, ""
}

// check is run's verdict without setting anything up: for while VoLTE Calls is off.
// It changes nothing on the SCR01.
func (v *voiceSetup) check(ctx context.Context) (bool, string) {
	probe, err := v.probe(ctx)
	if err != nil {
		return false, "Couldn't check the SCR01's phone setup"
	}
	v.smsDetail = ""
	if v.wantSMS != nil && v.wantSMS() && probe.BoundSHA != voice.OurSMSCinnamonSHA && !probe.SMSCapable {
		v.smsDetail = volteSetupOff
	}
	ok, detail := verdict(probe)
	if !ok && detail != imsNoSwitch {
		return false, volteSetupOff + ". " + detail
	}
	return ok, detail
}

// resume makes the next run do everything again after VoLTE Calls was off: the
// persistent fixes are checked at once, and Samsung IMS is kicked.
func (v *voiceSetup) resume() {
	v.persistAt = time.Time{}
	v.kickedIMSPid = ""
}

// persistEvery spaces persist's checks: what it fixes rarely changes.
var persistEvery = 30 * time.Minute

// persist checks the persistent VoLTE fixes (IMS APN, VoLTE user switch, carrier
// config, volte_avail_ovr) and sets only what reads wrong, each step once per phone
// process. It never fails the setup: what it could not set is logged, and checked
// again later. After a change Samsung IMS is kicked again, to pick it up.
func (v *voiceSetup) persist(ctx context.Context, idle func() bool) {
	if !v.persistAt.IsZero() && time.Since(v.persistAt) < persistEvery {
		return
	}
	v.persistAt = time.Now()
	output, err := v.shell(ctx, voice.PersistProbeCommand)
	if err != nil && output == "" {
		log.Printf("voice setup: persistent fixes: couldn't check")
		return
	}
	probe := voice.ParsePersistProbe(output)
	if unread := probe.UnreadableCarrierConfig(); probe.LGUPlus && len(unread) > 0 && !v.ccUnreadLogged {
		v.ccUnreadLogged = true
		log.Printf("voice setup: carrier config %s: unreadable, not set", strings.Join(unread, " "))
	}
	if v.persistTried == nil || (probe.PhonePid != "" && probe.PhonePid != v.persistPhone) {
		v.persistTried, v.persistPhone = map[string]bool{}, probe.PhonePid
	}
	changed := false
	for _, step := range voice.PersistPlan(probe) {
		if v.persistTried[step.Name] {
			continue
		}
		if !idle() {
			// Finish after the call.
			v.persistAt = time.Time{}
			break
		}
		v.persistTried[step.Name] = true
		if _, err := v.shell(ctx, step.Command); err != nil {
			log.Printf("voice setup: %s: couldn't set", step.Name)
			continue
		}
		log.Printf("voice setup: %s: set", step.Name)
		changed = true
	}
	if !changed {
		return
	}
	// A new IMS APN or VoLTE switch is read when Samsung IMS is kicked.
	v.kickedIMSPid = ""
	output, _ = v.shell(ctx, voice.PersistProbeCommand)
	for _, step := range voice.PersistPlan(voice.ParsePersistProbe(output)) {
		log.Printf("voice setup: %s: still wrong", step.Name)
	}
}

// overlay binds an overlay variant (apk, whose SHA-256 is sha), then restarts the
// phone process to read it. switching: in place of our other variant.
func (v *voiceSetup) overlay(ctx context.Context, idle func() bool, apk, sha string, switching bool) (bool, string) {
	if !overlayIsOurs(apk, sha) {
		return false, notSetUpForCalls
	}
	if !idle() {
		return false, waitingForCall
	}
	if _, err := v.shell(ctx, voice.OverlayBindCommand(apk, sha)); err != nil {
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) && exit.ExitCode() == voice.ExitUnexpectedOverlay {
			return false, "Unexpected Cinnamon overlay: not touched"
		}
		return false, "Couldn't set up the voice overlay"
	}
	if !idle() {
		return false, waitingForCall
	}
	_, _ = v.shell(ctx, voice.OverlayEnableCommand(switching))
	v.phoneRestartPending = true
	if !sleep(ctx, overlaySettle) {
		return false, waitingForCall
	}
	probe, err := v.probe(ctx)
	if err != nil || !probe.VoiceCapable {
		return false, notSetUpForCalls
	}
	return v.restartPhone(ctx, idle)
}

// restartPhone restarts the phone process to read a bound overlay, then waits for it.
func (v *voiceSetup) restartPhone(ctx context.Context, idle func() bool) (bool, string) {
	if !idle() {
		return false, waitingForCall
	}
	_, _ = v.shell(ctx, voice.PhoneRestartCommand)
	v.phoneRestartPending = false
	if !sleep(ctx, phoneRestart) {
		return false, waitingForCall
	}
	return true, ""
}

// fixDue says whether the switch fix may restart Samsung IMS (pid) now: a new IMS
// at once, the one already fixed after fixBackoff, and never past its last try.
func (v *voiceSetup) fixDue(pid string) bool {
	switch {
	case v.fixTries >= len(fixBackoff):
		return false
	case v.fixTries == 0 || pid != v.fixedIMSPid:
		return true
	}
	return time.Since(v.fixedAt) >= fixBackoff[v.fixTries-1]
}

// kickIMS makes Samsung IMS (pid) apply its switches. Each IMS is tried once: a kick
// that fails is not run again every pass, and its failure is logged once.
func (v *voiceSetup) kickIMS(ctx context.Context, pid string) {
	v.kickedIMSPid = pid
	if _, err := v.shell(ctx, voice.IMSKickCommand); err != nil {
		if !v.kickFailed {
			log.Printf("voice setup: Samsung IMS kick failed")
		}
		v.kickFailed = true
		return
	}
	v.kickFailed = false
}

// kick makes a restarted Samsung IMS apply its switches, unless run already kicked
// that IMS.
func (v *voiceSetup) kick(ctx context.Context) {
	probe, err := v.probe(ctx)
	if err != nil || probe.IMSPid == "" || probe.IMSPid == v.kickedIMSPid {
		return
	}
	v.kickIMS(ctx, probe.IMSPid)
}

func (v *voiceSetup) probe(ctx context.Context) (voice.Probe, error) {
	output, err := v.shell(ctx, voice.ProbeCommand)
	if err != nil && output == "" {
		return voice.Probe{}, err
	}
	return voice.ParseProbe(output), nil
}

// overlayIsOurs: the shipped overlay is there, byte for byte the one proven.
func overlayIsOurs(path, sha string) bool {
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == sha
}
