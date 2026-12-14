//go:build cgo && (android || jni)

package main

// JNI, for Android (and, with -tags jni, a desktop JVM): me.alex4386.utils.scr01tray.core.Libscr01tray
// (android/core) loads it and declares these. Bytes cross as byte[]: methods and their
// protobuf messages, as through the C ABI. Go calls back into Kotlin (stream events, the
// app's Host) from its own threads: each callback attaches the thread to the JVM for the
// one call and detaches it after, all in C, so Go moving goroutines between threads
// cannot split them.

/*
#include <jni.h>
#include <stdlib.h>
#include <string.h>

static JavaVM *scr01_vm;

static void scr01_jni_remember_vm(JNIEnv *env) {
	if (!scr01_vm) (*env)->GetJavaVM(env, &scr01_vm);
}

static jsize scr01_jni_len(JNIEnv *env, jbyteArray a) { return a ? (*env)->GetArrayLength(env, a) : 0; }
static void scr01_jni_get(JNIEnv *env, jbyteArray a, jsize n, void *buf) { (*env)->GetByteArrayRegion(env, a, 0, n, buf); }
static jbyteArray scr01_jni_new(JNIEnv *env, const void *b, jsize n) {
	jbyteArray a = (*env)->NewByteArray(env, n);
	if (a && n > 0) (*env)->SetByteArrayRegion(env, a, 0, n, b);
	return a;
}
static jobject scr01_jni_global(JNIEnv *env, jobject o) { return o ? (*env)->NewGlobalRef(env, o) : NULL; }
static void scr01_jni_release(JNIEnv *env, jobject o) { if (o) (*env)->DeleteGlobalRef(env, o); }

// The calling thread's JNIEnv, attaching it when it is not; *attached says to detach after.
static JNIEnv *scr01_jni_enter(int *attached) {
	JNIEnv *env = NULL;
	*attached = 0;
	if (!scr01_vm) return NULL;
	if ((*scr01_vm)->GetEnv(scr01_vm, (void **)&env, JNI_VERSION_1_6) == JNI_EDETACHED) {
		if ((*scr01_vm)->AttachCurrentThread(scr01_vm, (void *)&env, NULL) != JNI_OK) return NULL;
		*attached = 1;
	}
	return env;
}
static void scr01_jni_leave(int attached) {
	if (attached) (*scr01_vm)->DetachCurrentThread(scr01_vm);
}

// sink.onEvent(byte[]): a StreamEvent.
static void scr01_jni_event(jobject sink, const void *data, jsize len) {
	int attached;
	JNIEnv *env = scr01_jni_enter(&attached);
	if (!env) return;
	jclass c = (*env)->GetObjectClass(env, sink);
	jmethodID m = (*env)->GetMethodID(env, c, "onEvent", "([B)V");
	jbyteArray a = scr01_jni_new(env, data, len);
	if (m && a) (*env)->CallVoidMethod(env, sink, m, a);
	if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
	(*env)->DeleteLocalRef(env, a);
	(*env)->DeleteLocalRef(env, c);
	scr01_jni_leave(attached);
}

// Deletes a global reference from any thread (attaching it for the call), after the
// callback that used it has returned.
static void scr01_jni_release_global(jobject o) {
	int attached;
	JNIEnv *env = scr01_jni_enter(&attached);
	if (!env) return;
	if (o) (*env)->DeleteGlobalRef(env, o);
	scr01_jni_leave(attached);
}

// host.handle(int, byte[]): byte[]. The answer in *out (malloc'd), or the exception's
// text in *error (malloc'd).
static void scr01_jni_host(jobject host, jint op, const void *req, jsize len, void **out, jsize *out_len, char **error) {
	*out = NULL; *out_len = 0; *error = NULL;
	int attached;
	JNIEnv *env = scr01_jni_enter(&attached);
	if (!env) { *error = strdup("no JVM"); return; }
	jclass c = (*env)->GetObjectClass(env, host);
	jmethodID m = (*env)->GetMethodID(env, c, "handle", "(I[B)[B");
	jbyteArray a = scr01_jni_new(env, req, len);
	jbyteArray r = m && a ? (jbyteArray)(*env)->CallObjectMethod(env, host, m, op, a) : NULL;
	jthrowable t = (*env)->ExceptionOccurred(env);
	if (t) {
		(*env)->ExceptionClear(env);
		jclass tc = (*env)->GetObjectClass(env, t);
		jmethodID ts = (*env)->GetMethodID(env, tc, "toString", "()Ljava/lang/String;");
		jstring s = ts ? (jstring)(*env)->CallObjectMethod(env, t, ts) : NULL;
		const char *chars = s ? (*env)->GetStringUTFChars(env, s, NULL) : NULL;
		*error = strdup(chars ? chars : "the app failed");
		if (chars) (*env)->ReleaseStringUTFChars(env, s, chars);
		if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
	} else if (r) {
		*out_len = (*env)->GetArrayLength(env, r);
		*out = malloc(*out_len > 0 ? *out_len : 1);
		if (*out_len > 0) (*env)->GetByteArrayRegion(env, r, 0, *out_len, *out);
	}
	(*env)->DeleteLocalRef(env, c);
	scr01_jni_leave(attached);
}
*/
import "C"

