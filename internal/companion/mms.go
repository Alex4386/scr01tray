//go:build companion

package companion

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/mms"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// MMSHost is the app's MMS side: Telephony's content://mms and SmsManager's MMS calls,
// which only the default SMS app can use.
type MMSHost interface {
	MmsConfig(ctx context.Context) (*pb.HostMmsConfigResponse, error)
	MmsStore(ctx context.Context, request *pb.HostMmsStoreRequest) (*pb.HostMmsStoreResponse, error)
	MmsSend(ctx context.Context, request *pb.HostMmsSendRequest) error
	MmsDownload(ctx context.Context, request *pb.HostMmsDownloadRequest) error
	MmsUpdate(ctx context.Context, request *pb.HostMmsUpdateRequest) error
	MmsPartData(ctx context.Context, request *pb.HostMmsPartDataRequest) (*pb.HostMmsPartDataResponse, error)
	MmsFind(ctx context.Context, request *pb.HostMmsFindRequest) (*pb.HostMmsFindResponse, error)
	MarkReadMMS(ctx context.Context, ids []int64) (int, error)
	DeleteMessages(ctx context.Context, request *pb.HostDeleteMessagesRequest) (int, error)
	ThreadID(ctx context.Context, addresses []string) (int64, error)
}

// MMS timings; variables so tests can shorten them.
var (
	// MmsService waits up to 30 min for the MMS network, then tries HTTP 3 times: a
	// send or download without a result is failed only after this.
	mmsResultTimeout = 35 * time.Minute
	// After this a send without a result shows "Waiting for the MMS network".
	mmsWaitingAfter = 10 * time.Minute
	// How often the service looks for results, timeouts and untried notifications.
	mmsScanEvery = 10 * time.Minute
	// PDU files no operation points to go after this.
	mmsFileKeep  = time.Hour
	mmsPerMinute = 5
)

// resultOK is Activity.RESULT_OK.
const resultOK = -1

// Part sizes: chunks to clients, and the most one part may be.
const (
	partChunk    = 256 << 10
	maxPartBytes = 8 << 20
)

// MMSConfig is what the MMS service needs.
type MMSConfig struct {
	Host      MMSHost
	Messages  MessageHost
	Messaging *Messaging
	// DataDir is the app's files directory: PDUs go in DataDir/mms, where the app's
	// provider serves them to MmsService.
	DataDir string
	// Changed says rows changed (SMS ids, MMS ids): the watchers read them again.
	Changed func(sms, mms []int64)
	Now     func() time.Time
}

// MMS receives and sends MMS as the default SMS app. One per process: it outlives
// servers, like Messaging. PDUs are parsed and built here; the app only stores rows
// and calls SmsManager.
type MMS struct {
	cfg     MMSConfig
	dir     string
	uploads *uploads

	mu       sync.Mutex
	config   *pb.HostMmsConfigResponse
	configAt time.Time
	// detail is the last send's problem worth showing (service denied).
	detail     string
	processing map[string]bool
	// done are result files processed lately (a result comes by call and by file).
	done  map[string]time.Time
	sends []time.Time

	stop     chan struct{}
	stopOnce sync.Once
	wake     chan struct{}
	// work are Received's answers and downloads, which write under DataDir.
	work sync.WaitGroup
}

// NewMMS makes the MMS service; Start runs its background scan.
func NewMMS(cfg MMSConfig) *MMS {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Changed == nil {
		cfg.Changed = func(_, _ []int64) {}
	}
	m := &MMS{cfg: cfg, processing: map[string]bool{}, done: map[string]time.Time{},
		stop: make(chan struct{}), wake: make(chan struct{}, 1)}
	if cfg.DataDir != "" {
		m.dir = filepath.Join(cfg.DataDir, "mms")
		_ = os.MkdirAll(m.dir, 0o700)
		m.uploads = newUploads(filepath.Join(m.dir, "up"))
	} else {
		m.uploads = newUploads("")
	}
	if cfg.Messaging != nil {
		cfg.Messaging.setMMS(m)
	}
	return m
}

// Start scans now (results left by a dead process, untried notifications) and every
// 10 minutes after.
func (m *MMS) Start() {
	go func() {
		ticker := time.NewTicker(mmsScanEvery)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			m.scan(ctx)
			cancel()
			select {
			case <-m.stop:
				return
			case <-ticker.C:
			case <-m.wake:
			}
		}
	}()
}

