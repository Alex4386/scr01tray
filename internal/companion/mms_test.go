//go:build companion

package companion

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/mms"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// mmsApp adds the app's MMS side to smsApp: rows in content://mms, SmsManager calls.
type mmsApp struct {
	*smsApp
	config    *pb.HostMmsConfigResponse
	stores    []*pb.HostMmsStoreRequest
	sendCalls []*pb.HostMmsSendRequest
	downloads []*pb.HostMmsDownloadRequest
	updates   []*pb.HostMmsUpdateRequest
	deleted   []*pb.HostDeleteMessagesRequest
	parts     map[int64][]byte
	partOf    map[int64]int64
	locations map[int64]*pb.HostMmsFindResponse
	nextMMS   int64
	nextPart  int64
	sendErr   error
}

func newMMSApp() *mmsApp {
	return &mmsApp{
		smsApp: newSMSApp(), config: &pb.HostMmsConfigResponse{SubId: 1, MaxMessageSize: 300 << 10, MobileData: true},
		parts: map[int64][]byte{}, partOf: map[int64]int64{}, locations: map[int64]*pb.HostMmsFindResponse{},
		nextMMS: 500, nextPart: 900,
	}
}

func (a *mmsApp) MmsConfig(context.Context) (*pb.HostMmsConfigResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return proto.Clone(a.config).(*pb.HostMmsConfigResponse), nil
}

func (a *mmsApp) MmsStore(_ context.Context, request *pb.HostMmsStoreRequest) (*pb.HostMmsStoreResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stores = append(a.stores, request)
	a.nextMMS++
	row := &pb.SmsMessage{
		Id: a.nextMMS, Kind: pb.MessageKind_MESSAGE_KIND_MMS, Box: pb.MessageBox(request.Box), ThreadId: 5,
		MmsPending: request.MessageType == mms.TypeNotificationInd, Subject: request.Subject,
		Addresses: request.ThreadAddresses, DateMs: request.DateS * 1000, Read: request.Read,
		MmsExpiryMs: request.ExpiryS * 1000, MmsSize: request.Size, MmsStatus: request.RetrieveStatus,
	}
	for _, part := range request.Parts {
		if part.ContentType == mms.MediaSMIL {
			continue
		}
		a.nextPart++
		a.parts[a.nextPart] = append([]byte(part.Text), part.Data...)
		a.partOf[a.nextPart] = row.Id
		row.Parts = append(row.Parts, &pb.MmsPart{Id: a.nextPart, ContentType: part.ContentType, Name: part.Name,
			Size: int64(len(part.Data) + len(part.Text)), Text: part.Text})
	}
	a.rows = append(a.rows, row)
	a.locations[row.Id] = &pb.HostMmsFindResponse{
		Id: row.Id, MessageType: request.MessageType, ContentLocation: request.ContentLocation,
		TransactionId: request.TransactionId, ExpiryS: request.ExpiryS, Size: request.Size, SubId: request.SubId,
	}
	if request.ReplaceId != 0 {
		a.remove(request.ReplaceId)
	}
	return &pb.HostMmsStoreResponse{Id: row.Id, ThreadId: 5}, nil
}

// remove drops an MMS row. a is locked.
func (a *mmsApp) remove(id int64) bool {
	for i, r := range a.rows {
		if r.Kind == pb.MessageKind_MESSAGE_KIND_MMS && r.Id == id {
			a.rows = append(a.rows[:i], a.rows[i+1:]...)
			delete(a.locations, id)
			return true
		}
	}
	return false
}

func (a *mmsApp) mmsRow(id int64) *pb.SmsMessage {
	for _, r := range a.rows {
		if r.Kind == pb.MessageKind_MESSAGE_KIND_MMS && r.Id == id {
			return r
		}
	}
	return nil
}

func (a *mmsApp) MmsSend(_ context.Context, request *pb.HostMmsSendRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sendErr != nil {
		return a.sendErr
	}
	a.sendCalls = append(a.sendCalls, request)
	return nil
}

func (a *mmsApp) MmsDownload(_ context.Context, request *pb.HostMmsDownloadRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.downloads = append(a.downloads, request)
	return nil
}

