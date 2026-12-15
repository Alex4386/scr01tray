//go:build companion

package companion

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Alex4386/scr01tray/internal/model"
	"github.com/Alex4386/scr01tray/internal/sip"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// sipCall is the one SIP call: an outgoing call a SIP peer placed, or an incoming
// VoLTE call rung to SIP. Only the loop goroutine touches it.
type sipCall struct {
	m      *sip.Call
	ctx    context.Context
	cancel context.CancelFunc
	poll   context.CancelFunc

	// Outgoing: the peer's INVITE.
	invite    *sip.Request
	number    string
	finalCode int

	// The dialog once there is one.
	callID       string
	localTag     string
	remoteTag    string
	localHeader  string // our From in our requests
	remoteHeader string // their To in our requests
	remoteTarget string // the Request-URI of our in-dialog requests
	flow         sip.Source
	cseq         uint32
	viaTrunk     bool

	local  sip.Local
	sdp    []byte
	choice sip.Choice
	ims    sip.IMSMedia
	media  *sipMedia

	leg          SIPLeg
	bridge       *voice.Bridge
	bridgeCancel context.CancelFunc
	uplink       bool
	hold         bool

	// Incoming.
	branches   []*sipBranch
	answeredBy *sipBranch
	answeredAt time.Time

	since       time.Time
	connectedAt time.Time
}

// sipBranch is one INVITE we sent for an incoming VoLTE call.
type sipBranch struct {
	tx       *sip.ClientTx
	invite   *sip.Message
	dst      sip.Source
	media    *sipMedia
	local    sip.Local
	response *sip.Message
	failed   bool
	viaTrunk bool
	authed   bool
}

func (s *SIP) endpoint() *sip.Endpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ep
}

func (s *SIP) order() []sip.Codec {
	s.mu.Lock()
	defer s.mu.Unlock()
	var order []sip.Codec
	for _, c := range s.settings.CodecOrder {
		order = append(order, sip.Codec(c))
	}
	return sip.Order(order)
}

// matches says whether an in-dialog request belongs to the call's dialog and flow.
func (c *sipCall) matches(r *sip.Request) bool {
	if c.callID == "" || r.Msg.CallID() != c.callID || r.Msg.ToTag() != c.localTag || r.Msg.FromTag() != c.remoteTag {
		return false
	}
	return r.Source.Remote == c.flow.Remote && r.Source.Transport == c.flow.Transport
}

// handleCallRequest runs on the loop for INVITE, ACK, BYE, CANCEL, INFO, UPDATE.
func (s *SIP) handleCallRequest(r *sip.Request) {
	c := s.call
	switch r.Msg.Method {
	case "INVITE":
		if r.Msg.ToTag() != "" {
			s.reinvite(c, r)
			return
		}
		s.newInvite(r)
	case "ACK":
		// The ACK must belong to the dialog and come over its flow, as BYE does.
		if c != nil && c.invite != nil && c.matches(r) {
			s.event(c, sip.EvAck)
		}
	case "BYE":
		if c == nil || !c.matches(r) {
			s.respond(r, 481, "")
			return
		}
		_ = r.Respond(sip.NewResponse(r.Msg, 200, c.localTag))
		s.event(c, sip.EvBye)
	case "CANCEL":
		_ = r.Respond(sip.NewResponse(r.Msg, 200, sip.NewTag()))
		if c != nil && c.invite != nil && r.Cancelled == c.invite {
			s.event(c, sip.EvCancel)
		}
	case "INFO":
		if c == nil || !c.matches(r) {
			s.respond(r, 481, "")
			return
		}
		if digit, ok := dtmfRelay(r.Msg); ok && c.bridge != nil {
			c.bridge.DTMF(digit)
			log.Printf("sip: DTMF from INFO, in-band")
		}
		_ = r.Respond(sip.NewResponse(r.Msg, 200, c.localTag))
	case "UPDATE":
		if c == nil || !c.matches(r) {
			s.respond(r, 481, "")
			return
		}
		s.answerOffer(c, r, false)
	}
}

