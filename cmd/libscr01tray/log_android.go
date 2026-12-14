//go:build cgo && android

package main

/*
#cgo LDFLAGS: -llog
#include <android/log.h>
#include <stdlib.h>

static void scr01_log(const char *line) {
	__android_log_write(ANDROID_LOG_INFO, "SCR01Voice", line);
}
*/
import "C"

import (
	"bytes"
	"log"
	"sync"
	"unsafe"

	"github.com/Alex4386/scr01tray/internal/model"
)

// An app process's stderr goes nowhere on Android: the library's log goes to
// logcat instead, tag SCR01Voice, a line at a time, 7+ digit runs masked.
func init() {
	log.SetFlags(0)
	log.SetOutput(&logcat{})
}

type logcat struct {
	mu      sync.Mutex
	pending []byte
}

func (w *logcat) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		w.write(string(w.pending[:i]))
		w.pending = w.pending[i+1:]
	}
	if len(w.pending) > 4096 {
		w.write(string(w.pending))
		w.pending = nil
	}
	return len(p), nil
}

func (w *logcat) write(line string) {
	line = model.MaskDigits(line)
	text := C.CString(line)
	defer C.free(unsafe.Pointer(text))
	C.scr01_log(text)
}
