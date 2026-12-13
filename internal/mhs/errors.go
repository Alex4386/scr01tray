package mhs

import (
	"errors"
	"fmt"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// Error is what went wrong talking to the SCR01, as an issue clients can word.
type Error struct {
	Kind    pb.IssueKind
	Message string
	// signedOut is 400.006: sign in and ask again.
	signedOut bool
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Kind, e.Message)
	}
	return e.Kind.String()
}

// Issue is the error as the proto clients get.
func (e *Error) Issue() *pb.Issue {
	return &pb.Issue{Kind: e.Kind, Message: e.Message}
}

// IsAccess says whether the device answered but would not give the signed-in details.
func (e *Error) IsAccess() bool {
	switch e.Kind {
	case pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE, pb.IssueKind_ISSUE_KIND_PASSWORD_REQUIRED,
		pb.IssueKind_ISSUE_KIND_WRONG_PASSWORD, pb.IssueKind_ISSUE_KIND_PUK_LOCKED,
		pb.IssueKind_ISSUE_KIND_PASSWORD_RESET:
		return true
	}
	return e.signedOut
}

func newError(kind pb.IssueKind, message string) *Error {
	return &Error{Kind: kind, Message: message}
}

var (
	errNotSCR01  = newError(pb.IssueKind_ISSUE_KIND_NOT_SCR01, "")
	errSignedOut = &Error{Kind: pb.IssueKind_ISSUE_KIND_PASSWORD_REQUIRED, signedOut: true}
)

// AsError unwraps an *Error, or wraps any other error as unreachable.
func AsError(err error) *Error {
	var mhsErr *Error
	if errors.As(err, &mhsErr) {
		return mhsErr
	}
	return newError(pb.IssueKind_ISSUE_KIND_UNREACHABLE, err.Error())
}

// errorForCode maps the codes the SCR01's web page knows.
func errorForCode(code, message string) *Error {
	switch code {
	case "400.002":
		return newError(pb.IssueKind_ISSUE_KIND_SCREEN_IN_USE, "")
	case "400.006":
		return errSignedOut
	case "400.004", "400.005":
		return newError(pb.IssueKind_ISSUE_KIND_PUK_LOCKED, "")
	case "400.007":
		return newError(pb.IssueKind_ISSUE_KIND_PASSWORD_RESET, "")
	}
	if message == "" {
		message = code
	} else {
		message = code + ": " + message
	}
	return newError(pb.IssueKind_ISSUE_KIND_OTHER, message)
}
