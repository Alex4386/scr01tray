//go:build companion

package companion

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Alex4386/scr01tray/internal/android"
	"github.com/Alex4386/scr01tray/internal/sip"
	"github.com/Alex4386/scr01tray/internal/voice"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// The SIP service's files in the app's data directory, all 0600.
const (
	sipFile         = "sip.json"
	sipCallFile     = "sip-call.json"
	sipFirewallFile = "sip-firewall.json"
)

// SIP defaults and limits.
const (
	sipDefaultPort      = 5060
	sipDefaultRTPMin    = 40000
	sipDefaultRTPMax    = 40199
	sipDefaultPerHour   = 10
	sipMinPassword      = 12
	sipMaxCallLength    = 4 * time.Hour
	sipMediaTimeout     = 60 * time.Second
	sipNoMediaAfter     = 10 * time.Second
	sipOrphanWait       = 30 * time.Second
	sipAddressCheck     = 30 * time.Second
	sipNotReady         = "Call audio is not ready"
	sipTollFraudWarning = "Anyone who can sign in to SIP can make calls on your SIM's account."
)

// SIP timing; variables so tests can shorten them.
var (
	sipPreciseEvery = 500 * time.Millisecond
)

// SIPBackend is what SIP does with the SCR01's phone: the current server in the app.
type SIPBackend interface {
	// Place dials an already checked number (LTE hold, dial, root retry).
	Place(ctx context.Context, number string) error
	Answer(ctx context.Context) error
	End(ctx context.Context) error
	// Precise reads Android's precise call state (dumpsys telephony.registry).
	Precise(ctx context.Context) (android.PreciseCall, error)
}

// SIPAudio is the call audio engine as SIP uses it (CallAudio).
type SIPAudio interface {
	Carries() bool
	AttachSIP(ctx context.Context) (SIPLeg, error)
}

// SIPConfig is what the SIP service needs.
type SIPConfig struct {
	DataDir string
	Backend SIPBackend
	Audio   SIPAudio
	// Shell runs root commands (imscr.log, iptables); nil: neither.
	Shell Shell
	// Open opens the app's MediaCodecs (AMR-WB, Opus); nil: none.
	Open voice.CodecOpener
	// Opus says whether the app has Opus MediaCodecs (HOST_OP_CODEC_LIST).
	Opus func() bool
	// RootBuild: SIP can be turned on (the root build with call audio).
	RootBuild bool
	// Addresses are where to listen; nil: the Wi‑Fi side (and with anywhere, the
	// default route's interface). For tests.
	Addresses func(anywhere bool) []netip.Addr
	// WifiPeer says whether a source is on the Wi‑Fi side; nil: wifiPeerAt.
	WifiPeer func(local, remote netip.AddrPort) bool
	// Changed is told when the state changes (the app's screen).
	Changed func()
}

// sipStored is sip.json: settings without passwords, the HA1s, the trunk's password.
type sipStored struct {
	Settings      []byte `json:"settings"`
	HA1MD5        string `json:"ha1_md5,omitempty"`
	HA1SHA256     string `json:"ha1_sha256,omitempty"`
	TrunkPassword string `json:"trunk_password,omitempty"`
}

// SIP is the companion's SIP service. It is made once per process and outlives servers.
type SIP struct {
	cfg       SIPConfig
	digest    *sip.Digest
	guard     *sip.Guard
	registrar *sip.Registrar
	calls     *sip.Window
	loop      chan func()
	android   chan *pb.Call
	stop      chan struct{}
	stopped   chan struct{}
	dropped   atomic.Int64
	// firewallMu orders the firewall syncs; never held with mu.
	firewallMu sync.Mutex
	// firewallSyncs counts the firewall syncs still running; Stop waits for them,
	// so the rules and sip-firewall.json are settled when it returns.
	firewallSyncs sync.WaitGroup

	mu            sync.Mutex
	settings      *pb.SipSettings
	ha1           sip.HA1
	trunkPassword string
	ep            *sip.Endpoint
	listening     []string
	bound         []netip.Addr
	detail        string
	// call and androidCall are only touched on the loop goroutine.
	call        *sipCall
	androidCall *pb.Call
	trunk       *trunkClient
	// state copies for State(), set on the loop.
	callState *pb.SipCall
	orphan    *sipOrphan
	// abandoned: an outgoing SIP call that ended before it connected, while Android's
	// dial may still come up (CANCEL racing the dial intent). Loop only.
	abandoned *sipAbandoned
}

