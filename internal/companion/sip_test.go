//go:build companion

package companion

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/android"
	"github.com/Alex4386/scr01tray/internal/sip"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

var sipTimingOnce sync.Once

const sipTestPassword = "correct horse battery staple"

// fakeSIPBackend is the phone: dialing, answering and ending go to the test, which
// reports Android's call states back through SetCall.
type fakeSIPBackend struct {
	s        atomic.Pointer[SIP]
	placed   chan string
	answered atomic.Int32
	ended    atomic.Int32
	precise  atomic.Int32 // foreground state
	cause    atomic.Int32 // precise disconnect cause
	noState  atomic.Bool
}

func (b *fakeSIPBackend) Place(_ context.Context, number string) error {
	b.placed <- number
	return nil
}

func (b *fakeSIPBackend) Answer(context.Context) error {
	b.answered.Add(1)
	return nil
}

func (b *fakeSIPBackend) End(context.Context) error {
	b.ended.Add(1)
	if s := b.s.Load(); s != nil {
		s.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	}
	return nil
}

func (b *fakeSIPBackend) Precise(context.Context) (android.PreciseCall, error) {
	if b.noState.Load() {
		return android.PreciseCall{}, nil
	}
	return android.PreciseCall{Foreground: int(b.precise.Load()), Cause: -1, PreciseCause: int(b.cause.Load()), Known: true}, nil
}

// fakeLeg is the VoLTE call's audio: it sends AMR-WB frames (and a 1 kHz tone as PCM
// while the PCM path is on) every 20 ms, and keeps what the bridge sends it.
type fakeLeg struct {
	mu      sync.Mutex
	pcmOn   bool
	clients int
	written [][]byte
	queued  [][]byte
	frames  []voice.Frame
	stop    chan struct{}
	once    sync.Once
	ended   chan struct{}
}

func (l *fakeLeg) Format() voice.PayloadFormat { return voice.FormatBandwidthEfficient }
func (l *fakeLeg) SetPCM(on bool)              { l.mu.Lock(); l.pcmOn = on; l.mu.Unlock() }
func (l *fakeLeg) WritePCM(pcm []byte) {
	l.mu.Lock()
	l.written = append(l.written, append([]byte(nil), pcm...))
	l.mu.Unlock()
}
func (l *fakeLeg) QueueUplink(p []byte) {
	l.mu.Lock()
	l.queued = append(l.queued, append([]byte(nil), p...))
	l.mu.Unlock()
}
func (l *fakeLeg) Clients() int           { l.mu.Lock(); defer l.mu.Unlock(); return l.clients }
func (l *fakeLeg) Ended() <-chan struct{} { return l.ended }
func (l *fakeLeg) Detach()                { l.once.Do(func() { close(l.stop); close(l.ended) }) }

func (l *fakeLeg) Connect(b *voice.Bridge) {
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		n := 0
		for {
			select {
			case <-l.stop:
				return
			case <-ticker.C:
			}
			b.Tap(voice.Tap{PT: 104, Parsed: true, Format: voice.FormatBandwidthEfficient, CMR: 15, Frames: l.frames})
			l.mu.Lock()
			on := l.pcmOn
			l.mu.Unlock()
			if on {
				samples := make([]int16, voice.FrameSamples)
				for i := range samples {
					samples[i] = int16(8000 * math.Sin(2*math.Pi*1000*float64(n)/16000))
					n++
				}
				b.PCM(voice.Bytes(samples))
			}
		}
	}()
}

func (l *fakeLeg) counts() (written, queued int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.written), len(l.queued)
}

type fakeSIPAudio struct {
	mu   sync.Mutex
	legs []*fakeLeg
}

func (*fakeSIPAudio) Carries() bool { return true }

