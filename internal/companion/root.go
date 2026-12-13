//go:build companion && root

package companion

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const rootBuild = true

func init() { features = append(features, "root") }

// suPaths, tried in order. KernelSU answers an exec of /system/bin/su for the apps it
// allows, with no file there (so it is run by path, not looked up); Magisk and others
// put a real su in one of the others or in PATH.
var suPaths = []string{"/system/bin/su", "/system/xbin/su", "/sbin/su", "/debug_ramdisk/su", "su"}

// suPath is the su that last answered uid 0, which RootShell and the terminal run.
var suPath = "/system/bin/su"

// probeRoot asks each su for uid 0, and says why none gave it.
func probeRoot(ctx context.Context) (bool, string) {
	if os.Geteuid() == 0 {
		return true, ""
	}
	var reasons []string
	for _, path := range suPaths {
		try, cancel := context.WithTimeout(ctx, 5*time.Second)
		probe := exec.CommandContext(try, path, "-c", "id -u")
		probe.Env = shellEnv()
		output, err := probe.CombinedOutput()
		cancel()
		answer := strings.TrimSpace(string(output))
		if err == nil && answer == "0" {
			suPath = path
			return true, ""
		}
		reason := answer
		if err != nil {
			reason = strings.TrimSpace(err.Error() + " " + answer)
		}
		if first, _, _ := strings.Cut(reason, "\n"); first != "" {
			reasons = append(reasons, path+": "+first)
		}
	}
	return false, strings.Join(reasons, "; ")
}

// RootShell runs commands through su once KernelSU granted the app root, and as the
// app until then: the companion works the same, with more open when root is there.
func RootShell(ctx context.Context, command string) (string, error) {
	if os.Geteuid() == 0 || !hasRoot(ctx) {
		return LocalShell(ctx, command)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, suPath, "-c", command)
	cmd.Env = shellEnv()
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// rootTerminal is the helper under su, when root works: it makes the root shell's PTY
// itself (internal/ptyrelay).
func rootTerminal(ctx context.Context, helper string, rows, columns uint16) (*exec.Cmd, bool) {
	if helper == "" || os.Geteuid() == 0 || !hasRoot(ctx) {
		return nil, false
	}
	if _, err := os.Stat(helper); err != nil {
		return nil, false
	}
	line := "'" + strings.ReplaceAll(helper, "'", "'\\''") + "' " + strconv.Itoa(int(rows)) + " " + strconv.Itoa(int(columns))
	return exec.Command(suPath, "-c", line), true
}

// shellCommand is the terminal's shell: root when su works.
func shellCommand(ctx context.Context) *exec.Cmd {
	if os.Geteuid() != 0 && hasRoot(ctx) {
		return exec.Command(suPath)
	}
	return exec.Command(shellPath(), "-l")
}
