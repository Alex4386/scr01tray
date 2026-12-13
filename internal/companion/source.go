//go:build companion

package companion

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/android"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Source is where the companion reads Android: shell commands (as the app, or
// through su once KernelSU grants it) and the app's own APIs (mobile/).
type Source interface {
	Status(ctx context.Context) (*pb.AndroidStatus, error)
	// The newest first.
	Messages(ctx context.Context, limit int) ([]*pb.SmsMessage, error)
}

// Shell runs one shell command and returns its output.
type Shell func(ctx context.Context, command string) (string, error)

// LocalShell runs commands as the app itself.
func LocalShell(ctx context.Context, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shellPath(), "-c", command)
	cmd.Env = shellEnv()
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// androidPath is the PATH Android's own shells have. An app's process may have none,
// and a root shell from KernelSU (its su is /system/bin/sh as root) keeps the app's
// environment: without it, "id" or "dumpsys" is not found.
const androidPath = "/product/bin:/apex/com.android.runtime/bin:/apex/com.android.art/bin:/system_ext/bin:/system/bin:/system/xbin:/odm/bin:/vendor/bin:/vendor/xbin"

// shellEnv is the app's environment with Android's PATH first (where there is an
// Android: tests on a Mac keep theirs).
func shellEnv(extra ...string) []string {
	var env []string
	path := ""
	for _, entry := range os.Environ() {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
			continue
		}
		env = append(env, entry)
	}
	if _, err := os.Stat("/system/bin"); err == nil {
		if path == "" {
			path = androidPath
		} else {
			path = androidPath + ":" + path
		}
	}
	if path != "" {
		env = append(env, "PATH="+path)
	}
	return append(env, extra...)
}

// shellPath is Android's shell, or /bin/sh where there is none (tests on a Mac).
func shellPath() string {
	if _, err := os.Stat("/system/bin/sh"); err == nil {
		return "/system/bin/sh"
	}
	return "/bin/sh"
}

// ShellSource reads Android through the same commands a Mac runs over ADB.
type ShellSource struct {
	Run Shell
}

func (s ShellSource) Status(ctx context.Context) (*pb.AndroidStatus, error) {
	// Each part on its own: one that fails costs only itself.
	battery, _ := s.Run(ctx, android.BatteryCommand)
	registry, _ := s.Run(ctx, android.RegistryCommand)
	props, err := s.Run(ctx, android.PropsCommand)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	status := android.Status(battery, registry, props)
	if status.Battery == nil && status.Radio == nil && status.Telephony == nil {
		return nil, err
	}
	return status, nil
}

func (s ShellSource) Messages(ctx context.Context, limit int) ([]*pb.SmsMessage, error) {
	output, err := s.Run(ctx, android.MessagesCommand)
	if err != nil && !strings.Contains(output, "Row:") {
		if _, denied := android.IsDenied(err); !denied && output == "" {
			return nil, err
		}
	}
	messages, parseErr := android.Messages(output)
	if parseErr != nil {
		return nil, parseErr
	}
	if limit > 0 && len(messages) > limit {
		messages = messages[:limit]
	}
	return messages, nil
}
