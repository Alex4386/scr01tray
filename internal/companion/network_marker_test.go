//go:build companion

package companion

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/netmode"
	"github.com/Alex4386/scr01tray/internal/voice"
)

// rootMarker is where markerShell keeps root's marker in a test: apart from the
// app's data dir, as on the SCR01.
func rootMarker(dir string) string {
	return filepath.Join(dir, "adb", netmode.MarkerFile)
}

// markerShell answers the marker commands on rootMarker(dir), as root, and passes
// the rest to next.
func markerShell(dir string, next Shell) Shell {
	path := rootMarker(dir)
	return func(ctx context.Context, command string) (string, error) {
		switch {
		case command == markerReadCommand():
			data, _ := os.ReadFile(path)
			return "uid=0\n@@marker\n" + string(data), nil
		case command == markerRemoveCommand():
			_ = os.Remove(path)
			return "", nil
		case strings.HasPrefix(command, "mkdir -p "+voice.StateDir+" && printf %s "):
			rest := strings.TrimPrefix(command, "mkdir -p "+voice.StateDir+" && printf %s ")
			quoted, _, _ := strings.Cut(rest, " > ")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return "", err
			}
			return "", os.WriteFile(path, []byte(strings.Trim(quoted, "'")), 0o600)
		}
		return next(ctx, command)
	}
}

func TestMarkerCommands(t *testing.T) {
	if markerFile != "/data/adb/scr01_voice/"+netmode.MarkerFile {
		t.Errorf("marker at %s", markerFile)
	}
	data, _ := netmode.EncodeMarker(netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE})
	write := markerWriteCommand(data)
	if !strings.Contains(write, voice.Quote(string(data))) || !strings.HasSuffix(write, "mv -f "+markerFile+".tmp "+markerFile) {
		t.Errorf("write: %s", write)
	}
}

// A hold left in the app's data (by a companion before) moves to root's marker and
// is undone.
func TestNetworkMovesLegacyMarker(t *testing.T) {
	shortNetworkTimes(t, 10*time.Millisecond)
	dir := t.TempDir()
	radio := newFakeRadio()
	radio.power = netmode.MaskLTE
	m := netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE, SavedMode: 24, SubID: 1, PrevPower: netmode.MaskAllR}
	data, _ := netmode.EncodeMarker(m)
	legacy := filepath.Join(dir, netmode.MarkerFile)
	if err := os.WriteFile(legacy, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var wrote atomic.Bool
	shell := markerShell(dir, radio.shell)
	n := NewNetwork(NetworkConfig{
		Shell: func(ctx context.Context, command string) (string, error) {
			if strings.HasPrefix(command, "mkdir -p "+voice.StateDir+" && printf %s ") {
				wrote.Store(true)
			}
			return shell(ctx, command)
		},
		Root:    func(context.Context) bool { return true },
		APK:     "/data/app/companion/base.apk",
		DataDir: dir,
		Policy:  NewPolicyStore(dir),
	})
	t.Cleanup(n.Stop)
	// The marker is cleared after the undo, so wait for both.
	waitFor(t, "recovered", func() bool {
		radio.mu.Lock()
		defer radio.mu.Unlock()
		_, err := os.Stat(rootMarker(dir))
		return radio.power == netmode.MaskAllR && os.IsNotExist(err)
	})
	if _, err := os.Stat(legacy); err == nil {
		t.Error("legacy marker left in the app's data")
	}
	if !wrote.Load() {
		t.Error("legacy marker not moved to root's before the undo")
	}
}

// Without root the marker is not read yet; once root answers, the hold is undone.
func TestNetworkMarkerWaitsForRoot(t *testing.T) {
	shortNetworkTimes(t, 10*time.Millisecond)
	dir := t.TempDir()
	radio := newFakeRadio()
	radio.power = netmode.MaskLTE
	m := netmode.Marker{Kind: netmode.KindPower, Hold: netmode.HoldLTE, SavedMode: 24, SubID: 1, PrevPower: netmode.MaskAllR}
	data, _ := netmode.EncodeMarker(m)
	if err := os.MkdirAll(filepath.Dir(rootMarker(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rootMarker(dir), data, 0o600); err != nil {
		t.Fatal(err)
	}
	var root atomic.Bool
	shell := markerShell(dir, radio.shell)
	n := NewNetwork(NetworkConfig{
		Shell: func(ctx context.Context, command string) (string, error) {
			if command == markerReadCommand() && !root.Load() {
				return "uid=10200\n@@marker\n", nil
			}
			return shell(ctx, command)
		},
		Root:    func(context.Context) bool { return true },
		APK:     "/data/app/companion/base.apk",
		DataDir: dir,
		Policy:  NewPolicyStore(dir),
	})
	t.Cleanup(n.Stop)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(rootMarker(dir)); err != nil {
		t.Fatal("marker dropped without root")
	}
	root.Store(true)
	n.Recheck()
	waitFor(t, "recovered", func() bool {
		radio.mu.Lock()
		defer radio.mu.Unlock()
		return radio.power == netmode.MaskAllR
	})
}
