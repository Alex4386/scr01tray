//go:build companion

package companion

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/android"
	"github.com/Alex4386/scr01tray/internal/mms"
	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// MessageHost is the app's SMS side: Android's Telephony provider, SmsManager and
// RoleManager, which only the app can reach.
type MessageHost interface {
	State(ctx context.Context) (*pb.HostMessagingStateResponse, error)
	Messages(ctx context.Context, request *pb.HostMessagesRequest) ([]*pb.SmsMessage, error)
	Conversations(ctx context.Context, request *pb.HostConversationsRequest) ([]*pb.Conversation, error)
	SendSMS(ctx context.Context, address, body string) (*pb.HostSendSmsResponse, error)
	MarkRead(ctx context.Context, threadID int64, ids []int64) (int, error)
}

// Sending limits: per companion, whoever asks.
const (
	sendsPerMinute = 20
	clientRefKeep  = 10 * time.Minute
	// watchWindow is how many of the newest rows a watcher compares on each wake.
	watchWindow = 100
)

// sends counts sends and remembers answers by client_ref, in memory only.
type sends struct {
	mu   sync.Mutex
	at   []time.Time
	refs map[string]*sentRef
}

type sentRef struct {
	at       time.Time
	response *pb.SendMessageResponse
	err      error
	// done closes when the first send with the ref finished.
	done chan struct{}
}

func (s *Server) messaging() (*Messaging, MessageHost, error) {
	if s.config.Messaging == nil || s.config.Messages == nil {
		return nil, nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
	}
	return s.config.Messaging, s.config.Messages, nil
}

// decorate fills what Go derives: the delivery state, the number as people write
// it, and the kind for rows that do not say. MMS rows: mms.Decorate.
func decorate(message *pb.SmsMessage) *pb.SmsMessage {
	if message.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
		mms.Decorate(message, time.Now())
		return message
	}
	if message.Kind == pb.MessageKind_MESSAGE_KIND_UNSPECIFIED {
		message.Kind = pb.MessageKind_MESSAGE_KIND_SMS
	}
	if message.Box != pb.MessageBox_MESSAGE_BOX_UNSPECIFIED && message.Delivery == pb.Delivery_DELIVERY_UNSPECIFIED {
		message.Delivery = android.Delivery(message.Box, message.RawStatus)
	}
	if message.DisplayAddress == "" && message.Address != "" {
		message.DisplayAddress = model.FormatPhoneNumber(message.Address)
	}
	return message
}

func decorateConversation(c *pb.Conversation) *pb.Conversation {
	if len(c.DisplayAddresses) != len(c.Addresses) {
		c.DisplayAddresses = make([]string, len(c.Addresses))
		for i, address := range c.Addresses {
			c.DisplayAddresses[i] = model.FormatPhoneNumber(address)
		}
	}
	if len(c.Addresses) > 1 {
		c.Group = true
	}
	if c.Snippet == "" && c.HasAttachment {
		c.Snippet = "Attachment"
	}
	return c
}

// Thumbnails go out with the rows a response or event carries, at most this much in
// all: clients keep gRPC's 4 MiB limit. Parts over it ask GetMessagePart.
const thumbnailBudget = 1 << 20

// hostMessages is a HostMessagesRequest with MMS rows when MMS is served.
func (s *Server) hostMessages(request *pb.HostMessagesRequest) *pb.HostMessagesRequest {
	if s.config.MMS != nil {
		request.IncludeMms = true
	}
	return request
}

// idHints are MMS rows said to have changed, newest last, as changes.hinted is for SMS.
type idHints struct {
	mu  sync.Mutex
	ids []int64
}

func (h *idHints) add(ids []int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		for i, seen := range h.ids {
			if seen == id {
				h.ids = append(h.ids[:i], h.ids[i+1:]...)
				break
			}
		}
		h.ids = append(h.ids, id)
	}
	if extra := len(h.ids) - maxHinted; extra > 0 {
		h.ids = append([]int64(nil), h.ids[extra:]...)
	}
}

func (h *idHints) list() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int64(nil), h.ids...)
}

// messagesChanged hints SMS and MMS rows and wakes the watchers.
func (s *Server) messagesChanged(sms, mmsIDs []int64) {
	s.mmsHints.add(mmsIDs)
	s.MessagesChanged(sms...)
}

