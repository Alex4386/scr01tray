//go:build companion

package companion

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// CallControl is what the app does with the SCR01's phone: Android's TelecomManager.
type CallControl interface {
	// Available: the phone permissions are granted; missing lists those that are not.
	Available(ctx context.Context) (available bool, missing []string)
	// VoiceCapable is Android's isVoiceCapable(): false on a data-only device.
	VoiceCapable(ctx context.Context) bool
	// End declines a ringing call or hangs up the connected one; false with none.
	End(ctx context.Context) (bool, error)
	// Answer answers the ringing call; false with none.
	Answer(ctx context.Context) (bool, error)
	Place(ctx context.Context, number string) error
	// Log is the call log, newest first.
	Log(ctx context.Context, limit int) ([]*pb.CallLogEntry, error)
}

// callHub keeps the current call, which the app reports, for every watcher.
type callHub struct {
	mu      sync.Mutex
	current *pb.Call
	changed chan struct{}
	// previous is the state before the current one (RINGING after ACTIVE is call waiting).
	previous pb.Call_State
	// audio are the WatchCalls streams of clients that play call audio.
	audio map[*audioWatcher]struct{}
	// prepare cancels an outgoing call waiting for LTE; nil when none waits.
	prepare context.CancelCauseFunc
}

// audioWatcher is one WatchCalls stream with call_audio.
type audioWatcher struct {
	clientID string
	since    time.Time
}

// errIncoming cancels preparing an outgoing call when a call comes in.
var errIncoming = errors.New("A call came in")

func newCallHub() *callHub {
	return &callHub{
		current: &pb.Call{State: pb.Call_STATE_IDLE}, changed: make(chan struct{}),
		previous: pb.Call_STATE_IDLE, audio: map[*audioWatcher]struct{}{},
	}
}

// set replaces the current call and wakes the watchers.
func (h *callHub) set(call *pb.Call) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.setLocked(call)
}

func (h *callHub) setLocked(call *pb.Call) {
	if call.GetState() != h.current.GetState() {
		h.previous = h.current.GetState()
	}
	h.current = proto.Clone(call).(*pb.Call)
	h.wakeLocked()
}

func (h *callHub) wakeLocked() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// touch wakes the watchers to send the call again.
func (h *callHub) touch() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wakeLocked()
}

// now is the current call, and a channel closed when it changes.
func (h *callHub) now() (*pb.Call, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return proto.Clone(h.current).(*pb.Call), h.changed
}

// snapshot is the current call and the state before it.
func (h *callHub) snapshot() (*pb.Call, pb.Call_State) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return proto.Clone(h.current).(*pb.Call), h.previous
}

// StampCallID gives call its id: the same as last's while the call goes on (ringing
// to active), a new random one (16 bytes, hex) when a call starts, none when idle.
func StampCallID(last, call *pb.Call) {
	if call == nil {
		return
	}
	switch {
	case busy(call) && busy(last) && last.GetId() != "":
		call.Id = last.GetId()
	case busy(call) || call.GetState() == pb.Call_STATE_PREPARING:
		call.Id = newCallID()
	default:
		call.Id = ""
	}
}

func newCallID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// fromAndroid takes a call Android reported. While an outgoing call prepares, an
// IDLE is not shown and a RINGING cancels it. False when nothing was set.
func (h *callHub) fromAndroid(call *pb.Call) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prepare != nil {
		switch call.GetState() {
		case pb.Call_STATE_IDLE:
			return false
		case pb.Call_STATE_RINGING:
			h.prepare(errIncoming)
		}
	}
	if h.current.GetState() == pb.Call_STATE_PREPARING && h.current.GetId() != "" &&
		call.GetState() == pb.Call_STATE_ACTIVE && !call.GetIncoming() {
		// The outgoing call that prepared: one id from PREPARING on.
		call.Id = h.current.GetId()
	}
	h.setLocked(call)
	return true
}