// dtmfRelay reads an INFO's digit: application/dtmf-relay (Signal=5) or application/dtmf.
func dtmfRelay(m *sip.Message) (byte, bool) {
	ct := strings.ToLower(m.Get("Content-Type"))
	body := strings.TrimSpace(string(m.Body))
	switch {
	case strings.HasPrefix(ct, "application/dtmf-relay"):
		for _, line := range strings.Split(body, "\n") {
			name, value, ok := strings.Cut(line, "=")
			if ok && strings.EqualFold(strings.TrimSpace(name), "signal") {
				v := strings.TrimSpace(value)
				if len(v) == 1 {
					return v[0], true
				}
			}
		}
	case strings.HasPrefix(ct, "application/dtmf"):
		if len(body) == 1 {
			return body[0], true
		}
	}
	return 0, false
}

// reinvite answers a re-INVITE in the dialog: the same codec, and hold from its direction.
func (s *SIP) reinvite(c *sipCall, r *sip.Request) {
	if c == nil || !c.matches(r) {
		s.respond(r, 481, "")
		return
	}
	s.answerOffer(c, r, true)
}

func (s *SIP) answerOffer(c *sipCall, r *sip.Request, invite bool) {
	body := c.sdp
	if len(r.Msg.Body) > 0 {
		local := c.local
		local.Order = []sip.Codec{c.choice.Codec}
		local.Version++
		answer, _, err := sip.Answer(r.Msg.Body, local, c.ims)
		if err != nil {
			s.respond(r, 488, `305 scr01 "Incompatible media format"`)
			return
		}
		c.local.Version++
		body = answer
		if hold, err := sip.HoldState(r.Msg.Body); err == nil {
			c.hold = hold
			if c.bridge != nil {
				c.bridge.SetHold(hold)
			}
		}
	}
	resp := s.dialogResponse(c, r.Msg, 200, body)
	if invite {
		_ = r.RespondOK(resp, nil)
		return
	}
	_ = r.Respond(resp)
}

