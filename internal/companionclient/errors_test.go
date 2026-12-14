package companionclient

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestClassify(t *testing.T) {
	limited, _ := status.New(codes.ResourceExhausted, "too many sign-in attempts: try again in 4 min").
		WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(4 * time.Minute)})
	for _, test := range []struct {
		name  string
		err   error
		kind  pb.ErrorKind
		after time.Duration
	}{
		{"nil", nil, pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0},
		{"no pin", ErrNotTrusted, pb.ErrorKind_ERROR_KIND_NOT_TRUSTED, 0},
		{"pin wrapped", fmt.Errorf("dial: %w", pair.ErrCertificateChanged), pb.ErrorKind_ERROR_KIND_CERTIFICATE_CHANGED, 0},
		{"pin in status", status.Error(codes.Unavailable, "connection error: desc = \"transport: authentication handshake failed: the companion's certificate changed\""), pb.ErrorKind_ERROR_KIND_CERTIFICATE_CHANGED, 0},
		{"wrong password", status.Error(codes.Unauthenticated, "wrong password"), pb.ErrorKind_ERROR_KIND_WRONG_PASSWORD, 0},
		{"session gone", status.Error(codes.Unauthenticated, "not signed in"), pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0},
		{"limited", limited.Err(), pb.ErrorKind_ERROR_KIND_SIGN_IN_LIMITED, 4 * time.Minute},
		{"rate limit without retry info", status.Error(codes.ResourceExhausted, "too many messages"), pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0},
		{"unavailable", status.Error(codes.Unavailable, "connection refused"), pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0},
		{"deadline", status.Error(codes.DeadlineExceeded, "context deadline exceeded"), pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0},
		{"page could not check", status.Error(codes.Unavailable, "the SCR01's web page could not check the password: x"), pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0},
		{"plain deadline", context.DeadlineExceeded, pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0},
		{"dns", &net.DNSError{Err: "no such host", Name: "x"}, pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0},
		{"other", fmt.Errorf("something"), pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0},
	} {
		kind, after := Classify(test.err)
		if kind != test.kind || after != test.after {
			t.Errorf("%s: got %v %v, want %v %v", test.name, kind, after, test.kind, test.after)
		}
	}
}

func TestDialRefusesWithoutPin(t *testing.T) {
	_, err := Dial(Login{Address: "100.64.0.1", Password: "x", RequirePin: true})
	if err != ErrNotTrusted {
		t.Fatalf("got %v", err)
	}
	conn, err := Dial(Login{Address: "100.64.0.1", Password: "x", RequirePin: true, Fingerprint: "ab"})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestWithPort(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.1": "192.168.1.1:50551", "host:1": "host:1", "[fd00::1]:2": "[fd00::1]:2", "fd00::1": "[fd00::1]:50551",
	} {
		if got := withPort(in); got != want {
			t.Errorf("%s: got %s", in, got)
		}
	}
}