// sipAbandoned is the number of an outgoing SIP call that ended before it connected,
// and until when a call Android reports active to it is ended.
type sipAbandoned struct {
	number string
	until  time.Time
}

// sameNumber compares two phone numbers by their last 8 digits (010-1234-5678,
// +821012345678 and 01012345678 match); an empty one matches anything.
func sameNumber(a, b string) bool {
	digits := func(s string) string {
		var out []byte
		for i := 0; i < len(s); i++ {
			if s[i] >= '0' && s[i] <= '9' {
				out = append(out, s[i])
			}
		}
		if len(out) > 8 {
			out = out[len(out)-8:]
		}
		return string(out)
	}
	da, db := digits(a), digits(b)
	return da == "" || db == "" || da == db
}

// sipOrphan is sip-call.json: a SIP call that was connected when the companion died.
type sipOrphan struct {
	CallID   string `json:"call_id"`
	Outgoing bool   `json:"outgoing"`
}

// NewSIP loads the settings and starts the service (listening only when enabled).
func NewSIP(cfg SIPConfig) *SIP {
	s := &SIP{
		cfg: cfg, digest: sip.NewDigest(), guard: sip.NewGuard(), registrar: sip.NewRegistrar(),
		calls: sip.NewWindow(), loop: make(chan func(), 64), android: make(chan *pb.Call, 16), stop: make(chan struct{}),
		stopped: make(chan struct{}), settings: &pb.SipSettings{},
	}
	s.load()
	if data, err := os.ReadFile(s.path(sipCallFile)); err == nil {
		orphan := &sipOrphan{}
		if json.Unmarshal(data, orphan) == nil && orphan.CallID != "" {
			s.orphan = orphan
		}
		_ = os.Remove(s.path(sipCallFile))
	}
	go s.run()
	s.do(func() { s.apply(context.Background()) })
	return s
}

func (s *SIP) path(name string) string {
	if s.cfg.DataDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.DataDir, name)
}

func (s *SIP) load() {
	path := s.path(sipFile)
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var stored sipStored
	if json.Unmarshal(data, &stored) != nil {
		return
	}
	settings := &pb.SipSettings{}
	if proto.Unmarshal(stored.Settings, settings) != nil {
		return
	}
	s.settings = settings
	s.ha1 = sip.HA1{MD5: stored.HA1MD5, SHA256: stored.HA1SHA256}
	s.trunkPassword = stored.TrunkPassword
}

