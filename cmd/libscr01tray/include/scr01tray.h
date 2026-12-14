// libscr01tray: the shared SCR01 Tray core, over a C ABI.
//
// Every method takes and returns protobuf messages from proto/scr01/v1/.
// This header does not change when features are added: they are new methods.

#ifndef SCR01TRAY_H
#define SCR01TRAY_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Runs `method` with a protobuf-encoded request and returns a protobuf-encoded
// scr01.v1.CallResult, its length in *out_len. Free the result with scr01_free.
// Blocks until the method finishes (at most 30 seconds): call it off the UI thread.
void *scr01_call(const char *method, const void *request, int32_t request_len, int32_t *out_len);

// Frees a result of scr01_call.
void scr01_free(void *pointer);

// Receives a stream's protobuf-encoded scr01.v1.StreamEvent, on a thread of the
// library's. Copy the bytes: they are freed when it returns. Avoid calling
// scr01_stream_close from it: it is safe (it returns at once and this call is the
// last), but `context` must then stay valid until the callback returns.
typedef void (*scr01_event_fn)(void *context, const void *event, int32_t event_len);

// Opens a stream and returns its id. Failures arrive as an error event. After an
// end or error event nothing follows; call scr01_stream_close in any case, once:
// after it returns, `callback` is not called again and `context` can be freed.
int64_t scr01_stream_open(const char *method, const void *request, int32_t request_len,
                          scr01_event_fn callback, void *context);

// Sends input to a stream that takes it (companion.terminal). Returns 0 when the
// stream is gone or its buffer is full. Never waits for a callback in progress.
int32_t scr01_stream_send(int64_t id, const void *data, int32_t data_len);

void scr01_stream_close(int64_t id);

#ifdef __cplusplus
}
#endif

#endif