// MMSChanged says SMS or MMS rows changed (the MMS service's downloads and sends).
func (s *Server) MMSChanged(sms, mmsIDs []int64) { s.messagesChanged(sms, mmsIDs) }

func messageLimit(limit int32) int {
	if limit <= 0 || limit > 500 {
		return 200
	}
	return int(limit)
}

// ListMessages: without thread_id, before_date_ms or all_boxes, the inbox as it
// always was; otherwise every box, through the app.
func (s *Server) ListMessages(ctx context.Context, request *pb.ListMessagesRequest) (*pb.ListMessagesResponse, error) {
	limit := messageLimit(request.Limit)
	if request.ThreadId == 0 && request.BeforeDateMs == 0 && !request.AllBoxes {
		messages, err := s.config.Source.Messages(ctx, limit)
		if err != nil {
			return nil, status.Error(codes.PermissionDenied, err.Error())
		}
		return &pb.ListMessagesResponse{Messages: messages}, nil
	}
	_, host, err := s.messaging()
	if err != nil {
		return nil, err
	}
	messages, err := host.Messages(ctx, s.hostMessages(&pb.HostMessagesRequest{
		Limit: int32(limit), ThreadId: request.ThreadId, BeforeDateMs: request.BeforeDateMs, AllBoxes: true,
		IncludeThumbnails: s.config.MMS != nil, ThumbnailBudget: thumbnailBudget,
	}))
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	for _, message := range messages {
		decorate(message)
	}
	return &pb.ListMessagesResponse{Messages: messages}, nil
}