// newInvite takes an INVITE that starts a call: an outgoing VoLTE call.
func (s *SIP) newInvite(r *sip.Request) {
	settings := s.Settings()
	s.mu.Lock()
	trunk := s.trunk
	s.mu.Unlock()
	viaTrunk := trunk != nil && trunk.isServer(r.Source)
	target, ok := sip.Target(r.Msg.RequestURI)
	if viaTrunk {
		if !trunk.acceptsInvite(r.Msg) {
			s.respond(r, 404, "")
			return
		}
		// The PBX sends to our random contact user; the number is To's user.
		to, err := sip.ParseAddress(r.Msg.Get("To"))
		if err != nil {
			s.respond(r, 400, "")
			return
		}
		target, ok = to.URI.User, to.URI.User != ""
	} else {
		if !settings.Registrar {
			s.respond(r, 403, "")
			return
		}
		if !s.authenticate(r) {
			return
		}
	}
	if !ok {
		s.respond(r, 484, "")
		return
	}
	if s.call != nil || busy(s.androidCall) {
		s.respond(r, 486, "")
		return
	}
	if s.cfg.Audio == nil || !s.cfg.Audio.Carries() {
		s.respond(r, 503, `399 scr01 "`+sipNotReady+`"`)
		return
	}
	dial := sip.Policy{AllowInternational: settings.AllowInternational}.Check(target)
	if dial.Code != 0 {
		log.Printf("sip: outgoing call refused by the dial policy: %d", dial.Code)
		s.respond(r, dial.Code, dial.Warning)
		return
	}
	if len(r.Msg.Body) == 0 {
		s.respond(r, 488, `399 scr01 "An SDP offer is needed in the INVITE"`)
		return
	}
	if !s.calls.Take(int(settings.MaxCallsPerHour)) {
		log.Printf("sip: outgoing call refused: %d calls this hour", s.calls.Count())
		s.respond(r, 403, `399 scr01 "Too many calls this hour"`)
		s.changed()
		return
	}
	media, err := s.newMedia(r.Source.Local.Addr(), r.Source.Remote.Addr())
	if err != nil {
		log.Printf("sip: no RTP port: %s", errnoName(err))
		s.respond(r, 503, "")
		return
	}
	local := sip.Local{Addr: r.Source.Local.Addr().String(), Port: int(media.local.Port()), Order: s.order(),
		Opus: s.opus(), SessionID: uint64(time.Now().UnixNano() & 0x7fffffffffff), Version: 1}
	ims := sip.IMSMedia{Codec: sip.CodecAMRWB}
	answer, choice, err := sip.Answer(r.Msg.Body, local, ims)
	if err != nil {
		media.close()
		s.respond(r, 488, `305 scr01 "Incompatible media format"`)
		return
	}
	media.setRemote(choice)
	from, _ := sip.ParseAddress(r.Msg.Get("From"))
	contact := r.Msg.Get("Contact")
	target2 := from.Raw
	if a, err := sip.ParseAddress(contact); err == nil && !a.Star {
		target2 = a.Raw
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &sipCall{
		m: sip.NewOutgoing(), ctx: ctx, cancel: cancel, invite: r, number: dial.Number,
		callID: r.Msg.CallID(), localTag: sip.NewTag(), remoteTag: r.Msg.FromTag(),
		remoteHeader: r.Msg.Get("From"), remoteTarget: target2, flow: r.Source, cseq: 1,
		viaTrunk: viaTrunk, local: local, sdp: answer, choice: choice, ims: ims, media: media, since: time.Now(),
	}
	c.localHeader = r.Msg.Get("To") + ";tag=" + c.localTag
	s.call = c
	s.abandoned = nil
	s.calls.Count()
	_ = r.Respond(sip.NewResponse(r.Msg, 100, ""))
	log.Printf("sip: outgoing call: %s offered, %s", choice.Codec, viaName(viaTrunk))
	s.setCallState(c)
	number := dial.Number
	go func() {
		err := s.cfg.Backend.Place(ctx, number)
		if ctx.Err() != nil {
			// The SIP side ended while Android was dialing (CANCEL, BYE, SIP stopping):
			// the dial may still have gone out, so it is ended too.
			end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.cfg.Backend.End(end); err != nil {
				log.Printf("sip: ending the abandoned dial: %s", model.MaskDigits(err.Error()))
			}
			return
		}
		if err != nil {
			log.Printf("sip: dial failed: %s", model.MaskDigits(err.Error()))
			s.do(func() {
				if s.call == c {
					c.finalCode = 503
					s.event(c, sip.EvPlaceFailed)
				}
			})
		}
	}()
}

func viaName(trunk bool) string {
	if trunk {
		return "from the PBX"
	}
	return "from a registered device"
}

// dialogResponse is a response in the call's dialog, with our Contact and an SDP body.
func (s *SIP) dialogResponse(c *sipCall, request *sip.Message, code int, body []byte) *sip.Message {
	resp := sip.NewResponse(request, code, c.localTag)
	resp.Add("Contact", s.contact(c.flow))
	resp.Add("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, INFO, UPDATE")
	if body != nil {
		resp.Add("Content-Type", "application/sdp")
		resp.Body = body
	}
	return resp
}

// contact is our Contact for a flow.
func (s *SIP) contact(flow sip.Source) string {
	t := ""
	if flow.Transport == "TCP" {
		t = ";transport=tcp"
	}
	return "<sip:scr01@" + sip.HostPort(flow.Local.Addr().String(), int(flow.Local.Port())) + t + ">"
}

// event feeds the call's state machine and runs what it says.
func (s *SIP) event(c *sipCall, ev sip.Event) {
	if c == nil || s.call != c {
		return
	}
	before := c.m.State
	actions := c.m.Next(ev)
	if c.m.State != before {
		log.Printf("sip: call %s -> %s", before, c.m.State)
	}
	for _, a := range actions {
		s.act(c, a)
	}
	if c.m.Done() {
		s.finish(c)
	}
}

// endCall ends the current call for ev (EvStop). Loop.
func (s *SIP) endCall(ev sip.Event) {
	if c := s.call; c != nil {
		s.event(c, ev)
	}
}

func (s *SIP) act(c *sipCall, a sip.Action) {
	switch a {
	case sip.ActStartPoller:
		s.startPoller(c)
	case sip.ActStopPoller:
		if c.poll != nil {
			c.poll()
			c.poll = nil
		}
	case sip.ActJoinMedia:
		s.join(c)
	case sip.ActRinging:
		_ = c.invite.Respond(s.dialogResponse(c, c.invite.Msg, 180, nil))
	case sip.ActProgress:
		_ = c.invite.Respond(s.dialogResponse(c, c.invite.Msg, 183, c.sdp))
	case sip.ActOK:
		c.connectedAt = time.Now()
		_ = c.invite.RespondOK(s.dialogResponse(c, c.invite.Msg, 200, c.sdp), func() {
			s.do(func() { s.event(c, sip.EvAckTimeout) })
		})
		s.saveOrphan(s.androidCall.GetId(), true)
		s.setCallState(c)
	case sip.ActFinal:
		s.final(c)
	case sip.ActTerminated:
		_ = c.invite.Respond(sip.NewResponse(c.invite.Msg, 487, c.localTag))
	case sip.ActStartUplink:
		c.uplink = true
		if c.connectedAt.IsZero() {
			c.connectedAt = time.Now()
		}
		if c.bridge != nil {
			c.bridge.SetUplink(true)
		}
	case sip.ActBye:
		s.bye(c)
	case sip.ActEndCall:
		backend := s.cfg.Backend
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := backend.End(ctx); err != nil {
				log.Printf("sip: ending the call failed: %s", model.MaskDigits(err.Error()))
			}
		}()
	case sip.ActAnswer:
		c.answeredAt = time.Now()
		backend := s.cfg.Backend
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := backend.Answer(ctx); err != nil {
				log.Printf("sip: answering failed: %s", model.MaskDigits(err.Error()))
			}
		}()
	case sip.ActAckBranch:
		s.ackBranch(c, c.answeredBy)
	case sip.ActCancelBranches:
		for _, b := range c.branches {
			if b != c.answeredBy && !b.failed && b.tx != nil {
				reason := ""
				if c.answeredBy != nil || busy(s.androidCall) {
					reason = `SIP;cause=200;text="Call completed elsewhere"`
				}
				b.tx.Cancel(reason)
			}
		}
	case sip.ActStopMedia:
		s.stopMedia(c)
	}
}

