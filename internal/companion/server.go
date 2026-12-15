//go:build companion

// Package companion is the server in the companion app on the SCR01. It runs in the
// app's background service, with or without root: when KernelSU grants the app su,
// it offers more. Clients reach it over gRPC on the SCR01's Wi‑Fi side, with TLS
// they pin at pairing and a pairing token.
package companion

import (
	"context"
	"crypto/tls"
	"errors"
	"github.com/Alex4386/scr01tray/internal/buildinfo"
	"net"
	"sort"
	"sync"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// features lists the build tags; files behind a tag add to it.
var features = []string{"companion"}

// How often the streams read again when Android has said nothing: the app's listeners
// wake them at once on a change, so these only catch what they miss.
const (
	statusEvery   = 5 * time.Second
	messagesEvery = 10 * time.Second
)

// Config is what a server needs. Source is required.
type Config struct {
	Source  Source
	DataDir string
	// Listen addresses; empty means the SCR01's Wi‑Fi side (lanAddresses).
	Addresses []string
	// Boot reports the app's Start at Boot setting, and whether it has started by
	// itself after a restart. Nil means neither.
	Boot func() (autoStart, verified bool)
	// VerifyPassword checks an admin password, given the companion's address the
	// client used. Nil means the SCR01's own web page (mhs.CheckPassword).
	VerifyPassword func(ctx context.Context, host, password string) error
	// Install installs a received APK and says how. Nil refuses updates.
	Install func(path string) (pb.InstallUpdateResponse_Method, error)
	// PageReader reads the SCR01's web page for WatchDevice. Nil means the page itself.
	PageReader PageReader
	// Calls is the SCR01's phone. Nil means no calls.
	Calls CallControl
	// PTYHelper is the root terminal helper (cmd/scr01pty): a root shell gets its own
	// PTY through it. Empty means the app's PTY, which KernelSU's root shell cannot use.
	PTYHelper string
	// Audio is the call audio engine, which outlives a server. Nil means none.
	Audio *CallAudio
	// Network is the network mode and the LTE hold for calls (root build). Nil means none.
	Network *Network
	// Policy is the call policy, which outlives a server. Nil means none is served.
	Policy *PolicyStore
	// Messages is the app's SMS side (conversations, sending). Nil: only the inbox
	// is read, through Source.
	Messages MessageHost
	// Messaging is the SMS setting and state, which outlives a server. Nil: the
	// messaging RPCs are not served.
	Messaging *Messaging
	// Push is the call push sender, which outlives a server. Nil means none.
	Push *PushSender
	// MMS is the MMS service, which outlives a server. Nil: no MMS RPCs, SMS only.
	MMS *MMS
	// SIP is the SIP service, which outlives a server. Nil: no SIP RPCs.
	SIP *SIP
	// Remote listens on every interface ([::]:Port, IPv4 and IPv6) instead of the
	// Wi‑Fi side: the companion app's "Allow remote connections".
	Remote bool
	// Limiter counts failed sign-ins per source; it outlives a server. Nil makes one.
	Limiter *Limiter
}

// Server is a running companion.
type Server struct {
	pb.UnimplementedCompanionServiceServer

	sessions    *sessions
	signIn      *signIn
	config      Config
	fingerprint string
	grpc        *grpc.Server
	listeners   []net.Listener
	changes     *changes
	device      *deviceHub
	calls       *callHub
	clients     *clientStates
	autoAnswer  *autoAnswer
	sends       sends
	mmsHints    idHints
	unsubscribe func()
}

// Start listens and serves in the background.
func Start(config Config) (*Server, error) {
	if config.Source == nil {
		return nil, errors.New("companion: no source")
	}
	cert, fingerprint, err := identity(config.DataDir)
	if err != nil {
		return nil, err
	}
	addresses := config.Addresses
	optional := map[string]bool{}
	var fallback map[string]string
	switch {
	case len(addresses) > 0:
	case config.Remote:
		// Dual stack: Android's bindv6only is 0, and Go's wildcard "tcp" listener
		// takes IPv4 too. Without IPv6, IPv4 alone. No listener for 192.168.1.1 next
		// to it: the wildcard covers it, and binding both fails.
		addresses = []string{remoteAddress}
		fallback = map[string]string{remoteAddress: remoteAddress4}
	default:
		addresses = listenAddresses()
		optional[scr01Address] = true
	}
	limiter := config.Limiter
	if limiter == nil {
		limiter = NewLimiter()
	}

	verify := config.VerifyPassword
	if verify == nil {
		verify = checkPassword
	}
	server := &Server{
		config:      config,
		fingerprint: fingerprint,
		sessions:    &sessions{},
		signIn:      &signIn{dataDir: config.DataDir, verify: verify, limiter: limiter},
		changes:     newChanges(),
		calls:       newCallHub(),
	}
	server.clients = newClientStates(server.sessions.isOpen)
	server.clients.owns = server.sessions.ownsClient
	server.device = &deviceHub{server: server}
	server.autoAnswer = &autoAnswer{s: server, done: -1}
	server.unsubscribe = config.Policy.Subscribe(server.autoAnswer.update)
	auth := authorize{sessions: server.sessions}
	server.grpc = grpc.NewServer(
		grpc.Creds(credentials.NewTLS(&tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS13,
		})),
		grpc.UnaryInterceptor(auth.unary),
		grpc.StreamInterceptor(auth.stream),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: time.Minute, Timeout: 20 * time.Second}),
	)
	pb.RegisterCompanionServiceServer(server.grpc, server)

	for _, address := range addresses {
		listener, err := net.Listen("tcp", address)
		if err != nil && fallback[address] != "" {
			listener, err = net.Listen("tcp4", fallback[address])
		}
		if err != nil {
			// The SCR01's address on a device that has no such address.
			if optional[address] {
				continue
			}
			server.Stop()
			return nil, err
		}
		server.listeners = append(server.listeners, listener)
		go func() { _ = server.grpc.Serve(listener) }()
	}
	if len(server.listeners) == 0 {
		server.Stop()
		return nil, errors.New("companion: no Wi‑Fi address to listen on")
	}
	return server, nil
}

