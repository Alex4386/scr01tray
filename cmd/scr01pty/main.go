//go:build linux

// scr01pty is the companion's root helper, packed into the APK as libscr01pty.so so
// Android extracts it executable. The companion runs it under su, in one of two ways:
//
//	scr01pty ROWS COLUMNS
//
// opens its own PTY as root and relays a shell over stdin and stdout
// (internal/ptyrelay), for the root terminal.
//
//	scr01pty voice
//
// is the voice helper: it holds a call's RTP sockets, its uplink clock and the
// sipserverDebug property (internal/rtprelay).
package main

import (
	"os"
	"os/exec"
	"strconv"

	"github.com/Alex4386/scr01tray/internal/ptyrelay"
	"github.com/Alex4386/scr01tray/internal/rtprelay"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "voice" {
		if err := rtprelay.ServeVoice(os.Stdin, os.Stdout); err != nil {
			os.Stderr.WriteString("scr01pty voice: " + err.Error() + "\n")
			os.Exit(1)
		}
		return
	}
	rows, columns := uint16(24), uint16(80)
	if len(os.Args) == 3 {
		if r, err := strconv.Atoi(os.Args[1]); err == nil && r > 0 {
			rows = uint16(r)
		}
		if c, err := strconv.Atoi(os.Args[2]); err == nil && c > 0 {
			columns = uint16(c)
		}
	}
	shell := exec.Command("/system/bin/sh", "-l")
	shell.Env = append(os.Environ(), "TERM=xterm-256color")
	code, err := ptyrelay.Serve(os.Stdin, os.Stdout, shell, rows, columns)
	if err != nil {
		os.Stderr.WriteString("scr01pty: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(code)
}
