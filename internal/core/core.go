// Package core is libscr01tray's one entry: methods named in proto/scr01/v1 (core.proto
// for clients, host.proto for the companion app), each taking and returning a protobuf
// message. The C ABI and Android's JNI (cmd/libscr01tray) both route here, so every
// platform runs the same code. Build tags choose which methods a build has: client,
// companion (with terminal and root).
package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Alex4386/scr01tray/internal/buildinfo"
	"github.com/Alex4386/scr01tray/internal/companionclient"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// features lists the build tags in this build; files behind a tag add to it.
var features []string

// HostFunc answers what the library asks the companion app (host.proto's HostOp): the
// app sets it with SetHost before host.start.
type HostFunc func(op pb.HostOp, request []byte) ([]byte, error)

type handler func(ctx context.Context, request []byte) (proto.Message, error)

var handlers = map[string]handler{
	"version": func(context.Context, []byte) (proto.Message, error) {
		sorted := append([]string(nil), features...)
		sort.Strings(sorted)
		return &pb.VersionResponse{Version: buildinfo.Version, Features: sorted}, nil
	},
}

// callTimeout bounds one call: a C caller cannot cancel it.
const callTimeout = 30 * time.Second

// longCalls take longer than callTimeout by design.
var longCalls = map[string]time.Duration{
	// The companion may wait up to 45 s for VoLTE on LTE, then for the call to
	// start, then tries again as root.
	"companion.placeCall": 90 * time.Second,
	// su is tried at several paths, up to 5 seconds each.
	"companion.reprobeRoot": 45 * time.Second,
	// Sending waits for the radio to take every part; an MMS uploads its attachments
	// first.
	"companion.sendMessage": 180 * time.Second,
	// Up to 8 MiB in chunks.
	"companion.messagePart": 60 * time.Second,
	// It may wait for a voice setup pass, then about 20 s after the kick, 40 s after
	// restarting Samsung IMS and 40 s after restarting the phone process.
	"companion.reregisterIms": 180 * time.Second,
	"host.reregisterIms":      180 * time.Second,
}

// Call runs a method and returns an encoded CallResult. It never panics outward.
func Call(method string, request []byte) (result []byte) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = encodeError(fmt.Errorf("%s panicked: %v", method, recovered))
		}
	}()

	h, ok := handlers[method]
	if !ok {
		return encodeError(errors.New("unknown method " + method))
	}
	timeout := callTimeout
	if long, ok := longCalls[method]; ok {
		timeout = long
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	response, err := h(ctx, request)
	if err != nil {
		return encodeError(err)
	}
	encoded, err := proto.Marshal(response)
	if err != nil {
		return encodeError(err)
	}
	out, _ := proto.Marshal(&pb.CallResult{Result: &pb.CallResult_Ok{Ok: encoded}})
	return out
}

// encodeError says what went wrong, with its kind for companion errors (a client
// does not match error text).
func encodeError(err error) []byte {
	kind, retryAfter := companionclient.Classify(err)
	out, _ := proto.Marshal(&pb.CallResult{
		Result:    &pb.CallResult_Error{Error: err.Error()},
		ErrorKind: kind, RetryAfterMs: retryAfter.Milliseconds(),
	})
	return out
}
