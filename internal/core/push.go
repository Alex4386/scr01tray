//go:build client

package core

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/push"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Call push: the iPhone's side of the relay. push.open runs on the thread that got
// the VoIP push, so it does no network.

var pushHTTP = &http.Client{Timeout: 15 * time.Second}

// decodeSealed reads a push's "s": base64url, padded or not.
func decodeSealed(text string) ([]byte, error) {
	text = strings.TrimRight(strings.TrimSpace(text), "=")
	sealed, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, push.ErrSealed
	}
	return sealed, nil
}

func init() {
	handlers["push.sealKey"] = func(context.Context, []byte) (proto.Message, error) {
		key, err := push.NewKey()
		if err != nil {
			return nil, err
		}
		return &pb.PushSealKeyResponse{Key: key}, nil
	}
	handlers["push.register"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.PushRegisterRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		relay := request.Relay
		if relay == "" {
			relay = push.DefaultRelay
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		reply, err := push.Register(ctx, pushHTTP, relay, push.RegisterRequest{
			Platform: "apns", Token: request.Token, Sandbox: request.Sandbox,
			ServerKey: request.ServerKey, App: request.App,
		})
		if err != nil {
			return nil, err
		}
		return &pb.PushRegisterResponse{Handle: reply.Handle, Expires: reply.Expires}, nil
	}
	handlers["push.open"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.PushOpenRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		sealed, err := decodeSealed(request.Sealed)
		if err != nil {
			return nil, err
		}
		plain, err := push.Open(request.Key, sealed)
		if err != nil {
			return nil, err
		}
		call := &pb.CallPush{}
		if err := proto.Unmarshal(plain, call); err != nil {
			return nil, errors.New("push: the opened push is not a call")
		}
		return call, nil
	}
	handlers["push.seal"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.PushSealRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		plain, err := proto.Marshal(request.GetCall())
		if err != nil {
			return nil, err
		}
		sealed, err := push.Seal(request.Key, plain)
		if err != nil {
			return nil, err
		}
		return &pb.PushSealResponse{Sealed: base64.RawURLEncoding.EncodeToString(sealed)}, nil
	}
}