func (a *mmsApp) MmsUpdate(_ context.Context, request *pb.HostMmsUpdateRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.updates = append(a.updates, request)
	row := a.mmsRow(request.Id)
	if row == nil {
		return errors.New("not found")
	}
	if request.Box != 0 {
		row.Box = pb.MessageBox(request.Box)
	}
	if request.Status != 0 {
		row.RawStatus = request.Status
	}
	if request.ClearStatus {
		row.RawStatus = 0
	}
	if request.ResponseStatus != 0 {
		row.MmsStatus = request.ResponseStatus
	}
	if request.RetrieveStatus != 0 {
		row.MmsStatus = request.RetrieveStatus
	}
	if request.ClearRetrieveStatus || request.ClearResponseStatus {
		row.MmsStatus = 0
	}
	return nil
}

func (a *mmsApp) MmsPartData(_ context.Context, request *pb.HostMmsPartDataRequest) (*pb.HostMmsPartDataResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	data, ok := a.parts[request.PartId]
	if !ok {
		return nil, errors.New("part not found")
	}
	if request.Thumbnail {
		return &pb.HostMmsPartDataResponse{Data: []byte("thumb"), MessageId: a.partOf[request.PartId]}, nil
	}
	end := min(int(request.Offset)+int(request.Length), len(data))
	return &pb.HostMmsPartDataResponse{
		Data: data[request.Offset:end], Total: int64(len(data)), ContentType: "image/jpeg", Name: "a.jpg",
		MessageId: a.partOf[request.PartId],
	}, nil
}

func (a *mmsApp) MmsFind(_ context.Context, request *pb.HostMmsFindRequest) (*pb.HostMmsFindResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, found := range a.locations {
		if (request.Id != 0 && request.Id == id) ||
			(request.Id == 0 && request.ContentLocation != "" && request.ContentLocation == found.ContentLocation) {
			return proto.Clone(found).(*pb.HostMmsFindResponse), nil
		}
	}
	return &pb.HostMmsFindResponse{}, nil
}

func (a *mmsApp) MarkReadMMS(_ context.Context, ids []int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.marked = append(a.marked, ids...)
	return len(ids), nil
}

func (a *mmsApp) DeleteMessages(_ context.Context, request *pb.HostDeleteMessagesRequest) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deleted = append(a.deleted, request)
	n := 0
	for _, id := range request.MmsIds {
		if a.remove(id) {
			n++
		}
	}
	return n, nil
}

func (a *mmsApp) ThreadID(context.Context, []string) (int64, error) { return 5, nil }

func (a *mmsApp) lastSend() *pb.HostMmsSendRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sendCalls) == 0 {
		return nil
	}
	return a.sendCalls[len(a.sendCalls)-1]
}

type mmsHarness struct {
	app     *mmsApp
	service *MMS
	server  *Server
	client  pb.CompanionServiceClient
	dir     string
	mu      sync.Mutex
	now     time.Time
}

func (h *mmsHarness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *mmsHarness) advance(d time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(d)
	h.mu.Unlock()
}

func startMMS(t *testing.T) *mmsHarness {
	t.Helper()
	h := &mmsHarness{app: newMMSApp(), dir: t.TempDir(), now: time.Now()}
	messaging := NewMessaging(MessagingConfig{
		Store: NewMessagingStore(h.dir), Host: h.app, Package: "companion",
		Root: func(context.Context) bool { return false },
	})
	h.service = NewMMS(MMSConfig{
		Host: h.app, Messages: h.app, Messaging: messaging, DataDir: h.dir, Now: h.clock,
		Changed: func(sms, ids []int64) {
			if h.server != nil {
				h.server.MMSChanged(sms, ids)
			}
		},
	})
	h.server = startServer(t, Config{Messages: h.app, Messaging: messaging, MMS: h.service})
	// Runs before the server stops and the data directory goes: Received's
	// answers and downloads write there.
	t.Cleanup(h.service.Stop)
	h.client = dial(t, h.server, "", adminPassword).Client
	return h
}

// retrieveConf is an m-retrieve-conf with a text and a JPEG.
func retrieveConf(t *testing.T) []byte {
	t.Helper()
	pdu, err := mms.ComposeSendReq(&mms.SendReq{TransactionID: "TR", To: []string{"01012345678"}, Text: "hello",
		Attachments: []mms.Attachment{{ContentType: mms.MediaJPEG, Name: "p.jpg", Data: []byte{1, 2, 3}}}})
	if err != nil {
		t.Fatal(err)
	}
	pdu[1] = mms.TypeRetrieveConf
	return pdu
}