func (a *fakeSIPAudio) AttachSIP(context.Context) (SIPLeg, error) {
	frame := voice.Frame{Type: 2, Good: true, Data: bytes.Repeat([]byte{0x5a}, 32)}
	frame.Data[31] &= 0xf8
	leg := &fakeLeg{stop: make(chan struct{}), ended: make(chan struct{}), frames: []voice.Frame{frame}}
	a.mu.Lock()
	a.legs = append(a.legs, leg)
	a.mu.Unlock()
	return leg, nil
}

func (a *fakeSIPAudio) leg() *fakeLeg {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.legs) == 0 {
		return nil
	}
	return a.legs[len(a.legs)-1]
}

type pcmTestCodec struct{}

func (pcmTestCodec) Process([]byte) ([][]byte, error) {
	return [][]byte{make([]byte, voice.FramePCMBytes)}, nil
}
func (pcmTestCodec) Close() error { return nil }

// sipRig is a SIP service on 127.0.0.1 and a test UA.
type sipRig struct {
	t       *testing.T
	s       *SIP
	backend *fakeSIPBackend
	audio   *fakeSIPAudio
	server  sip.Source // the UA's flow to the service
	ua      *sip.Endpoint
	inbox   chan *sip.Request
	port    uint16
	wifi    atomic.Bool
}

func freePort(t *testing.T) uint16 {
	t.Helper()
	for i := 0; i < 20; i++ {
		u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			continue
		}
		port := u.LocalAddr().(*net.UDPAddr).Port
		_ = u.Close()
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = l.Close()
			return uint16(port)
		}
	}
	t.Fatal("no free port")
	return 0
}

func newSIPRig(t *testing.T) *sipRig {
	t.Helper()
	// Set once and kept: transaction goroutines may outlive a test.
	sipTimingOnce.Do(func() { sip.T1, sipPreciseEvery = 20*time.Millisecond, 20*time.Millisecond })
	r := &sipRig{t: t, backend: &fakeSIPBackend{placed: make(chan string, 4)}, audio: &fakeSIPAudio{},
		inbox: make(chan *sip.Request, 16)}
	r.wifi.Store(true)
	r.s = NewSIP(SIPConfig{
		DataDir: t.TempDir(), Backend: r.backend, Audio: r.audio, RootBuild: true,
		Open:      func(voice.CodecKind, int) (voice.Codec, int, error) { return pcmTestCodec{}, 16000, nil },
		Addresses: func(bool) []netip.Addr { return []netip.Addr{netip.MustParseAddr("127.0.0.1")} },
		WifiPeer:  func(_, _ netip.AddrPort) bool { return r.wifi.Load() },
	})
	r.backend.s.Store(r.s)
	t.Cleanup(r.s.Stop)
	r.port = freePort(t)
	rtpMin := 30000 + uint32(r.port%200)*100
	if _, err := r.s.Set(t.Context(), &pb.SipSettings{
		Enabled: true, Registrar: true, Username: "alice", Password: sipTestPassword, Port: uint32(r.port),
		RtpPortMin: rtpMin, RtpPortMax: rtpMin + 98,
	}); err != nil {
		t.Fatal(err)
	}
	r.ua = sip.NewEndpoint(sip.EndpointConfig{Handle: func(req *sip.Request) {
		select {
		case r.inbox <- req:
		default:
		}
	}})
	t.Cleanup(r.ua.Close)
	local, err := r.ua.ListenUDP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	r.server = sip.Source{Transport: "UDP", Local: local, Remote: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), r.port)}
	return r
}

// final sends a request and waits for its final response (nil: none came).
func (r *sipRig) final(m *sip.Message) (*sip.Message, *sip.ClientTx) {
	r.t.Helper()
	tx, err := r.ua.Request(m, r.server)
	if err != nil {
		r.t.Fatal(err)
	}
	var last *sip.Message
	timeout := time.After(10 * time.Second)
	for {
		select {
		case resp, ok := <-tx.Responses:
			if !ok {
				return last, tx
			}
			if resp.StatusCode >= 200 {
				last = resp
			}
		case <-timeout:
			r.t.Fatal("no final response")
		}
	}
}

