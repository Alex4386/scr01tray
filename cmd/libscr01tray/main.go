// Command libscr01tray is the library every app links: the C ABI (Swift on Apple,
// and later Windows and Linux GUIs) and, on Android, JNI (jni.go). The C surface is
// include/scr01tray.h; new features are new methods and messages in proto/scr01/v1,
// not new functions. Build tags choose the methods (internal/core).
package main

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef void (*scr01_event_fn)(void *context, const void *event, int32_t event_len);

static inline void scr01_deliver(scr01_event_fn fn, void *context, const void *event, int32_t event_len) {
	fn(context, event, event_len);
}
*/
import "C"

import (
	"unsafe"

	"github.com/Alex4386/scr01tray/internal/core"
)

//export scr01_call
func scr01_call(method *C.char, request unsafe.Pointer, requestLen C.int32_t, outLen *C.int32_t) unsafe.Pointer {
	result := core.Call(C.GoString(method), input(request, requestLen))
	*outLen = C.int32_t(len(result))
	if len(result) == 0 {
		// Still a pointer the caller may free.
		return C.malloc(1)
	}
	return C.CBytes(result)
}

//export scr01_free
func scr01_free(pointer unsafe.Pointer) {
	C.free(pointer)
}

//export scr01_stream_open
func scr01_stream_open(method *C.char, request unsafe.Pointer, requestLen C.int32_t, callback C.scr01_event_fn, context unsafe.Pointer) C.int64_t {
	id := core.Open(C.GoString(method), input(request, requestLen), func(event []byte) {
		data := C.CBytes(event)
		defer C.free(data)
		C.scr01_deliver(callback, context, data, C.int32_t(len(event)))
	})
	return C.int64_t(id)
}

//export scr01_stream_send
func scr01_stream_send(id C.int64_t, data unsafe.Pointer, length C.int32_t) C.int32_t {
	if core.Send(int64(id), input(data, length)) {
		return 1
	}
	return 0
}

//export scr01_stream_close
func scr01_stream_close(id C.int64_t) {
	core.Close(int64(id))
}

func input(pointer unsafe.Pointer, length C.int32_t) []byte {
	if pointer == nil || length <= 0 {
		return nil
	}
	return C.GoBytes(pointer, C.int(length))
}

func main() {}