// saveLocked writes sip.json. s.mu is held.
func (s *SIP) saveLocked() error {
	path := s.path(sipFile)
	if path == "" {
		return nil
	}
	settings := proto.Clone(s.settings).(*pb.SipSettings)
	settings.Password, settings.PasswordSet = "", false
	if settings.TrunkConfig != nil {
		settings.TrunkConfig.Password, settings.TrunkConfig.PasswordSet = "", false
	}
	raw, err := proto.Marshal(settings)
	if err != nil {
		return err
	}
	data, err := json.Marshal(sipStored{Settings: raw, HA1MD5: s.ha1.MD5, HA1SHA256: s.ha1.SHA256, TrunkPassword: s.trunkPassword})
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// Stop ends any SIP call (the VoLTE call too), closes the sockets and removes the
// firewall rules.
func (s *SIP) Stop() {
	done := make(chan struct{})
	s.do(func() {
		s.endCall(sip.EvStop)
		s.closeListeners()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	close(s.stop)
	<-s.stopped
	// Each sync ends within its own 30-second shell deadline.
	s.firewallSyncs.Wait()
}

// do runs f on the loop goroutine.
func (s *SIP) do(f func()) {
	select {
	case s.loop <- f:
	case <-s.stop:
	}
}

func (s *SIP) run() {
	defer close(s.stopped)
	check := time.NewTicker(5 * time.Second)
	defer check.Stop()
	lastAddresses := time.Now()
	for {
		select {
		case <-s.stop:
			return
		case f := <-s.loop:
			f()
		case call := <-s.android:
			s.androidChanged(call)
		case <-check.C:
			s.checkCall()
			if time.Since(lastAddresses) >= sipAddressCheck {
				lastAddresses = time.Now()
				s.checkAddresses()
			}
		}
	}
}

func (s *SIP) changed() {
	if s.cfg.Changed != nil {
		go s.cfg.Changed()
	}
}

// Settings is a copy with passwords out.
func (s *SIP) Settings() *pb.SipSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publicSettingsLocked()
}

func (s *SIP) publicSettingsLocked() *pb.SipSettings {
	out := proto.Clone(s.settings).(*pb.SipSettings)
	out.Password, out.PasswordSet = "", s.ha1.MD5 != ""
	if out.Port == 0 {
		out.Port = sipDefaultPort
	}
	if out.RtpPortMin == 0 {
		out.RtpPortMin = sipDefaultRTPMin
	}
	if out.RtpPortMax == 0 {
		out.RtpPortMax = sipDefaultRTPMax
	}
	if out.MaxCallsPerHour == 0 {
		out.MaxCallsPerHour = sipDefaultPerHour
	}
	if len(out.CodecOrder) == 0 {
		for _, c := range sip.DefaultOrder {
			out.CodecOrder = append(out.CodecOrder, pb.SipCodec(c))
		}
	}
	if out.TrunkConfig != nil {
		out.TrunkConfig.Password = ""
		out.TrunkConfig.PasswordSet = s.trunkPassword != ""
	}
	return out
}

// Set validates and saves new settings, then applies them.
func (s *SIP) Set(ctx context.Context, in *pb.SipSettings) (*pb.SipState, error) {
	if in == nil {
		in = &pb.SipSettings{}
	}
	in = proto.Clone(in).(*pb.SipSettings)
	s.mu.Lock()
	old := s.settings
	ha1, trunkPassword := s.ha1, s.trunkPassword
	s.mu.Unlock()

	if in.Enabled && !s.cfg.RootBuild {
		return nil, status.Error(codes.FailedPrecondition, "SIP needs the companion's root build with call audio")
	}
	if in.Port == 0 {
		in.Port = sipDefaultPort
	}
	if in.Port > 65535 || in.Port == Port {
		return nil, status.Error(codes.InvalidArgument, "The SIP port must be 1-65535 and not the companion's own")
	}
	if in.RtpPortMin == 0 {
		in.RtpPortMin = sipDefaultRTPMin
	}
	if in.RtpPortMax == 0 {
		in.RtpPortMax = sipDefaultRTPMax
	}
	if in.RtpPortMin < 1024 || in.RtpPortMax > 65535 || in.RtpPortMax < in.RtpPortMin+20 ||
		(in.Port >= in.RtpPortMin && in.Port <= in.RtpPortMax) {
		return nil, status.Error(codes.InvalidArgument, "The RTP ports need a range of at least 20 above 1023, apart from the SIP port")
	}
	if in.MaxCallsPerHour == 0 {
		in.MaxCallsPerHour = sipDefaultPerHour
	}
	in.MaxCallsPerHour = min(max(in.MaxCallsPerHour, 1), 60)
	in.Username = strings.TrimSpace(in.Username)
	if in.Username != "" && (len(in.Username) > 64 || strings.ContainsAny(in.Username, " :@;<>\"\r\n\t")) {
		return nil, status.Error(codes.InvalidArgument, "The SIP username can't have spaces or : @ ; < > \"")
	}
	switch {
	case in.Password != "":
		if len(in.Password) < sipMinPassword {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("The SIP password needs at least %d characters", sipMinPassword))
		}
		ha1 = sip.ComputeHA1(in.Username, sip.Realm, in.Password)
	case in.Username != old.GetUsername() && ha1.MD5 != "":
		return nil, status.Error(codes.InvalidArgument, "Changing the username needs the password again")
	}
	in.Password, in.PasswordSet = "", false
	for _, source := range in.AllowedSources {
		if _, err := parseSource(source); err != nil {
			return nil, status.Error(codes.InvalidArgument, "Not an address or CIDR: "+source)
		}
	}
	for _, c := range in.CodecOrder {
		if c < pb.SipCodec_SIP_CODEC_AMR_WB || c > pb.SipCodec_SIP_CODEC_PCMU {
			return nil, status.Error(codes.InvalidArgument, "Unknown codec")
		}
	}
	if t := in.TrunkConfig; t != nil {
		if t.Password != "" {
			trunkPassword = t.Password
		}
		t.Password, t.PasswordSet = "", false
		if t.Expires != 0 {
			t.Expires = min(max(t.Expires, 60), 3600)
		}
		for _, v := range []string{t.Server, t.Username, t.AuthUsername, t.Domain, t.InboundUri} {
			if strings.ContainsAny(v, " \r\n\t<>\"") {
				return nil, status.Error(codes.InvalidArgument, "PBX settings can't have spaces or < > \"")
			}
		}
		if t.InboundUri != "" {
			if _, err := sip.ParseURI(t.InboundUri); err != nil {
				return nil, status.Error(codes.InvalidArgument, "Incoming Calls To is not a SIP URI")
			}
		}
	}
	if in.Enabled {
		if !in.Registrar && !in.Trunk {
			return nil, status.Error(codes.InvalidArgument, "Turn on Softphones Register Here or Register to a PBX")
		}
		if in.Registrar && (in.Username == "" || ha1.MD5 == "") {
			return nil, status.Error(codes.InvalidArgument, "Set a username and password first")
		}
		if in.Trunk && (in.TrunkConfig.GetServer() == "" || in.TrunkConfig.GetUsername() == "" || trunkPassword == "") {
			return nil, status.Error(codes.InvalidArgument, "Set the PBX's server, username and password first")
		}
	}
	s.mu.Lock()
	s.settings, s.ha1, s.trunkPassword = in, ha1, trunkPassword
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, status.Error(codes.Internal, "Couldn't save the SIP settings")
	}
	if !in.Registrar || in.Username != old.GetUsername() {
		s.registrar.Clear()
	}
	done := make(chan struct{})
	s.do(func() {
		s.apply(ctx)
		close(done)
	})
	select {
	case <-done:
	case <-ctx.Done():
	}
	s.changed()
	return s.State(ctx), nil
}