// final answers the SIP caller's INVITE with a failure: Android's cause when known.
func (s *SIP) final(c *sipCall) {
	if c.finalCode != 0 {
		_ = c.invite.Respond(sip.NewResponse(c.invite.Msg, c.finalCode, c.localTag))
		return
	}
	backend, invite, tag := s.cfg.Backend, c.invite, c.localTag
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		code := 480
		if p, err := backend.Precise(ctx); err == nil {
			code = sip.StatusForCause(p.PreciseCause, p.Cause)
		}
		log.Printf("sip: outgoing call ended before answer: %d", code)
		_ = invite.Respond(sip.NewResponse(invite.Msg, code, tag))
	}()
}

// startPoller reads the precise call state every 500 ms while the call dials.
func (s *SIP) startPoller(c *sipCall) {
	ctx, cancel := context.WithCancel(c.ctx)
	c.poll = cancel
	backend := s.cfg.Backend
	post := func(ev sip.Event) { s.do(func() { s.event(c, ev) }) }
	go func() {
		ticker := time.NewTicker(sipPreciseEvery)
		defer ticker.Stop()
		alerted := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			rctx, rcancel := context.WithTimeout(ctx, 3*time.Second)
			p, err := backend.Precise(rctx)
			rcancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil || !p.Known {
				log.Printf("sip: no precise call state: answering at media start")
				post(sip.EvNoPrecise)
				return
			}
			switch p.Foreground {
			case sip.PreciseAlerting:
				if !alerted {
					alerted = true
					post(sip.EvPreciseAlerting)
				}
			case sip.PreciseActive:
				post(sip.EvPreciseActive)
				return
			}
		}
	}()
}

// join attaches a bridge to the call's audio once it has media.
func (s *SIP) join(c *sipCall) {
	if c.leg != nil {
		return
	}
	audio := s.cfg.Audio
	go func() {
		ctx, cancel := context.WithTimeout(c.ctx, ringJoinWait)
		defer cancel()
		leg, err := audio.AttachSIP(ctx)
		s.do(func() {
			if err != nil {
				if s.call == c {
					log.Printf("sip: no call audio for the SIP leg")
					if c.m.State == sip.InAnswering {
						s.event(c, sip.EvNoMediaTimeout)
					}
				}
				return
			}
			if s.call != c || c.leg != nil {
				leg.Detach()
				return
			}
			s.connectBridge(c, leg)
		})
	}()
}

