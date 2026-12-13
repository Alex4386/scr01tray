//go:build companion && !root

package companion

import (
	"context"
	"os/exec"
)

const rootBuild = false

func probeRoot(context.Context) (bool, string) { return false, "" }

func shellCommand(context.Context) *exec.Cmd {
	return exec.Command(shellPath(), "-l")
}

func rootTerminal(context.Context, string, uint16, uint16) (*exec.Cmd, bool) { return nil, false }

// RootShell: without the root build there is none, so the app's own shell.
func RootShell(ctx context.Context, command string) (string, error) { return LocalShell(ctx, command) }
