//go:build linux || darwin

package ptyrelay

import (
	"errors"
	"io"
	"os/exec"

	"github.com/creack/pty"
)

// Serve runs shell on a new PTY of rows x columns and relays: frames from in to the
// PTY, the PTY's output to out. It returns the shell's exit code.
func Serve(in io.Reader, out io.Writer, shell *exec.Cmd, rows, columns uint16) (int, error) {
	terminal, err := pty.StartWithSize(shell, &pty.Winsize{Rows: rows, Cols: columns})
	if err != nil {
		return -1, err
	}
	defer terminal.Close()

	go func() {
		for {
			frame, err := ReadFrame(in)
			if err != nil {
				// The companion hung up: so does the shell.
				_ = shell.Process.Kill()
				return
			}
			if frame.Resize {
				_ = pty.Setsize(terminal, &pty.Winsize{Rows: frame.Rows, Cols: frame.Columns})
				continue
			}
			if _, err := terminal.Write(frame.Data); err != nil {
				return
			}
		}
	}()

	// EOF, or EIO on Linux, once the shell has exited.
	_, _ = io.Copy(out, terminal)
	if err := shell.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return -1, err
	}
	return 0, nil
}
