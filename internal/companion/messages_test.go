//go:build companion

package companion

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// smsApp is a fake of the app's SMS side.
type smsApp struct {
	mu      sync.Mutex
	state   *pb.HostMessagingStateResponse
	rows    []*pb.SmsMessage
	sent    []string
	sendErr error
	marked  []int64
	nextID  int64
	// limit: honour the request's limit (newest first), as the app does.
	limit bool
	// windowReads counts reads of the newest rows of all boxes, as a watch does.
	windowReads int
}

func newSMSApp() *smsApp {
	return &smsApp{nextID: 100, state: &pb.HostMessagingStateResponse{
		DefaultPackage: "companion", RoleAvailable: true, RoleHeld: true, SmsCapable: true,
	}}
}

func (a *smsApp) State(context.Context) (*pb.HostMessagingStateResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return proto.Clone(a.state).(*pb.HostMessagingStateResponse), nil
}

func (a *smsApp) Messages(_ context.Context, request *pb.HostMessagesRequest) ([]*pb.SmsMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*pb.SmsMessage
	byID := len(request.Ids) > 0 || len(request.MmsIds) > 0
	if request.AllBoxes && request.Limit > 0 && !byID {
		a.windowReads++
	}
	for i := len(a.rows) - 1; i >= 0; i-- {
		m := a.rows[i]
		isMMS := m.Kind == pb.MessageKind_MESSAGE_KIND_MMS
		if isMMS && !request.IncludeMms {
			continue
		}
		if byID {
			ids := request.Ids
			if isMMS {
				ids = request.MmsIds
			}
			found := false
			for _, id := range ids {
				found = found || id == m.Id
			}
			if !found {
				continue
			}
		}
		if request.ThreadId != 0 && m.ThreadId != request.ThreadId {
			continue
		}
		out = append(out, proto.Clone(m).(*pb.SmsMessage))
		if a.limit && !byID && request.Limit > 0 && len(out) >= int(request.Limit) {
			break
		}
	}
	return out, nil
}

func (a *smsApp) Conversations(_ context.Context, request *pb.HostConversationsRequest) ([]*pb.Conversation, error) {
	return []*pb.Conversation{
		{ThreadId: 1, Addresses: []string{"01011112222"}, DateMs: 10},
		{ThreadId: 2, Addresses: []string{"+821033334444"}, DateMs: 20},
	}, nil
}

func (a *smsApp) SendSMS(_ context.Context, address, body string) (*pb.HostSendSmsResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sendErr != nil {
		return nil, a.sendErr
	}
	a.sent = append(a.sent, address)
	a.nextID++
	a.rows = append(a.rows, &pb.SmsMessage{Id: a.nextID, Address: address, Body: body, ThreadId: 1,
		Box: pb.MessageBox_MESSAGE_BOX_OUTBOX, RawStatus: -1, DateMs: time.Now().UnixMilli()})
	return &pb.HostSendSmsResponse{Id: a.nextID, ThreadId: 1, Parts: 1}, nil
}

func (a *smsApp) MarkRead(_ context.Context, thread int64, ids []int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.marked = append(a.marked, ids...)
	return len(ids), nil
}

func (a *smsApp) reads() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.windowReads
}

// watchSynced waits until a watch started after reads window reads knows the rows:
// it read its first window, which it only keeps, and read again after a wake. Later
// changes then come as events.
func watchSynced(t *testing.T, server *Server, app *smsApp, reads int) {
	t.Helper()
	waitFor(t, "the first window", func() bool { return app.reads() > reads })
	server.MessagesChanged()
	waitFor(t, "a read after the first window", func() bool { return app.reads() > reads+1 })
}

func (a *smsApp) set(change func(*smsApp)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(a)
}