func (r *sipRig) uri(user string) string {
	return "sip:" + user + "@127.0.0.1:" + fmt.Sprint(r.port)
}

func (r *sipRig) register(password string) *sip.Message {
	build := func() *sip.Message {
		m := &sip.Message{Method: "REGISTER", RequestURI: "sip:127.0.0.1:" + fmt.Sprint(r.port)}
		m.Add("From", "<sip:alice@127.0.0.1>;tag=reg1")
		m.Add("To", "<sip:alice@127.0.0.1>")
		m.Add("Call-ID", "reg-call")
		m.Add("CSeq", "1 REGISTER")
		m.Add("Contact", "<sip:alice@"+r.server.Local.String()+">;expires=600")
		return m
	}
	resp, _ := r.final(build())
	if resp == nil || resp.StatusCode != 401 {
		return resp
	}
	m := build()
	m.Set("CSeq", "2 REGISTER")
	m.Add("Authorization", authorization(r.t, resp, "REGISTER", m.RequestURI, password))
	resp, _ = r.final(m)
	return resp
}

func authorization(t *testing.T, resp *sip.Message, method, uri, password string) string {
	t.Helper()
	for _, v := range resp.Values("WWW-Authenticate") {
		if ch, ok := sip.ParseChallenge(v); ok && ch.Algorithm == sip.MD5 {
			return ch.Authorization(method, uri, "alice", password, 1)
		}
	}
	t.Fatal("no MD5 challenge")
	return ""
}

func g722Offer(port int) []byte {
	return []byte(fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"+
		"m=audio %d RTP/AVP 9 0 101\r\na=rtpmap:9 G722/8000\r\na=rtpmap:0 PCMU/8000\r\n"+
		"a=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\na=sendrecv\r\n", port))
}

// invite sends an authenticated INVITE and returns its transaction after the 100.
func (r *sipRig) invite(callID, number string, offer []byte) *sip.ClientTx {
	r.t.Helper()
	build := func(cseq int) *sip.Message {
		m := &sip.Message{Method: "INVITE", RequestURI: r.uri(number)}
		m.Add("From", "<sip:alice@127.0.0.1>;tag=from-"+callID)
		m.Add("To", "<"+r.uri(number)+">")
		m.Add("Call-ID", callID)
		m.Add("CSeq", fmt.Sprintf("%d INVITE", cseq))
		m.Add("Contact", "<sip:alice@"+r.server.Local.String()+">")
		m.Add("Content-Type", "application/sdp")
		m.Body = offer
		return m
	}
	first, _ := r.final(build(1))
	if first == nil || first.StatusCode != 401 {
		r.t.Fatalf("INVITE without credentials: %v", first)
	}
	m := build(2)
	m.Add("Authorization", authorization(r.t, first, "INVITE", m.RequestURI, sipTestPassword))
	tx, err := r.ua.Request(m, r.server)
	if err != nil {
		r.t.Fatal(err)
	}
	return tx
}

// next waits for a response of the transaction with code.
func next(t *testing.T, tx *sip.ClientTx, code int) *sip.Message {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case resp, ok := <-tx.Responses:
			if !ok {
				t.Fatalf("closed waiting for %d", code)
			}
			if resp.StatusCode == code {
				return resp
			}
			if resp.StatusCode >= 200 {
				t.Fatalf("got %d %s waiting for %d (%s)", resp.StatusCode, resp.Reason, code, resp.Get("Warning"))
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %d", code)
		}
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *sipRig) ack(tx *sip.ClientTx, ok *sip.Message) {
	m := &sip.Message{Method: "ACK", RequestURI: r.uri("x")}
	sent := tx.Message()
	m.Add("From", sent.Get("From"))
	m.Add("To", ok.Get("To"))
	m.Add("Call-ID", sent.CallID())
	n, _, _ := sent.CSeq()
	m.Add("CSeq", fmt.Sprintf("%d ACK", n))
	if _, err := r.ua.Stateless(m, r.server); err != nil {
		r.t.Fatal(err)
	}
}