// RemoveRegistration forgets one registered device.
func (s *SIP) RemoveRegistration(id string) bool {
	ok := s.registrar.Remove(id)
	if ok {
		s.changed()
	}
	return ok
}

// State is what clients and the app's screen show.
func (s *SIP) State(context.Context) *pb.SipState {
	carries := s.cfg.Audio != nil && s.cfg.Audio.Carries()
	s.mu.Lock()
	state := &pb.SipState{
		Settings: s.publicSettingsLocked(), Running: s.ep != nil && len(s.listening) > 0,
		Detail: s.detail, Listening: append([]string(nil), s.listening...), CallAudio: carries,
	}
	if s.callState != nil {
		state.Call = proto.Clone(s.callState).(*pb.SipCall)
	}
	trunk := s.trunk
	s.mu.Unlock()
	if state.Settings.Enabled && !carries && state.Detail == "" {
		state.Detail = sipNotReady
	}
	for _, b := range s.registrar.Bindings() {
		state.Registrations = append(state.Registrations, &pb.SipRegistration{
			Id: b.ID, UserAgent: b.UserAgent, Transport: transportOf(b.Source.Transport),
			ExpiresMs: b.Expires.UnixMilli(), Remote: b.Remote,
		})
	}
	if trunk != nil {
		state.Trunk = trunk.status()
	}
	for _, c := range sip.DefaultOrder {
		if c == sip.CodecEVS || (c == sip.CodecOpus && !s.opus()) {
			continue
		}
		state.AvailableCodecs = append(state.AvailableCodecs, pb.SipCodec(c))
	}
	state.AuthFailuresLastHour = int32(s.guard.FailuresLastHour())
	state.CallsLastHour = int32(s.calls.Count())
	return state
}