func notification(location string) []byte {
	pdu := []byte{0x8C, 0x82, 0x98}
	pdu = append(pdu, "T1\x00"...)
	pdu = append(pdu, 0x89, 15, 0x80)
	pdu = append(pdu, "+821055556666\x00"...)
	pdu = append(pdu, 0x8E, 1, 0x80, 0x83)
	return append(append(pdu, location...), 0)
}

func sendConf(status byte, messageID string) []byte {
	pdu := []byte{0x8C, 0x81, 0x98, 'T', 0, 0x8D, 0x92, 0x92, status}
	if messageID != "" {
		pdu = append(append(append(pdu, 0x8B), messageID...), 0)
	}
	return pdu
}

func TestMMSReceiveAndDownload(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	location := "http://omammsc.uplus.co.kr:9084/m1"
	got, err := h.service.Received(ctx, &pb.HostMmsPushRequest{Pdu: notification(location), SubId: 1})
	if err != nil || got.Id == 0 || !got.QueuedDownload {
		t.Fatalf("%v %v", got, err)
	}
	// The same notification again: no second row.
	if again, err := h.service.Received(ctx, &pb.HostMmsPushRequest{Pdu: notification(location)}); err != nil || again.Id != 0 {
		t.Fatalf("repeat: %v %v", again, err)
	}
	waitFor(t, "download", func() bool { h.app.mu.Lock(); defer h.app.mu.Unlock(); return len(h.app.downloads) == 1 })
	download := h.app.downloads[0]
	if download.LocationUrl != location || download.RowId != got.Id {
		t.Fatalf("download: %v", download)
	}
	h.app.mu.Lock()
	downloading := h.app.mmsRow(got.Id).RawStatus
	h.app.mu.Unlock()
	if downloading != mms.StatusDownloading {
		t.Errorf("not marked downloading: %d", downloading)
	}
	// MmsService writes the PDU into our file, then the app hands over the result.
	if err := os.WriteFile(filepath.Join(h.dir, "mms", download.File), retrieveConf(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.service.Result(ctx, &pb.HostMmsResultRequest{File: download.File, RowId: got.Id, ResultCode: resultOK, Download: true}); err != nil {
		t.Fatal(err)
	}
	h.app.mu.Lock()
	inbox := h.app.stores[len(h.app.stores)-1]
	gone := h.app.mmsRow(got.Id) == nil
	h.app.mu.Unlock()
	if inbox.MessageType != mms.TypeRetrieveConf || inbox.ReplaceId != got.Id || inbox.ContentLocation != location || !gone {
		t.Fatalf("inbox: %v", inbox)
	}
	ack := h.app.lastSend()
	if ack == nil || ack.Purpose != pb.HostMmsSendRequest_PURPOSE_NOTIFY_RESP || ack.LocationUrl != "" {
		t.Fatalf("notifyresp: %v", ack)
	}
	data, _ := os.ReadFile(filepath.Join(h.dir, "mms", ack.File))
	if !bytes.Equal(data, mms.ComposeNotifyRespInd("T1", mms.StatusRetrieved)) {
		t.Errorf("notifyresp bytes: %x", data)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "mms", download.File)); !os.IsNotExist(err) {
		t.Error("downloaded PDU kept")
	}
	// The same result again (by file and by call) does nothing.
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: download.File, RowId: got.Id, ResultCode: 5, Download: true})
	h.app.mu.Lock()
	stores := len(h.app.stores)
	h.app.mu.Unlock()
	if stores != 2 {
		t.Errorf("processed twice: %d stores", stores)
	}

	// Thread listing shows the message decorated, with the text joined.
	list, err := h.client.ListMessages(ctx, &pb.ListMessagesRequest{AllBoxes: true})
	if err != nil {
		t.Fatal(err)
	}
	var row *pb.SmsMessage
	for _, m := range list.Messages {
		if m.Kind == pb.MessageKind_MESSAGE_KIND_MMS {
			row = m
		}
	}
	if row == nil || row.Body != "hello" || row.Delivery != pb.Delivery_DELIVERY_RECEIVED || len(row.Parts) != 2 {
		t.Fatalf("listed: %v", row)
	}
}

