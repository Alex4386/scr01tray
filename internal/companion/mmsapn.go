//go:build companion

package companion

import (
	"context"
	"log"
	"sync"

	"github.com/Alex4386/scr01tray/internal/mms"
	"github.com/Alex4386/scr01tray/internal/voice"
)

// apnStep is Set Up MMS APN (root): LG U+'s internet APN gets the mms type and the
// MMSC, recorded in voice.SMSStateDir/apn.orig and apn.applied for the undo. It runs
// from Messaging.AfterSetup, only while the phone is idle.
type apnStep struct {
	shell Shell
	dir   string

	mu      sync.Mutex
	ready   bool
	running bool
	detail  string
}

func newAPNStep(shell Shell) *apnStep {
	return &apnStep{shell: shell, dir: voice.SMSStateDir}
}

func (a *apnStep) set(ready bool, detail string) {
	a.mu.Lock()
	a.ready, a.detail = ready, detail
	a.mu.Unlock()
}

func (a *apnStep) setRunning(running bool) {
	a.mu.Lock()
	a.running = running
	a.mu.Unlock()
}

// state is what MmsState shows.
func (a *apnStep) state() (ready, running bool, detail string) {
	if a == nil {
		return false, false, ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ready, a.running, a.detail
}

func (a *apnStep) probe(ctx context.Context) (mms.APNProbe, bool) {
	output, err := a.shell(ctx, mms.APNProbeCommand(a.dir))
	if err != nil && output == "" {
		return mms.APNProbe{}, false
	}
	return mms.ParseAPNProbe(output), true
}

func (a *apnStep) run(ctx context.Context, name, command string) bool {
	if _, err := a.shell(ctx, command); err != nil {
		// No output in the log: it could name the APN's values.
		log.Printf("mms apn: %s: exit %d", name, exitCode(err))
		return false
	}
	log.Printf("mms apn: %s: ok", name)
	return true
}

// on checks the APN and sets it up when it lacks mms or the MMSC; every pass, since a
// SIM swap or Reset to default takes it away.
func (a *apnStep) on(ctx context.Context, idle func() bool) {
	a.setRunning(true)
	defer a.setRunning(false)
	p, ok := a.probe(ctx)
	if !ok {
		a.set(false, "Couldn't read the APN")
		return
	}
	plan := mms.PlanAPN(p)
	switch {
	case plan.Ready:
		a.set(true, "")
		return
	case !plan.Apply:
		a.set(false, plan.Detail)
		return
	case !idle():
		a.set(false, waitingForCall)
		return
	}
	if !a.run(ctx, "apply", mms.APNApplyCommand(a.dir, plan, p.Orig)) {
		a.set(false, "Couldn't set the MMS APN")
		return
	}
	after, ok := a.probe(ctx)
	row, found := after.FindRow(plan.Row.ID)
	if !ok || !found || !after.Applied.Matches(row) {
		// Not what we wrote: put it back as it was.
		if found && after.Orig.Present {
			a.run(ctx, "undo", mms.APNRestoreCommand(a.dir, after.Orig))
		}
		a.set(false, "Couldn't set the MMS APN")
		return
	}
	a.set(true, "")
}

// off puts the APN back when the records say we changed it, and only if it still
// reads what we wrote. left: the phone is busy and the records remain; the next pass
// tries again. A probe or restore that fails does not hold up the rest of turning SMS
// off: the records stay for a later pass.
func (a *apnStep) off(ctx context.Context, idle func() bool) (left bool) {
	p, ok := a.probe(ctx)
	if !ok {
		return false
	}
	a.set(false, "")
	if !p.Orig.Present && !p.Applied.Present {
		return false
	}
	if !idle() {
		return true
	}
	a.setRunning(true)
	defer a.setRunning(false)
	row, found := p.FindRow(p.Applied.ID)
	if p.Orig.Present && found && p.Applied.Matches(row) {
		if !a.run(ctx, "restore", mms.APNRestoreCommand(a.dir, p.Orig)) {
			a.set(false, "Couldn't put the APN back")
		}
		return false
	}
	a.run(ctx, "forget", mms.APNForgetCommand(a.dir))
	a.set(false, "The APN was changed since; left as it is")
	return false
}
