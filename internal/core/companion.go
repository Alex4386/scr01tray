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
// The lock is never held across a dial or a Close: a dial for one address runs alone
// (dialing), and other addresses never wait for it.
var connections struct {
	sync.Mutex
	byAddress map[string]*companionConnection
	dialing   map[string]*pendingDial
}

// pendingDial is a dial in progress for one address; done closes when it ends.
type pendingDial struct{ done chan struct{} }

// The dial and close of a companion connection; tests replace them.
var (
	dialCompanion  = companionclient.Dial
	closeCompanion = func(c *companionclient.Conn) { c.Close() }
)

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
	if login.GetRequirePin() && login.GetFingerprint() == "" {
		// Before any reuse: a connection that learned a fingerprint on its own must
		// not carry a login that may only use a pin it was given.
		return nil, companionclient.ErrNotTrusted
	}
	for {
		connections.Lock()
		var stale *companionclient.Conn
		if c, ok := connections.byAddress[address]; ok {
			if c.reusable(login) {
				connections.Unlock()
				return c.conn, nil
			}
			stale = c.conn
			delete(connections.byAddress, address)
		}
		if pending, ok := connections.dialing[address]; ok {
			// Another call dials this address: wait for it, then reuse its connection
			// or replace it.
			connections.Unlock()
			if stale != nil {
				closeCompanion(stale)
			}
			<-pending.done
			continue
		}
		pending := &pendingDial{done: make(chan struct{})}
		if connections.dialing == nil {
			connections.dialing = map[string]*pendingDial{}
		}
		connections.dialing[address] = pending
		connections.Unlock()
		if stale != nil {
			closeCompanion(stale)
		}

		conn, err := dialCompanion(companionclient.Login{
			Address: address, Fingerprint: login.GetFingerprint(), Password: login.GetPassword(),
			ClientName: login.GetClientName(), RequirePin: login.GetRequirePin(),
		})

		connections.Lock()
		delete(connections.dialing, address)
		if err == nil {
			if connections.byAddress == nil {
				connections.byAddress = map[string]*companionConnection{}
			}
			connections.byAddress[address] = &companionConnection{
				pinned: login.GetFingerprint(), password: login.GetPassword(), conn: conn,
			}
		}
		close(pending.done)
		connections.Unlock()
		return conn, err
	}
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
	// A TLS handshake only: the fingerprint, for comparing with the companion's screen
	// before trusting it. No password is sent.
	handlers["companion.certificate"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request := &pb.CompanionCallRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		fingerprint, err := companionclient.Certificate(ctx, request.GetLogin().GetAddress())
		if err != nil {
			return nil, err
		}
		return &pb.CompanionCertificateResponse{Fingerprint: fingerprint}, nil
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
		watch, err := client.WatchCalls(ctx, &pb.WatchCallsRequest{
			CallAudio: request.CallAudio, ClientId: request.ClientId, Foreground: request.Foreground,
		})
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
	handlers["companion.reregisterIms"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ReregisterIms(ctx, &pb.ReregisterImsRequest{RestartPhone: request.RestartPhone})
	}
	// The companion's SIP service.
	handlers["companion.sip"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.GetSip(ctx, &pb.GetSipRequest{})
	}
	handlers["companion.setSip"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.SetSip(ctx, &pb.SetSipRequest{Settings: request.SipSettings})
	}
	handlers["companion.removeSipRegistration"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.RemoveSipRegistration(ctx, &pb.RemoveSipRegistrationRequest{Id: request.SipRegistrationId})
	}
	// Text messages (the companion as the SMS app).
	handlers["companion.messaging"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.GetMessaging(ctx, &pb.GetMessagingRequest{})
	}
	handlers["companion.setMessaging"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.SetMessaging(ctx, &pb.SetMessagingRequest{Settings: request.MessagingSettings})
	}
	handlers["companion.conversations"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ListConversations(ctx, &pb.ListConversationsRequest{Limit: request.Limit, ThreadId: request.ThreadId})
	}
	handlers["companion.thread"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ListMessages(ctx, &pb.ListMessagesRequest{
			Limit: request.Limit, ThreadId: request.ThreadId, BeforeDateMs: request.BeforeDateMs, AllBoxes: true,
		})
	}
	handlers["companion.sendMessage"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		attachments, err := uploadLarge(ctx, client, request.Attachments)
		if err != nil {
			return nil, err
		}
		return client.SendMessage(ctx, &pb.SendMessageRequest{
			To: request.To, Body: request.Body, ClientRef: request.ClientRef,
			Attachments: attachments, Subject: request.Subject, RetryId: request.RetryId,
		})
	}
	// One MMS part, joined from its chunks (or its thumbnail).
	handlers["companion.messagePart"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return messagePart(ctx, client, &pb.GetMessagePartRequest{
			MessageId: request.MessageId, PartId: request.PartId, Thumbnail: request.Thumbnail,
		})
	}
	handlers["companion.downloadMessage"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.DownloadMessage(ctx, &pb.DownloadMessageRequest{Id: request.MessageId})
	}
	handlers["companion.deleteMessages"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.DeleteMessages(ctx, &pb.DeleteMessagesRequest{Keys: request.MessageKeys, ThreadId: request.ThreadId})
	}
	handlers["companion.markRead"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.MarkRead(ctx, &pb.MarkReadRequest{ThreadId: request.ThreadId, Ids: request.MessageIds, MmsIds: request.MmsIds})
	}
	// Every box's changes: WatchMessagesResponse messages (event, message, conversation).
	streams["companion.watchMessageEvents"] = func(ctx context.Context, data []byte, s *Stream) error {
		_, client, err := companionRequest(data)
		if err != nil {
			return err
		}
		watch, err := client.WatchMessages(ctx, &pb.WatchMessagesRequest{AllBoxes: true})
		if err != nil {
			return err
		}
		for {
			reply, err := watch.Recv()
			if err != nil {
				return err
			}
			s.Deliver(reply)
		}
	}
	// Call push: the companion's key, and where it rings this iPhone.
	handlers["companion.pushKey"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		_, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.GetPushKey(ctx, &pb.GetPushKeyRequest{})
	}
	handlers["companion.registerPushTarget"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.RegisterPushTarget(ctx, &pb.RegisterPushTargetRequest{Target: request.PushTarget})
	}
	handlers["companion.unregisterPushTarget"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.UnregisterPushTarget(ctx, &pb.UnregisterPushTargetRequest{ClientId: request.ClientId})
	}
	// The app moved to the foreground or the background (iOS): ReportClientStateResponse.
	handlers["companion.reportClientState"] = func(ctx context.Context, data []byte) (proto.Message, error) {
		request, client, err := companionRequest(data)
		if err != nil {
			return nil, err
		}
		return client.ReportClientState(ctx, &pb.ReportClientStateRequest{
			ClientId: request.ClientId, Foreground: request.Foreground,
		})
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
