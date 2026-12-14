//go:build companion

package companion

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/pair"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeSource struct{}

func (fakeSource) Status(context.Context) (*pb.AndroidStatus, error) {
	level := int32(85)
	return &pb.AndroidStatus{Battery: &pb.Battery{Level: &level}}, nil
}

func (fakeSource) Messages(context.Context, int) ([]*pb.SmsMessage, error) {
	return []*pb.SmsMessage{{Id: 1, Body: "hello"}}, nil
}

const adminPassword = "admin-password"

// fakePage stands in for the SCR01's web page: it knows adminPassword, unless its
// screen is on, when it can't say.
type fakePage struct{ screenOn bool }

var errScreenOn = errors.New("screen in use")

func (p *fakePage) verify(_ context.Context, _, password string) error {
	if p.screenOn {
		return errScreenOn
	}
	if password != adminPassword {
		return wrongPassword
	}
	return nil
}

func start(t *testing.T) (*Server, *fakePage) {
	t.Helper()
	page := &fakePage{}
	server, err := Start(Config{
		Source:         fakeSource{},
		DataDir:        t.TempDir(),
		Addresses:      []string{"127.0.0.1:0"},
		VerifyPassword: page.verify,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Stop)
	return server, page
}

func dial(t *testing.T, server *Server, fingerprint, password string) *companionclient.Conn {
	t.Helper()
	conn, err := companionclient.Dial(companionclient.Login{
		Address: server.Addresses()[0], Fingerprint: fingerprint, Password: password, ClientName: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func TestSignedInClient(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), adminPassword)

	caps, err := companionclient.Capabilities(t.Context(), conn)
	if err != nil || caps.Root || !caps.Messages {
		t.Fatalf("%v %v", caps, err)
	}
	reply, err := conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{})
	if err != nil || reply.Status.GetBattery().GetLevel() != 85 {
		t.Fatalf("%v %v", reply, err)
	}
	list, err := conn.Client.ListMessages(t.Context(), &pb.ListMessagesRequest{})
	if err != nil || len(list.Messages) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if list := server.Sessions(); len(list) != 1 || list[0].Name != "test" {
		t.Fatalf("sessions: %v", list)
	}
}

func TestFirstConnectionLearnsTheCertificate(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, "", adminPassword)
	if _, err := companionclient.Capabilities(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	if conn.Fingerprint() != server.Fingerprint() {
		t.Fatalf("saw %q, want %q", conn.Fingerprint(), server.Fingerprint())
	}
}

func TestOtherCertificateIsRefused(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, pair.Fingerprint([]byte("another")), adminPassword)
	if _, err := conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("want Unavailable (TLS refused), got %v", err)
	}
}

func TestWrongPasswordIsRefusedThenSlowedDown(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), "guess")
	for i := 0; i < freeTries; i++ {
		if _, err := conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("try %d: want Unauthenticated, got %v", i, err)
		}
	}
	// Even the right password waits now.
	right := dial(t, server, server.Fingerprint(), adminPassword)
	_, err := right.Client.GetStatus(t.Context(), &pb.GetStatusRequest{})
	if kind, after := companionclient.Classify(err); kind != pb.ErrorKind_ERROR_KIND_SIGN_IN_LIMITED || after < 50*time.Second || after > time.Minute {
		t.Fatalf("want sign-in limited for 1 min, got %v (%v %v)", err, kind, after)
	}
}

func TestScreenOnGuessesCount(t *testing.T) {
	server, page := start(t)
	page.screenOn = true
	conn := dial(t, server, server.Fingerprint(), "guess")
	for i := 0; i < freeTries; i++ {
		if _, err := conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
			t.Fatalf("try %d: want Unavailable, got %v", i, err)
		}
	}
	if _, err := conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("want ResourceExhausted, got %v", err)
	}
}

func TestLimiterOutlivesTheServer(t *testing.T) {
	limiter := NewLimiter()
	first := startServer(t, Config{Limiter: limiter})
	conn := dial(t, first, first.Fingerprint(), "guess")
	for i := 0; i < freeTries; i++ {
		_, _ = conn.Client.GetStatus(t.Context(), &pb.GetStatusRequest{})
	}
	first.Stop()
	second := startServer(t, Config{Limiter: limiter})
	right := dial(t, second, second.Fingerprint(), adminPassword)
	if _, err := right.Client.GetStatus(t.Context(), &pb.GetStatusRequest{}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a restart reset the count: %v", err)
	}
}

func TestRemoteAccessCapability(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	caps, err := companionclient.Capabilities(t.Context(), conn)
	if err != nil || caps.RemoteAccess {
		t.Fatalf("%v %v", caps, err)
	}
	if list := server.Sessions(); len(list) != 1 || list[0].Remote {
		t.Fatalf("a loopback session is not remote: %v", list)
	}
}