func TestMMSDownloadFailureAndManualRetry(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	if _, err := h.client.SetMessaging(ctx, &pb.SetMessagingRequest{Settings: &pb.MessagingSettings{MmsManualDownload: true}}); err != nil {
		t.Fatal(err)
	}
	got, err := h.service.Received(ctx, &pb.HostMmsPushRequest{Pdu: notification("http://omammsc.uplus.co.kr:9084/x")})
	if err != nil || got.QueuedDownload {
		t.Fatalf("manual: %v %v", got, err)
	}
	// Not downloaded now: the notification is still answered, X-Mms-Status Deferred.
	var deferred *pb.HostMmsSendRequest
	for deadline := time.Now().Add(2 * time.Second); deferred == nil && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		deferred = h.app.lastSend()
	}
	if deferred == nil || deferred.Purpose != pb.HostMmsSendRequest_PURPOSE_NOTIFY_RESP {
		t.Fatalf("deferred notifyresp: %v", deferred)
	}
	if data, err := os.ReadFile(filepath.Join(h.dir, "mms", deferred.File)); err != nil || !bytes.Equal(data, mms.ComposeNotifyRespInd("T1", mms.StatusDeferred)) {
		t.Fatalf("deferred pdu: %x %v", data, err)
	}
	reply, err := h.client.DownloadMessage(ctx, &pb.DownloadMessageRequest{Id: got.Id})
	if err != nil || reply.Message.MmsDownload != pb.MmsDownload_MMS_DOWNLOAD_DOWNLOADING {
		t.Fatalf("download: %v %v", reply, err)
	}
	file := h.app.downloads[0].File
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: file, RowId: got.Id, ResultCode: 4, HttpStatus: 500, Download: true})
	row, _ := h.service.row(ctx, got.Id)
	if row.MmsDownload != pb.MmsDownload_MMS_DOWNLOAD_FAILED {
		t.Fatalf("failed: %v", row)
	}
	// Retry: success sends m-acknowledge-ind (manual download).
	if _, err := h.client.DownloadMessage(ctx, &pb.DownloadMessageRequest{Id: got.Id}); err != nil {
		t.Fatal(err)
	}
	file = h.app.downloads[1].File
	_ = os.WriteFile(filepath.Join(h.dir, "mms", file), retrieveConf(t), 0o600)
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: file, RowId: got.Id, ResultCode: resultOK, Download: true})
	if ack := h.app.lastSend(); ack == nil || ack.Purpose != pb.HostMmsSendRequest_PURPOSE_ACKNOWLEDGE {
		t.Fatalf("acknowledge: %v", ack)
	}
}

func TestMMSExpiredNotDownloaded(t *testing.T) {
	h := startMMS(t)
	pdu := notification("http://omammsc.uplus.co.kr:9084/x")
	// Absolute expiry in 1970.
	pdu = append(pdu, 0x88, 3, 0x80, 1, 1)
	got, err := h.service.Received(t.Context(), &pb.HostMmsPushRequest{Pdu: pdu})
	if err != nil || got.QueuedDownload {
		t.Fatalf("%v %v", got, err)
	}
	row, _ := h.service.row(t.Context(), got.Id)
	if row.MmsDownload != pb.MmsDownload_MMS_DOWNLOAD_EXPIRED {
		t.Errorf("%v", row.MmsDownload)
	}
	if _, err := h.client.DownloadMessage(t.Context(), &pb.DownloadMessageRequest{Id: got.Id}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("download expired: %v", err)
	}
}

