//go:build companion

package companion

import (
	"testing"

	"github.com/Alex4386/scr01tray/internal/netmode"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestPolicyStore(t *testing.T) {
	dir := t.TempDir()
	store := NewPolicyStore(dir)
	if !proto.Equal(store.Get(), netmode.DefaultPolicy()) {
		t.Fatalf("defaults: %v", store.Get())
	}
	calls := 0
	unsubscribe := store.Subscribe(func() { calls++ })
	saved, err := store.Set(&pb.CallPolicy{AutoAnswer: true, AutoAnswerAfterMs: 99999})
	if err != nil || saved.AutoAnswerAfterMs != 30000 || calls != 1 {
		t.Fatalf("%v %v %d", saved, err, calls)
	}
	unsubscribe()
	if _, err := store.Set(&pb.CallPolicy{AutoAnswerAfterMs: -1}); err != nil || calls != 1 {
		t.Fatalf("%v %d", err, calls)
	}
	again := NewPolicyStore(dir)
	if got := again.Get(); got.AutoAnswer || got.AutoAnswerAfterMs != 0 || got.LteForOutgoingCalls {
		t.Fatalf("reloaded: %v", got)
	}
	var none *PolicyStore
	if !proto.Equal(none.Get(), netmode.DefaultPolicy()) {
		t.Error("nil store")
	}
}

func TestCallPolicyRPC(t *testing.T) {
	policy := NewPolicyStore(t.TempDir())
	server := startServer(t, Config{Calls: &phone{}, Policy: policy})
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	got, err := conn.Client.GetCallPolicy(t.Context(), &pb.GetCallPolicyRequest{})
	if err != nil || !got.Policy.LteForOutgoingCalls {
		t.Fatalf("%v %v", got, err)
	}
	set, err := conn.Client.SetCallPolicy(t.Context(), &pb.SetCallPolicyRequest{Policy: &pb.CallPolicy{BackToSaAfterCall: true, AutoAnswerAfterMs: 1000}})
	if err != nil || set.Policy.LteForOutgoingCalls || set.Policy.AutoAnswerAfterMs != 1000 || !policy.Get().BackToSaAfterCall {
		t.Fatalf("%v %v", set, err)
	}

	older := startServer(t, Config{Calls: &phone{}})
	conn = dial(t, older, older.Fingerprint(), adminPassword)
	if _, err := conn.Client.GetCallPolicy(t.Context(), &pb.GetCallPolicyRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without a store: %v", err)
	}
}