func bridgeCodec(c sip.Codec) voice.BridgeCodec {
	switch c {
	case sip.CodecAMRWB:
		return voice.BridgeAMRWB
	case sip.CodecEVS:
		return voice.BridgeEVS
	case sip.CodecOpus:
		return voice.BridgeOpus
	case sip.CodecG722:
		return voice.BridgeG722
	case sip.CodecPCMA:
		return voice.BridgePCMA
	}
	return voice.BridgePCMU
}

func (s *SIP) connectBridge(c *sipCall, leg SIPLeg) {
	media := c.media
	cfg := voice.BridgeConfig{
		Codec: bridgeCodec(c.choice.Codec), PT: uint8(c.choice.PT), OctetAlign: c.choice.OctetAlign,
		ModeSet: c.choice.ModeSet, EventPT: -1, CNPT: c.choice.CNPT, IMS: leg, Open: s.cfg.Open,
		Send:   media.send,
		Status: func(line string) { log.Printf("sip: %s", line) },
	}
	if c.choice.EventPT != 0 {
		cfg.EventPT = c.choice.EventPT
	}
	for _, alt := range c.choice.Alternates {
		cfg.Alternates = append(cfg.Alternates, voice.BridgePT{PT: uint8(alt.PT), Codec: bridgeCodec(alt.Codec), OctetAlign: alt.OctetAlign})
	}
	b := voice.NewBridge(cfg)
	ctx, cancel := context.WithCancel(c.ctx)
	c.leg, c.bridge, c.bridgeCancel = leg, b, cancel
	b.SetHold(c.hold)
	b.SetUplink(c.uplink)
	b.Start()
	media.attach(b)
	leg.Connect(b)
	go b.Run(ctx)
	go media.reports(ctx, b)
	go func() {
		select {
		case <-b.Started():
			s.do(func() {
				s.setCallState(c)
				s.event(c, sip.EvMediaStarted)
			})
		case <-ctx.Done():
		}
	}()
}

func (s *SIP) stopMedia(c *sipCall) {
	if c.bridgeCancel != nil {
		c.bridgeCancel()
		c.bridgeCancel = nil
	}
	if c.leg != nil {
		c.leg.Detach()
	}
	if c.media != nil {
		c.media.close()
	}
}

// bye sends BYE in the dialog (once).
func (s *SIP) bye(c *sipCall) {
	ep := s.endpoint()
	if ep == nil || c.callID == "" || c.remoteTag == "" {
		return
	}
	c.cseq++
	m := &sip.Message{Method: "BYE", RequestURI: c.remoteTarget}
	m.Add("From", c.localHeader)
	m.Add("To", c.remoteHeader)
	m.Add("Call-ID", c.callID)
	m.Add("CSeq", strconv.FormatUint(uint64(c.cseq), 10)+" BYE")
	tx, err := ep.Request(m, c.flow)
	if err != nil {
		return
	}
	go func() {
		for range tx.Responses {
		}
	}()
}

// finish forgets the call. Loop.
func (s *SIP) finish(c *sipCall) {
	if s.call != c {
		return
	}
	s.stopMedia(c)
	for _, b := range c.branches {
		if b.media != nil {
			b.media.close()
		}
	}
	if c.m.Outgoing && c.connectedAt.IsZero() && c.number != "" {
		// Android's call may come up after the SIP side gave up on it.
		s.abandoned = &sipAbandoned{number: c.number, until: time.Now().Add(sipOrphanWait)}
	}
	c.cancel()
	s.call = nil
	s.mu.Lock()
	s.callState = nil
	s.mu.Unlock()
	s.clearOrphan()
	log.Printf("sip: call over after %s", time.Since(c.since).Round(time.Second))
	s.changed()
}

// setCallState updates what State shows for the call.
func (s *SIP) setCallState(c *sipCall, notify ...bool) {
	state := &pb.SipCall{
		Direction: pb.SipCall_DIRECTION_INCOMING, Codec: pb.SipCodec(c.choice.Codec),
		SinceMs: c.since.UnixMilli(), ViaTrunk: c.viaTrunk,
	}
	if c.m.Outgoing {
		state.Direction = pb.SipCall_DIRECTION_OUTGOING
	}
	if c.bridge != nil {
		down, up := c.bridge.Passthrough()
		state.Passthrough = down && up
		state.Detail = c.choice.Describe(down && up)
	} else if c.choice.Codec != sip.CodecUnknown {
		state.Detail = c.choice.Codec.String()
	}
	s.mu.Lock()
	s.callState = state
	s.mu.Unlock()
	if len(notify) == 0 || notify[0] {
		s.changed()
	}
}