func (r *sipRig) bye(tx *sip.ClientTx, ok *sip.Message) *sip.Message {
	m := &sip.Message{Method: "BYE", RequestURI: r.uri("x")}
	sent := tx.Message()
	m.Add("From", sent.Get("From"))
	m.Add("To", ok.Get("To"))
	m.Add("Call-ID", sent.CallID())
	m.Add("CSeq", "10 BYE")
	resp, _ := r.final(m)
	return resp
}

func tonePowerAt(x []int16, freq float64) float64 {
	k := 2 * math.Cos(2*math.Pi*freq/16000)
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + k*s1 - s2
		s2, s1 = s1, s0
	}
	return math.Sqrt(s1*s1+s2*s2-k*s1*s2) / float64(len(x)) * 2
}

func TestSIPRegisterAndGuard(t *testing.T) {
	r := newSIPRig(t)
	if resp := r.register(sipTestPassword); resp == nil || resp.StatusCode != 200 || !strings.Contains(resp.Get("Contact"), "expires=") {
		t.Fatalf("register: %v", resp)
	}
	state := r.s.State(t.Context())
	if len(state.Registrations) != 1 || !state.Running || state.Settings.Password != "" || !state.Settings.PasswordSet {
		t.Fatalf("%+v", state)
	}
	// Not from the Wi‑Fi side: no answer at all.
	r.wifi.Store(false)
	if resp := r.register(sipTestPassword); resp == nil || resp.StatusCode != 408 {
		t.Fatalf("outside source answered: %v", resp)
	}
	r.wifi.Store(true)
	for i := 0; i < sip.GuardFreeTries; i++ {
		if resp := r.register("wrong password!!"); resp == nil || resp.StatusCode != 403 {
			t.Fatalf("wrong password %d: %v", i, resp)
		}
	}
	if resp := r.register(sipTestPassword); resp == nil || resp.StatusCode != 408 {
		t.Fatalf("held source answered: %v", resp)
	}
	if n := r.s.State(t.Context()).AuthFailuresLastHour; n != sip.GuardFreeTries {
		t.Fatal("failures", n)
	}
}