// Stop ends the background scan and waits for Received's answers and downloads.
func (m *MMS) Stop() {
	m.stopOnce.Do(func() { close(m.stop) })
	m.work.Wait()
}

// Wake runs a scan soon (the role changed, or a result file was written).
func (m *MMS) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *MMS) now() time.Time { return m.cfg.Now() }

func (m *MMS) changed(sms, ids []int64) { m.cfg.Changed(sms, ids) }

// mmsConfig is the carrier's MMS config and our numbers, read at most every 5 minutes.
func (m *MMS) mmsConfig(ctx context.Context) *pb.HostMmsConfigResponse {
	m.mu.Lock()
	if m.config != nil && m.now().Sub(m.configAt) < 5*time.Minute {
		c := m.config
		m.mu.Unlock()
		return c
	}
	m.mu.Unlock()
	c, err := m.cfg.Host.MmsConfig(ctx)
	if err != nil || c == nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.config != nil {
			return m.config
		}
		return &pb.HostMmsConfigResponse{}
	}
	m.mu.Lock()
	m.config, m.configAt = c, m.now()
	m.mu.Unlock()
	return c
}

func (m *MMS) settings() *pb.MessagingSettings {
	if m.cfg.Messaging == nil {
		return &pb.MessagingSettings{}
	}
	return m.cfg.Messaging.cfg.Store.Get()
}

// roleHeld: only the default SMS app may write content://mms and use MmsService.
func (m *MMS) roleHeld(ctx context.Context) bool {
	if m.cfg.Messaging == nil {
		return false
	}
	state, err := m.cfg.Messaging.hostState(ctx)
	return err == nil && messagingMode(state, m.cfg.Messaging.cfg.Package) == pb.MessagingMode_MESSAGING_MODE_COMPANION
}

// State is MMS for MessagingState: available with the role and SEND_SMS, the limits,
// and why not.
func (m *MMS) State(ctx context.Context, base *pb.MessagingState) *pb.MmsState {
	state := &pb.MmsState{}
	config := m.mmsConfig(ctx)
	mms.LimitsFromConfig(config).Fill(state)
	state.Available = base.GetMode() == pb.MessagingMode_MESSAGING_MODE_COMPANION && base.GetCanSend()
	m.mu.Lock()
	detail := m.detail
	m.mu.Unlock()
	switch {
	case !state.Available:
		state.Detail = "MMS needs the companion as the SMS app (Enable SMS)"
	case !config.GetMobileData():
		state.Detail = "Mobile data is off on the SCR01: MMS needs it"
	case detail != "":
		state.Detail = detail
	case m.waiting():
		state.Detail = "Waiting for the MMS network"
	}
	return state
}

// mmsOp is what a PDU file is for, kept next to it as <uuid>.op: results and timeouts
// are handled after a restart too.
type mmsOp struct {
	Kind     string `json:"kind"` // send, download, ack
	Row      int64  `json:"row,omitempty"`
	Location string `json:"location,omitempty"`
	TrID     string `json:"tr,omitempty"`
	Manual   bool   `json:"manual,omitempty"`
	SubID    int32  `json:"sub,omitempty"`
	Started  int64  `json:"started"`
}