func (s *SIP) opus() bool { return s.cfg.Opus != nil && s.cfg.Open != nil && s.cfg.Opus() }

func transportOf(t string) pb.SipTransport {
	if t == "TCP" {
		return pb.SipTransport_SIP_TRANSPORT_TCP
	}
	return pb.SipTransport_SIP_TRANSPORT_UDP
}

func parseSource(text string) (netip.Prefix, error) {
	text = strings.TrimSpace(text)
	if p, err := netip.ParsePrefix(text); err == nil {
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()), nil
}

// apply starts, restarts or stops the listeners and the trunk for the settings. Loop.
func (s *SIP) apply(ctx context.Context) {
	s.mu.Lock()
	settings := proto.Clone(s.settings).(*pb.SipSettings)
	s.mu.Unlock()
	s.closeListeners()
	if !settings.Enabled {
		s.endCall(sip.EvStop)
		s.mu.Lock()
		s.detail = ""
		s.mu.Unlock()
		s.syncFirewall(nil, 0, 0, 0)
		return
	}
	addresses := s.addresses(settings.AllowAnywhere)
	ep := sip.NewEndpoint(sip.EndpointConfig{
		Admit: s.admit, Handle: s.handle,
		ConnClosed: s.registrar.DropConn,
		Dropped:    func(string) { s.dropped.Add(1) },
		Idle: func(src sip.Source) time.Duration {
			if s.registrar.IsRegistered(src) {
				return 10 * time.Minute
			}
			return time.Minute
		},
	})
	port := uint16(settings.Port)
	var listening []string
	var bound []netip.Addr
	for _, addr := range addresses {
		ap := netip.AddrPortFrom(addr, port)
		if _, err := ep.ListenUDP(ap); err != nil {
			if addr.String() != "192.168.1.1" {
				log.Printf("sip: listen udp failed: %s", errnoName(err))
			}
			continue
		}
		if _, err := ep.ListenTCP(ap); err != nil {
			log.Printf("sip: listen tcp failed: %s", errnoName(err))
		} else {
			listening = append(listening, "tcp "+ap.String())
		}
		listening = append(listening, "udp "+ap.String())
		bound = append(bound, addr)
	}
	sort.Strings(listening)
	s.mu.Lock()
	s.ep, s.listening, s.bound = ep, listening, bound
	s.detail = ""
	if len(listening) == 0 {
		s.detail = "No Wi‑Fi address to listen on"
	}
	s.mu.Unlock()
	log.Printf("sip: on, %d sockets, registrar=%t trunk=%t anywhere=%t", len(listening), settings.Registrar, settings.Trunk, settings.AllowAnywhere)
	s.syncFirewall(bound, port, uint16(settings.RtpPortMin), uint16(settings.RtpPortMax))
	if settings.Trunk {
		s.mu.Lock()
		password := s.trunkPassword
		s.mu.Unlock()
		t := newTrunkClient(s, ep, settings.TrunkConfig, password)
		s.mu.Lock()
		s.trunk = t
		s.mu.Unlock()
		t.start()
	}
	_ = ctx
}