// checkCall ends calls whose media went quiet or ran too long. Loop, every 5 s.
func (s *SIP) checkCall() {
	c := s.call
	if c == nil {
		return
	}
	now := time.Now()
	switch c.m.State {
	case sip.Connected:
		last := c.connectedAt
		if c.bridge != nil {
			if rtp := c.bridge.LastRTP(); rtp.After(last) {
				last = rtp
			}
		}
		if (!c.hold && now.Sub(last) > sipMediaTimeout) || now.Sub(c.connectedAt) > sipMaxCallLength {
			log.Printf("sip: no RTP from the peer, or the call ran too long: ending it")
			s.event(c, sip.EvMediaTimeout)
		}
	case sip.InAnswering:
		if !c.answeredAt.IsZero() && now.Sub(c.answeredAt) > sipNoMediaAfter {
			s.event(c, sip.EvNoMediaTimeout)
		}
	}
	if c.bridge != nil {
		s.setCallState(c, false)
	}
}

// androidChanged takes the app's call state. Loop.
func (s *SIP) androidChanged(call *pb.Call) {
	prev := s.androidCall
	s.androidCall = call
	if prev.GetState() == call.GetState() {
		return
	}
	c := s.call
	switch call.GetState() {
	case pb.Call_STATE_ACTIVE:
		if c != nil {
			s.event(c, sip.EvAndroidActive)
		} else if s.endAbandoned(call) {
			log.Printf("sip: ending a call the SIP caller gave up on while it was dialed")
			s.act(&sipCall{}, sip.ActEndCall)
		} else {
			s.checkOrphan(call)
		}
	case pb.Call_STATE_IDLE:
		if c != nil {
			s.event(c, sip.EvAndroidIdle)
		}
	case pb.Call_STATE_RINGING:
		if (prev.GetState() == pb.Call_STATE_IDLE || prev.GetState() == pb.Call_STATE_UNSPECIFIED) && c == nil {
			s.ring(call)
		}
	}
}

// endAbandoned says whether an outgoing call Android reports active is one a SIP
// caller gave up on before it connected (same number, within 30 s). Loop.
func (s *SIP) endAbandoned(call *pb.Call) bool {
	a := s.abandoned
	s.abandoned = nil
	return a != nil && !call.GetIncoming() && time.Now().Before(a.until) && sameNumber(a.number, call.GetNumber())
}

// checkOrphan ends a VoLTE call that a SIP call carried when the companion died, if no
// SIP dialog took it up in 30 s.
func (s *SIP) checkOrphan(call *pb.Call) {
	orphan := s.orphan
	if orphan == nil || call.GetId() != orphan.CallID {
		return
	}
	s.orphan = nil
	time.AfterFunc(sipOrphanWait, func() {
		s.do(func() {
			if s.call == nil && s.androidCall.GetState() == pb.Call_STATE_ACTIVE && s.androidCall.GetId() == orphan.CallID {
				log.Printf("sip: ending a call left over from a SIP call before a restart")
				s.act(&sipCall{}, sip.ActEndCall)
			}
		})
	})
}