func TestSIPSettings(t *testing.T) {
	s := NewSIP(SIPConfig{DataDir: t.TempDir(), Backend: &fakeSIPBackend{}, Audio: &fakeSIPAudio{},
		Addresses: func(bool) []netip.Addr { return nil }})
	defer s.Stop()
	if _, err := s.Set(t.Context(), &pb.SipSettings{Enabled: true, Registrar: true, Username: "a", Password: sipTestPassword}); err == nil {
		t.Fatal("enabled without the root build")
	}
	s.cfg.RootBuild = true
	for name, settings := range map[string]*pb.SipSettings{
		"short password": {Username: "a", Password: "short"},
		"bad username":   {Username: "a b", Password: sipTestPassword},
		"bad source":     {Username: "a", Password: sipTestPassword, AllowedSources: []string{"nope"}},
		"no account":     {Enabled: true, Registrar: true},
		"no mode":        {Enabled: true, Username: "a", Password: sipTestPassword},
		"bad rtp":        {Username: "a", Password: sipTestPassword, RtpPortMin: 5000, RtpPortMax: 5010},
	} {
		if _, err := s.Set(t.Context(), settings); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := s.Set(t.Context(), &pb.SipSettings{Username: "a", Password: sipTestPassword}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(t.Context(), &pb.SipSettings{Username: "b"}); err == nil {
		t.Fatal("username changed without the password")
	}
	// Reloaded from disk: no password in the file, HA1 kept.
	again := NewSIP(SIPConfig{DataDir: s.cfg.DataDir, Backend: &fakeSIPBackend{}, Audio: &fakeSIPAudio{}})
	defer again.Stop()
	if st := again.Settings(); !st.PasswordSet || st.Username != "a" || st.Port != 5060 {
		t.Fatalf("%+v", st)
	}
	data, _ := os.ReadFile(s.path(sipFile))
	if bytes.Contains(data, []byte(sipTestPassword)) {
		t.Fatal("password stored")
	}
}

func TestSIPOutgoingCall(t *testing.T) {
	r := newSIPRig(t)
	rtp, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer rtp.Close()
	rtpPort := rtp.LocalAddr().(*net.UDPAddr).Port
	tx := r.invite("out-1", "010-1234-5678", g722Offer(rtpPort))
	next(t, tx, 100)
	select {
	case number := <-r.backend.placed:
		if number != "01012345678" {
			t.Fatal(number)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not dialed")
	}
	// A second INVITE while the call is up: busy.
	busyTx := r.invite("out-2", "01099998888", g722Offer(rtpPort+2))
	next(t, busyTx, 486)

	r.backend.precise.Store(sip.PreciseDialing)
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE, Id: "call-1"})
	// Media starts (the fake leg's first packet): 183 with the SDP.
	progress := next(t, tx, 183)
	if !strings.Contains(string(progress.Body), "G722/8000") || strings.Contains(string(progress.Body), "PCMU") {
		t.Fatalf("183 SDP:\n%s", progress.Body)
	}
	r.backend.precise.Store(sip.PreciseActive)
	ok := next(t, tx, 200)
	if string(ok.Body) != string(progress.Body) {
		t.Fatal("200 SDP differs from 183")
	}
	r.ack(tx, ok)

	// Downlink: G.722 with the fake call's 1 kHz tone.
	_ = rtp.SetReadDeadline(time.Now().Add(5 * time.Second))
	dec := voice.NewG722Decoder()
	var heard []int16
	buf := make([]byte, 2048)
	var peer *net.UDPAddr
	for len(heard) < 16000/2 {
		n, from, err := rtp.ReadFromUDP(buf)
		if err != nil {
			t.Fatal("no RTP from the companion", err)
		}
		pkt, err := voice.Parse(buf[:n])
		if err != nil || pkt.PayloadType != 9 {
			t.Fatalf("pt %d %v", pkt.PayloadType, err)
		}
		peer = from
		heard = append(heard, dec.Decode(pkt.Payload)...)
	}
	if p := tonePowerAt(heard[len(heard)/2:], 1000); p < 2000 {
		t.Fatalf("tone not heard: %.0f", p)
	}
	// Uplink: our G.722 reaches the call's mix.
	enc := voice.NewG722Encoder()
	before, _ := r.audio.leg().counts()
	for i := 0; i < 10; i++ {
		samples := make([]int16, 320)
		pkt := voice.Packet{PayloadType: 9, Seq: uint16(i), Timestamp: uint32(160 * i), SSRC: 7, Payload: enc.Encode(samples)}
		_, _ = rtp.WriteToUDP(pkt.Marshal(), peer)
	}
	waitUntil(t, "uplink PCM", func() bool { w, _ := r.audio.leg().counts(); return w >= before+10 })
	// RFC 4733 "5": an in-band tone into the call.
	before, _ = r.audio.leg().counts()
	for i := 0; i < 4; i++ {
		ev := voice.TelephoneEvent{Event: 5, End: i == 3, Duration: uint16(160 * (i + 1))}
		pkt := voice.Packet{PayloadType: 101, Seq: uint16(20 + i), Timestamp: 4000, SSRC: 7, Payload: ev.Marshal()}
		_, _ = rtp.WriteToUDP(pkt.Marshal(), peer)
	}
	waitUntil(t, "DTMF tone", func() bool { w, _ := r.audio.leg().counts(); return w >= before+5 })
	leg := r.audio.leg()
	leg.mu.Lock()
	tone := voice.Samples(leg.written[before+2])
	leg.mu.Unlock()
	if tonePowerAt(tone, 770) < 1000 || tonePowerAt(tone, 1336) < 1000 {
		t.Fatal("not a 5")
	}
	if st := r.s.State(t.Context()); st.Call == nil || st.Call.Codec != pb.SipCodec_SIP_CODEC_G722 || st.CallsLastHour != 1 {
		t.Fatalf("%+v", st.Call)
	}
	if resp := r.bye(tx, ok); resp == nil || resp.StatusCode != 200 {
		t.Fatalf("BYE: %v", resp)
	}
	waitUntil(t, "EndCall", func() bool { return r.backend.ended.Load() == 1 })
	waitUntil(t, "call over", func() bool { return r.s.State(t.Context()).Call == nil })
}

func TestSIPOutgoingCancelAndBusy(t *testing.T) {
	r := newSIPRig(t)
	tx := r.invite("c-1", "01012345678", g722Offer(40000))
	next(t, tx, 100)
	<-r.backend.placed
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	time.Sleep(50 * time.Millisecond)
	tx.Cancel("")
	next(t, tx, 487)
	waitUntil(t, "EndCall", func() bool { return r.backend.ended.Load() == 1 })
	waitUntil(t, "call over", func() bool { return r.s.State(t.Context()).Call == nil })

	// CANCEL before Android reports the dial: the call that comes up late is ended.
	tx = r.invite("c-5", "01012345678", g722Offer(40006))
	next(t, tx, 100)
	<-r.backend.placed
	tx.Cancel("")
	next(t, tx, 487)
	waitUntil(t, "call over", func() bool { return r.s.State(t.Context()).Call == nil })
	ended := r.backend.ended.Load()
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE, Number: "010-1234-5678"})
	waitUntil(t, "late call ended", func() bool { return r.backend.ended.Load() > ended })
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	time.Sleep(50 * time.Millisecond)

	// The far side is busy: Android ends the call with cause 17 -> 486.
	tx = r.invite("c-2", "01012345678", g722Offer(40002))
	next(t, tx, 100)
	<-r.backend.placed
	r.backend.precise.Store(sip.PreciseDialing)
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE})
	time.Sleep(50 * time.Millisecond)
	r.backend.cause.Store(17)
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	next(t, tx, 486)

	// Refused by policy, never dialled.
	tx = r.invite("c-3", "**21*01012345678#", g722Offer(40004))
	next(t, tx, 484)
	tx = r.invite("c-4", "112", g722Offer(40004))
	if resp := next(t, tx, 380); !strings.Contains(resp.Get("Warning"), "emergency") {
		t.Fatal(resp.Get("Warning"))
	}
	select {
	case n := <-r.backend.placed:
		t.Fatal("dialled", n)
	default:
	}
}