func TestNoSessionIsRefused(t *testing.T) {
	server, _ := start(t)
	// A call that skips sign-in, with a made-up session.
	_, err := pb.NewCompanionServiceClient(rawConn(t, server)).GetStatus(t.Context(), &pb.GetStatusRequest{})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("want Unauthenticated, got %v", err)
	}
}

func TestScreenOnAcceptsTheLastCheckedPassword(t *testing.T) {
	server, page := start(t)
	first := dial(t, server, server.Fingerprint(), adminPassword)
	if _, err := companionclient.Capabilities(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	page.screenOn = true
	again := dial(t, server, server.Fingerprint(), adminPassword)
	if _, err := companionclient.Capabilities(t.Context(), again); err != nil {
		t.Fatalf("remembered password refused: %v", err)
	}
	other := dial(t, server, server.Fingerprint(), "another-password")
	if _, err := companionclient.Capabilities(t.Context(), other); status.Code(err) != codes.Unavailable {
		t.Fatalf("want Unavailable for an unchecked password, got %v", err)
	}
}

func TestSignsInAgainAfterARestart(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	if _, err := companionclient.Capabilities(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	// The companion forgets its sessions when it restarts.
	server.SignOutAll()
	if _, err := companionclient.Capabilities(t.Context(), conn); err != nil {
		t.Fatalf("did not sign in again: %v", err)
	}
}

func TestSeveralDevicesAndSigningOutOne(t *testing.T) {
	server, _ := start(t)
	mac := dial(t, server, server.Fingerprint(), adminPassword)
	phone := dial(t, server, server.Fingerprint(), adminPassword)
	for _, c := range []*companionclient.Conn{mac, phone} {
		if _, err := companionclient.Capabilities(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	list := server.Sessions()
	if len(list) != 2 {
		t.Fatalf("sessions: %v", list)
	}
	server.SignOut(list[0].ID)
	if len(server.Sessions()) != 1 {
		t.Fatalf("after signing out one: %v", server.Sessions())
	}
}

func TestNetworkCapabilities(t *testing.T) {
	server, _ := start(t)
	conn := dial(t, server, server.Fingerprint(), adminPassword)
	caps, err := companionclient.Capabilities(t.Context(), conn)
	if err != nil || caps.NetworkMode || caps.NetworkModeDetail != networkUnavailable() || caps.CallPolicy {
		t.Fatalf("without network: %v %v", caps, err)
	}
	reply, err := conn.Client.GetNetworkMode(t.Context(), &pb.GetNetworkModeRequest{})
	if err != nil || reply.Network.Detail != networkUnavailable() || reply.Network.CanSet {
		t.Fatalf("network mode: %v %v", reply, err)
	}
	if _, err := conn.Client.SetNetworkMode(t.Context(), &pb.SetNetworkModeRequest{Mode: pb.NetworkMode_NETWORK_MODE_LTE_ONLY}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("set without network: %v", err)
	}

	rig := newNetworkRig(t, 10*time.Millisecond, nil, nil)
	waitFor(t, "ready", func() bool { ok, _ := rig.net.Ready(); return ok })
	withNetwork := startServer(t, Config{Calls: &phone{}, Network: rig.net, Policy: rig.policy})
	conn = dial(t, withNetwork, withNetwork.Fingerprint(), adminPassword)
	caps, err = companionclient.Capabilities(t.Context(), conn)
	if err != nil || !caps.NetworkMode || caps.NetworkModeDetail != "" || !caps.CallPolicy {
		t.Fatalf("with network: %v %v", caps, err)
	}
	reply, err = conn.Client.GetNetworkMode(t.Context(), &pb.GetNetworkModeRequest{})
	if err != nil || reply.Network.Mode != pb.NetworkMode_NETWORK_MODE_NR_LTE || reply.Network.Access != pb.RadioAccess_RADIO_ACCESS_NR_SA ||
		!reply.Network.ImsRegistered || reply.Network.ImsAccess != pb.RadioAccess_RADIO_ACCESS_NR_SA || !reply.Network.CanSet {
		t.Fatalf("network mode: %v %v", reply, err)
	}
	set, err := conn.Client.SetNetworkMode(t.Context(), &pb.SetNetworkModeRequest{Mode: pb.NetworkMode_NETWORK_MODE_LTE_ONLY})
	if err != nil || set.Network.Mode != pb.NetworkMode_NETWORK_MODE_LTE_ONLY {
		t.Fatalf("set: %v %v", set, err)
	}
}
