//go:build companion

package companion

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	"github.com/Alex4386/scr01tray/internal/voice"
)

// SMS setup waits; variables so tests can shorten them.
var (
	smsRegisterMax = 90 * time.Second
	roleListWait   = 15 * time.Second
)

// smsSetup runs the device steps behind Enable SMS (root): permissions, Samsung IMS's
// SMS over IMS, and the SMS role. The overlay's SMS variant is the voice setup's
// part (voiceSetup.wantSMS). Every step reads the state first and runs only while
// the phone is idle; turning the setting off undoes what turning it on did, in an
// order that leaves the steps that may kill the companion for late. Only Samsung IMS
// and the permission controller are restarted here; never system_server.
type smsSetup struct {
	shell         Shell
	pkg           string
	roleRefresh   func(context.Context) error
	held          func(context.Context) bool
	roleAvailable func(context.Context) bool

	// fixedIMSPid is the Samsung IMS that started after our switch: if it still has
	// SMS over IMS off, restarting it again would only loop.
	fixedIMSPid string
	// pcBound is the overlay the permission controller last restarted for: it caches
	// whether the SMS role is available, so it restarts once per overlay change.
	pcBound string
	// phoneRestarted is when the phone process was last restarted from here.
	phoneRestarted time.Time
}

// step runs one command and logs how it went: no output on success; on failure the
// exit code and the output, digits masked, cut to 200 characters.
func (s *smsSetup) step(ctx context.Context, name, command string) (string, error) {
	output, err := s.shell(ctx, command)
	if err == nil {
		log.Printf("sms setup: %s: ok", name)
		return output, nil
	}
	code := -1
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	text := model.MaskDigits(output)
	if len(text) > 200 {
		text = text[:200]
	}
	log.Printf("sms setup: %s: exit %d: %s", name, code, text)
	return output, err
}

