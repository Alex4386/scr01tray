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
)

const notSetUpForCalls = "Android on the SCR01 is not set up for calls"

// voiceSetup makes Android on the SCR01 ready for VoLTE calls, as far as root can at
// runtime: the voice overlay, and Samsung IMS's switches. All of it resets at boot.
type voiceSetup struct {
	shell      Shell
	overlayAPK string
	// fixedIMSPid is the Samsung IMS that started after our switch fix: if it still
	// has VoLTE off, restarting it again would only loop.
	fixedIMSPid string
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
	if !probe.VoiceCapable {
		if ok, detail := v.overlay(ctx, idle); !ok {
			return false, detail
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

// overlay binds the voice overlay, then restarts the phone process to read it.
func (v *voiceSetup) overlay(ctx context.Context, idle func() bool) (bool, string) {
	if !overlayIsOurs(v.overlayAPK) {
		return false, notSetUpForCalls
	}
	if !idle() {
		return false, waitingForCall
	}
	if _, err := v.shell(ctx, voice.OverlayBindCommand(v.overlayAPK)); err != nil {
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) && exit.ExitCode() == voice.ExitUnexpectedOverlay {
			return false, "Unexpected Cinnamon overlay: not touched"
		}
		return false, "Couldn't set up the voice overlay"
	}
	if !idle() {
		return false, waitingForCall
	}
	_, _ = v.shell(ctx, voice.OverlayEnableCommand)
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
func overlayIsOurs(path string) bool {
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == voice.OurCinnamonSHA
}