import (
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/Alex4386/scr01tray/internal/core"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

func bytesOf(env *C.JNIEnv, a C.jbyteArray) []byte {
	n := C.scr01_jni_len(env, a)
	b := make([]byte, int(n))
	if n > 0 {
		C.scr01_jni_get(env, a, n, unsafe.Pointer(&b[0]))
	}
	return b
}

func byteArray(env *C.JNIEnv, b []byte) C.jbyteArray {
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	return C.scr01_jni_new(env, p, C.jsize(len(b)))
}

// call(method, request): a CallResult, as scr01_call.
//
//export Java_me_alex4386_utils_scr01tray_core_Libscr01tray_call
func Java_me_alex4386_utils_scr01tray_core_Libscr01tray_call(env *C.JNIEnv, _ C.jobject, method, request C.jbyteArray) C.jbyteArray {
	return byteArray(env, core.Call(string(bytesOf(env, method)), bytesOf(env, request)))
}

// jniSink is an open stream's sink, a global reference.
type jniSink struct {
	ref C.jobject
	// Set when Kotlin closed the stream from inside onEvent: the reference is still in
	// use until that callback returns, which then releases it.
	releaseAfterDelivery atomic.Bool
}

// The sinks of open streams, by stream id.
var sinks sync.Map

// openStream(method, request, sink): a stream's id. sink.onEvent gets its StreamEvents.
//
//export Java_me_alex4386_utils_scr01tray_core_Libscr01tray_openStream
func Java_me_alex4386_utils_scr01tray_core_Libscr01tray_openStream(env *C.JNIEnv, _ C.jobject, method, request C.jbyteArray, sink C.jobject) C.jlong {
	C.scr01_jni_remember_vm(env)
	s := &jniSink{ref: C.scr01_jni_global(env, sink)}
	id := core.Open(string(bytesOf(env, method)), bytesOf(env, request), func(event []byte) {
		data := C.CBytes(event)
		defer C.free(data)
		C.scr01_jni_event(s.ref, data, C.jsize(len(event)))
		// A re-entrant streamClose ran inside this callback: it was the last one.
		if s.releaseAfterDelivery.CompareAndSwap(true, false) {
			C.scr01_jni_release_global(s.ref)
		}
	})
	sinks.Store(id, s)
	return C.jlong(id)
}

// streamSend(id, data): false when the stream is gone or full.
//
//export Java_me_alex4386_utils_scr01tray_core_Libscr01tray_streamSend
func Java_me_alex4386_utils_scr01tray_core_Libscr01tray_streamSend(env *C.JNIEnv, _ C.jobject, id C.jlong, data C.jbyteArray) C.jboolean {
	if core.Send(int64(id), bytesOf(env, data)) {
		return C.JNI_TRUE
	}
	return C.JNI_FALSE
}

// streamClose(id): no event comes after it returns. Safe from inside the sink's own
// onEvent: then the event being delivered is the last, and the sink is released when
// it returns.
//
//export Java_me_alex4386_utils_scr01tray_core_Libscr01tray_streamClose
func Java_me_alex4386_utils_scr01tray_core_Libscr01tray_streamClose(env *C.JNIEnv, _ C.jobject, id C.jlong) {
	reentrant := core.Close(int64(id))
	value, ok := sinks.LoadAndDelete(int64(id))
	if !ok {
		return
	}
	s := value.(*jniSink)
	if reentrant {
		s.releaseAfterDelivery.Store(true)
		return
	}
	C.scr01_jni_release(env, s.ref)
}

var currentHost struct {
	sync.Mutex
	ref C.jobject
}

// setHost(host): what answers the library's questions to the app (host.proto's HostOp);
// null clears it.
//
//export Java_me_alex4386_utils_scr01tray_core_Libscr01tray_setHost
func Java_me_alex4386_utils_scr01tray_core_Libscr01tray_setHost(env *C.JNIEnv, _ C.jobject, host C.jobject) {
	C.scr01_jni_remember_vm(env)
	currentHost.Lock()
	defer currentHost.Unlock()
	if currentHost.ref != 0 {
		C.scr01_jni_release(env, currentHost.ref)
		currentHost.ref = 0
	}
	if host == 0 {
		setHost(nil)
		return
	}
	currentHost.ref = C.scr01_jni_global(env, host)
	setHost(askApp)
}

func askApp(op pb.HostOp, request []byte) ([]byte, error) {
	currentHost.Lock()
	ref := currentHost.ref
	currentHost.Unlock()
	if ref == 0 {
		return nil, errors.New("the app has no host")
	}
	var in unsafe.Pointer
	if len(request) > 0 {
		in = C.CBytes(request)
		defer C.free(in)
	}
	var out unsafe.Pointer
	var outLen C.jsize
	var message *C.char
	C.scr01_jni_host(ref, C.jint(op), in, C.jsize(len(request)), &out, &outLen, &message)
	if message != nil {
		defer C.free(unsafe.Pointer(message))
		return nil, errors.New(C.GoString(message))
	}
	if out == nil {
		return nil, nil
	}
	defer C.free(out)
	return C.GoBytes(out, C.int(outLen)), nil
}