func startMessaging(t *testing.T, app *smsApp) (*Server, pb.CompanionServiceClient) {
	t.Helper()
	messaging := NewMessaging(MessagingConfig{
		Store: NewMessagingStore(t.TempDir()), Host: app, Package: "companion",
		Root: func(context.Context) bool { return false },
	})
	server := startServer(t, Config{Messages: app, Messaging: messaging})
	conn := dial(t, server, "", adminPassword)
	return server, conn.Client
}

func TestSendMessage(t *testing.T) {
	app := newSMSApp()
	_, client := startMessaging(t, app)
	ctx := t.Context()

	reply, err := client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"010-1111 2222"}, Body: "hi", ClientRef: "r1"})
	if err != nil || reply.Message.GetId() != 101 || reply.Message.Delivery != pb.Delivery_DELIVERY_SENDING {
		t.Fatalf("%v %v", reply, err)
	}
	if app.sent[0] != "01011112222" {
		t.Errorf("sent to %q", app.sent[0])
	}
	// The same client_ref again: the first answer, nothing sent.
	again, err := client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "hi", ClientRef: "r1"})
	if err != nil || again.Message.GetId() != 101 || len(app.sent) != 1 {
		t.Fatalf("repeat: %v %v %d", again, err, len(app.sent))
	}

	for name, c := range map[string]struct {
		request *pb.SendMessageRequest
		code    codes.Code
	}{
		"group":    {&pb.SendMessageRequest{To: []string{"01011112222", "01033334444"}, Body: "x"}, codes.InvalidArgument},
		"no one":   {&pb.SendMessageRequest{Body: "x"}, codes.InvalidArgument},
		"letters":  {&pb.SendMessageRequest{To: []string{"call me"}, Body: "x"}, codes.InvalidArgument},
		"empty":    {&pb.SendMessageRequest{To: []string{"01011112222"}, Body: "  "}, codes.InvalidArgument},
		"too long": {&pb.SendMessageRequest{To: []string{"01011112222"}, Body: strings.Repeat("가", 67*10+1)}, codes.InvalidArgument},
	} {
		if _, err := client.SendMessage(ctx, c.request); status.Code(err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}

	app.set(func(a *smsApp) { a.state.MissingPermissions = []string{"SEND_SMS"} })
	if _, err := client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "x"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("without SEND_SMS: %v", err)
	}
	app.set(func(a *smsApp) { a.state.MissingPermissions = nil; a.sendErr = errors.New("radio off") })
	if _, err := client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "x", ClientRef: "r2"}); status.Code(err) != codes.Unavailable {
		t.Errorf("app failed: %v", err)
	}
	// A failed send is not remembered: the retry sends.
	app.set(func(a *smsApp) { a.sendErr = nil })
	if _, err := client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "x", ClientRef: "r2"}); err != nil {
		t.Errorf("retry: %v", err)
	}
}

func TestSendMessageLimit(t *testing.T) {
	app := newSMSApp()
	_, client := startMessaging(t, app)
	var err error
	for i := 0; i <= sendsPerMinute && err == nil; i++ {
		_, err = client.SendMessage(t.Context(), &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "x"})
	}
	if status.Code(err) != codes.ResourceExhausted || len(app.sent) != sendsPerMinute {
		t.Fatalf("%v after %d", err, len(app.sent))
	}
}

func TestMarkReadOnlyAsTheSMSApp(t *testing.T) {
	app := newSMSApp()
	_, client := startMessaging(t, app)
	if _, err := client.MarkRead(t.Context(), &pb.MarkReadRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("nothing: %v", err)
	}
	if reply, err := client.MarkRead(t.Context(), &pb.MarkReadRequest{Ids: []int64{5}}); err != nil || reply.Updated != 1 {
		t.Errorf("%v %v", reply, err)
	}
	app.set(func(a *smsApp) { a.state.RoleHeld = false; a.state.DefaultPackage = "com.samsung.android.messaging" })
	if _, err := client.MarkRead(t.Context(), &pb.MarkReadRequest{Ids: []int64{5}}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("another app: %v", err)
	}
}

