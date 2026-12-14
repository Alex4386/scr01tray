//go:build companion

package companion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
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
)

const notSetUpForCalls = "Android on the SCR01 is not set up for calls"

// voiceSetup makes Android on the SCR01 ready for VoLTE calls, as far as root can at
// runtime: the voice overlay, and Samsung IMS's switches. All of it resets at boot.
type voiceSetup struct {
	shell      Shell
	overlayAPK string
	// smsOverlayAPK is the overlay's SMS variant, bound while wantSMS says so.
	smsOverlayAPK string
	wantSMS       func() bool
	// fixedIMSPid is the Samsung IMS that started after our switch fix: if it still
	// has VoLTE off, restarting it again would only loop.
	fixedIMSPid string
	// lastSwitch is when the overlay last changed for Enable SMS.
	lastSwitch time.Time
	// smsDetail is why the overlay's SMS variant is not bound, for the SMS state.
	smsDetail string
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
	if !probe.IMSEnabled || !probe.VoLTEEnabled {
		if !idle() {
			return false, waitingForCall
		}
		if probe.IMSPid == "" {
			return false, "Samsung IMS is not running on the SCR01"
		}
		if probe.IMSPid == v.fixedIMSPid {
			return false, "Samsung IMS has VoLTE turned off"
		}
		if _, err := v.shell(ctx, voice.IMSSwitchFixCommand(probe.IMSPid)); err != nil {
			return false, "Couldn't turn on VoLTE in Samsung IMS"
		}
		old := probe.IMSPid
		for waited := time.Duration(0); waited < imsRestartMax; waited += imsPollEvery {
			if !sleep(ctx, imsPollEvery) {
				return false, waitingForCall
			}
			if probe, err = v.probe(ctx); err == nil && probe.IMSPid != "" && probe.IMSPid != old {
				v.fixedIMSPid = probe.IMSPid
				break
			}
		}
		if !idle() {
			return false, waitingForCall
		}
		_, _ = v.shell(ctx, voice.IMSKickCommand)
		if probe, err = v.probe(ctx); err != nil {
			return false, "Couldn't check the SCR01's phone setup"
		}
	}
	switch {
	case !probe.VoiceCapable:
		return false, notSetUpForCalls
	case !probe.IMSEnabled || !probe.VoLTEEnabled:
		return false, "Samsung IMS has VoLTE turned off"
	}
	return true, ""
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
	if !sleep(ctx, overlaySettle) {
		return false, waitingForCall
	}
	probe, err := v.probe(ctx)
	if err != nil || !probe.VoiceCapable {
		return false, notSetUpForCalls
	}
	if !idle() {
		return false, waitingForCall
	}
	_, _ = v.shell(ctx, voice.PhoneRestartCommand)
	if !sleep(ctx, phoneRestart) {
		return false, waitingForCall
	}
	return true, ""
}

// kick makes a restarted Samsung IMS apply its switches.
func (v *voiceSetup) kick(ctx context.Context) {
	_, _ = v.shell(ctx, voice.IMSKickCommand)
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