var pduName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.pdu$`)

func newPDUName() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0F | 0x40
	b[8] = b[8]&0x3F | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:] + ".pdu"
}

func (m *MMS) path(name string) string { return filepath.Join(m.dir, name) }

func stem(name string) string { return strings.TrimSuffix(name, ".pdu") }

// writeOp writes a PDU (or an empty file for a download) and its op.
func (m *MMS) writeOp(pdu []byte, op mmsOp) (string, error) {
	if m.dir == "" {
		return "", errors.New("no data directory")
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", err
	}
	name := newPDUName()
	op.Started = m.now().UnixMilli()
	data, _ := json.Marshal(op)
	if err := writeFileAtomic(m.path(stem(name)+".op"), data); err != nil {
		return "", err
	}
	if err := os.WriteFile(m.path(name), pdu, 0o600); err != nil {
		_ = os.Remove(m.path(stem(name) + ".op"))
		return "", err
	}
	return name, nil
}

func (m *MMS) readOp(name string) *mmsOp {
	data, err := os.ReadFile(m.path(stem(name) + ".op"))
	if err != nil {
		return nil
	}
	op := &mmsOp{}
	if json.Unmarshal(data, op) != nil {
		return nil
	}
	return op
}

// forget removes a PDU's files.
func (m *MMS) forget(name string) {
	for _, suffix := range []string{".pdu", ".op", ".result"} {
		_ = os.Remove(m.path(stem(name) + suffix))
	}
}

// ops lists the operations waiting for a result.
func (m *MMS) ops() map[string]*mmsOp {
	out := map[string]*mmsOp{}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".op"); ok {
			if op := m.readOp(name + ".pdu"); op != nil {
				out[name+".pdu"] = op
			}
		}
	}
	return out
}

// waiting: a send has had no result for 10 minutes (MmsService waits for the network).
func (m *MMS) waiting() bool {
	if m.dir == "" {
		return false
	}
	for _, op := range m.ops() {
		if op.Kind == "send" && m.now().Sub(time.UnixMilli(op.Started)) > mmsWaitingAfter {
			return true
		}
	}
	return false
}

// userAgent is what goes to the MMSC instead of Android's, when set.
func (m *MMS) userAgent() (string, string) {
	s := m.settings()
	return strings.TrimSpace(s.GetMmsUserAgent()), strings.TrimSpace(s.GetMmsUaprofUrl())
}

// allowedLocation says whether a notification's content location can be downloaded:
// http or https. A host other than LG U+'s MMSC is logged (never the URL) and still
// downloaded until the device tests show which hosts LG U+ uses.
func allowedLocation(location string) bool {
	u, err := url.Parse(location)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if mmsc, err := url.Parse(mms.LGUPlusMMSC); err == nil && !strings.EqualFold(u.Hostname(), mmsc.Hostname()) {
		log.Printf("mms: content location on another host")
	}
	return true
}

// Received handles a WAP push: the notification row, then the download when automatic.
func (m *MMS) Received(ctx context.Context, request *pb.HostMmsPushRequest) (*pb.HostMmsReceivedResponse, error) {
	n, err := mms.DecodeNotificationInd(request.GetPdu())
	if err != nil {
		return nil, err
	}
	find := &pb.HostMmsFindRequest{ContentLocation: n.ContentLocation}
	if n.ContentLocation == "" {
		find = &pb.HostMmsFindRequest{TransactionId: n.TransactionId}
	}
	if found, err := m.cfg.Host.MmsFind(ctx, find); err == nil && found.GetId() != 0 {
		log.Printf("mms: repeated notification")
		return &pb.HostMmsReceivedResponse{}, nil
	}
	stored, err := m.cfg.Host.MmsStore(ctx, mms.NotificationPlan(n, n.TransactionId, request.SubId, m.now()))
	if err != nil {
		return nil, err
	}
	m.changed(nil, []int64{stored.Id})
	response := &pb.HostMmsReceivedResponse{Id: stored.Id}
	if !m.autoDownload(ctx, n.ExpiryMs, n.Size, n.ContentLocation) {
		// Not retrieved now: the MMSC still gets its answer to the notification
		// (X-Mms-Status Deferred, as AOSP's NotificationTransaction sends).
		if n.TransactionId != "" && m.roleHeld(ctx) {
			location, tr, sub := n.ContentLocation, n.TransactionId, request.SubId
			m.work.Add(1)
			go func() {
				defer m.work.Done()
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				m.notifyResp(ctx, tr, location, sub, mms.StatusDeferred)
			}()
		}
	} else {
		response.QueuedDownload = true
		row, location, tr, sub := stored.Id, n.ContentLocation, n.TransactionId, request.SubId
		m.work.Add(1)
		go func() {
			defer m.work.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := m.download(ctx, row, location, tr, sub, false); err != nil {
				log.Printf("mms: download: %v", err)
				if tr != "" {
					m.notifyResp(ctx, tr, location, sub, mms.StatusDeferred)
				}
			}
		}()
	}
	return response, nil
}

// autoDownload: automatic download is on, the companion holds the role, the message
// has not expired, is not far over the size limit, and its location is http(s).
func (m *MMS) autoDownload(ctx context.Context, expiryMs, size int64, location string) bool {
	if m.settings().GetMmsManualDownload() || !m.roleHeld(ctx) {
		return false
	}
	if expiryMs > 0 && expiryMs < m.now().UnixMilli() {
		return false
	}
	if limit := mms.LimitsFromConfig(m.mmsConfig(ctx)).MaxMessageBytes; size > 2*limit {
		return false
	}
	return allowedLocation(location)
}

// download asks MmsService for a message into a new file; the result comes through
// Result.
func (m *MMS) download(ctx context.Context, row int64, location, trID string, subID int32, manual bool) error {
	if !allowedLocation(location) {
		_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, RetrieveStatus: mms.TransportFailure, ClearStatus: true})
		m.changed(nil, []int64{row})
		return errors.New("the notification has no usable location")
	}
	name, err := m.writeOp(nil, mmsOp{Kind: "download", Row: row, Location: location, TrID: trID, Manual: manual, SubID: subID})
	if err != nil {
		return err
	}
	if err := m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, Status: mms.StatusDownloading, ClearRetrieveStatus: true}); err != nil {
		m.forget(name)
		return err
	}
	m.changed(nil, []int64{row})
	ua, uaprof := m.userAgent()
	err = m.cfg.Host.MmsDownload(ctx, &pb.HostMmsDownloadRequest{
		File: name, LocationUrl: location, RowId: row, SubId: subID, UserAgent: ua, UaprofUrl: uaprof,
	})
	if err != nil {
		m.forget(name)
		_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, RetrieveStatus: mms.TransportFailure, ClearStatus: true})
		m.changed(nil, []int64{row})
		return err
	}
	return nil
}

// Result handles what MmsService answered for a send or download (host.mmsResult, or
// a result file found by the scan).
func (m *MMS) Result(ctx context.Context, request *pb.HostMmsResultRequest) error {
	name := request.GetFile()
	if !pduName.MatchString(name) {
		return errors.New("mms: not one of our files")
	}
	m.mu.Lock()
	if m.processing[name] {
		m.mu.Unlock()
		return nil
	}
	if _, done := m.done[name]; done {
		m.mu.Unlock()
		_ = os.Remove(m.path(stem(name) + ".result"))
		return nil
	}
	m.processing[name] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.processing, name)
		m.done[name] = m.now()
		for k, at := range m.done {
			if m.now().Sub(at) > 2*time.Hour {
				delete(m.done, k)
			}
		}
		m.mu.Unlock()
	}()
	op := m.readOp(name)
	switch {
	case request.Download || op != nil && op.Kind == "download":
		m.downloaded(ctx, name, op, request)
	case request.Purpose == pb.HostMmsSendRequest_PURPOSE_SEND_REQ || op != nil && op.Kind == "send":
		m.sent(ctx, op, request)
	default:
		if request.ResultCode != resultOK {
			log.Printf("mms: acknowledgement not sent: error %d, http %d", request.ResultCode, request.HttpStatus)
		}
	}
	m.forget(name)
	return nil
}

func (m *MMS) downloaded(ctx context.Context, name string, op *mmsOp, request *pb.HostMmsResultRequest) {
	row := request.RowId
	if op != nil && op.Row != 0 {
		row = op.Row
	}
	if op == nil {
		op = &mmsOp{Row: row}
	}
	if row == 0 {
		return
	}
	retrieveStatus := int32(mms.TransportFailure)
	if request.ResultCode == resultOK {
		data, err := readLimited(m.path(name), mms.MaxPDUBytes)
		var message *mms.Message
		if err == nil {
			message, err = mms.DecodeRetrieveConf(data)
		}
		switch {
		case err != nil:
			log.Printf("mms: downloaded message unreadable: %v", err)
		case message.RetrieveStatus != 0 && message.RetrieveStatus != mms.ResponseOK:
			retrieveStatus = int32(message.RetrieveStatus)
			log.Printf("mms: the MMSC refused the download: status 0x%x", message.RetrieveStatus)
		default:
			config := m.mmsConfig(ctx)
			plan := mms.InboxPlan(message, len(data), config.GetOwnNumbers(), op.SubID, op.Location, row, m.now())
			stored, err := m.cfg.Host.MmsStore(ctx, plan)
			if err == nil {
				log.Printf("mms: downloaded, %d parts", len(message.Parts))
				m.changed(nil, []int64{row, stored.Id})
				m.acknowledge(ctx, op, message, config)
				return
			}
			log.Printf("mms: storing the downloaded message: %v", err)
		}
	} else {
		log.Printf("mms: download failed: error %d, http %d", request.ResultCode, request.HttpStatus)
	}
	_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, RetrieveStatus: retrieveStatus, ClearStatus: true})
	m.changed(nil, []int64{row})
	if !op.Manual && op.TrID != "" {
		// An automatic download that failed: the notification is answered Deferred.
		m.notifyResp(ctx, op.TrID, op.Location, op.SubID, mms.StatusDeferred)
	}
}

// notifyResp sends an m-notifyresp-ind with an X-Mms-Status; its result is ignored.
func (m *MMS) notifyResp(ctx context.Context, trID, location string, subID int32, status int) {
	m.sendAck(ctx, mms.ComposeNotifyRespInd(trID, status), pb.HostMmsSendRequest_PURPOSE_NOTIFY_RESP, location, subID, m.mmsConfig(ctx))
}

// acknowledge tells the MMSC: m-notifyresp-ind after an automatic download,
// m-acknowledge-ind after a manual one (AOSP Messaging's choice). Its result is
// ignored.
func (m *MMS) acknowledge(ctx context.Context, op *mmsOp, message *mms.Message, config *pb.HostMmsConfigResponse) {
	var pdu []byte
	purpose := pb.HostMmsSendRequest_PURPOSE_NOTIFY_RESP
	switch {
	case op.Manual && message.TransactionID != "":
		pdu, purpose = mms.ComposeAcknowledgeInd(message.TransactionID), pb.HostMmsSendRequest_PURPOSE_ACKNOWLEDGE
	case !op.Manual && op.TrID != "":
		pdu = mms.ComposeNotifyRespInd(op.TrID, mms.StatusRetrieved)
	default:
		return
	}
	m.sendAck(ctx, pdu, purpose, op.Location, op.SubID, config)
}

// sendAck hands an m-notifyresp-ind or m-acknowledge-ind to MmsService, to the
// notification's location when the carrier wants that (NotifyWapMmsc).
func (m *MMS) sendAck(ctx context.Context, pdu []byte, purpose pb.HostMmsSendRequest_Purpose, contentLocation string, subID int32, config *pb.HostMmsConfigResponse) {
	location := ""
	if config.GetNotifyWapMmsc() {
		location = contentLocation
	}
	name, err := m.writeOp(pdu, mmsOp{Kind: "ack", SubID: subID})
	if err != nil {
		return
	}
	ua, uaprof := m.userAgent()
	if err := m.cfg.Host.MmsSend(ctx, &pb.HostMmsSendRequest{
		Purpose: purpose, File: name, LocationUrl: location, SubId: subID, UserAgent: ua, UaprofUrl: uaprof,
	}); err != nil {
		m.forget(name)
	}
}

func (m *MMS) sent(ctx context.Context, op *mmsOp, request *pb.HostMmsResultRequest) {
	row := request.RowId
	if op != nil && op.Row != 0 {
		row = op.Row
	}
	if row == 0 {
		return
	}
	update := &pb.HostMmsUpdateRequest{Id: row, ResponseStatus: mms.TransportFailure}
	if request.ResultCode == resultOK {
		conf, err := mms.DecodeSendConf(request.Data)
		switch {
		case err != nil:
			// HTTP 200 without a readable answer: taken as sent, as AOSP does.
			update = &pb.HostMmsUpdateRequest{Id: row, Box: mms.BoxSent, ResponseStatus: mms.ResponseOK}
		case conf.OK():
			update = &pb.HostMmsUpdateRequest{Id: row, Box: mms.BoxSent, ResponseStatus: mms.ResponseOK, MessageId: conf.MessageID}
			m.setDetail("")
		default:
			update.ResponseStatus = int32(conf.ResponseStatus)
			log.Printf("mms: the MMSC refused the message: status 0x%x", conf.ResponseStatus)
			if conf.ResponseStatus == mms.ResponseErrorServiceDenied {
				m.setDetail("MMS isn't available on this line")
			}
		}
	} else {
		log.Printf("mms: send failed: error %d, http %d", request.ResultCode, request.HttpStatus)
	}
	if update.Box == mms.BoxSent {
		log.Printf("mms: sent")
	}
	_ = m.cfg.Host.MmsUpdate(ctx, update)
	m.changed(nil, []int64{row})
}

func (m *MMS) setDetail(detail string) {
	m.mu.Lock()
	m.detail = detail
	m.mu.Unlock()
}

func readLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, errors.New("too large")
	}
	return os.ReadFile(path)
}

// scan handles result files left by a dead process, failed timeouts, untried
// notifications and old files.
func (m *MMS) scan(ctx context.Context) {
	if m.dir == "" {
		return
	}
	entries, _ := os.ReadDir(m.dir)
	for _, e := range entries {
		if s, ok := strings.CutSuffix(e.Name(), ".result"); ok {
			data, err := readLimited(m.path(e.Name()), 1<<20)
			request := &pb.HostMmsResultRequest{}
			if err != nil || proto.Unmarshal(data, request) != nil || request.File != s+".pdu" {
				_ = os.Remove(m.path(e.Name()))
				continue
			}
			_ = m.Result(ctx, request)
		}
	}
	now := m.now()
	ops := m.ops()
	busyRows := map[int64]bool{}
	for name, op := range ops {
		age := now.Sub(time.UnixMilli(op.Started))
		switch {
		case op.Kind == "send" && age > mmsResultTimeout:
			log.Printf("mms: no result for a send after %v", mmsResultTimeout)
			_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: op.Row, ResponseStatus: mms.TransportFailure})
			_ = os.Remove(m.path(stem(name) + ".op"))
			m.changed(nil, []int64{op.Row})
		case op.Kind == "download" && age > mmsResultTimeout:
			log.Printf("mms: no result for a download after %v", mmsResultTimeout)
			_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: op.Row, RetrieveStatus: mms.TransportFailure, ClearStatus: true})
			_ = os.Remove(m.path(stem(name) + ".op"))
			m.changed(nil, []int64{op.Row})
		case op.Kind == "ack" && age > mmsFileKeep:
			m.forget(name)
		default:
			busyRows[op.Row] = true
		}
	}
	// Files no operation points to.
	entries, _ = os.ReadDir(m.dir)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".pdu") {
			continue
		}
		if _, ok := ops[e.Name()]; ok {
			if _, err := os.Stat(m.path(stem(e.Name()) + ".op")); err == nil {
				continue
			}
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > mmsFileKeep {
			_ = os.Remove(m.path(e.Name()))
		}
	}
	m.retryPending(ctx, busyRows)
}

// retryPending downloads notifications not tried yet (the process was not running
// when they came, or died while downloading), when automatic download is on.
func (m *MMS) retryPending(ctx context.Context, busy map[int64]bool) {
	if m.cfg.Messages == nil || !m.roleHeld(ctx) {
		return
	}
	rows, err := m.cfg.Messages.Messages(ctx, &pb.HostMessagesRequest{Limit: 100, AllBoxes: true, IncludeMms: true})
	if err != nil {
		return
	}
	for _, row := range rows {
		if row.Kind != pb.MessageKind_MESSAGE_KIND_MMS || !row.MmsPending || busy[row.Id] {
			continue
		}
		state := mms.Download(row, m.now())
		if state == pb.MmsDownload_MMS_DOWNLOAD_DOWNLOADING {
			// Marked downloading by a process that died: not tried as far as we know.
			_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row.Id, ClearStatus: true})
			m.changed(nil, []int64{row.Id})
			row.RawStatus = 0
			state = mms.Download(row, m.now())
		}
		if state != pb.MmsDownload_MMS_DOWNLOAD_PENDING {
			continue
		}
		found, err := m.cfg.Host.MmsFind(ctx, &pb.HostMmsFindRequest{Id: row.Id})
		if err != nil || found.GetId() == 0 {
			continue
		}
		if !m.autoDownload(ctx, found.ExpiryS*1000, found.Size, found.ContentLocation) {
			continue
		}
		if err := m.download(ctx, row.Id, found.ContentLocation, found.TransactionId, found.SubId, false); err != nil {
			log.Printf("mms: download: %v", err)
		}
	}
}

// DownloadNow downloads a pending notification on request; failed ones too.
func (m *MMS) DownloadNow(ctx context.Context, id int64) (*pb.SmsMessage, error) {
	if !m.roleHeld(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "Only the SMS app can download MMS")
	}
	row, err := m.row(ctx, id)
	if err != nil {
		return nil, err
	}
	if !row.MmsPending {
		return row, nil
	}
	switch mms.Download(row, m.now()) {
	case pb.MmsDownload_MMS_DOWNLOAD_DOWNLOADING:
		return row, nil
	case pb.MmsDownload_MMS_DOWNLOAD_EXPIRED:
		return nil, status.Error(codes.FailedPrecondition, "The message expired on the MMS server")
	}
	found, err := m.cfg.Host.MmsFind(ctx, &pb.HostMmsFindRequest{Id: id})
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if found.GetId() == 0 {
		return nil, status.Error(codes.NotFound, "The message is gone")
	}
	if err := m.download(ctx, id, found.ContentLocation, found.TransactionId, found.SubId, true); err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return m.row(ctx, id)
}

// row reads one MMS row, decorated.
func (m *MMS) row(ctx context.Context, id int64) (*pb.SmsMessage, error) {
	if m.cfg.Messages == nil {
		return nil, status.Error(codes.Unimplemented, "messages are not served")
	}
	rows, err := m.cfg.Messages.Messages(ctx, &pb.HostMessagesRequest{Limit: 1, AllBoxes: true, IncludeMms: true, MmsIds: []int64{id}})
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	for _, r := range rows {
		if r.Kind == pb.MessageKind_MESSAGE_KIND_MMS && r.Id == id {
			return decorate(r), nil
		}
	}
	return nil, status.Error(codes.NotFound, "The message is gone")
}

// outgoingMMS is a send asked for.
type outgoingMMS struct {
	to          []string
	subject     string
	text        string
	attachments []mms.Attachment
	retryID     int64
}

func (m *MMS) allowSend() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	kept := m.sends[:0]
	for _, at := range m.sends {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	m.sends = kept
	if len(m.sends) >= mmsPerMinute {
		return false
	}
	m.sends = append(m.sends, now)
	return true
}

// Send composes an m-send-req, writes the outbox row (or reuses a failed one for a
// retry) and hands the PDU to MmsService. The result arrives through Result.
func (m *MMS) Send(ctx context.Context, out *outgoingMMS) (*pb.SmsMessage, error) {
	if !m.roleHeld(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "MMS needs the companion as the SMS app (Enable SMS)")
	}
	config := m.mmsConfig(ctx)
	limits := mms.LimitsFromConfig(config)
	if out.retryID != 0 {
		if err := m.loadRetry(ctx, out); err != nil {
			return nil, err
		}
	}
	if len(out.attachments) > limits.MaxAttachments {
		return nil, status.Errorf(codes.InvalidArgument, "Up to %d attachments", limits.MaxAttachments)
	}
	for _, a := range out.attachments {
		if _, ok := mms.AllowedMedia[strings.ToLower(a.ContentType)]; !ok {
			return nil, status.Errorf(codes.InvalidArgument, "Can't send %s by MMS", a.ContentType)
		}
		if len(a.Data) == 0 {
			return nil, status.Error(codes.InvalidArgument, "An attachment is empty")
		}
	}
	if n := mms.TextBytes(out.text); n > limits.MaxTextBytes {
		return nil, status.Errorf(codes.InvalidArgument, "The text is too long for MMS (%d of %d bytes)", n, limits.MaxTextBytes)
	}
	req := &mms.SendReq{
		TransactionID: mms.NewTransactionID(), Date: m.now(), To: out.to, Subject: out.subject,
		Text: out.text, Attachments: out.attachments,
	}
	pdu, err := mms.ComposeSendReq(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "Write a message")
	}
	if int64(len(pdu)) > limits.MaxMessageBytes {
		return nil, status.Error(codes.InvalidArgument, mms.TooLarge(int64(len(pdu)), limits.MaxMessageBytes))
	}
	if !m.allowSend() {
		return nil, status.Error(codes.ResourceExhausted, "Too many MMS: wait a minute")
	}
	row := out.retryID
	if row != 0 {
		err = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, Box: mms.BoxOutbox, ClearResponseStatus: true, DateS: m.now().Unix()})
	} else {
		var stored *pb.HostMmsStoreResponse
		stored, err = m.cfg.Host.MmsStore(ctx, mms.OutboxPlan(req, len(pdu), config.GetSubId(), m.now()))
		if err == nil {
			row = stored.Id
		}
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	name, err := m.writeOp(pdu, mmsOp{Kind: "send", Row: row, SubID: config.GetSubId()})
	if err == nil {
		ua, uaprof := m.userAgent()
		err = m.cfg.Host.MmsSend(ctx, &pb.HostMmsSendRequest{
			Purpose: pb.HostMmsSendRequest_PURPOSE_SEND_REQ, File: name, RowId: row, SubId: config.GetSubId(),
			UserAgent: ua, UaprofUrl: uaprof,
		})
		if err != nil {
			m.forget(name)
		}
	}
	if err != nil {
		_ = m.cfg.Host.MmsUpdate(ctx, &pb.HostMmsUpdateRequest{Id: row, ResponseStatus: mms.TransportFailure})
		m.changed(nil, []int64{row})
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	log.Printf("mms: sending, %d recipients, %d attachments, %d bytes", len(out.to), len(out.attachments), len(pdu))
	m.changed(nil, []int64{row})
	message, err := m.row(ctx, row)
	if err != nil {
		// The row is written; the watch brings it.
		return decorate(&pb.SmsMessage{
			Id: row, Kind: pb.MessageKind_MESSAGE_KIND_MMS, Box: pb.MessageBox_MESSAGE_BOX_OUTBOX,
			Addresses: out.to, Body: out.text, Subject: out.subject, DateMs: m.now().UnixMilli(), Read: true,
		}), nil
	}
	return message, nil
}

// loadRetry fills a retry from the failed row: its recipients, subject, text and parts.
func (m *MMS) loadRetry(ctx context.Context, out *outgoingMMS) error {
	row, err := m.row(ctx, out.retryID)
	if err != nil {
		return err
	}
	if !mms.Failed(row) {
		return status.Error(codes.FailedPrecondition, "Only a message that failed can be sent again")
	}
	if len(row.Addresses) == 0 {
		return status.Error(codes.FailedPrecondition, "The message has no recipients")
	}
	out.to, out.subject, out.text, out.attachments = row.Addresses, row.Subject, "", nil
	var texts []string
	for _, part := range row.Parts {
		ct := strings.ToLower(part.ContentType)
		switch {
		case ct == mms.MediaText:
			texts = append(texts, part.Text)
		case ct == mms.MediaSMIL:
		default:
			data, _, err := m.partData(ctx, row.Id, part.Id)
			if err != nil {
				return err
			}
			out.attachments = append(out.attachments, mms.Attachment{ContentType: ct, Name: part.Name, Data: data})
		}
	}
	out.text = strings.Join(texts, "\n")
	return nil
}

// partData reads a whole part (at most 8 MiB), checking that it belongs to the message.
func (m *MMS) partData(ctx context.Context, messageID, partID int64) ([]byte, *pb.HostMmsPartDataResponse, error) {
	var data []byte
	var first *pb.HostMmsPartDataResponse
	for {
		chunk, err := m.cfg.Host.MmsPartData(ctx, &pb.HostMmsPartDataRequest{PartId: partID, Offset: int64(len(data)), Length: partChunk})
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "not found") {
				return nil, nil, status.Error(codes.NotFound, "The attachment is gone")
			}
			return nil, nil, status.Error(codes.Unavailable, err.Error())
		}
		if first == nil {
			first = chunk
			if chunk.MessageId != 0 && chunk.MessageId != messageID {
				return nil, nil, status.Error(codes.NotFound, "The attachment is gone")
			}
			if chunk.Total > maxPartBytes {
				return nil, nil, status.Error(codes.FailedPrecondition, "The attachment is over 8 MB")
			}
		}
		data = append(data, chunk.Data...)
		if len(chunk.Data) == 0 || int64(len(data)) >= first.Total {
			break
		}
		if len(data) > maxPartBytes {
			return nil, nil, status.Error(codes.FailedPrecondition, "The attachment is over 8 MB")
		}
	}
	return data, first, nil
}

// attachments reads a send's attachments: inline, or uploaded by this session.
func (m *MMS) attachments(scope string, in []*pb.Attachment) ([]mms.Attachment, []string, error) {
	var out []mms.Attachment
	var used []string
	for _, a := range in {
		ct, name, data := strings.ToLower(strings.TrimSpace(a.ContentType)), a.Name, a.Data
		if a.UploadId != "" {
			upCT, upName, upData, err := m.uploads.get(scope, a.UploadId)
			if err != nil {
				return nil, nil, status.Error(codes.FailedPrecondition, err.Error())
			}
			data = upData
			if ct == "" {
				ct = upCT
			}
			if name == "" {
				name = upName
			}
			used = append(used, a.UploadId)
		}
		if len(data) > uploadMaxBytes {
			return nil, nil, status.Error(codes.InvalidArgument, errUploadTooLarge.Error())
		}
		out = append(out, mms.Attachment{ContentType: ct, Name: name, Data: data})
	}
	return out, used, nil
}
