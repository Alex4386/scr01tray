//go:build companion

package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companion"
	"github.com/Alex4386/scr01tray/internal/companionclient"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

func TestHostAnswersForTheApp(t *testing.T) {
	SetHost(func(op pb.HostOp, request []byte) ([]byte, error) {
		switch op {
		case pb.HostOp_HOST_OP_MESSAGES:
			in := &pb.HostMessagesRequest{}
			_ = proto.Unmarshal(request, in)
			return proto.Marshal(&pb.HostMessagesResponse{Messages: []*pb.SmsMessage{{Id: int64(in.Limit), Body: "hello"}}})
		case pb.HostOp_HOST_OP_BOOT:
			return proto.Marshal(&pb.HostBootResponse{AutoStart: true})
		default:
			return nil, errors.New("no installer here")
		}
	})
	defer SetHost(nil)

	messages, err := appSource{}.Messages(context.Background(), 7)
	if err != nil || len(messages) != 1 || messages[0].Id != 7 || messages[0].Body != "hello" {
		t.Fatalf("messages: %v %v", messages, err)
	}
	if autoStart, verified := boot(); !autoStart || verified {
		t.Fatalf("boot: %v %v", autoStart, verified)
	}

	state := &pb.HostStateResponse{}
	result := &pb.CallResult{}
	if err := proto.Unmarshal(Call("host.state", nil), result); err != nil || result.GetError() != "" {
		t.Fatalf("host.state: %v %q", err, result.GetError())
	}
	_ = proto.Unmarshal(result.GetOk(), state)
	if state.Running || !state.NeedsRestart {
		t.Fatalf("state before start: %v", state)
	}
}

func TestHostCodecs(t *testing.T) {
	var closed []int64
	SetHost(func(op pb.HostOp, request []byte) ([]byte, error) {
		switch op {
		case pb.HostOp_HOST_OP_CODEC_OPEN:
			in := &pb.HostCodecOpenRequest{}
			_ = proto.Unmarshal(request, in)
			if in.Kind != pb.HostCodecOpenRequest_KIND_AMR_WB_ENCODER || in.BitRate != 23850 {
				return nil, errors.New("unexpected open")
			}
			return proto.Marshal(&pb.HostCodecOpenResponse{Id: 7, Name: "c2.android.amrwb.encoder"})
		case pb.HostOp_HOST_OP_CODEC_PROCESS:
			in := &pb.HostCodecProcessRequest{}
			_ = proto.Unmarshal(request, in)
			if in.Id != 7 {
				return nil, errors.New("unknown codec")
			}
			return proto.Marshal(&pb.HostCodecProcessResponse{Output: [][]byte{in.Input[:1], in.Input[1:]}})
		case pb.HostOp_HOST_OP_CODEC_CLOSE:
			in := &pb.HostCodecCloseRequest{}
			_ = proto.Unmarshal(request, in)
			closed = append(closed, in.Id)
			return nil, nil
		}
		return nil, errors.New("unexpected op")
	})
	defer SetHost(nil)

	codec, err := hostCodecs{}.Encoder(23850)
	if err != nil {
		t.Fatal(err)
	}
	out, err := codec.Process([]byte{1, 2, 3})
	if err != nil || len(out) != 2 || out[1][1] != 3 {
		t.Fatalf("%v %v", out, err)
	}
	if err := codec.Close(); err != nil || len(closed) != 1 || closed[0] != 7 {
		t.Fatalf("close: %v %v", closed, err)
	}
	if _, err := (hostCodecs{}).Decoder(); err == nil {
		t.Error("decoder opened where the host refuses")
	}
}

// seededCalls is a phone with every permission.
type seededCalls struct{}

func (seededCalls) Available(context.Context) (bool, []string)           { return true, nil }
func (seededCalls) VoiceCapable(context.Context) bool                    { return true }
func (seededCalls) End(context.Context) (bool, error)                    { return false, nil }
func (seededCalls) Answer(context.Context) (bool, error)                 { return false, nil }
func (seededCalls) Place(context.Context, string) error                  { return nil }
func (seededCalls) Log(context.Context, int) ([]*pb.CallLogEntry, error) { return nil, nil }

type quietSource struct{}

func (quietSource) Status(context.Context) (*pb.AndroidStatus, error) {
	return &pb.AndroidStatus{}, nil
}
func (quietSource) Messages(context.Context, int) ([]*pb.SmsMessage, error) { return nil, nil }