func TestMMSSend(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{
		To: []string{"010-1111-2222", "01033334444"}, Body: "group hi", ClientRef: "m1",
		Attachments: []*pb.Attachment{{ContentType: "image/jpeg", Name: "a.jpg", Data: []byte{0xFF, 0xD8, 0xFF, 0xD9}}},
	})
	if err != nil || reply.Kind != pb.MessageKind_MESSAGE_KIND_MMS || reply.Message.Delivery != pb.Delivery_DELIVERY_SENDING || !reply.Message.Group {
		t.Fatalf("%v %v", reply, err)
	}
	send := h.app.lastSend()
	if send.Purpose != pb.HostMmsSendRequest_PURPOSE_SEND_REQ || send.RowId != reply.Message.Id || send.SubId != 1 {
		t.Fatalf("send: %v", send)
	}
	pdu, _ := os.ReadFile(filepath.Join(h.dir, "mms", send.File))
	pdu[1] = mms.TypeRetrieveConf
	decoded, err := mms.DecodeRetrieveConf(pdu)
	if err != nil || len(decoded.To) != 2 || len(decoded.Parts) != 3 {
		t.Fatalf("pdu: %v %v", decoded, err)
	}
	// Same client_ref: the first answer.
	again, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222", "01033334444"}, Body: "group hi", ClientRef: "m1"})
	if err != nil || again.Message.Id != reply.Message.Id || len(h.app.sendCalls) != 1 {
		t.Fatalf("dedupe: %v %v", again, err)
	}
	// The MMSC took it.
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: send.File, RowId: send.RowId, ResultCode: resultOK,
		Purpose: pb.HostMmsSendRequest_PURPOSE_SEND_REQ, Data: sendConf(0x80, "MID")})
	row, _ := h.service.row(ctx, send.RowId)
	if row.Delivery != pb.Delivery_DELIVERY_SENT {
		t.Fatalf("sent: %v", row)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "mms", send.File)); !os.IsNotExist(err) {
		t.Error("PDU kept after the result")
	}
}

func TestMMSSendDeniedAndRetry(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"}, Body: "x", Subject: "s"})
	if err != nil {
		t.Fatal(err)
	}
	id := reply.Message.Id
	// Retry refused while sending.
	if _, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{RetryId: id}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("retry while sending: %v", err)
	}
	send := h.app.lastSend()
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: send.File, RowId: id, ResultCode: resultOK,
		Purpose: pb.HostMmsSendRequest_PURPOSE_SEND_REQ, Data: sendConf(0x82, "")})
	row, _ := h.service.row(ctx, id)
	if row.Delivery != pb.Delivery_DELIVERY_FAILED || row.MmsStatus != 0x82 {
		t.Fatalf("denied: %v", row)
	}
	state, _ := h.client.GetMessaging(ctx, &pb.GetMessagingRequest{})
	if state.State.Mms.Detail != "MMS isn't available on this line" {
		t.Errorf("detail: %q", state.State.Mms.Detail)
	}
	retried, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{RetryId: id})
	if err != nil || retried.Message.Id != id || retried.Message.Delivery != pb.Delivery_DELIVERY_SENDING {
		t.Fatalf("retry: %v %v", retried, err)
	}
	if n := len(h.app.sendCalls); n != 2 {
		t.Errorf("sends: %d", n)
	}
}

func TestMMSSendTimeout(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	id := reply.Message.Id
	h.advance(11 * time.Minute)
	h.service.scan(ctx)
	if row, _ := h.service.row(ctx, id); row.Delivery != pb.Delivery_DELIVERY_SENDING {
		t.Fatalf("at 11 min: %v", row.Delivery)
	}
	if state, _ := h.client.GetMessaging(ctx, &pb.GetMessagingRequest{}); state.State.Mms.Detail != "Waiting for the MMS network" {
		t.Errorf("waiting detail: %q", state.State.Mms.Detail)
	}
	h.advance(25 * time.Minute)
	h.service.scan(ctx)
	if row, _ := h.service.row(ctx, id); row.Delivery != pb.Delivery_DELIVERY_FAILED {
		t.Fatalf("at 36 min: %v", row.Delivery)
	}
	// A late OK still counts.
	send := h.app.lastSend()
	_ = h.service.Result(ctx, &pb.HostMmsResultRequest{File: send.File, RowId: id, ResultCode: resultOK,
		Purpose: pb.HostMmsSendRequest_PURPOSE_SEND_REQ, Data: sendConf(0x80, "M")})
	if row, _ := h.service.row(ctx, id); row.Delivery != pb.Delivery_DELIVERY_SENT {
		t.Fatalf("late result: %v", row.Delivery)
	}
}