// WatchMessages: without all_boxes, each new inbox SMS, as it always was. With it,
// ADDED and UPDATED events for every box, each with its conversation.
func (s *Server) WatchMessages(request *pb.WatchMessagesRequest, stream grpc.ServerStreamingServer[pb.WatchMessagesResponse]) error {
	if request.GetAllBoxes() {
		return s.watchAllBoxes(stream)
	}
	ctx := stream.Context()
	newest := int64(-1)
	ticker := time.NewTicker(messagesEvery)
	defer ticker.Stop()
	for {
		changed := s.changes.messagesChanged()
		messages, err := s.config.Source.Messages(ctx, 50)
		if err != nil {
			return status.Error(codes.PermissionDenied, err.Error())
		}
		if newest < 0 {
			newest = 0
			for _, message := range messages {
				newest = max(newest, message.Id)
			}
		} else {
			// Oldest first, so a client shows them in order.
			for i := len(messages) - 1; i >= 0; i-- {
				if messages[i].Id > newest {
					if err := stream.Send(&pb.WatchMessagesResponse{Message: messages[i]}); err != nil {
						return err
					}
					newest = messages[i].Id
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-changed:
			// The provider can lag the broadcast a little.
			if !sleep(ctx, settle) {
				return nil
			}
		}
	}
}

// messageKey: SMS and MMS ids are separate id spaces.
func messageKey(m *pb.SmsMessage) string {
	if m.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
		return "mms:" + itoa(m.Id)
	}
	return "sms:" + itoa(m.Id)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	negative := n < 0
	if negative {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// messageState is what an UPDATED event follows: where it is, delivery, read, and
// for MMS the download and the parts. thread and kind say what a DELETED event
// carries.
type messageState struct {
	box       pb.MessageBox
	rawStatus int32
	read      bool
	errorCode int32
	mmsStatus int32
	pending   bool
	download  pb.MmsDownload
	parts     int
	thread    int64
}

func stateOf(m *pb.SmsMessage) messageState {
	return messageState{
		box: m.Box, rawStatus: m.RawStatus, read: m.Read, errorCode: m.ErrorCode, mmsStatus: m.MmsStatus,
		pending: m.MmsPending, download: m.MmsDownload, parts: len(m.Parts), thread: m.ThreadId,
	}
}

// keyRow parses a message key back.
func keyRow(key string) (pb.MessageKind, int64) {
	kind, id, _ := strings.Cut(key, ":")
	var n int64
	for _, c := range id {
		n = n*10 + int64(c-'0')
	}
	if kind == "mms" {
		return pb.MessageKind_MESSAGE_KIND_MMS, n
	}
	return pb.MessageKind_MESSAGE_KIND_SMS, n
}

// window is one read: the rows by key, and the keys that were looked up by id
// (hinted) without being found.
type window struct {
	rows   map[string]*pb.SmsMessage
	newest map[string]bool
	gone   map[string]bool
}

// readWindow is the newest rows plus the hinted ones, by key, without thumbnails.
func (s *Server) readWindow(ctx context.Context, host MessageHost) (map[string]*pb.SmsMessage, error) {
	w, err := s.readWindowFull(ctx, host, nil)
	if err != nil {
		return nil, err
	}
	return w.rows, nil
}

// readWindowFull also looks up check (keys that left the newest window) by id, and
// says which of them and of the hinted ones are gone.
func (s *Server) readWindowFull(ctx context.Context, host MessageHost, check []string) (*window, error) {
	newest, err := host.Messages(ctx, s.hostMessages(&pb.HostMessagesRequest{Limit: watchWindow, AllBoxes: true}))
	if err != nil {
		return nil, err
	}
	w := &window{rows: map[string]*pb.SmsMessage{}, newest: map[string]bool{}, gone: map[string]bool{}}
	for _, m := range newest {
		key := messageKey(decorate(m))
		w.rows[key] = m
		w.newest[key] = true
	}
	smsIDs, mmsIDs := s.changes.hints(), s.mmsHints.list()
	if s.config.MMS == nil {
		mmsIDs = nil
	}
	for _, key := range check {
		kind, id := keyRow(key)
		if kind == pb.MessageKind_MESSAGE_KIND_MMS {
			mmsIDs = append(mmsIDs, id)
		} else {
			smsIDs = append(smsIDs, id)
		}
	}
	var asked []string
	for _, id := range smsIDs {
		asked = append(asked, "sms:"+itoa(id))
	}
	for _, id := range mmsIDs {
		asked = append(asked, "mms:"+itoa(id))
	}
	if len(asked) > 0 {
		request := s.hostMessages(&pb.HostMessagesRequest{Limit: int32(len(asked)), AllBoxes: true, Ids: smsIDs, MmsIds: mmsIDs})
		hinted, err := host.Messages(ctx, request)
		if err == nil {
			found := map[string]bool{}
			for _, m := range hinted {
				key := messageKey(decorate(m))
				w.rows[key] = m
				found[key] = true
			}
			for _, key := range asked {
				if !found[key] {
					w.gone[key] = true
				}
			}
		}
	}
	return w, nil
}

func (s *Server) watchAllBoxes(stream grpc.ServerStreamingServer[pb.WatchMessagesResponse]) error {
	_, host, err := s.messaging()
	if err != nil {
		return err
	}
	ctx := stream.Context()
	var seen map[string]messageState
	// inWindow are the keys of the last read's newest rows: one that leaves it was
	// usually pushed out by newer rows, and is looked up by id before it counts as gone.
	inWindow := map[string]bool{}
	ticker := time.NewTicker(messagesEvery)
	defer ticker.Stop()
	for {
		changed := s.changes.messagesChanged()
		var check []string
		if s.config.MMS != nil {
			for key := range inWindow {
				check = append(check, key)
			}
		}
		w, err := s.readWindowFull(ctx, host, nil)
		if err == nil && len(check) > 0 {
			left := check[:0]
			for _, key := range check {
				if !w.newest[key] {
					left = append(left, key)
				}
			}
			if len(left) > 0 {
				w, err = s.readWindowFull(ctx, host, left)
			}
		}
		if err != nil {
			return status.Error(codes.Unavailable, err.Error())
		}
		inWindow = w.newest
		if seen == nil {
			seen = map[string]messageState{}
			for key, m := range w.rows {
				seen[key] = stateOf(m)
			}
		} else if err := s.sendChanges(ctx, stream, host, w, seen); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-changed:
			if !sleep(ctx, settle) {
				return nil
			}
		}
	}
}

// sendChanges sends ADDED for new rows and UPDATED for changed ones, oldest first.
func (s *Server) sendChanges(ctx context.Context, stream grpc.ServerStreamingServer[pb.WatchMessagesResponse],
	host MessageHost, w *window, seen map[string]messageState) error {
	type event struct {
		message *pb.SmsMessage
		kind    pb.MessageEvent
	}
	rows := w.rows
	var events []event
	// Rows that are gone: only those a watcher knew (MMS builds only send DELETED).
	if s.config.MMS != nil {
		for key := range w.gone {
			was, known := seen[key]
			if !known {
				continue
			}
			kind, id := keyRow(key)
			events = append(events, event{&pb.SmsMessage{Id: id, Kind: kind, ThreadId: was.thread}, pb.MessageEvent_MESSAGE_EVENT_DELETED})
			delete(seen, key)
		}
	}
	for key, m := range rows {
		was, known := seen[key]
		now := stateOf(m)
		switch {
		case !known:
			events = append(events, event{m, pb.MessageEvent_MESSAGE_EVENT_ADDED})
		case was != now:
			events = append(events, event{m, pb.MessageEvent_MESSAGE_EVENT_UPDATED})
		}
		seen[key] = now
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].message.DateMs != events[j].message.DateMs {
			return events[i].message.DateMs < events[j].message.DateMs
		}
		return events[i].message.Id < events[j].message.Id
	})
	s.withThumbnails(ctx, host, func(yield func(*pb.SmsMessage) *pb.SmsMessage) {
		for i := range events {
			if events[i].kind != pb.MessageEvent_MESSAGE_EVENT_DELETED {
				events[i].message = yield(events[i].message)
			}
		}
	})
	conversations := map[int64]*pb.Conversation{}
	for _, e := range events {
		reply := &pb.WatchMessagesResponse{Message: e.message, Event: e.kind}
		if thread := e.message.ThreadId; thread != 0 {
			c, ok := conversations[thread]
			if !ok {
				if list, err := host.Conversations(ctx, &pb.HostConversationsRequest{Limit: 1, ThreadId: thread}); err == nil && len(list) > 0 {
					c = decorateConversation(list[0])
				}
				conversations[thread] = c
			}
			reply.Conversation = c
		}
		if err := stream.Send(reply); err != nil {
			return err
		}
	}
	// Keep the map from growing without end: forget what left the window.
	if len(seen) > 4*watchWindow+maxHinted {
		for key := range seen {
			if _, ok := rows[key]; !ok {
				delete(seen, key)
			}
		}
	}
	return nil
}

