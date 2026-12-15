//go:build companion

package companion

import (
	"context"
	"log"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alex4386/scr01tray/internal/sip"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Trunk timing; variables so tests can shorten them.
var (
	trunkKeepalive  = 25 * time.Second
	trunkFirstRetry = 30 * time.Second
	trunkMaxRetry   = 5 * time.Minute
)

// handleRegister is the registrar: digest, then the binding.
func (s *SIP) handleRegister(r *sip.Request) {
	settings := s.Settings()
	if !settings.Registrar {
		s.respond(r, 403, "")
		return
	}
	if !s.authenticate(r) {
		return
	}
	to, err := sip.ParseAddress(r.Msg.Get("To"))
	if err != nil || to.URI.User != settings.Username {
		s.respond(r, 403, "")
		return
	}
	res := s.registrar.Register(r.Msg, r.Source, !s.wifiPeer(r.Source))
	resp := sip.NewResponse(r.Msg, res.Code, sip.NewTag())
	switch res.Code {
	case 423:
		resp.Add("Min-Expires", strconv.Itoa(res.MinExpires))
	case 200:
		for _, c := range res.Contacts {
			resp.Add("Contact", c)
		}
		resp.Add("Date", time.Now().UTC().Format(time.RFC1123))
	}
	_ = r.Respond(resp)
	if res.Code == 200 {
		log.Printf("sip: registration: %d devices", len(s.registrar.Bindings()))
		s.changed()
	}
}

// trunkClient registers to a PBX and keeps the flow open. INVITEs from the PBX come
// back on that flow, so nothing has to listen on the mobile network.
type trunkClient struct {
	s        *SIP
	ep       *sip.Endpoint
	cfg      *pb.SipTrunk
	password string
	ctx      context.Context
	cancel   context.CancelFunc
	callID   string
	fromTag  string
	contact  string // our random contact user

	mu         sync.Mutex
	servers    []netip.Addr
	flow       sip.Source
	registered bool
	detail     string
	expires    time.Time
	cseq       uint32
	nc         int
}

func newTrunkClient(s *SIP, ep *sip.Endpoint, cfg *pb.SipTrunk, password string) *trunkClient {
	ctx, cancel := context.WithCancel(context.Background())
	if cfg == nil {
		cfg = &pb.SipTrunk{}
	}
	return &trunkClient{s: s, ep: ep, cfg: proto.Clone(cfg).(*pb.SipTrunk), password: password, ctx: ctx, cancel: cancel,
		callID: sip.NewCallID(), fromTag: sip.NewTag(), contact: "t" + sip.RandomToken(8), detail: "Registering"}
}

func (t *trunkClient) start() { go t.run() }

func (t *trunkClient) stop() { t.cancel() }

func (t *trunkClient) domain() string {
	if t.cfg.Domain != "" {
		return t.cfg.Domain
	}
	host, _, err := net.SplitHostPort(t.cfg.Server)
	if err != nil {
		return strings.Trim(t.cfg.Server, "[]")
	}
	return host
}

func (t *trunkClient) authUser() string {
	if t.cfg.AuthUsername != "" {
		return t.cfg.AuthUsername
	}
	return t.cfg.Username
}

func (t *trunkClient) transport() string {
	if t.cfg.Transport == pb.SipTransport_SIP_TRANSPORT_TCP {
		return "TCP"
	}
	return "UDP"
}

func (t *trunkClient) run() {
	wait := trunkFirstRetry
	keepalive := time.NewTicker(trunkKeepalive)
	defer keepalive.Stop()
	for {
		expires, err := t.register()
		var next time.Duration
		if err != nil {
			t.set(false, err.Error(), time.Time{})
			log.Printf("sip: PBX registration failed: %s", err)
			next = wait
			wait = min(wait*2, trunkMaxRetry)
		} else {
			t.set(true, "", time.Now().Add(expires))
			wait = trunkFirstRetry
			next = expires * 8 / 10
		}
		t.s.changed()
		timer := time.NewTimer(next)
	waiting:
		for {
			select {
			case <-t.ctx.Done():
				timer.Stop()
				return
			case <-keepalive.C:
				t.mu.Lock()
				flow := t.flow
				t.mu.Unlock()
				if flow.Transport != "" {
					// RFC 5626 CRLF keepalive: conntrack and CGNAT keep the flow.
					_ = t.ep.Send(flow, []byte("\r\n\r\n"))
				}
			case <-timer.C:
				break waiting
			}
		}
	}
}

func (t *trunkClient) set(registered bool, detail string, expires time.Time) {
	t.mu.Lock()
	t.registered, t.detail, t.expires = registered, detail, expires
	t.mu.Unlock()
}

type trunkError string

func (e trunkError) Error() string { return string(e) }

// resolve finds the server's addresses and port.
func (t *trunkClient) resolve() ([]netip.Addr, uint16, error) {
	host, portText, err := net.SplitHostPort(t.cfg.Server)
	if err != nil {
		host, portText = strings.Trim(t.cfg.Server, "[]"), "5060"
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return nil, 0, trunkError("The PBX's port is not a number")
	}
	ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, 0, trunkError("Couldn't find the PBX's address")
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	return addrs, uint16(port), nil
}

// ensureFlow opens the flow to the server once: a UDP socket on the local address
// that routes to it, or a TCP connection.
func (t *trunkClient) ensureFlow() (sip.Source, error) {
	t.mu.Lock()
	flow := t.flow
	t.mu.Unlock()
	if flow.Transport != "" {
		return flow, nil
	}
	addrs, port, err := t.resolve()
	if err != nil {
		return sip.Source{}, err
	}
	remote := netip.AddrPortFrom(addrs[0], port)
	t.mu.Lock()
	t.servers = addrs
	t.mu.Unlock()
	if t.transport() == "TCP" {
		ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
		defer cancel()
		flow, err = t.ep.DialTCP(ctx, remote)
		if err != nil {
			return sip.Source{}, trunkError("Couldn't connect to the PBX")
		}
	} else {
		conn, err := net.Dial("udp", remote.String())
		if err != nil {
			return sip.Source{}, trunkError("No route to the PBX")
		}
		localAddr := conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		_ = conn.Close()
		local, err := t.ep.ListenUDP(netip.AddrPortFrom(localAddr, 0))
		if err != nil {
			return sip.Source{}, trunkError("Couldn't open a socket for the PBX")
		}
		flow = sip.Source{Transport: "UDP", Local: local, Remote: remote}
	}
	t.mu.Lock()
	t.flow = flow
	t.mu.Unlock()
	return flow, nil
}

// register sends REGISTER (answering one challenge) and gives the granted expiry.
func (t *trunkClient) register() (time.Duration, error) {
	flow, err := t.ensureFlow()
	if err != nil {
		return 0, err
	}
	expires := int(t.cfg.Expires)
	if expires == 0 {
		expires = 300
	}
	domain := t.domain()
	aor := "<sip:" + t.cfg.Username + "@" + domain + ">"
	tr := ""
	if flow.Transport == "TCP" {
		tr = ";transport=tcp"
	}
	contact := "<sip:" + t.contact + "@" + sip.HostPort(flow.Local.Addr().String(), int(flow.Local.Port())) + tr + ">"
	build := func(auth string, header string) *sip.Message {
		t.mu.Lock()
		t.cseq++
		cseq := t.cseq
		t.mu.Unlock()
		m := &sip.Message{Method: "REGISTER", RequestURI: "sip:" + domain}
		m.Add("From", aor+";tag="+t.fromTag)
		m.Add("To", aor)
		m.Add("Call-ID", t.callID)
		m.Add("CSeq", strconv.FormatUint(uint64(cseq), 10)+" REGISTER")
		m.Add("Contact", contact)
		m.Add("Expires", strconv.Itoa(expires))
		if auth != "" {
			m.Add(header, auth)
		}
		return m
	}
	resp, err := t.send(build("", ""), flow)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode == 401 || resp.StatusCode == 407 {
		header, auth := t.answer(resp, "REGISTER", "sip:"+domain)
		if auth == "" {
			return 0, trunkError("The PBX asks for a sign-in we can't answer")
		}
		if resp, err = t.send(build(auth, header), flow); err != nil {
			return 0, err
		}
	}
	switch {
	case resp.StatusCode == 200:
	case resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 407:
		return 0, trunkError("The PBX refused the username or password")
	default:
		return 0, trunkError("The PBX answered " + strconv.Itoa(resp.StatusCode))
	}
	granted := expires
	for _, c := range resp.Values("Contact") {
		if a, err := sip.ParseAddress(c); err == nil && a.URI.User == t.contact {
			if n, err := strconv.Atoi(a.Params["expires"]); err == nil {
				granted = n
			}
		}
	}
	if granted <= 0 {
		return 0, trunkError("The PBX gave no registration time")
	}
	return time.Duration(max(granted, 30)) * time.Second, nil
}

func (t *trunkClient) send(m *sip.Message, flow sip.Source) (*sip.Message, error) {
	tx, err := t.ep.Request(m, flow)
	if err != nil {
		return nil, trunkError("Couldn't send to the PBX")
	}
	var final *sip.Message
	for {
		select {
		case resp, ok := <-tx.Responses:
			if !ok {
				if final == nil {
					return nil, trunkError("The PBX did not answer")
				}
				return final, nil
			}
			if resp.StatusCode >= 200 {
				final = resp
			}
		case <-t.ctx.Done():
			return nil, trunkError("Stopped")
		}
	}
}

// answer builds Authorization (or Proxy-Authorization) for a challenge.
func (t *trunkClient) answer(resp *sip.Message, method, uri string) (string, string) {
	header, out := "WWW-Authenticate", "Authorization"
	if resp.StatusCode == 407 {
		header, out = "Proxy-Authenticate", "Proxy-Authorization"
	}
	for _, value := range resp.Values(header) {
		if ch, ok := sip.ParseChallenge(value); ok {
			t.mu.Lock()
			t.nc++
			nc := t.nc
			t.mu.Unlock()
			return out, ch.Authorization(method, uri, t.authUser(), t.password, nc)
		}
	}
	return "", ""
}

// authorize is an INVITE to send again with credentials after a challenge.
func (t *trunkClient) authorize(sent *sip.Message, resp *sip.Message) *sip.Message {
	header, auth := t.answer(resp, "INVITE", sent.RequestURI)
	if auth == "" {
		return nil
	}
	m := sent.Clone()
	m.Del("Via")
	m.Del("Authorization")
	m.Del("Proxy-Authorization")
	n, _, _ := sent.CSeq()
	m.Set("CSeq", strconv.FormatUint(uint64(n+1), 10)+" INVITE")
	m.Add(header, auth)
	return m
}

// isServer says whether a source is the PBX (its addresses, or our flow to it).
func (t *trunkClient) isServer(src sip.Source) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.flow.Transport == "TCP" {
		return src.Conn != 0 && src.Conn == t.flow.Conn
	}
	if src.Transport == "UDP" && src.Local != t.flow.Local {
		return false
	}
	for _, a := range t.servers {
		if a == src.Remote.Addr() {
			return true
		}
	}
	return false
}

// acceptsInvite: only while registered, and only to the contact user we registered.
func (t *trunkClient) acceptsInvite(m *sip.Message) bool {
	t.mu.Lock()
	registered := t.registered
	t.mu.Unlock()
	u, err := sip.ParseURI(m.RequestURI)
	return registered && err == nil && u.User == t.contact
}

func (t *trunkClient) ready() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.registered && t.flow.Transport != ""
}

// inbound is where an incoming VoLTE call goes on the PBX.
func (t *trunkClient) inbound() (sip.Source, string, string) {
	t.mu.Lock()
	flow := t.flow
	t.mu.Unlock()
	uri := t.cfg.InboundUri
	if uri == "" {
		uri = "sip:" + t.cfg.Username + "@" + t.domain()
	}
	return flow, uri, t.domain()
}

func (t *trunkClient) status() *pb.SipTrunkStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := &pb.SipTrunkStatus{Registered: t.registered, Detail: t.detail}
	if !t.expires.IsZero() {
		st.ExpiresMs = t.expires.UnixMilli()
	}
	return st
}
