package core

import (
	"bytes"
	"runtime"
	"strconv"
)

// goid is the calling goroutine's id, or 0 when it can't be read. Used only by Close to
// tell a call from inside the stream's own callback (which must not wait for itself).
//
// That works across the C ABI and JNI because a cgo callback into Go (C calling an
// exported Go function on a thread that is inside a Go-to-C call) runs on the goroutine
// that made the C call: the callback that delivers an event and a Close made from it
// share the goroutine id. A Close from any other thread runs on another goroutine.
//
// It reads the id from runtime.Stack's first line ("goroutine 123 [running]:"); about a
// microsecond per call, fine for call audio's 50 events a second.
func goid() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	line, ok := bytes.CutPrefix(buf[:n], []byte("goroutine "))
	if !ok {
		return 0
	}
	end := bytes.IndexByte(line, ' ')
	if end < 0 {
		return 0
	}
	id, err := strconv.ParseInt(string(line[:end]), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}
