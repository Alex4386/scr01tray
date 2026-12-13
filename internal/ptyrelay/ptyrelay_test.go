//go:build linux || darwin

package ptyrelay

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestFrames(t *testing.T) {
	var buffer bytes.Buffer
	w := NewWriter(&buffer)
	if err := w.Data([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Resize(40, 120); err != nil {
		t.Fatal(err)
	}
	first, err := ReadFrame(&buffer)
	if err != nil || string(first.Data) != "ls\n" || first.Resize {
		t.Fatalf("%v %v", first, err)
	}
	second, err := ReadFrame(&buffer)
	if err != nil || !second.Resize || second.Rows != 40 || second.Columns != 120 {
		t.Fatalf("%v %v", second, err)
	}
	if _, err := ReadFrame(&buffer); err != io.EOF {
		t.Errorf("end: %v", err)
	}
}

// A shell under Serve has a real tty: what the root shell lacked on the app's PTY.
func TestServeGivesTheShellATTY(t *testing.T) {
	in, feed := io.Pipe()
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() {
		code, _ := Serve(in, &out, exec.Command("/bin/sh"), 24, 80)
		done <- code
	}()
	w := NewWriter(feed)
	_ = w.Resize(30, 100)
	_ = w.Data([]byte("tty >/dev/null && echo IS-A-TTY; stty size; exit 3\n"))
	select {
	case code := <-done:
		if code != 3 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shell did not exit")
	}
	if text := out.String(); !strings.Contains(text, "IS-A-TTY") || !strings.Contains(text, "30 100") {
		t.Errorf("output: %q", text)
	}
}