// closeListeners stops the trunk and closes every socket. Loop.
func (s *SIP) closeListeners() {
	s.mu.Lock()
	ep, trunk := s.ep, s.trunk
	s.ep, s.trunk, s.listening, s.bound = nil, nil, nil, nil
	s.mu.Unlock()
	if trunk != nil {
		trunk.stop()
	}
	if ep != nil {
		ep.Close()
	}
}

// addresses are where SIP listens: exact addresses only, never a wildcard (Samsung
// IMS binds its own SIP port on the IMS network, and a wildcard could take it).
func (s *SIP) addresses(anywhere bool) []netip.Addr {
	if s.cfg.Addresses != nil {
		return s.cfg.Addresses(anywhere)
	}
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	add := func(a netip.Addr) {
		a = a.Unmap()
		if a.IsValid() && !a.IsUnspecified() && !a.IsLoopback() && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, address := range listenAddresses() {
		if host, _, err := net.SplitHostPort(address); err == nil {
			if a, err := netip.ParseAddr(host); err == nil {
				add(a)
			}
		}
	}
	if anywhere {
		for _, a := range defaultRouteAddresses() {
			add(a)
		}
	}
	return out
}

// defaultRouteAddresses are the addresses of the interface that carries the default
// route, found with a UDP connect (which sends nothing). Never the IMS network's.
func defaultRouteAddresses() []netip.Addr {
	var out []netip.Addr
	for _, target := range []string{"1.1.1.1:53", "[2606:4700:4700::1111]:53"} {
		conn, err := net.Dial("udp", target)
		if err != nil {
			continue
		}
		local := conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
		_ = conn.Close()
		if local.IsValid() && !local.IsLinkLocalUnicast() {
			out = append(out, local.Unmap())
		}
	}
	return out
}

// checkAddresses re-binds when the Wi‑Fi side's addresses changed. Loop.
func (s *SIP) checkAddresses() {
	s.mu.Lock()
	enabled, anywhere := s.settings.Enabled, s.settings.AllowAnywhere
	bound := append([]netip.Addr(nil), s.bound...)
	s.mu.Unlock()
	if !enabled || s.call != nil {
		return
	}
	now := s.addresses(anywhere)
	if sameAddrs(now, bound) {
		return
	}
	log.Printf("sip: addresses changed, listening again")
	s.apply(context.Background())
}

func sameAddrs(a, b []netip.Addr) bool {
	set := map[netip.Addr]bool{}
	for _, x := range a {
		if x.String() == "192.168.1.1" {
			continue
		}
		set[x] = true
	}
	n := 0
	for _, x := range b {
		if x.String() == "192.168.1.1" {
			continue
		}
		if !set[x] {
			return false
		}
		n++
	}
	return n == len(set)
}

// admit decides, before any parsing, whether a datagram or connection is answered.
func (s *SIP) admit(src sip.Source) bool {
	s.mu.Lock()
	trunk := s.trunk
	anywhere := s.settings.AllowAnywhere
	allowed := s.settings.AllowedSources
	s.mu.Unlock()
	if trunk != nil && trunk.isServer(src) {
		return true
	}
	// The cheap checks first: only sources that would be answered get guard state.
	if !anywhere && !s.wifiPeer(src) {
		return false
	}
	if len(allowed) > 0 {
		remote := src.Remote.Addr().Unmap()
		listed := false
		for _, text := range allowed {
			if p, err := parseSource(text); err == nil && p.Contains(remote) {
				listed = true
				break
			}
		}
		if !listed {
			return false
		}
	}
	return s.guard.Admit(src.Key())
}

func (s *SIP) wifiPeer(src sip.Source) bool {
	if s.cfg.WifiPeer != nil {
		return s.cfg.WifiPeer(src.Local, src.Remote)
	}
	s.mu.Lock()
	var lan []net.IP
	for _, a := range s.bound {
		lan = append(lan, net.IP(a.AsSlice()))
	}
	s.mu.Unlock()
	return wifiPeerAt(net.UDPAddrFromAddrPort(src.Local), net.UDPAddrFromAddrPort(src.Remote), lan)
}

// handle gets every new request from the endpoint's read goroutines.
func (s *SIP) handle(r *sip.Request) {
	m := r.Msg
	if mf := m.Get("Max-Forwards"); mf == "0" && m.Method != "ACK" && m.Method != "OPTIONS" {
		s.respond(r, 483, "")
		return
	}
	switch m.Method {
	case "REGISTER":
		s.handleRegister(r)
	case "OPTIONS":
		resp := sip.NewResponse(m, 200, sip.NewTag())
		resp.Add("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, INFO, UPDATE")
		resp.Add("Accept", "application/sdp")
		_ = r.Respond(resp)
	case "INVITE", "ACK", "BYE", "CANCEL", "INFO", "UPDATE":
		s.do(func() { s.handleCallRequest(r) })
	case "PRACK", "NOTIFY", "SUBSCRIBE", "MESSAGE", "REFER", "PUBLISH":
		s.respond(r, 501, "")
	default:
		s.respond(r, 405, "")
	}
}

func (s *SIP) respond(r *sip.Request, code int, warning string) {
	resp := sip.NewResponse(r.Msg, code, sip.NewTag())
	if warning != "" {
		resp.Add("Warning", warning)
	}
	if code == 405 {
		resp.Add("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, INFO, UPDATE, REGISTER")
	}
	_ = r.Respond(resp)
}

// challenge answers 401 with our digest challenges.
func (s *SIP) challenge(r *sip.Request, stale bool) {
	resp := sip.NewResponse(r.Msg, 401, sip.NewTag())
	for _, c := range s.digest.Challenges(r.Source.Key(), stale) {
		resp.Add("WWW-Authenticate", c)
	}
	_ = r.Respond(resp)
}

// authenticate checks digest for registrar-side requests; false when it answered.
func (s *SIP) authenticate(r *sip.Request) bool {
	s.mu.Lock()
	username, ha1 := s.settings.Username, s.ha1
	s.mu.Unlock()
	verdict, _ := s.digest.Verify(r.Msg, r.Source.Key(), func(u string) (sip.HA1, bool) {
		return ha1, u == username && ha1.MD5 != ""
	})
	switch verdict {
	case sip.OK:
		s.guard.Succeed(r.Source.Key())
		return true
	case sip.Missing:
		s.challenge(r, false)
	case sip.Stale:
		s.challenge(r, true)
	default:
		s.guard.Fail(r.Source.Key())
		log.Printf("sip: sign-in failed (%d in the last hour)", s.guard.FailuresLastHour())
		s.respond(r, 403, "")
		s.changed()
	}
	return false
}

// saveOrphan records a connected SIP call; clearOrphan removes it.
func (s *SIP) saveOrphan(callID string, outgoing bool) {
	if path := s.path(sipCallFile); path != "" && callID != "" {
		data, _ := json.Marshal(sipOrphan{CallID: callID, Outgoing: outgoing})
		_ = writeFileAtomic(path, data)
	}
}

func (s *SIP) clearOrphan() {
	if path := s.path(sipCallFile); path != "" {
		_ = os.Remove(path)
	}
}

// SetCall is the app's call state. It never blocks: the loop takes the latest.
func (s *SIP) SetCall(call *pb.Call) {
	if call == nil {
		return
	}
	call = proto.Clone(call).(*pb.Call)
	for {
		select {
		case s.android <- call:
			return
		case <-s.stop:
			return
		default:
		}
		// Full: the oldest change goes; the latest state is what counts.
		select {
		case <-s.android:
		default:
		}
	}
}
