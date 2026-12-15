//go:build companion

package companion

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// settingShell answers the root setting read with setting and records the rest.
type settingShell struct {
	mu       sync.Mutex
	setting  string
	commands []string
}

func (s *settingShell) run(_ context.Context, command string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if command == voice.SMSSettingReadCommand() {
		return s.setting, nil
	}
	s.commands = append(s.commands, command)
	return "", nil
}

func (s *settingShell) ran(part string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, command := range s.commands {
		if strings.Contains(command, part) {
			count++
		}
	}
	return count
}

func newSettingMessaging(t *testing.T, dir, setting string) (*Messaging, *settingShell) {
	t.Helper()
	shell := &settingShell{setting: setting}
	m := NewMessaging(MessagingConfig{
		Store: NewMessagingStore(dir), Package: smsPkg, Shell: shell.run,
		Root: func(context.Context) bool { return true },
	})
	return m, shell
}

// The undo steps of Enable SMS: none may run on a fresh install's first pass.
var undoParts = []string{"remove-role-holder", "pm revoke", voice.SMSClearStateCommand}

func TestMessagingFreshInstallTakesRootSetting(t *testing.T) {
	for _, tc := range []struct {
		name, setting   string
		enabled, mmsAPN bool
	}{
		{"setting file", "uid=0\nsetting=1\nenabled=1\nmms_apn=1\nleftover=1\n", true, true},
		{"setting file off", "uid=0\nsetting=1\nenabled=0\nmms_apn=0\nleftover=1\n", false, false},
		{"leftover state", "uid=0\nleftover=1\n", true, false},
		{"leftover with APN", "uid=0\nleftover=1\napn_applied=1\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, shell := newSettingMessaging(t, t.TempDir(), tc.setting)
			if got := m.WantSMS(); got != tc.enabled {
				t.Fatalf("WantSMS %t", got)
			}
			settings := m.cfg.Store.Get()
			if settings.GetEnabled() != tc.enabled || settings.GetMmsApn() != tc.mmsAPN || !m.cfg.Store.Saved() {
				t.Fatalf("store: %v saved %t", settings, m.cfg.Store.Saved())
			}
			if tc.enabled {
				m.AfterSetup(t.Context(), idleAlways, true, "")
				for _, part := range undoParts {
					if shell.ran(part) > 0 {
						t.Errorf("%q ran", part)
					}
				}
			}
			// Root's copy already says so: not written again.
			if shell.ran(voice.SMSSettingFile) > 0 {
				t.Error("rewrote root's setting")
			}
		})
	}
}

// Without root the setting is not known: nothing runs, and nothing is decided.
func TestMessagingFreshInstallWaitsForRoot(t *testing.T) {
	m, shell := newSettingMessaging(t, t.TempDir(), "uid=10200\n")
	if m.WantSMS() {
		t.Fatal("WantSMS without root")
	}
	m.AfterSetup(t.Context(), idleAlways, true, "")
	if len(shell.commands) != 0 || m.cfg.Store.Saved() {
		t.Fatalf("ran %v, saved %t", shell.commands, m.cfg.Store.Saved())
	}
	// Root answers: the leftover state turns it on.
	shell.setting = "uid=0\nleftover=1\n"
	if !m.WantSMS() || !m.cfg.Store.Get().GetEnabled() {
		t.Fatal("not taken once root answered")
	}
}

// A fresh install on a device with no SMS state stays off, and writes nothing.
func TestMessagingFreshInstallNothingToTake(t *testing.T) {
	m, shell := newSettingMessaging(t, t.TempDir(), "uid=0\n")
	if m.WantSMS() {
		t.Fatal("WantSMS")
	}
	m.AfterSetup(t.Context(), idleAlways, true, "")
	if m.cfg.Store.Saved() || shell.ran(voice.SMSSettingFile) > 0 {
		t.Fatal("decided for the user")
	}
}

// The user's settings go next to the SMS state, once per change.
func TestMessagingKeepsRootSetting(t *testing.T) {
	dir := t.TempDir()
	data, _ := proto.Marshal(&pb.MessagingSettings{Enabled: true})
	if err := os.WriteFile(filepath.Join(dir, messagingFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m, shell := newSettingMessaging(t, dir, "uid=0\n")
	m.AfterSetup(t.Context(), idleAlways, true, "")
	m.AfterSetup(t.Context(), idleAlways, true, "")
	write := voice.SMSSettingWriteCommand(true, false)
	if got := shell.ran(write); got != 1 {
		t.Fatalf("%d writes", got)
	}
	if _, err := m.Set(t.Context(), &pb.MessagingSettings{}); err != nil {
		t.Fatal(err)
	}
	m.AfterSetup(t.Context(), idleAlways, true, "")
	if got := shell.ran(voice.SMSSettingWriteCommand(false, false)); got != 1 {
		t.Fatalf("%d off writes", got)
	}
}