func TestMessagingModes(t *testing.T) {
	for _, c := range []struct {
		state *pb.HostMessagingStateResponse
		mode  pb.MessagingMode
	}{
		{nil, pb.MessagingMode_MESSAGING_MODE_UNSPECIFIED},
		{&pb.HostMessagingStateResponse{}, pb.MessagingMode_MESSAGING_MODE_UNAVAILABLE},
		{&pb.HostMessagingStateResponse{SmsCapable: true}, pb.MessagingMode_MESSAGING_MODE_NONE},
		{&pb.HostMessagingStateResponse{SmsCapable: true, DefaultPackage: "other"}, pb.MessagingMode_MESSAGING_MODE_OTHER_APP},
		{&pb.HostMessagingStateResponse{SmsCapable: true, DefaultPackage: "companion"}, pb.MessagingMode_MESSAGING_MODE_COMPANION},
		{&pb.HostMessagingStateResponse{RoleAvailable: true, RoleHeld: true}, pb.MessagingMode_MESSAGING_MODE_COMPANION},
	} {
		if got := messagingMode(c.state, "companion"); got != c.mode {
			t.Errorf("%v: %v", c.state, got)
		}
	}
}

func TestEnableSMSNeedsRoot(t *testing.T) {
	_, client := startMessaging(t, newSMSApp())
	_, err := client.SetMessaging(t.Context(), &pb.SetMessagingRequest{Settings: &pb.MessagingSettings{Enabled: true}})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("%v", err)
	}
	reply, err := client.GetMessaging(t.Context(), &pb.GetMessagingRequest{})
	if err != nil || reply.State.Settings.GetEnabled() || reply.State.Mode != pb.MessagingMode_MESSAGING_MODE_COMPANION || !reply.State.CanSend {
		t.Fatalf("%v %v", reply, err)
	}
}

func TestConversationsNewestFirst(t *testing.T) {
	_, client := startMessaging(t, newSMSApp())
	reply, err := client.ListConversations(t.Context(), &pb.ListConversationsRequest{})
	if err != nil || len(reply.Conversations) != 2 || reply.Conversations[0].ThreadId != 2 || reply.State == nil {
		t.Fatalf("%v %v", reply, err)
	}
}

func TestWatchAllBoxes(t *testing.T) {
	app := newSMSApp()
	app.rows = []*pb.SmsMessage{{Id: 1, ThreadId: 1, Box: pb.MessageBox_MESSAGE_BOX_INBOX, DateMs: 1}}
	server, client := startMessaging(t, app)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := app.reads()
	stream, err := client.WatchMessages(ctx, &pb.WatchMessagesRequest{AllBoxes: true})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan *pb.WatchMessagesResponse, 8)
	go func() {
		for {
			reply, err := stream.Recv()
			if err != nil {
				close(events)
				return
			}
			events <- reply
		}
	}()
	watchSynced(t, server, app, reads)
	app.set(func(a *smsApp) {
		a.rows = append(a.rows, &pb.SmsMessage{Id: 2, ThreadId: 1, Box: pb.MessageBox_MESSAGE_BOX_INBOX, DateMs: 2})
		a.rows[0].Read = true
	})
	server.MessagesChanged(2)
	got := map[int64]pb.MessageEvent{}
	timeout := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case reply, ok := <-events:
			if !ok {
				t.Fatal("stream ended")
			}
			got[reply.Message.Id] = reply.Event
			if reply.Conversation.GetThreadId() == 0 {
				t.Errorf("no conversation: %v", reply)
			}
		case <-timeout:
			t.Fatalf("got %v", got)
		}
	}
	if got[1] != pb.MessageEvent_MESSAGE_EVENT_UPDATED || got[2] != pb.MessageEvent_MESSAGE_EVENT_ADDED {
		t.Errorf("%v", got)
	}
}