// startPrepare shows an outgoing call preparing. False when a call is up or another
// prepares.
func (h *callHub) startPrepare(call *pb.Call, cancel context.CancelCauseFunc) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prepare != nil || busy(h.current) {
		return false
	}
	h.prepare = cancel
	h.setLocked(call)
	return true
}

// endPrepare forgets the prepare; with idle, the call goes IDLE if still PREPARING.
func (h *callHub) endPrepare(idle bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prepare = nil
	if idle {
		h.idleIfPreparingLocked()
	}
}

func (h *callHub) idleIfPreparing() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.idleIfPreparingLocked()
}

func (h *callHub) idleIfPreparingLocked() {
	if h.current.GetState() == pb.Call_STATE_PREPARING {
		h.setLocked(&pb.Call{State: pb.Call_STATE_IDLE, SinceMs: time.Now().UnixMilli()})
	}
}

// cancelPrepare cancels a preparing outgoing call; false when none prepares.
func (h *callHub) cancelPrepare() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prepare == nil {
		return false
	}
	h.prepare(context.Canceled)
	return true
}

func (h *callHub) addAudio(clientID string) *audioWatcher {
	w := &audioWatcher{clientID: clientID, since: time.Now()}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.audio[w] = struct{}{}
	return w
}

func (h *callHub) removeAudio(w *audioWatcher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.audio, w)
}

// audioClient is the longest-connected audio watcher's client id; "" with none.
func (h *callHub) audioClient() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var oldest *audioWatcher
	for w := range h.audio {
		if oldest == nil || w.since.Before(oldest.since) {
			oldest = w
		}
	}
	if oldest == nil {
		return "", false
	}
	return oldest.clientID, true
}

// SetCall is the app reporting that the call changed. It returns the call's id as
// the server keeps it: an outgoing call that prepared keeps its PREPARING id, so
// the caller stores that one too and later reports carry it.
func (s *Server) SetCall(call *pb.Call) string {
	if call == nil {
		return ""
	}
	call = proto.Clone(call).(*pb.Call)
	call.DisplayNumber = model.FormatPhoneNumber(call.Number)
	if s.calls.fromAndroid(call) {
		s.autoAnswer.update()
	}
	return call.GetId()
}

// decorate adds what the companion knows to a call it sends.
func (s *Server) decorate(call *pb.Call) {
	call.CallAudio = s.config.Audio != nil && s.config.Audio.Carries()
	call.AutoAnswerAtMs, call.AutoAnswerClient = s.autoAnswer.forCall(call)
}

func (s *Server) callsAvailable(ctx context.Context) bool {
	available, _ := s.callPermissions(ctx)
	return available
}

func (s *Server) callPermissions(ctx context.Context) (bool, []string) {
	if s.config.Calls == nil {
		return false, nil
	}
	return s.config.Calls.Available(ctx)
}