func (s *Server) ListConversations(ctx context.Context, request *pb.ListConversationsRequest) (*pb.ListConversationsResponse, error) {
	m, host, err := s.messaging()
	if err != nil {
		return nil, err
	}
	list, err := host.Conversations(ctx, &pb.HostConversationsRequest{Limit: int32(messageLimit(request.Limit)), ThreadId: request.ThreadId})
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	for _, c := range list {
		decorateConversation(c)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].DateMs > list[j].DateMs })
	return &pb.ListConversationsResponse{Conversations: list, State: m.State(ctx)}, nil
}

// withThumbnails reads MMS rows with images again with their thumbnails: each walks
// the rows, and yield replaces one.
func (s *Server) withThumbnails(ctx context.Context, host MessageHost, each func(yield func(*pb.SmsMessage) *pb.SmsMessage)) {
	if s.config.MMS == nil {
		return
	}
	var ids []int64
	each(func(m *pb.SmsMessage) *pb.SmsMessage {
		if m.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
			for _, p := range m.Parts {
				if strings.HasPrefix(strings.ToLower(p.ContentType), "image/") && len(p.Thumbnail) == 0 {
					ids = append(ids, m.Id)
					break
				}
			}
		}
		return m
	})
	if len(ids) == 0 {
		return
	}
	rows, err := host.Messages(ctx, &pb.HostMessagesRequest{
		Limit: int32(len(ids)), AllBoxes: true, IncludeMms: true, MmsIds: ids,
		IncludeThumbnails: true, ThumbnailBudget: thumbnailBudget,
	})
	if err != nil {
		return
	}
	byID := map[int64]*pb.SmsMessage{}
	for _, r := range rows {
		if r.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
			byID[r.Id] = r
		}
	}
	each(func(m *pb.SmsMessage) *pb.SmsMessage {
		if r, ok := byID[m.Id]; ok && m.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
			return decorate(r)
		}
		return m
	})
}

// wantsMMS says whether a send goes as MMS: attachments, a subject, several numbers,
// a retry, or text over 10 SMS parts while MMS is available.
func wantsMMS(request *pb.SendMessageRequest, state *pb.MessagingState) bool {
	return len(request.Attachments) > 0 || strings.TrimSpace(request.Subject) != "" || len(request.To) > 1 ||
		request.RetryId != 0 ||
		(state.GetMms().GetAvailable() && model.MeasureSMS(request.Body, state.SmsFormat).TooLong)
}