const amrAnswer = "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
	"m=audio %d RTP/AVP 97\r\na=rtpmap:97 AMR-WB/16000\r\na=fmtp:97 octet-align=1\r\na=sendrecv\r\n"

func TestSIPIncomingCall(t *testing.T) {
	r := newSIPRig(t)
	if resp := r.register(sipTestPassword); resp == nil || resp.StatusCode != 200 {
		t.Fatal("register", resp)
	}
	rtp, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer rtp.Close()
	rtpPort := rtp.LocalAddr().(*net.UDPAddr).Port

	r.s.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true, Number: "01055556666", Id: "in-1"})
	var invite *sip.Request
	select {
	case invite = <-r.inbox:
	case <-time.After(5 * time.Second):
		t.Fatal("no INVITE")
	}
	if invite.Msg.Method != "INVITE" || !strings.Contains(invite.Msg.Get("From"), "01055556666") {
		t.Fatalf("%s %s", invite.Msg.Method, invite.Msg.Get("From"))
	}
	if !strings.Contains(string(invite.Msg.Body), "m=audio") || !strings.Contains(string(invite.Msg.Body), " RTP/AVP 96 97 ") {
		t.Fatalf("offer:\n%s", invite.Msg.Body)
	}
	_ = invite.Respond(sip.NewResponse(invite.Msg, 180, "uatag"))
	ok := sip.NewResponse(invite.Msg, 200, "uatag")
	ok.Add("Contact", "<sip:alice@"+r.server.Local.String()+">")
	ok.Add("Content-Type", "application/sdp")
	ok.Body = []byte(fmt.Sprintf(amrAnswer, rtpPort))
	acked := make(chan struct{})
	go func() {
		for req := range r.inbox {
			if req.Msg.Method == "ACK" {
				close(acked)
				return
			}
		}
	}()
	_ = invite.RespondOK(ok, nil)
	select {
	case <-acked:
	case <-time.After(5 * time.Second):
		t.Fatal("no ACK")
	}
	waitUntil(t, "answer", func() bool { return r.backend.answered.Load() == 1 })
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE, Incoming: true, Id: "in-1"})

	// Downlink AMR-WB passed through, repacked octet-aligned, frames byte-equal.
	_ = rtp.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	n, peer, err := rtp.ReadFromUDP(buf)
	if err != nil {
		t.Fatal("no RTP", err)
	}
	pkt, _ := voice.Parse(buf[:n])
	_, frames, err := voice.ParseOctetAligned(pkt.Payload)
	leg := r.audio.leg()
	if err != nil || pkt.PayloadType != 97 || len(frames) != 1 || !bytes.Equal(frames[0].Data, leg.frames[0].Data) {
		t.Fatalf("pt %d frames %v %v", pkt.PayloadType, frames, err)
	}
	// Uplink: our octet-aligned frames reach the IMS queue in its format.
	for i := 0; i < 3; i++ {
		p := voice.Packet{PayloadType: 97, Seq: uint16(i), Timestamp: uint32(320 * i), SSRC: 5, Payload: voice.PackOctetAligned(15, leg.frames)}
		_, _ = rtp.WriteToUDP(p.Marshal(), peer)
	}
	waitUntil(t, "passthrough uplink", func() bool { _, q := leg.counts(); return q >= 3 })
	leg.mu.Lock()
	_, up, err := voice.ParseBandwidthEfficient(leg.queued[0])
	pcm := leg.pcmOn
	leg.mu.Unlock()
	if err != nil || !bytes.Equal(up[0].Data, leg.frames[0].Data) || pcm {
		t.Fatalf("uplink frame %v pcm=%t", err, pcm)
	}
	st := r.s.State(t.Context())
	if st.Call == nil || !st.Call.Passthrough || st.Call.Direction != pb.SipCall_DIRECTION_INCOMING {
		t.Fatalf("%+v", st.Call)
	}
	// A client joins: the uplink is decoded into the mix, no more passthrough frames.
	leg.mu.Lock()
	leg.clients = 1
	leg.mu.Unlock()
	_, queued := leg.counts()
	for i := 3; i < 6; i++ {
		p := voice.Packet{PayloadType: 97, Seq: uint16(i), Timestamp: uint32(320 * i), SSRC: 5, Payload: voice.PackOctetAligned(15, leg.frames)}
		_, _ = rtp.WriteToUDP(p.Marshal(), peer)
	}
	waitUntil(t, "decoded uplink", func() bool { w, _ := leg.counts(); return w >= 3 })
	if _, q := leg.counts(); q != queued {
		t.Fatal("passthrough frames after a client joined")
	}
	// Android ends the call: the SIP leg gets a BYE.
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_IDLE})
	select {
	case req := <-r.inbox:
		if req.Msg.Method != "BYE" {
			t.Fatal(req.Msg.Method)
		}
		_ = req.Respond(sip.NewResponse(req.Msg, 200, ""))
	case <-time.After(5 * time.Second):
		t.Fatal("no BYE")
	}
}

