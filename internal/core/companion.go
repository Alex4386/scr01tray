//go:build client

package core

import (
	"context"
	"sync"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	"github.com/Alex4386/scr01tray/internal/model"
	"github.com/Alex4386/scr01tray/internal/releases"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// One connection per address, kept between calls; replaced when the login changes.
var connections struct {
	sync.Mutex
	byAddress map[string]*companionConnection
}

type companionConnection struct {
	// The fingerprint and password it was dialed with.
	pinned   string
	password string
	conn     *companionclient.Conn
}

// reusable: same password, and the same pin, or the one this connection learned on
// its first connection (which the client then saves and sends).
func (c *companionConnection) reusable(login *pb.CompanionLogin) bool {
	if c.password != login.GetPassword() {
		return false
	}
	return login.GetFingerprint() == c.pinned ||
		(c.pinned == "" && login.GetFingerprint() == c.conn.Fingerprint())
}

func companionClient(login *pb.CompanionLogin) (*companionclient.Conn, error) {
	address := login.GetAddress()
	connections.Lock()
	defer connections.Unlock()
	if c, ok := connections.byAddress[address]; ok {
		if c.reusable(login) {
			return c.conn, nil
		}
		c.conn.Close()
		delete(connections.byAddress, address)
	}
	conn, err := companionclient.Dial(companionclient.Login{
		Address: address, Fingerprint: login.GetFingerprint(), Password: login.GetPassword(),
		ClientName: login.GetClientName(),
	})
	if err != nil {
		return nil, err
	}
	if connections.byAddress == nil {
		connections.byAddress = map[string]*companionConnection{}
	}
	connections.byAddress[address] = &companionConnection{
		pinned: login.GetFingerprint(), password: login.GetPassword(), conn: conn,
	}
	return conn, nil
}

func companionRequest(data []byte) (*pb.CompanionCallRequest, pb.CompanionServiceClient, error) {
	request := &pb.CompanionCallRequest{}
	if err := proto.Unmarshal(data, request); err != nil {
		return nil, nil, err
	}
	conn, err := companionClient(request.GetLogin())
	if err != nil {
		return nil, nil, err
	}
	return request, conn.Client, nil
}

func init() {
	handlers["companion.capabilities"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.CompanionCallRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		conn, err := companionClient(request.GetLogin())
		if err != nil {
			return nil, err
		}
		capabilities, err := companionclient.Capabilities(ctx, conn)
		if err != nil {
			return nil, err
		}
		return &pb.CompanionCapabilitiesResponse{Capabilities: capabilities, Fingerprint: conn.Fingerprint()}, nil
	}
	handlers["companion.reprobeRoot"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.CompanionCallRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		conn, err := companionClient(request.GetLogin())
		if err != nil {
			return nil, err
		}
		capabilities, err := companionclient.ReprobeRoot(ctx, conn)
		if err != nil {
			return nil, err
		}
		return &pb.CompanionCapabilitiesResponse{Capabilities: capabilities, Fingerprint: conn.Fingerprint()}, nil
	}
	handlers["releases.list"] = func(ctx context.Context, _ []byte) (proto.Message, error) {
		list, err := releases.List(ctx)
		if err != nil {
			return nil, err
		}
		return &pb.ListReleasesResponse{Releases: list}, nil
	}
	handlers["releases.download"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.DownloadReleaseRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		path, err := releases.Download(ctx, request.GetApkUrl(), request.GetSha256())
		if err != nil {
			return nil, err
		}
		return &pb.DownloadReleaseResponse{Path: path}, nil
	}
	handlers["version.newer"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.VersionNewerRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return &pb.VersionNewerResponse{Newer: model.Newer(request.GetCandidate(), request.GetCurrent())}, nil
	}
	handlers["companion.update"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.CompanionUpdateRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		conn, err := companionClient(request.GetLogin())
		if err != nil {
			return nil, err
		}
		return companionclient.InstallUpdate(ctx, conn, request.GetApkPath(), request.GetVersion())
	}
	handlers["companion.status"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		reply, err := client.GetStatus(ctx, &pb.GetStatusRequest{})
		if err != nil {
			return nil, err
		}
		return reply.Status, nil
	}
	handlers["companion.messages"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ListMessages(ctx, &pb.ListMessagesRequest{Limit: request.Limit})
	}

	streams["companion.watchStatus"] = func(ctx context.Context, data []byte, s *Stream) error {
		_, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		watch, err := client.WatchStatus(ctx, &pb.WatchStatusRequest{})
		if err != nil {
			return err
		}
		for {
			reply, err := watch.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply.Status)
		}
	}
	// The web page's readings, read by the companion on the device: delivers
	// FetchResponse, as a client's own fetch would give.
	streams["companion.watchDevice"] = func(ctx context.Context, data []byte, s *Stream) error {
		_, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		watch, err := client.WatchDevice(ctx, &pb.WatchDeviceRequest{})
		if err != nil {
			return err
		}
		for {
			reply, err := watch.Recv()
			if err != nil {
				return err
			}
			s.Deliver(&pb.FetchResponse{Status: reply.Status, Issue: reply.Issue, Failed: reply.Failed})
		}
	}
	streams["companion.watchMessages"] = func(ctx context.Context, data []byte, s *Stream) error {
		_, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		watch, err := client.WatchMessages(ctx, &pb.WatchMessagesRequest{})
		if err != nil {
			return err
		}
		for {
			reply, err := watch.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply.Message)
		}
	}
	// The SCR01's call, as it changes: Call messages.
	// call_audio and client_id say this client plays call audio now (auto-answer).
	streams["companion.watchCalls"] = func(ctx context.Context, data []byte, s *Stream) error {
		request, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		watch, err := client.WatchCalls(ctx, &pb.WatchCallsRequest{CallAudio: request.CallAudio, ClientId: request.ClientId})
		if err != nil {
			return err
		}
		for {
			reply, err := watch.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply.Call)
		}
	}
	handlers["companion.endCall"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.EndCall(ctx, &pb.EndCallRequest{})
	}
	handlers["companion.answerCall"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.AnswerCall(ctx, &pb.AnswerCallRequest{})
	}
	// The call's audio: the client sends encoded CallAudioRequest messages (its
	// microphone) with Send; the stream delivers CallAudioResponse messages.
	streams["companion.callAudio"] = func(ctx context.Context, data []byte, s *Stream) error {
		_, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		audio, err := client.CallAudio(ctx)
		if err != nil {
			return err
		}
		go func() {
			for input := range s.Input() {
				message := &pb.CallAudioRequest{}
				if proto.Unmarshal(input, message) != nil || audio.Send(message) != nil {
					return
				}
			}
			_ = audio.CloseSend()
		}()
		for {
			reply, err := audio.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply)
		}
	}
	handlers["companion.listCalls"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ListCalls(ctx, &pb.ListCallsRequest{Limit: request.Limit})
	}
	handlers["companion.placeCall"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.PlaceCall(ctx, &pb.PlaceCallRequest{Number: request.Number})
	}
	handlers["companion.networkMode"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.GetNetworkMode(ctx, &pb.GetNetworkModeRequest{})
	}
	handlers["companion.setNetworkMode"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.SetNetworkMode(ctx, &pb.SetNetworkModeRequest{Mode: request.NetworkMode, ConfirmNrOnly: request.ConfirmNrOnly})
	}
	handlers["companion.callPolicy"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.GetCallPolicy(ctx, &pb.GetCallPolicyRequest{})
	}
	handlers["companion.setCallPolicy"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.SetCallPolicy(ctx, &pb.SetCallPolicyRequest{Policy: request.CallPolicy})
	}
	// The client sends encoded OpenTerminalRequest messages with Send; the stream
	// delivers OpenTerminalResponse messages.
	streams["companion.terminal"] = func(ctx context.Context, data []byte, s *Stream) error {
		request, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		terminal, err := client.OpenTerminal(ctx)
		if err != nil {
			return err
		}
		rows, columns := request.Rows, request.Columns
		if rows == 0 || columns == 0 {
			rows, columns = 24, 80
		}
		if err := terminal.Send(&pb.OpenTerminalRequest{Input: &pb.OpenTerminalRequest_Resize{
			Resize: &pb.TerminalSize{Rows: rows, Columns: columns},
		}}); err != nil {
			return err
		}
		go func() {
			for input := range s.Input() {
				message := &pb.OpenTerminalRequest{}
				if proto.Unmarshal(input, message) != nil || terminal.Send(message) != nil {
					return
				}
			}
			_ = terminal.CloseSend()
		}()
		for {
			reply, err := terminal.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply)
			if _, exited := reply.Output.(*pb.OpenTerminalResponse_ExitCode); exited {
				return nil
			}
		}
	}
}