// A call reported before the server starts reaches the server's watchers.
func TestLastCallSeedsANewServer(t *testing.T) {
	encoded, _ := proto.Marshal(&pb.HostCallRequest{Call: &pb.Call{State: pb.Call_STATE_ACTIVE, Number: "0101234"}})
	result := &pb.CallResult{}
	if err := proto.Unmarshal(Call("host.call", encoded), result); err != nil || result.GetError() != "" {
		t.Fatalf("host.call: %v %q", err, result.GetError())
	}
	defer func() { host.Lock(); host.lastCall = nil; host.Unlock() }()

	server, err := companion.Start(companion.Config{
		Source: quietSource{}, DataDir: t.TempDir(), Addresses: []string{"127.0.0.1:0"}, Calls: seededCalls{},
		VerifyPassword: func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	host.Lock()
	seedCall(server)
	host.Unlock()

	conn, err := companionclient.Dial(companionclient.Login{Address: server.Addresses()[0], Password: "admin", ClientName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	watch, err := conn.Client.WatchCalls(t.Context(), &pb.WatchCallsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := watch.Recv()
	if err != nil || reply.Call.State != pb.Call_STATE_ACTIVE {
		t.Fatalf("%v %v", reply, err)
	}
}

func TestHostStartKeepsThePolicy(t *testing.T) {
	hostAddresses = []string{"127.0.0.1:0"}
	defer func() { hostAddresses = nil }()
	dir := t.TempDir()
	encoded, _ := proto.Marshal(&pb.HostStartRequest{DataDir: dir, ApkPath: "/data/app/companion/base.apk"})
	for range 2 {
		result := &pb.CallResult{}
		if err := proto.Unmarshal(Call("host.start", encoded), result); err != nil || result.GetError() != "" {
			t.Fatalf("host.start: %v %q", err, result.GetError())
		}
	}
	defer func() {
		Call("host.stop", nil)
		host.Lock()
		host.policy = nil
		host.Unlock()
	}()
	host.Lock()
	policy, network, server := host.policy, host.network, host.server
	host.Unlock()
	if policy == nil || server == nil {
		t.Fatal("no policy or server")
	}
	if network != nil && !rootSupported {
		t.Error("a network without the root build")
	}
	if _, err := policy.Set(&pb.CallPolicy{AutoAnswer: true, AutoAnswerAfterMs: 5000}); err != nil {
		t.Fatal(err)
	}
	if again := companion.NewPolicyStore(dir).Get(); !again.AutoAnswer || again.AutoAnswerAfterMs != 5000 {
		t.Errorf("not kept: %v", again)
	}
}

func hostCall(t *testing.T, method string, request proto.Message, response proto.Message) {
	t.Helper()
	var encoded []byte
	if request != nil {
		encoded, _ = proto.Marshal(request)
	}
	result := &pb.CallResult{}
	if err := proto.Unmarshal(Call(method, encoded), result); err != nil || result.GetError() != "" {
		t.Fatalf("%s: %v %q", method, err, result.GetError())
	}
	if response != nil {
		_ = proto.Unmarshal(result.GetOk(), response)
	}
}

// The call id stays from ringing to the end, push targets show on the screen, and
// Sign Out All removes them.
func TestHostCallIDsAndPushTargets(t *testing.T) {
	hostAddresses = []string{"127.0.0.1:0"}
	SetHost(func(pb.HostOp, []byte) ([]byte, error) { return nil, errors.New("no app here") })
	defer func() {
		Call("host.stop", nil)
		SetHost(nil)
		hostAddresses = nil
		host.Lock()
		host.policy, host.messaging, host.push, host.lastCall = nil, nil, nil, nil
		host.Unlock()
	}()
	hostCall(t, "host.start", &pb.HostStartRequest{DataDir: t.TempDir(), AllowRemote: true}, nil)

	hostCall(t, "host.call", &pb.HostCallRequest{Call: &pb.Call{State: pb.Call_STATE_RINGING, Incoming: true}}, nil)
	host.Lock()
	id := host.lastCall.GetId()
	host.Unlock()
	if len(id) != 32 || !ringing(id) || ringing("other") {
		t.Fatalf("ringing id %q", id)
	}
	hostCall(t, "host.call", &pb.HostCallRequest{Call: &pb.Call{State: pb.Call_STATE_ACTIVE, Incoming: true}}, nil)
	host.Lock()
	same := host.lastCall.GetId()
	host.Unlock()
	if same != id || ringing(id) {
		t.Fatalf("active id %q, want %q", same, id)
	}
	hostCall(t, "host.call", &pb.HostCallRequest{Call: &pb.Call{State: pb.Call_STATE_IDLE}}, nil)
	host.Lock()
	idle := host.lastCall.GetId()
	host.Unlock()
	if idle != "" {
		t.Fatalf("idle id %q", idle)
	}

	push := currentPush()
	if push == nil {
		t.Fatal("no push sender")
	}
	target := &pb.PushTarget{ClientId: "phone", ClientName: "iPhone", Relay: "https://relay.example", Handle: "h",
		SealKey: make([]byte, 32), ExpiresMs: time.Now().Add(time.Hour).UnixMilli()}
	if err := push.Register(target); err != nil {
		t.Fatal(err)
	}
	state := &pb.HostStateResponse{}
	hostCall(t, "host.state", &pb.HostStateRequest{}, state)
	if len(state.PushTargets) != 1 || state.PushTargets[0].Name != "iPhone" {
		t.Fatalf("state: %v", state)
	}
	hostCall(t, "host.removePushTarget", &pb.HostRemovePushTargetRequest{ClientId: "phone"}, nil)
	if len(push.Targets()) != 0 {
		t.Fatal("not removed")
	}
	_ = push.Register(target)
	hostCall(t, "host.signOut", &pb.HostSignOutRequest{}, nil)
	if len(push.Targets()) != 0 {
		t.Fatal("Sign Out All kept the target")
	}
}

func TestHostMMSNotification(t *testing.T) {
	result := &pb.CallResult{}
	encoded, _ := proto.Marshal(&pb.HostMmsPushRequest{Pdu: []byte{0x8c, 0x80}})
	if err := proto.Unmarshal(Call("host.mmsNotification", encoded), result); err != nil || result.GetError() == "" {
		t.Fatalf("a send-req was decoded: %v %v", err, result)
	}
}