func TestSIPIncomingAnsweredElsewhere(t *testing.T) {
	r := newSIPRig(t)
	if resp := r.register(sipTestPassword); resp == nil || resp.StatusCode != 200 {
		t.Fatal("register", resp)
	}
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_RINGING, Incoming: true, Number: ""})
	var invite *sip.Request
	select {
	case invite = <-r.inbox:
	case <-time.After(5 * time.Second):
		t.Fatal("no INVITE")
	}
	if !strings.Contains(invite.Msg.Get("From"), "anonymous.invalid") {
		t.Fatal(invite.Msg.Get("From"))
	}
	_ = invite.Respond(sip.NewResponse(invite.Msg, 180, "uatag"))
	// Answered on the Mac: the SIP branch is cancelled.
	r.s.SetCall(&pb.Call{State: pb.Call_STATE_ACTIVE, Incoming: true})
	select {
	case req := <-r.inbox:
		if req.Msg.Method != "CANCEL" || !strings.Contains(req.Msg.Get("Reason"), "Call completed elsewhere") {
			t.Fatalf("%s %q", req.Msg.Method, req.Msg.Get("Reason"))
		}
		if req.Cancelled == nil {
			t.Fatal("CANCEL matched nothing")
		}
		_ = req.Respond(sip.NewResponse(req.Msg, 200, ""))
		_ = invite.Respond(sip.NewResponse(invite.Msg, 487, "uatag"))
	case <-time.After(5 * time.Second):
		t.Fatal("no CANCEL")
	}
	if r.backend.answered.Load() != 0 {
		t.Fatal("answered")
	}
}