// ring invites the SIP targets to an incoming VoLTE call.
func (s *SIP) ring(call *pb.Call) {
	settings := s.Settings()
	if !settings.Enabled || settings.NoIncoming || s.cfg.Audio == nil || !s.cfg.Audio.Carries() {
		return
	}
	s.mu.Lock()
	trunk := s.trunk
	s.mu.Unlock()
	var bindings []sip.Binding
	if settings.Registrar {
		bindings = s.registrar.Bindings()
	}
	trunkReady := trunk != nil && trunk.ready()
	if len(bindings) == 0 && !trunkReady {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &sipCall{m: sip.NewIncoming(), ctx: ctx, cancel: cancel, since: time.Now()}
	s.call = c
	s.abandoned = nil
	shell := s.cfg.Shell
	go func() {
		ims := sip.IMSMedia{Codec: sip.CodecAMRWB}
		if shell != nil {
			rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
			if out, err := shell(rctx, sip.IMSMediaCommand); err == nil {
				ims = sip.ParseIMSMedia(out)
			}
			rcancel()
		}
		s.do(func() {
			if s.call != c || c.m.State != sip.InRinging {
				return
			}
			c.ims = ims
			s.sendBranches(c, call, bindings, trunk)
		})
	}()
}

func (s *SIP) sendBranches(c *sipCall, call *pb.Call, bindings []sip.Binding, trunk *trunkClient) {
	ep := s.endpoint()
	if ep == nil {
		s.event(c, sip.EvBranchesFailed)
		return
	}
	type target struct {
		dst      sip.Source
		uri      string
		viaTrunk bool
		domain   string
	}
	var targets []target
	for _, b := range bindings {
		targets = append(targets, target{dst: b.Source, uri: b.Contact})
	}
	if trunk != nil && trunk.ready() {
		flow, uri, domain := trunk.inbound()
		targets = append(targets, target{dst: flow, uri: uri, viaTrunk: true, domain: domain})
	}
	for _, t := range targets {
		media, err := s.newMedia(t.dst.Local.Addr(), t.dst.Remote.Addr())
		if err != nil {
			continue
		}
		local := sip.Local{Addr: t.dst.Local.Addr().String(), Port: int(media.local.Port()), Order: s.order(),
			Opus: s.opus(), SessionID: uint64(time.Now().UnixNano() & 0x7fffffffffff), Version: 1}
		host := t.domain
		if host == "" {
			host = t.dst.Local.Addr().String()
			if t.dst.Local.Addr().Is6() {
				host = "[" + host + "]"
			}
		}
		m := &sip.Message{Method: "INVITE", RequestURI: t.uri}
		from := callerID(call.GetNumber(), host)
		m.Add("From", from+";tag="+sip.NewTag())
		m.Add("To", "<"+t.uri+">")
		m.Add("Call-ID", sip.NewCallID())
		m.Add("CSeq", "1 INVITE")
		m.Add("Contact", s.contact(t.dst))
		if strings.Contains(from, "anonymous.invalid") {
			m.Add("Privacy", "id")
		} else {
			m.Add("P-Asserted-Identity", from)
		}
		m.Add("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, INFO, UPDATE")
		m.Add("Content-Type", "application/sdp")
		m.Body = sip.Offer(local, c.ims)
		b := &sipBranch{invite: m, dst: t.dst, media: media, local: local, viaTrunk: t.viaTrunk}
		tx, err := ep.Request(m, t.dst)
		if err != nil {
			media.close()
			continue
		}
		b.tx = tx
		b.invite = tx.Message()
		c.branches = append(c.branches, b)
		go s.watchBranch(c, b, tx)
	}
	log.Printf("sip: incoming call rung to %d SIP targets", len(c.branches))
	if len(c.branches) == 0 {
		s.event(c, sip.EvBranchesFailed)
	}
}

// callerID is From for an incoming call: the number (never logged), or anonymous.
func callerID(number, host string) string {
	digits := strings.TrimPrefix(number, "+")
	ok := digits != ""
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			ok = false
		}
	}
	if !ok {
		return `"Anonymous" <sip:anonymous@anonymous.invalid>`
	}
	display := strings.NewReplacer(`"`, "", `\`, "").Replace(model.FormatPhoneNumber(number))
	return `"` + display + `" <sip:` + number + `@` + host + `>`
}

func (s *SIP) watchBranch(c *sipCall, b *sipBranch, tx *sip.ClientTx) {
	for resp := range tx.Responses {
		if resp.StatusCode < 200 {
			continue
		}
		resp := resp
		s.do(func() { s.branchFinal(c, b, resp) })
		return
	}
}

// branchFinal takes a branch's final response. Loop.
func (s *SIP) branchFinal(c *sipCall, b *sipBranch, resp *sip.Message) {
	if resp.StatusCode >= 300 {
		if (resp.StatusCode == 401 || resp.StatusCode == 407) && b.viaTrunk && !b.authed && s.call == c && c.m.State == sip.InRinging {
			s.mu.Lock()
			trunk := s.trunk
			s.mu.Unlock()
			if trunk != nil {
				if retry := trunk.authorize(b.invite, resp); retry != nil {
					b.authed = true
					if ep := s.endpoint(); ep != nil {
						if tx, err := ep.Request(retry, b.dst); err == nil {
							b.tx, b.invite = tx, tx.Message()
							go s.watchBranch(c, b, tx)
							return
						}
					}
				}
			}
		}
		b.failed = true
		b.media.close()
		if s.call == c {
			all := true
			for _, other := range c.branches {
				all = all && other.failed
			}
			if all {
				s.event(c, sip.EvBranchesFailed)
			}
		}
		return
	}
	b.response = resp
	if s.call != c || c.m.State != sip.InRinging || c.answeredBy != nil {
		// A late 2xx: ACK it, then BYE that branch.
		s.ackAndBye(b, resp)
		return
	}
	choice, err := sip.ReadAnswer(resp.Body, b.local, c.ims)
	if err != nil {
		s.ackAndBye(b, resp)
		b.failed = true
		return
	}
	b.media.setRemote(choice)
	to := resp.Get("To")
	c.callID = b.invite.CallID()
	c.localTag = b.invite.FromTag()
	c.remoteTag = resp.ToTag()
	c.localHeader = b.invite.Get("From")
	c.remoteHeader = to
	c.remoteTarget = b.invite.RequestURI
	if a, err := sip.ParseAddress(resp.Get("Contact")); err == nil && !a.Star {
		c.remoteTarget = a.Raw
	}
	c.flow, c.viaTrunk, c.local, c.sdp, c.choice = b.dst, b.viaTrunk, b.local, b.invite.Body, choice
	c.media = b.media
	n, _, _ := b.invite.CSeq()
	c.cseq = n
	c.answeredBy = b
	log.Printf("sip: incoming call answered over SIP: %s", choice.Codec)
	s.event(c, sip.EvBranchAnswered)
	s.saveOrphan(s.androidCall.GetId(), false)
	s.setCallState(c)
}

// ackBranch ACKs the answering branch's 2xx (again for each retransmission).
func (s *SIP) ackBranch(c *sipCall, b *sipBranch) {
	if b == nil || b.response == nil {
		return
	}
	ep := s.endpoint()
	if ep == nil {
		return
	}
	n, _, _ := b.invite.CSeq()
	ack := &sip.Message{Method: "ACK", RequestURI: c.remoteTarget}
	ack.Add("From", b.invite.Get("From"))
	ack.Add("To", b.response.Get("To"))
	ack.Add("Call-ID", b.invite.CallID())
	ack.Add("CSeq", strconv.FormatUint(uint64(n), 10)+" ACK")
	if sent, err := ep.Stateless(ack, b.dst); err == nil {
		b.tx.SetAck(sent)
	}
}

// ackAndBye ends a branch that answered too late.
func (s *SIP) ackAndBye(b *sipBranch, resp *sip.Message) {
	ep := s.endpoint()
	if ep == nil {
		return
	}
	target := b.invite.RequestURI
	if a, err := sip.ParseAddress(resp.Get("Contact")); err == nil && !a.Star {
		target = a.Raw
	}
	n, _, _ := b.invite.CSeq()
	ack := &sip.Message{Method: "ACK", RequestURI: target}
	ack.Add("From", b.invite.Get("From"))
	ack.Add("To", resp.Get("To"))
	ack.Add("Call-ID", b.invite.CallID())
	ack.Add("CSeq", strconv.FormatUint(uint64(n), 10)+" ACK")
	if sent, err := ep.Stateless(ack, b.dst); err == nil {
		b.tx.SetAck(sent)
	}
	bye := &sip.Message{Method: "BYE", RequestURI: target}
	bye.Add("From", b.invite.Get("From"))
	bye.Add("To", resp.Get("To"))
	bye.Add("Call-ID", b.invite.CallID())
	bye.Add("CSeq", strconv.FormatUint(uint64(n+1), 10)+" BYE")
	if tx, err := ep.Request(bye, b.dst); err == nil {
		go func() {
			for range tx.Responses {
			}
		}()
	}
	if b.media != nil {
		b.media.close()
	}
}