func TestMMSResultFileAtScan(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	send := h.app.lastSend()
	result, _ := proto.Marshal(&pb.HostMmsResultRequest{File: send.File, RowId: reply.Message.Id, ResultCode: resultOK,
		Purpose: pb.HostMmsSendRequest_PURPOSE_SEND_REQ, Data: sendConf(0x80, "M")})
	resultFile := filepath.Join(h.dir, "mms", strings.TrimSuffix(send.File, ".pdu")+".result")
	_ = os.WriteFile(resultFile, result, 0o600)
	h.service.scan(ctx)
	if row, _ := h.service.row(ctx, reply.Message.Id); row.Delivery != pb.Delivery_DELIVERY_SENT {
		t.Fatalf("%v", row.Delivery)
	}
	if _, err := os.Stat(resultFile); !os.IsNotExist(err) {
		t.Error("result file kept")
	}
	if err := h.service.Result(ctx, &pb.HostMmsResultRequest{File: "../x.pdu"}); err == nil {
		t.Error("a foreign file name was accepted")
	}
}

func TestMMSSendChecks(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	big := make([]byte, 310<<10)
	for name, c := range map[string]struct {
		request *pb.SendMessageRequest
		code    codes.Code
	}{
		"too large":  {&pb.SendMessageRequest{To: []string{"01011112222"}, Attachments: []*pb.Attachment{{ContentType: "image/jpeg", Data: big}}}, codes.InvalidArgument},
		"type":       {&pb.SendMessageRequest{To: []string{"01011112222"}, Attachments: []*pb.Attachment{{ContentType: "application/pdf", Data: []byte{1}}}}, codes.InvalidArgument},
		"empty":      {&pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}}, codes.InvalidArgument},
		"no upload":  {&pb.SendMessageRequest{To: []string{"01011112222"}, Attachments: []*pb.Attachment{{ContentType: "image/jpeg", UploadId: "nope"}}}, codes.FailedPrecondition},
		"bad number": {&pb.SendMessageRequest{To: []string{"01011112222", "abc"}, Body: "x"}, codes.InvalidArgument},
		"retry gone": {&pb.SendMessageRequest{RetryId: 9999}, codes.NotFound},
		"six images": {&pb.SendMessageRequest{To: []string{"01011112222"}, Attachments: sixImages()}, codes.InvalidArgument},
	} {
		if _, err := h.client.SendMessage(ctx, c.request); status.Code(err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Without the role: no MMS.
	h.app.set(func(a *smsApp) { a.state.RoleHeld = false; a.state.DefaultPackage = "other" })
	if _, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}, Body: "x"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("no role: %v", err)
	}
}

func sixImages() []*pb.Attachment {
	var out []*pb.Attachment
	for i := 0; i < 6; i++ {
		out = append(out, &pb.Attachment{ContentType: "image/png", Data: []byte{1}})
	}
	return out
}

func TestMMSRateLimit(t *testing.T) {
	h := startMMS(t)
	var err error
	sent := 0
	for i := 0; i <= mmsPerMinute && err == nil; i++ {
		_, err = h.client.SendMessage(t.Context(), &pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}, Body: "x"})
		if err == nil {
			sent++
		}
	}
	if status.Code(err) != codes.ResourceExhausted || sent != mmsPerMinute {
		t.Fatalf("%v after %d", err, sent)
	}
}

func uploadForTest(t *testing.T, client pb.CompanionServiceClient, data []byte, size int64, sum []byte) (*pb.UploadAttachmentResponse, error) {
	t.Helper()
	stream, err := client.UploadAttachment(t.Context())
	if err != nil {
		return nil, err
	}
	_ = stream.Send(&pb.UploadAttachmentRequest{Part: &pb.UploadAttachmentRequest_Info{Info: &pb.AttachmentInfo{
		ContentType: "image/jpeg", Name: "big.jpg", Size: size, Sha256: sum}}})
	for i := 0; i < len(data); i += 1000 {
		_ = stream.Send(&pb.UploadAttachmentRequest{Part: &pb.UploadAttachmentRequest_Data{Data: data[i:min(i+1000, len(data))]}})
	}
	return stream.CloseAndRecv()
}