func TestSIPFirewallRules(t *testing.T) {
	rules := sipFirewallRules([]netip.Addr{netip.MustParseAddr("192.168.1.1")}, 5060, 40000, 40199)
	want := []string{
		"INPUT -p udp -d 192.168.1.1 --dport 5060 -j ACCEPT",
		"INPUT -p tcp -d 192.168.1.1 --dport 5060 -j ACCEPT",
		"INPUT -p udp -d 192.168.1.1 --dport 40000:40199 -j ACCEPT",
	}
	for i, r := range rules {
		if r.Tool != "iptables" || r.Spec != want[i] {
			t.Fatalf("%+v", r)
		}
	}
	shell := &recordingShell{}
	s := NewSIP(SIPConfig{DataDir: t.TempDir(), Backend: &fakeSIPBackend{}, Audio: &fakeSIPAudio{}, Shell: shell.run,
		Addresses: func(bool) []netip.Addr { return nil }})
	defer s.Stop()
	s.syncFirewall([]netip.Addr{netip.MustParseAddr("192.168.1.1")}, 5060, 40000, 40199)
	waitUntil(t, "rules added", func() bool { return shell.count("-I") == 3 })
	s.syncFirewall(nil, 0, 0, 0)
	waitUntil(t, "rules removed", func() bool { return shell.count("-D") == 3 })
	for _, c := range shell.list() {
		if strings.Contains(c, "-i ") || (strings.Contains(c, "INPUT") && !strings.Contains(c, "-d 192.168.1.1")) {
			t.Fatal("interface-wide rule:", c)
		}
	}
}

type recordingShell struct {
	mu       sync.Mutex
	commands []string
}

func (r *recordingShell) run(_ context.Context, command string) (string, error) {
	r.mu.Lock()
	r.commands = append(r.commands, command)
	r.mu.Unlock()
	return "", nil
}

func (r *recordingShell) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.commands...)
}

func (r *recordingShell) count(flag string) int {
	n := 0
	for _, c := range r.list() {
		if strings.Contains(c, " "+flag+" ") {
			n++
		}
	}
	return n
}