// Remote reports whether the server listens on every interface.
func (s *Server) Remote() bool { return s.config.Remote && len(s.config.Addresses) == 0 }

// Fingerprint is what a client pins.
func (s *Server) Fingerprint() string { return s.fingerprint }

// Addresses are where the server listens.
func (s *Server) Addresses() []string {
	addresses := make([]string, 0, len(s.listeners))
	for _, listener := range s.listeners {
		addresses = append(addresses, listener.Addr().String())
	}
	return addresses
}

func (s *Server) Stop() {
	if s.grpc != nil {
		s.grpc.Stop()
	}
	if s.unsubscribe != nil {
		s.unsubscribe()
	}
	if s.autoAnswer != nil {
		s.autoAnswer.stop()
	}
}

// SignIn checks the SCR01's admin password and opens a session.
func (s *Server) SignIn(ctx context.Context, request *pb.SignInRequest) (*pb.SignInResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var source, local net.Addr
	if p, ok := peer.FromContext(ctx); ok {
		source, local = p.Addr, p.LocalAddr
	}
	// Decided by where the connection arrived too: a VPN on private addresses is remote.
	lan := wifiPeer(local, source)
	if err := s.signIn.check(ctx, source, lan, localHost(ctx), request.GetPassword()); err != nil {
		return nil, err
	}
	return &pb.SignInResponse{Session: s.sessions.start(request.GetClientName(), !lan)}, nil
}

// Sessions lists the signed-in devices, oldest first.
func (s *Server) Sessions() []SessionInfo { return s.sessions.list() }

// SignOut signs out one device; SignOutAll every device. They sign in again by
// themselves with the admin password, so to keep one out, change that password.
// The push targets the signed-out sessions registered go too, so a revoked iPhone
// no longer rings (and gets no caller's number). Idle expiry keeps them: an iPhone
// that rings only through the push may not open a session for days.
func (s *Server) SignOut(id string) {
	s.removePush(s.sessions.end(id))
	s.clients.forgetClosed()
}

func (s *Server) SignOutAll() {
	s.removePush(s.sessions.end(""))
	s.clients.forgetClosed()
}

func (s *Server) removePush(clients []string) {
	if s.config.Push == nil {
		return
	}
	for _, client := range clients {
		s.config.Push.Unregister(client)
	}
}