func TestUploadAttachment(t *testing.T) {
	h := startMMS(t)
	data := bytes.Repeat([]byte{7}, 5000)
	sum := sha256.Sum256(data)
	reply, err := uploadForTest(t, h.client, data, int64(len(data)), sum[:])
	if err != nil || reply.UploadId == "" {
		t.Fatalf("%v %v", reply, err)
	}
	if _, err := uploadForTest(t, h.client, data, int64(len(data)), make([]byte, 32)); status.Code(err) != codes.DataLoss {
		t.Errorf("bad sum: %v", err)
	}
	if _, err := uploadForTest(t, h.client, data, 10, nil); status.Code(err) != codes.InvalidArgument {
		t.Errorf("more than said: %v", err)
	}
	if _, err := uploadForTest(t, h.client, nil, 3<<20, nil); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("too large: %v", err)
	}
	// Another session can't use it.
	other := dial(t, h.server, "", adminPassword).Client
	_, err = other.SendMessage(t.Context(), &pb.SendMessageRequest{To: []string{"01011112222"},
		Attachments: []*pb.Attachment{{UploadId: reply.UploadId}}})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("other session: %v", err)
	}
	sent, err := h.client.SendMessage(t.Context(), &pb.SendMessageRequest{To: []string{"01011112222"},
		Attachments: []*pb.Attachment{{UploadId: reply.UploadId}}})
	if err != nil || sent.Kind != pb.MessageKind_MESSAGE_KIND_MMS {
		t.Fatalf("send with upload: %v %v", sent, err)
	}
	// Used once.
	h.service.uploads.mu.Lock()
	kept := len(h.service.uploads.items)
	h.service.uploads.mu.Unlock()
	if kept != 0 {
		t.Error("upload kept")
	}
	// A failed send frees its uploads too: the client uploads again to retry.
	again, err := uploadForTest(t, h.client, data, int64(len(data)), sum[:])
	if err != nil {
		t.Fatal(err)
	}
	h.app.mu.Lock()
	h.app.sendErr = errors.New("no network")
	h.app.mu.Unlock()
	if _, err := h.client.SendMessage(t.Context(), &pb.SendMessageRequest{To: []string{"01011112222"},
		Attachments: []*pb.Attachment{{UploadId: again.UploadId}}}); err == nil {
		t.Fatal("send should fail")
	}
	h.service.uploads.mu.Lock()
	kept = len(h.service.uploads.items)
	h.service.uploads.mu.Unlock()
	if kept != 0 {
		t.Error("upload kept after a failed send")
	}
	// Ten per session.
	u := newUploads(t.TempDir())
	for i := 0; i < uploadMaxPerSession; i++ {
		if _, _, err := u.add("s", "image/png", "a", []byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := u.add("s", "image/png", "a", []byte{1}); !errors.Is(err, errUploadsFull) {
		t.Errorf("eleventh: %v", err)
	}
	if _, _, err := u.add("t", "image/png", "a", []byte{1}); err != nil {
		t.Errorf("other session: %v", err)
	}
	// Expiry.
	start := time.Now()
	u.now = func() time.Time { return start.Add(uploadKeep + time.Minute) }
	if _, _, err := u.add("s", "image/png", "a", []byte{1}); err != nil {
		t.Errorf("after expiry: %v", err)
	}
}

func TestGetMessagePart(t *testing.T) {
	h := startMMS(t)
	ctx := t.Context()
	data := bytes.Repeat([]byte("abcdefgh"), 70000) // 560,000 bytes: three chunks
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222"},
		Attachments: []*pb.Attachment{{ContentType: "image/jpeg", Data: data[:200000]}}})
	if err != nil {
		t.Fatal(err)
	}
	var part *pb.MmsPart
	for _, p := range reply.Message.Parts {
		if p.ContentType == "image/jpeg" {
			part = p
		}
	}
	h.app.mu.Lock()
	h.app.parts[part.Id] = data
	h.app.mu.Unlock()
	stream, err := h.client.GetMessagePart(ctx, &pb.GetMessagePartRequest{MessageId: reply.Message.Id, PartId: part.Id})
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	chunks := 0
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if chunk.Offset != int64(len(got)) || chunk.Total != int64(len(data)) {
			t.Fatalf("chunk at %d: %d of %d", len(got), chunk.Offset, chunk.Total)
		}
		got = append(got, chunk.Data...)
		chunks++
	}
	if !bytes.Equal(got, data) || chunks != 3 {
		t.Errorf("%d bytes in %d chunks", len(got), chunks)
	}
	// Another message's id: not found.
	stream, _ = h.client.GetMessagePart(ctx, &pb.GetMessagePartRequest{MessageId: reply.Message.Id + 1, PartId: part.Id})
	if _, err := stream.Recv(); status.Code(err) != codes.NotFound {
		t.Errorf("wrong message: %v", err)
	}
	stream, _ = h.client.GetMessagePart(ctx, &pb.GetMessagePartRequest{MessageId: reply.Message.Id, PartId: part.Id, Thumbnail: true})
	if chunk, err := stream.Recv(); err != nil || string(chunk.Data) != "thumb" {
		t.Errorf("thumbnail: %v %v", chunk, err)
	}
}

