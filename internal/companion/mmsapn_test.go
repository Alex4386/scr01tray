//go:build companion

package companion

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// fakeAPN is telephony/carriers' LG U+ row and the record files, behind the commands
// mms.APN*Command builds.
type fakeAPN struct {
	mu       sync.Mutex
	typ      string
	mmsc     string // "NULL" for null
	files    map[string]string
	commands []string
}

var (
	bindType = regexp.MustCompile(`--bind 'type:s:([^']*)'`)
	bindMMSC = regexp.MustCompile(`--bind 'mmsc:(s|n):([^']*)'`)
	printfTo = regexp.MustCompile(`printf '%s\\n' ((?:'[^']*' ?)+) > (\S+)`)
)

func (f *fakeAPN) shell(_ context.Context, command string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, command)
	if strings.HasPrefix(command, "echo @@pref") {
		return "@@pref\nRow: 0 _id=3, numeric=45006, apn=internet.lguplus.co.kr, type=" + f.typ + ", mmsc=" + f.mmsc +
			", mmsproxy=NULL, mmsport=NULL\n@@all\n@@orig\n" + f.files["apn.orig"] + "@@applied\n" + f.files["apn.applied"] + "@@end\n", nil
	}
	for _, m := range printfTo.FindAllStringSubmatch(command, -1) {
		lines := strings.Split(strings.Trim(m[1], "' "), "' '")
		f.files[m[2][strings.LastIndex(m[2], "/")+1:]] = strings.Join(lines, "\n") + "\n"
	}
	if m := bindType.FindStringSubmatch(command); m != nil {
		f.typ = m[1]
	}
	if m := bindMMSC.FindStringSubmatch(command); m != nil {
		if m[1] == "n" {
			f.mmsc = "NULL"
		} else {
			f.mmsc = strings.ReplaceAll(m[2], `\:`, ":")
		}
	}
	if strings.Contains(command, "rm -f") {
		delete(f.files, "apn.orig")
		delete(f.files, "apn.applied")
	}
	return "", nil
}

func TestAPNStep(t *testing.T) {
	f := &fakeAPN{typ: "default,supl", mmsc: "NULL", files: map[string]string{}}
	a := newAPNStep(f.shell)
	idle := func() bool { return true }
	a.on(t.Context(), idle)
	if ready, _, detail := a.state(); !ready || detail != "" {
		t.Fatalf("on: %v %q", ready, detail)
	}
	if f.typ != "default,supl,mms" || f.mmsc != "http://omammsc.uplus.co.kr:9084" || f.files["apn.orig"] == "" {
		t.Fatalf("row: %q %q %v", f.typ, f.mmsc, f.files)
	}
	// Ready: nothing written again.
	n := len(f.commands)
	a.on(t.Context(), idle)
	if len(f.commands) != n+1 {
		t.Errorf("wrote again: %v", f.commands[n:])
	}
	// Off: back as it was, records gone.
	if left := a.off(t.Context(), idle); left {
		t.Fatal("left")
	}
	if f.typ != "default,supl" || f.mmsc != "NULL" || len(f.files) != 0 {
		t.Fatalf("restored: %q %q %v", f.typ, f.mmsc, f.files)
	}
	// Changed by the user since: left alone, records dropped.
	a.on(t.Context(), idle)
	f.typ = "default"
	a.off(t.Context(), idle)
	if _, _, detail := a.state(); f.typ != "default" || len(f.files) != 0 || !strings.Contains(detail, "changed since") {
		t.Fatalf("changed since: %q %v %q", f.typ, f.files, detail)
	}
	// Busy: nothing changes, and turning off waits.
	f.typ, f.mmsc = "default", "NULL"
	a.on(t.Context(), func() bool { return false })
	if f.typ != "default" {
		t.Error("changed during a call")
	}
}