func (s *Server) GetCapabilities(ctx context.Context, request *pb.GetCapabilitiesRequest) (*pb.GetCapabilitiesResponse, error) {
	if request.GetRecheckRoot() {
		RecheckRoot()
	}
	root := hasRoot(ctx)
	callsAvailable, callsMissing := s.callPermissions(ctx)
	detail := ""
	if rootBuild && !root {
		detail = RootDetail()
	}
	sorted := append([]string(nil), features...)
	sort.Strings(sorted)
	_, messagesErr := s.config.Source.Messages(ctx, 1)
	var autoStart, bootVerified bool
	if s.config.Boot != nil {
		autoStart, bootVerified = s.config.Boot()
	}
	callAudio, callAudioDetail := false, ""
	if s.config.Audio != nil {
		callAudio, callAudioDetail = s.config.Audio.Ready()
	} else {
		callAudioDetail = NoCallAudioDetail()
	}
	networkMode, networkDetail := false, networkUnavailable()
	if s.config.Network != nil {
		networkMode, networkDetail = s.config.Network.Ready()
	}
	capabilities := &pb.Capabilities{
		Version:           buildinfo.Version,
		Features:          sorted,
		Root:              root,
		RootDetail:        detail,
		Terminal:          terminalAvailable,
		AutoStart:         autoStart,
		BootVerified:      bootVerified,
		DeviceReadings:    true,
		Calls:             callsAvailable,
		CallsMissing:      callsMissing,
		VoiceCapable:      s.config.Calls != nil && s.config.Calls.VoiceCapable(ctx),
		Messages:          messagesErr == nil,
		CallAudio:         callAudio,
		CallAudioDetail:   callAudioDetail,
		NetworkMode:       networkMode,
		NetworkModeDetail: networkDetail,
		CallPolicy:        s.config.Policy != nil,
		RemoteAccess:      s.Remote(),
		CallPush:          s.config.Push != nil,
		ClientState:       true,
		Mms:               s.config.MMS != nil,
		Sip:               s.config.SIP != nil,
		ImsReregister:     s.config.Audio != nil && s.config.Policy != nil,
	}
	if s.config.Audio != nil {
		if ready, detail := s.config.Audio.VoiceSetup(); !ready {
			capabilities.VoiceSetupDetail = detail
		}
	}
	if m, _, err := s.messaging(); err == nil {
		state := m.State(ctx)
		capabilities.Messaging = true
		capabilities.MessagingMode = state.Mode
		capabilities.CanSendMessages = state.CanSend
		capabilities.MessagingDetail = state.Detail
	}
	return &pb.GetCapabilitiesResponse{Capabilities: capabilities}, nil
}

func (s *Server) GetStatus(ctx context.Context, _ *pb.GetStatusRequest) (*pb.GetStatusResponse, error) {
	current, err := s.config.Source.Status(ctx)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return &pb.GetStatusResponse{Status: current}, nil
}

func (s *Server) WatchStatus(_ *pb.WatchStatusRequest, stream grpc.ServerStreamingServer[pb.WatchStatusResponse]) error {
	ctx := stream.Context()
	var last *pb.AndroidStatus
	ticker := time.NewTicker(statusEvery)
	defer ticker.Stop()
	for {
		// Taken before the read, so a change during it is not missed.
		changed := s.changes.statusChanged()
		if current, err := s.config.Source.Status(ctx); err == nil && !proto.Equal(current, last) {
			if err := stream.Send(&pb.WatchStatusResponse{Status: current}); err != nil {
				return err
			}
			last = current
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

// sleep waits d, or less when ctx ends: false then.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// rootCheck remembers whether su worked: a yes for a minute, a no for ten seconds,
// so a grant in KernelSU shows soon.
var rootCheck struct {
	sync.Mutex
	at     time.Time
	result bool
	detail string
}

// HasRoot reports whether su works now (KernelSU granted it), checked at most once a
// minute. Always false in a build without the root tag.
func HasRoot(ctx context.Context) bool { return hasRoot(ctx) }

// RecheckRoot drops the remembered answer, e.g. right after the user granted root.
func RecheckRoot() {
	rootCheck.Lock()
	rootCheck.at = time.Time{}
	rootCheck.Unlock()
}

func hasRoot(ctx context.Context) bool {
	if !rootBuild {
		return false
	}
	rootCheck.Lock()
	defer rootCheck.Unlock()
	keep := 10 * time.Second
	if rootCheck.result {
		keep = time.Minute
	}
	if time.Since(rootCheck.at) < keep {
		return rootCheck.result
	}
	had := rootCheck.result
	rootCheck.result, rootCheck.detail = probeRoot(ctx)
	rootCheck.at = time.Now()
	if rootCheck.result && !had && OnRootGranted != nil {
		go OnRootGranted()
	}
	return rootCheck.result
}

// OnRootGranted runs once su starts working, at startup or when KernelSU grants it
// while the companion runs: the host grants the app what root can (DUMP and more).
var OnRootGranted func()

// RootDetail is why the last check found no root, as su answered.
func RootDetail() string {
	rootCheck.Lock()
	defer rootCheck.Unlock()
	return rootCheck.detail
}