func (s *Server) WatchCalls(request *pb.WatchCallsRequest, stream grpc.ServerStreamingServer[pb.WatchCallsResponse]) error {
	if !s.callsAvailable(stream.Context()) {
		return status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	if request.GetCallAudio() {
		w := s.calls.addAudio(request.GetClientId())
		defer s.calls.removeAudio(w)
	}
	if id := request.GetClientId(); id != "" && len(id) <= 64 && printable(id) {
		// While this stream is live and the client says it is in the foreground, its
		// ringing calls are not pushed (clientstate.go).
		session, _ := sessionToken(stream.Context())
		w := s.clients.open(id, session, request.GetForeground())
		defer s.clients.close(w)
	}
	for {
		call, changed := s.calls.now()
		s.decorate(call)
		if err := stream.Send(&pb.WatchCallsResponse{Call: call}); err != nil {
			return err
		}
		select {
		case <-stream.Context().Done():
			return nil
		case <-changed:
		}
	}
}

func (s *Server) EndCall(ctx context.Context, _ *pb.EndCallRequest) (*pb.EndCallResponse, error) {
	if !s.callsAvailable(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	if s.calls.cancelPrepare() {
		// PlaceCall undoes the hold and answers Canceled.
		return &pb.EndCallResponse{Ended: true}, nil
	}
	ended, err := s.config.Calls.End(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.EndCallResponse{Ended: ended}, nil
}

func (s *Server) AnswerCall(ctx context.Context, _ *pb.AnswerCallRequest) (*pb.AnswerCallResponse, error) {
	if !s.callsAvailable(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	answered, err := s.config.Calls.Answer(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &pb.AnswerCallResponse{Answered: answered}, nil
}

func (s *Server) PlaceCall(ctx context.Context, request *pb.PlaceCallRequest) (*pb.PlaceCallResponse, error) {
	if !s.callsAvailable(ctx) {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	number, ok := DialableNumber(request.GetNumber())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "not a phone number")
	}
	held, err := s.Place(ctx, number)
	if err != nil {
		return nil, err
	}
	return &pb.PlaceCallResponse{LteHold: held}, nil
}

// Place dials a number that is already checked: the LTE hold first when on 5G SA,
// then the dial with its root retry. PlaceCall and SIP use it. held says the SCR01 is
// held on LTE for the call.
func (s *Server) Place(ctx context.Context, number string) (bool, error) {
	if !s.callsAvailable(ctx) {
		return false, status.Error(codes.FailedPrecondition, "the companion has no phone permissions")
	}
	held, err := s.prepareOutgoing(ctx, number)
	if err != nil {
		return false, err
	}
	if err := s.dial(ctx, number); err != nil {
		if s.config.Network != nil {
			s.config.Network.Abort()
		}
		s.calls.idleIfPreparing()
		return false, err
	}
	return held, nil
}

// End ends the call (or cancels one preparing) the way EndCall does.
func (s *Server) End(ctx context.Context) error {
	_, err := s.EndCall(ctx, &pb.EndCallRequest{})
	return err
}

// Answer answers the ringing call the way AnswerCall does.
func (s *Server) Answer(ctx context.Context) error {
	_, err := s.AnswerCall(ctx, &pb.AnswerCallRequest{})
	return err
}

// prepareOutgoing moves the SCR01 to LTE first when it is on 5G SA, showing the
// call as PREPARING meanwhile. held says the SCR01 is held on LTE for the call. On
// 5G SA it refuses while the voice setup is not ready, and when VoLTE does not
// register on LTE in time; PlaceCall and SIP both come through here.
func (s *Server) prepareOutgoing(ctx context.Context, number string) (bool, error) {
	network := s.config.Network
	if network == nil {
		return false, nil
	}
	need, err := network.NeedsHold(ctx)
	if err != nil {
		return false, status.Error(codes.FailedPrecondition, status.Convert(err).Message())
	}
	if !need {
		return false, nil
	}
	// LTE without the voice setup has no VoLTE, and LG U+ has no fallback: the call
	// would only fail there.
	if ready, detail := s.voiceReady(); !ready {
		network.Abort()
		return false, status.Error(codes.FailedPrecondition, detail)
	}
	pctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	preparing := &pb.Call{
		State: pb.Call_STATE_PREPARING, Number: number, DisplayNumber: model.FormatPhoneNumber(number),
		SinceMs: time.Now().UnixMilli(), Id: newCallID(),
	}
	if !s.calls.startPrepare(preparing, cancel) {
		return false, status.Error(codes.FailedPrecondition, "A call is already up")
	}
	s.autoAnswer.update()
	held, err := network.PrepareOutgoing(pctx)
	if err == nil && pctx.Err() != nil {
		// Ended or rung over just as the move finished: don't dial.
		network.Abort()
		err = context.Cause(pctx)
	}
	s.calls.endPrepare(err != nil)
	if err == nil {
		return held, nil
	}
	switch {
	case errors.Is(context.Cause(pctx), errIncoming), status.Code(err) == codes.Aborted:
		return false, status.Error(codes.Aborted, errIncoming.Error())
	case pctx.Err() != nil:
		return false, status.Error(codes.Canceled, "Cancelled")
	}
	return false, status.Error(codes.FailedPrecondition, status.Convert(err).Message())
}

// voiceReady says whether the voice setup is done, or why not. Call audio's own
// troubles (helper, codec) don't stop a call: they only cost the Mac its audio.
// With no call audio engine there is nothing to wait for.
func (s *Server) voiceReady() (bool, string) {
	if s.config.Audio == nil {
		return true, ""
	}
	return s.config.Audio.VoiceSetup()
}

// dial places the call. Android can take a call from an app in the background and
// drop it without a word: wait for the call to start, then try again as root, then
// say so.
func (s *Server) dial(ctx context.Context, number string) error {
	if err := s.config.Calls.Place(ctx, number); err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	if s.waitForCall(ctx, callStartTimeout) {
		return nil
	}
	rooted, output := dialAsRoot(ctx, number)
	if rooted && s.waitForCall(ctx, callStartTimeout) {
		return nil
	}
	reason := "The SCR01 didn't start the call."
	if !s.config.Calls.VoiceCapable(ctx) {
		reason += " Android on it reports it is not voice capable (set up for data only), so it neither dials nor rings."
	}
	if output != "" {
		reason += " As root: " + output
	}
	return status.Error(codes.Aborted, reason)
}

// callStartTimeout is how long a dialed call has to show as active.
var callStartTimeout = 5 * time.Second

// rootDialTimeout bounds the root retry: with the waits, dialing takes about 20
// seconds, and with up to 45 s on LTE first PlaceCall still answers inside the
// client's limit for it (90 s).
var rootDialTimeout = 8 * time.Second

// waitForCall waits up to timeout for a call to be active.
func (s *Server) waitForCall(ctx context.Context, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		call, changed := s.calls.now()
		if call.State == pb.Call_STATE_ACTIVE {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-changed:
		}
	}
}

// dialAsRoot dials through Android's call intent as root, which no background limit
// stops, and answers what am said when it was not just "Starting". False without root.
func dialAsRoot(ctx context.Context, number string) (bool, string) {
	if !hasRoot(ctx) {
		return false, ""
	}
	// number is dialable (digits, a leading +, * and #): only # needs encoding.
	uri := "tel:" + strings.ReplaceAll(number, "#", "%23")
	ctx, cancel := context.WithTimeout(ctx, rootDialTimeout)
	defer cancel()
	output, err := RootShell(ctx, "am start -a android.intent.action.CALL -d '"+uri+"' 2>&1")
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "Starting:") && !strings.HasPrefix(line, "Status: ok") {
			lines = append(lines, line)
		}
	}
	detail := strings.Join(lines, "; ")
	if len(detail) > 300 {
		detail = detail[:300]
	}
	return err == nil, detail
}

func (s *Server) ListCalls(ctx context.Context, request *pb.ListCallsRequest) (*pb.ListCallsResponse, error) {
	if s.config.Calls == nil {
		return nil, status.Error(codes.FailedPrecondition, "the companion has no calls")
	}
	limit := int(request.GetLimit())
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	calls, err := s.config.Calls.Log(ctx, limit)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	for _, call := range calls {
		call.DisplayNumber = model.FormatPhoneNumber(call.Number)
	}
	return &pb.ListCallsResponse{Calls: calls}, nil
}

// DialableNumber keeps what a dialer takes (digits, a leading +, * and #) and drops
// spaces, dashes, dots and brackets; anything else makes it no number.
func DialableNumber(text string) (string, bool) {
	var b strings.Builder
	for i, r := range strings.TrimSpace(text) {
		switch {
		case unicode.IsDigit(r) && r < 128, r == '*', r == '#':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ', r == '-', r == '.', r == '(', r == ')':
		default:
			return "", false
		}
	}
	number := b.String()
	digits := strings.TrimLeft(number, "+")
	return number, digits != "" && len(number) <= 32
}