func exitCode(err error) int {
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func (s *smsSetup) probe(ctx context.Context) (voice.SMSProbe, error) {
	output, err := s.shell(ctx, voice.SMSProbeCommand(s.pkg))
	if err != nil && output == "" {
		return voice.SMSProbe{}, err
	}
	return voice.ParseSMSProbe(output), nil
}

const couldNotCheckSMS = "Couldn't check the SCR01's SMS setup"

// on runs the steps while Enable SMS is on. ready: SMS works with the companion as
// the SMS app; detail says why not, or warns (SMS over IMS missing).
func (s *smsSetup) on(ctx context.Context, idle func() bool, voiceOK bool) (ready bool, detail string, overIMS bool) {
	if !idle() {
		return false, waitingForCall, false
	}
	p, err := s.probe(ctx)
	if err != nil {
		return false, couldNotCheckSMS, false
	}
	if !p.Applied {
		_, _ = s.step(ctx, "mark", "mkdir -p "+voice.SMSStateDir+" && touch "+voice.SMSStateDir+"/applied")
	}

	// D1: the permissions the SMS app needs.
	if missing := p.Missing(); len(missing) > 0 {
		if !idle() {
			return false, waitingForCall, false
		}
		_, _ = s.step(ctx, "grant", voice.SMSGrantCommand(s.pkg, missing))
		if p, err = s.probe(ctx); err != nil {
			return false, couldNotCheckSMS, false
		}
		if missing = p.Missing(); len(missing) > 0 {
			return false, fmt.Sprintf("Android did not grant %s: reinstall the companion from SCR01 Tray", missing[0]), false
		}
	}

	// D2, D3: the overlay's SMS variant, bound by the voice setup.
	if !p.SMSCapablePhone || (p.BoundSHA != "" && p.BoundSHA != voice.OurSMSCinnamonSHA) {
		if voiceOK && p.SMSCapableAndroid && p.BoundSHA == voice.OurSMSCinnamonSHA &&
			time.Since(s.phoneRestarted) >= switchEvery {
			// Bound, but the phone process started before it (a call cut the setup
			// short): it reads the overlay only when it starts.
			if !idle() {
				return false, waitingForCall, false
			}
			s.phoneRestarted = time.Now()
			_, _ = s.step(ctx, "phone restart", voice.PhoneRestartCommand)
		}
		return false, "Waiting for the phone process", false
	}
	if p.BoundSHA != s.pcBound && p.PermissionController != "" {
		if !idle() {
			return false, waitingForCall, false
		}
		_, _ = s.step(ctx, "permission controller", voice.PermissionControllerRestartCommand(p.PermissionController))
		s.pcBound = p.BoundSHA
	}

	// D4: SMS over IMS in Samsung IMS.
	warning := ""
	if !p.SMSIP || !p.EnableServiceSmsip {
		switch {
		case p.IMSPid == "":
			warning = "Samsung IMS is not running on the SCR01"
		case p.IMSPid == s.fixedIMSPid:
			warning = "Samsung IMS has SMS over IMS turned off"
		default:
			if !idle() {
				return false, waitingForCall, false
			}
			if _, err := s.step(ctx, "smsip on", voice.SMSIPOnCommand(p.IMSPid)); err == nil {
				if !s.imsRestarted(ctx, p.IMSPid, true) {
					return false, waitingForCall, false
				}
				if !idle() {
					return false, waitingForCall, false
				}
				_, _ = s.step(ctx, "ims kick", voice.IMSKickCommand)
			} else if exitCode(err) != 3 {
				warning = "Couldn't turn on SMS over IMS in Samsung IMS"
			}
			if p, err = s.probe(ctx); err != nil {
				return false, couldNotCheckSMS, false
			}
		}
	}
	overIMS = p.HasService("smsip")
	if !overIMS && warning == "" {
		warning = "LG U+ did not register SMS over IMS"
	}

	// D5: the SMS role. Pruned while the overlay was missing, so this runs at every boot.
	if !s.held(ctx) {
		if !idle() {
			return false, waitingForCall, overIMS
		}
		holder := ""
		for _, h := range p.RoleHolders {
			if h != s.pkg {
				holder = h
				break
			}
		}
		smsDefault := p.SMSDefault
		if smsDefault == s.pkg {
			smsDefault = ""
		}
		_, _ = s.step(ctx, "save holder", voice.SMSSaveHolderCommand(holder, smsDefault))
		if !p.RoleListed && !s.roleAvailable(ctx) {
			if s.roleRefresh != nil {
				if err := s.roleRefresh(ctx); err != nil {
					log.Printf("sms setup: role refresh: %v", err)
				}
			}
			for waited := time.Duration(0); waited < roleListWait; waited += imsPollEvery {
				if !sleep(ctx, imsPollEvery) {
					return false, waitingForCall, overIMS
				}
				if s.roleAvailable(ctx) {
					break
				}
				if p, err = s.probe(ctx); err == nil && p.RoleListed {
					break
				}
			}
		}
		if !idle() {
			return false, waitingForCall, overIMS
		}
		_, _ = s.step(ctx, "role", voice.SMSRoleAddCommand(s.pkg))
		if !s.held(ctx) && p.PermissionController != "" {
			// The permission controller may still say the role is not available.
			_, _ = s.step(ctx, "permission controller", voice.PermissionControllerRestartCommand(p.PermissionController))
			if !sleep(ctx, overlaySettle) || !idle() {
				return false, waitingForCall, overIMS
			}
			_, _ = s.step(ctx, "role", voice.SMSRoleAddCommand(s.pkg))
		}
		if !s.held(ctx) {
			return false, "Android did not make the companion the SMS app", overIMS
		}
	}
	return true, warning, overIMS
}

// offResult is how far turning Enable SMS off got.
type offResult struct {
	detail string
	// beforeOverlayLeft: steps that must come before the overlay goes back remain.
	beforeOverlayLeft bool
}

// off undoes the steps while Enable SMS is off: SMS over IMS, the role, the
// permissions, then (after the voice setup has put the voice-only overlay back) the
// state. Nothing happens on a device where it never ran.
func (s *smsSetup) off(ctx context.Context, idle func() bool, undoing bool) offResult {
	waiting := offResult{detail: waitingForCall, beforeOverlayLeft: undoing}
	if !idle() {
		return waiting
	}
	p, err := s.probe(ctx)
	if err != nil {
		return offResult{detail: couldNotCheckSMS, beforeOverlayLeft: undoing}
	}
	if !p.Applied && !p.SMSIPChanged && !p.HolderSaved && len(p.GrantedByUs) == 0 {
		return offResult{}
	}
	if p.SMSIPChanged && p.IMSPid != "" {
		if _, err := s.step(ctx, "smsip off", voice.SMSIPOffCommand(p.IMSPid)); err == nil {
			if !s.imsRestarted(ctx, p.IMSPid, false) || !idle() {
				return waiting
			}
			_, _ = s.step(ctx, "ims kick", voice.IMSKickCommand)
		}
	}
	holds := s.held(ctx)
	for _, h := range p.RoleHolders {
		holds = holds || h == s.pkg
	}
	switch {
	case holds && !p.OwnRole():
		// The user granted it, or an earlier install got it: it stays.
		if p.HolderSaved || p.RoleInstall != "" {
			_, _ = s.step(ctx, "role forget", voice.SMSRoleForgetCommand)
		}
	case holds || p.HolderSaved:
		if !idle() {
			return waiting
		}
		// May kill the companion: the pass carries on after the restart.
		_, _ = s.step(ctx, "role restore", voice.SMSRoleRestoreCommand(s.pkg))
	}
	if len(p.GrantedByUs) > 0 {
		if !idle() {
			return waiting
		}
		_, _ = s.step(ctx, "revoke", voice.SMSRevokeCommand(s.pkg, p.GrantedByUs))
	}
	if p, err = s.probe(ctx); err != nil {
		return offResult{detail: couldNotCheckSMS}
	}
	if s.leftToUndo(p) {
		// A step failed (Samsung IMS restarted under it, say): keep the state, so
		// the next pass tries again instead of forgetting what is still changed.
		return offResult{detail: "Turning SMS off"}
	}
	if p.BoundSHA == voice.OurSMSCinnamonSHA {
		// The voice setup binds the voice-only overlay next.
		return offResult{detail: "Turning SMS off"}
	}
	if p.BoundSHA != s.pcBound && p.PermissionController != "" {
		_, _ = s.step(ctx, "permission controller", voice.PermissionControllerRestartCommand(p.PermissionController))
		s.pcBound = p.BoundSHA
	}
	_, _ = s.step(ctx, "clear", voice.SMSClearStateCommand)
	return offResult{}
}

// leftToUndo says whether turning SMS off still has a step to undo: SMS over IMS,
// the SMS role (when the steps gave it to this install) or the permissions.
func (s *smsSetup) leftToUndo(p voice.SMSProbe) bool {
	if p.SMSIPChanged || p.HolderSaved || len(p.GrantedByUs) > 0 {
		return true
	}
	if !p.OwnRole() {
		return false
	}
	for _, h := range p.RoleHolders {
		if h == s.pkg {
			return true
		}
	}
	return false
}

// imsRestarted waits for Samsung IMS to come back with a new pid after a switch
// change, then (turning on) for it to register. False when ctx ended.
func (s *smsSetup) imsRestarted(ctx context.Context, old string, register bool) bool {
	for waited := time.Duration(0); waited < imsRestartMax; waited += imsPollEvery {
		if !sleep(ctx, imsPollEvery) {
			return false
		}
		if p, err := s.probe(ctx); err == nil && p.IMSPid != "" && p.IMSPid != old {
			if register {
				s.fixedIMSPid = p.IMSPid
			}
			break
		}
	}
	if !register {
		return true
	}
	for waited := time.Duration(0); waited < smsRegisterMax; waited += imsPollEvery {
		if p, err := s.probe(ctx); err == nil && p.Registered {
			return true
		}
		if !sleep(ctx, imsPollEvery) {
			return false
		}
	}
	return true
}
