package companionclient

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Classify says what kind of failure err is, so a client does not match error text.
// retryAfter is set for ERROR_KIND_SIGN_IN_LIMITED when the companion said how long.
func Classify(err error) (kind pb.ErrorKind, retryAfter time.Duration) {
	if err == nil {
		return pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0
	}
	switch {
	case errors.Is(err, ErrNotTrusted):
		return pb.ErrorKind_ERROR_KIND_NOT_TRUSTED, 0
	case errors.Is(err, pair.ErrCertificateChanged),
		// gRPC carries the handshake's error as text inside an UNAVAILABLE status.
		strings.Contains(err.Error(), pair.ErrCertificateChanged.Error()):
		return pb.ErrorKind_ERROR_KIND_CERTIFICATE_CHANGED, 0
	}
	if s, ok := status.FromError(err); ok && s.Code() != codes.Unknown {
		switch s.Code() {
		case codes.Unauthenticated:
			if strings.Contains(s.Message(), "wrong password") {
				return pb.ErrorKind_ERROR_KIND_WRONG_PASSWORD, 0
			}
		case codes.ResourceExhausted:
			for _, detail := range s.Details() {
				if info, ok := detail.(*errdetails.RetryInfo); ok {
					return pb.ErrorKind_ERROR_KIND_SIGN_IN_LIMITED, info.GetRetryDelay().AsDuration()
				}
			}
		case codes.Unavailable, codes.DeadlineExceeded:
			// The companion's own "could not check" is UNAVAILABLE too, but it answered.
			if !strings.Contains(s.Message(), "web page could not check") {
				return pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0
			}
		}
		return pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0
	}
	var netErr net.Error
	var dnsErr *net.DNSError
	var opErr *net.OpError
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &dnsErr) || errors.As(err, &opErr) ||
		(errors.As(err, &netErr) && netErr.Timeout()) {
		return pb.ErrorKind_ERROR_KIND_UNREACHABLE, 0
	}
	return pb.ErrorKind_ERROR_KIND_UNSPECIFIED, 0
}