func TestDeleteMessagesAndDeletedEvents(t *testing.T) {
	h := startMMS(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reply, err := h.client.SendMessage(ctx, &pb.SendMessageRequest{To: []string{"01011112222", "01022223333"}, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	reads := h.app.reads()
	stream, err := h.client.WatchMessages(ctx, &pb.WatchMessagesRequest{AllBoxes: true})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan *pb.WatchMessagesResponse, 8)
	go func() {
		for {
			r, err := stream.Recv()
			if err != nil {
				close(events)
				return
			}
			events <- r
		}
	}()
	watchSynced(t, h.server, h.app.smsApp, reads)
	if _, err := h.client.DeleteMessages(ctx, &pb.DeleteMessagesRequest{Keys: []string{"bad"}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad key: %v", err)
	}
	deleted, err := h.client.DeleteMessages(ctx, &pb.DeleteMessagesRequest{Keys: []string{"mms:" + itoa(reply.Message.Id)}})
	if err != nil || deleted.Deleted != 1 {
		t.Fatalf("%v %v", deleted, err)
	}
	select {
	case e := <-events:
		if e.Event != pb.MessageEvent_MESSAGE_EVENT_DELETED || e.Message.Id != reply.Message.Id || e.Message.Kind != pb.MessageKind_MESSAGE_KIND_MMS {
			t.Fatalf("event: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no DELETED event")
	}
	h.app.set(func(a *smsApp) { a.state.RoleHeld = false; a.state.DefaultPackage = "other" })
	if _, err := h.client.DeleteMessages(ctx, &pb.DeleteMessagesRequest{ThreadId: 5}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("without the role: %v", err)
	}
}

func TestWindowPushOutIsNotDeleted(t *testing.T) {
	h := startMMS(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.app.set(func(a *smsApp) {
		for i := 1; i <= watchWindow; i++ {
			a.rows = append(a.rows, &pb.SmsMessage{Id: int64(i), ThreadId: 1, Box: pb.MessageBox_MESSAGE_BOX_INBOX, DateMs: int64(i)})
		}
	})
	reads := h.app.reads()
	stream, err := h.client.WatchMessages(ctx, &pb.WatchMessagesRequest{AllBoxes: true})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan *pb.WatchMessagesResponse, 8)
	go func() {
		for {
			r, err := stream.Recv()
			if err != nil {
				close(events)
				return
			}
			events <- r
		}
	}()
	watchSynced(t, h.server, h.app.smsApp, reads)
	// One newer row pushes row 1 out of the newest 100; the fake returns every row, so
	// limit it by hand: drop row 1 from what "newest" means by making the fake honour
	// the limit.
	h.app.set(func(a *smsApp) {
		a.limit = true
		a.rows = append(a.rows, &pb.SmsMessage{Id: 1000, ThreadId: 1, Box: pb.MessageBox_MESSAGE_BOX_INBOX, DateMs: 1000})
	})
	h.server.MessagesChanged(1000)
	select {
	case e := <-events:
		if e.Event != pb.MessageEvent_MESSAGE_EVENT_ADDED || e.Message.Id != 1000 {
			t.Fatalf("event: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ADDED event")
	}
	select {
	case e := <-events:
		t.Fatalf("unexpected: %v", e)
	case <-time.After(500 * time.Millisecond):
	}
}

func TestMarkReadMMS(t *testing.T) {
	h := startMMS(t)
	reply, err := h.client.MarkRead(t.Context(), &pb.MarkReadRequest{MmsIds: []int64{3, 4}, Ids: []int64{1}})
	if err != nil || reply.Updated != 3 {
		t.Fatalf("%v %v", reply, err)
	}
	caps, _ := h.client.GetCapabilities(t.Context(), &pb.GetCapabilitiesRequest{})
	if !caps.Capabilities.Mms {
		t.Error("capabilities without mms")
	}
}