func (s *Server) SendMessage(ctx context.Context, request *pb.SendMessageRequest) (*pb.SendMessageResponse, error) {
	m, host, err := s.messaging()
	if err != nil {
		return nil, err
	}
	if s.config.MMS != nil {
		if state := m.State(ctx); wantsMMS(request, state) {
			return s.sendMMS(ctx, request, state)
		}
	}
	if len(request.To) != 1 {
		return nil, status.Error(codes.InvalidArgument, "Group messages need MMS, which this companion can't send")
	}
	number, err := model.NormalizeRecipient(request.To[0])
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if strings.TrimSpace(request.Body) == "" {
		return nil, status.Error(codes.InvalidArgument, "Write a message")
	}
	state := m.State(ctx)
	if model.MeasureSMS(request.Body, state.SmsFormat).TooLong {
		return nil, status.Errorf(codes.InvalidArgument, "The message is longer than %d texts", model.MaxSMSParts)
	}
	if !state.CanSend {
		detail := state.Detail
		if detail == "" {
			detail = "The SCR01 can't send SMS"
		}
		return nil, status.Error(codes.FailedPrecondition, detail)
	}

	ref := strings.TrimSpace(request.ClientRef)
	first, wait := s.sends.claim(ref)
	if wait != nil {
		select {
		case <-wait.done:
			if wait.err != nil {
				return nil, wait.err
			}
			return proto.Clone(wait.response).(*pb.SendMessageResponse), nil
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	response, err := s.send(ctx, host, number, request.Body)
	s.sends.finish(ref, first, response, err)
	return response, err
}

// sendMMS checks and sends an MMS, with the same client_ref dedupe and shared limit
// as SMS.
func (s *Server) sendMMS(ctx context.Context, request *pb.SendMessageRequest, state *pb.MessagingState) (*pb.SendMessageResponse, error) {
	service := s.config.MMS
	out := &outgoingMMS{subject: strings.TrimSpace(request.Subject), text: request.Body, retryID: request.RetryId}
	if request.RetryId == 0 {
		to, err := model.NormalizeRecipients(request.To)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		out.to = to
		if strings.TrimSpace(request.Body) == "" && len(request.Attachments) == 0 {
			return nil, status.Error(codes.InvalidArgument, "Write a message")
		}
	}
	if !state.GetMms().GetAvailable() {
		detail := state.GetMms().GetDetail()
		if detail == "" {
			detail = "MMS isn't available on the SCR01"
		}
		return nil, status.Error(codes.FailedPrecondition, detail)
	}
	attachments, uploaded, err := service.attachments(uploadScope(ctx), request.Attachments)
	if err != nil {
		return nil, err
	}
	// Uploads are single-use: the client uploads again for every attempt, so a failed
	// send must not keep its uploads holding the session's quota.
	defer service.uploads.remove(uploaded...)
	out.attachments = attachments

	ref := strings.TrimSpace(request.ClientRef)
	first, wait := s.sends.claim(ref)
	if wait != nil {
		select {
		case <-wait.done:
			if wait.err != nil {
				return nil, wait.err
			}
			return proto.Clone(wait.response).(*pb.SendMessageResponse), nil
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	var response *pb.SendMessageResponse
	if !s.sends.allow() {
		err = status.Error(codes.ResourceExhausted, "Too many messages: wait a minute")
	} else {
		var message *pb.SmsMessage
		message, err = service.Send(ctx, out)
		if err == nil {
			response = &pb.SendMessageResponse{Message: message, Parts: 1, Kind: pb.MessageKind_MESSAGE_KIND_MMS}
		}
	}
	s.sends.finish(ref, first, response, err)
	return response, err
}

// claim: for a new ref, the entry to finish (nil without a ref); for a known one,
// the first send to wait for.
func (r *sends) claim(ref string) (first, wait *sentRef) {
	if ref == "" {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for key, entry := range r.refs {
		if now.Sub(entry.at) > clientRefKeep {
			delete(r.refs, key)
		}
	}
	if entry, ok := r.refs[ref]; ok {
		return nil, entry
	}
	if r.refs == nil {
		r.refs = map[string]*sentRef{}
	}
	entry := &sentRef{at: now, done: make(chan struct{})}
	r.refs[ref] = entry
	return entry, nil
}

// finish records the first send's answer for the ref's repeats. A send that did
// not go out (rate limit, the app failed) is forgotten, so a retry tries again.
func (r *sends) finish(ref string, first *sentRef, response *pb.SendMessageResponse, err error) {
	if first == nil {
		return
	}
	if response != nil {
		first.response = proto.Clone(response).(*pb.SendMessageResponse)
	}
	first.err = err
	if code := status.Code(err); code == codes.ResourceExhausted || code == codes.Unavailable {
		r.mu.Lock()
		if r.refs[ref] == first {
			delete(r.refs, ref)
		}
		r.mu.Unlock()
	}
	close(first.done)
}

// allow counts a send against the limit.
func (r *sends) allow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	kept := r.at[:0]
	for _, at := range r.at {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	r.at = kept
	if len(r.at) >= sendsPerMinute {
		return false
	}
	r.at = append(r.at, now)
	return true
}

func (s *Server) send(ctx context.Context, host MessageHost, number, body string) (*pb.SendMessageResponse, error) {
	if !s.sends.allow() {
		return nil, status.Error(codes.ResourceExhausted, "Too many messages: wait a minute")
	}
	sent, err := host.SendSMS(ctx, number, body)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	response := &pb.SendMessageResponse{Parts: sent.Parts, Kind: pb.MessageKind_MESSAGE_KIND_SMS}
	if sent.Id != 0 {
		if rows, err := host.Messages(ctx, &pb.HostMessagesRequest{Limit: 1, AllBoxes: true, Ids: []int64{sent.Id}}); err == nil && len(rows) > 0 {
			response.Message = decorate(rows[0])
		}
	}
	if response.Message == nil {
		// Another app is the SMS app and writes the row itself: the watch brings it.
		response.Message = decorate(&pb.SmsMessage{
			Id: sent.Id, ThreadId: sent.ThreadId, Address: number, Body: body, DateMs: time.Now().UnixMilli(),
			Read: true, Box: pb.MessageBox_MESSAGE_BOX_OUTBOX, RawStatus: -1,
		})
	}
	s.MessagesChanged(sent.Id)
	return response, nil
}

func (s *Server) MarkRead(ctx context.Context, request *pb.MarkReadRequest) (*pb.MarkReadResponse, error) {
	m, host, err := s.messaging()
	if err != nil {
		return nil, err
	}
	if request.ThreadId == 0 && len(request.Ids) == 0 && len(request.MmsIds) == 0 {
		return nil, status.Error(codes.InvalidArgument, "no messages")
	}
	if m.State(ctx).Mode != pb.MessagingMode_MESSAGING_MODE_COMPANION {
		return nil, status.Error(codes.FailedPrecondition, "Only the SMS app can mark messages read")
	}
	updated := 0
	if request.ThreadId != 0 || len(request.Ids) > 0 {
		n, err := host.MarkRead(ctx, request.ThreadId, request.Ids)
		if err != nil {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		updated += n
	}
	if len(request.MmsIds) > 0 {
		if s.config.MMS == nil {
			return nil, status.Error(codes.FailedPrecondition, needsNewerCompanion)
		}
		n, err := s.config.MMS.cfg.Host.MarkReadMMS(ctx, request.MmsIds)
		if err != nil {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		updated += n
	}
	s.messagesChanged(request.Ids, request.MmsIds)
	return &pb.MarkReadResponse{Updated: int32(updated)}, nil
}

func (s *Server) GetMessaging(ctx context.Context, _ *pb.GetMessagingRequest) (*pb.MessagingResponse, error) {
	m, _, err := s.messaging()
	if err != nil {
		return nil, err
	}
	return &pb.MessagingResponse{State: m.State(ctx)}, nil
}

func (s *Server) SetMessaging(ctx context.Context, request *pb.SetMessagingRequest) (*pb.MessagingResponse, error) {
	m, _, err := s.messaging()
	if err != nil {
		return nil, err
	}
	state, err := m.Set(ctx, request.GetSettings())
	if err != nil {
		return nil, err
	}
	return &pb.MessagingResponse{State: state}, nil
}
