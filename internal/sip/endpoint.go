package sip

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Transaction timers (RFC 3261 17); variables so tests can shorten them.
var (
	T1 = 500 * time.Millisecond
	T2 = 4 * time.Second
	// txLinger is how long a finished transaction absorbs retransmissions.
	txLinger = 32 * time.Second
	// tcpFirstWait and tcpIdle bound a TCP connection without traffic.
	tcpFirstWait = 30 * time.Second
	tcpIdle      = 60 * time.Second
)

// TCP connection caps.
const (
	maxConnsPerSource = 4
	maxConns          = 32
)

// UserAgent is the only product token we send (no version: scanners fingerprint it).
const UserAgent = "SCR01"

// ErrClosed: the endpoint or the connection is gone.
var ErrClosed = errors.New("sip: closed")

// EndpointConfig is what an endpoint asks its owner.
type EndpointConfig struct {
	// Admit runs for every datagram and TCP connection before any parsing: false
	// drops it without an answer. Nil admits everything.
	Admit func(Source) bool
	// Handle gets each new request (not retransmissions; ACKs to our non-2xx are
	// absorbed). It must not block.
	Handle func(*Request)
	// ConnClosed reports a TCP connection that ended.
	ConnClosed func(conn uint64)
	// Idle is how long a TCP connection may stay quiet; nil: 60 s.
	Idle func(Source) time.Duration
	// Dropped counts what was dropped before parsing (for the state, never logged in detail).
	Dropped func(reason string)
}

// Endpoint is the SIP transport and transaction layer over UDP and TCP sockets on
// exact addresses. Responses always go back to where the request came from.
type Endpoint struct {
	cfg EndpointConfig

	mu        sync.Mutex
	udp       map[netip.AddrPort]*net.UDPConn
	listeners []net.Listener
	conns     map[uint64]*tcpConn
	perSource map[string]int
	server    map[string]*serverTx
	client    map[string]*ClientTx
	pending   map[string]*pending2xx
	closed    bool
	nextConn  atomic.Uint64
	wg        sync.WaitGroup
}

type tcpConn struct {
	conn   net.Conn
	source Source
	mu     sync.Mutex
}

// NewEndpoint makes an endpoint with no sockets yet.
func NewEndpoint(cfg EndpointConfig) *Endpoint {
	return &Endpoint{
		cfg: cfg, udp: map[netip.AddrPort]*net.UDPConn{}, conns: map[uint64]*tcpConn{},
		perSource: map[string]int{}, server: map[string]*serverTx{}, client: map[string]*ClientTx{},
		pending: map[string]*pending2xx{},
	}
}

func (e *Endpoint) admit(s Source) bool { return e.cfg.Admit == nil || e.cfg.Admit(s) }

func (e *Endpoint) dropped(reason string) {
	if e.cfg.Dropped != nil {
		e.cfg.Dropped(reason)
	}
}

// ListenUDP binds a UDP socket on an exact address (port 0 picks one). Never give it
// a wildcard address for the SIP port: see docs/ai/sip-trunk.md.
func (e *Endpoint) ListenUDP(addr netip.AddrPort) (netip.AddrPort, error) {
	conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return netip.AddrPort{}, err
	}
	local := conn.LocalAddr().(*net.UDPAddr).AddrPort()
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = conn.Close()
		return netip.AddrPort{}, ErrClosed
	}
	e.udp[local] = conn
	e.mu.Unlock()
	e.wg.Add(1)
	go e.readUDP(conn, local)
	return local, nil
}

// ListenTCP listens on an exact address.
func (e *Endpoint) ListenTCP(addr netip.AddrPort) (netip.AddrPort, error) {
	l, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return netip.AddrPort{}, err
	}
	local := l.Addr().(*net.TCPAddr).AddrPort()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = l.Close()
		return netip.AddrPort{}, ErrClosed
	}
	e.listeners = append(e.listeners, l)
	e.mu.Unlock()
	e.wg.Add(1)
	go e.accept(l)
	return netip.AddrPortFrom(local.Addr().Unmap(), local.Port()), nil
}

// DialTCP opens a connection to a server (the trunk); messages on it go through Admit
// like any other.
func (e *Endpoint) DialTCP(ctx context.Context, remote netip.AddrPort) (Source, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", remote.String())
	if err != nil {
		return Source{}, err
	}
	return e.addConn(conn, true)
}

// Close closes every socket and ends every transaction.
func (e *Endpoint) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	for _, c := range e.udp {
		_ = c.Close()
	}
	for _, l := range e.listeners {
		_ = l.Close()
	}
	for _, c := range e.conns {
		_ = c.conn.Close()
	}
	for _, tx := range e.server {
		tx.stop()
	}
	for _, p := range e.pending {
		p.stopOnce()
	}
	clients := make([]*ClientTx, 0, len(e.client))
	for _, tx := range e.client {
		clients = append(clients, tx)
	}
	e.mu.Unlock()
	for _, tx := range clients {
		tx.finish(nil)
	}
	e.wg.Wait()
}

// UDPAddrs are the bound UDP addresses.
func (e *Endpoint) UDPAddrs() []netip.AddrPort {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []netip.AddrPort
	for a := range e.udp {
		out = append(out, a)
	}
	return out
}

func (e *Endpoint) readUDP(conn *net.UDPConn, local netip.AddrPort) {
	defer e.wg.Done()
	buf := make([]byte, MaxUDPMessage+1)
	for {
		n, remote, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		remote = netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port())
		src := Source{Transport: "UDP", Local: local, Remote: remote}
		if n > MaxUDPMessage {
			e.dropped("size")
			continue
		}
		if !e.admit(src) {
			e.dropped("source")
			continue
		}
		data := buf[:n]
		if len(bytes.TrimSpace(data)) == 0 {
			// RFC 5626 keepalive.
			continue
		}
		m, err := Parse(data)
		if err != nil {
			e.dropped("malformed")
			continue
		}
		e.dispatch(m, src)
	}
}

func (e *Endpoint) accept(l net.Listener) {
	defer e.wg.Done()
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if _, err := e.addConn(conn, false); err != nil {
			_ = conn.Close()
		}
	}
}

func tcpSource(conn net.Conn, id uint64) Source {
	local := conn.LocalAddr().(*net.TCPAddr).AddrPort()
	remote := conn.RemoteAddr().(*net.TCPAddr).AddrPort()
	return Source{Transport: "TCP", Conn: id,
		Local:  netip.AddrPortFrom(local.Addr().Unmap(), local.Port()),
		Remote: netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port())}
}

func (e *Endpoint) addConn(conn net.Conn, dialed bool) (Source, error) {
	id := e.nextConn.Add(1)
	src := tcpSource(conn, id)
	if !dialed && !e.admit(src) {
		e.dropped("source")
		return Source{}, errors.New("sip: source not admitted")
	}
	key := src.Key()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Source{}, ErrClosed
	}
	if !dialed && (e.perSource[key] >= maxConnsPerSource || len(e.conns) >= maxConns) {
		e.mu.Unlock()
		e.dropped("connections")
		return Source{}, errors.New("sip: too many connections")
	}
	c := &tcpConn{conn: conn, source: src}
	e.conns[id] = c
	e.perSource[key]++
	e.mu.Unlock()
	e.wg.Add(1)
	go e.readTCP(c)
	return src, nil
}

func (e *Endpoint) readTCP(c *tcpConn) {
	defer e.wg.Done()
	defer func() {
		_ = c.conn.Close()
		e.mu.Lock()
		delete(e.conns, c.source.Conn)
		key := c.source.Key()
		if e.perSource[key]--; e.perSource[key] <= 0 {
			delete(e.perSource, key)
		}
		e.mu.Unlock()
		if e.cfg.ConnClosed != nil {
			e.cfg.ConnClosed(c.source.Conn)
		}
	}()
	r := bufio.NewReaderSize(c.conn, 4096)
	first := true
	for {
		wait := tcpIdle
		if first {
			wait = tcpFirstWait
		} else if e.cfg.Idle != nil {
			wait = e.cfg.Idle(c.source)
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(wait))
		data, ping, err := readStreamMessage(r)
		if err != nil {
			return
		}
		if ping {
			// RFC 5626 section 4.4.1: CRLFCRLF ping, CRLF pong.
			_ = e.writeConn(c, []byte("\r\n"))
			continue
		}
		if !e.admit(c.source) {
			return
		}
		m, err := Parse(data)
		if err != nil {
			e.dropped("malformed")
			return
		}
		first = false
		e.dispatch(m, c.source)
	}
}

// readStreamMessage reads one message framed by Content-Length, or a CRLFCRLF ping.
func readStreamMessage(r *bufio.Reader) ([]byte, bool, error) {
	var head bytes.Buffer
	blank := 0
	// Leading CRLFs: a ping is two of them in a row with nothing else.
	for {
		b, err := r.Peek(1)
		if err != nil {
			return nil, false, err
		}
		if b[0] != '\r' && b[0] != '\n' {
			break
		}
		_, _ = r.ReadByte()
		if b[0] == '\n' {
			blank++
			if blank == 2 {
				return nil, true, nil
			}
		}
	}
	contentLength := -1
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				return nil, false, ErrTooLarge
			}
			return nil, false, err
		}
		head.Write(line)
		if head.Len() > MaxTCPMessage {
			return nil, false, ErrTooLarge
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if trimmed == "" {
			break
		}
		name, value, ok := strings.Cut(trimmed, ":")
		if ok {
			name = strings.ToLower(strings.TrimSpace(name))
			if name == "content-length" || name == "l" {
				n, err := strconv.Atoi(strings.TrimSpace(value))
				if err != nil || n < 0 {
					return nil, false, ErrMalformed
				}
				contentLength = n
			}
		}
	}
	if contentLength < 0 {
		// Required on streams (RFC 3261 18.3).
		return nil, false, ErrMalformed
	}
	if head.Len()+contentLength > MaxTCPMessage {
		return nil, false, ErrTooLarge
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, false, err
	}
	head.Write(body)
	return head.Bytes(), false, nil
}

func (e *Endpoint) writeConn(c *tcpConn, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.conn.Write(data)
	return err
}

// Send writes raw bytes to a source the way it came.
func (e *Endpoint) Send(dst Source, data []byte) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrClosed
	}
	if dst.Transport == "TCP" {
		c := e.conns[dst.Conn]
		e.mu.Unlock()
		if c == nil {
			return ErrClosed
		}
		return e.writeConn(c, data)
	}
	conn := e.udp[dst.Local]
	e.mu.Unlock()
	if conn == nil {
		return ErrClosed
	}
	_, err := conn.WriteToUDPAddrPort(data, dst.Remote)
	return err
}

// SendMessage validates and sends a message without a transaction (ACK for 2xx, a
// stateless response).
func (e *Endpoint) SendMessage(dst Source, m *Message) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return e.Send(dst, m.Bytes())
}

// Stateless sends a request outside any transaction (an ACK for a 2xx): a Via with a
// fresh branch goes on top. The message as sent is returned.
func (e *Endpoint) Stateless(m *Message, dst Source) (*Message, error) {
	m = m.Clone()
	m.Headers = append([]Header{{"Via", "SIP/2.0/" + dst.Transport + " " +
		HostPort(dst.Local.Addr().String(), int(dst.Local.Port())) + ";branch=" + NewBranch() + ";rport"}}, m.Headers...)
	if m.Get("Max-Forwards") == "" {
		m.Add("Max-Forwards", "70")
	}
	return m, e.SendMessage(dst, m)
}

// Request is an incoming request and its server transaction.
type Request struct {
	Msg    *Message
	Source Source
	// Cancelled is, for a CANCEL, the INVITE it cancels (nil when none matched:
	// the endpoint has already answered 481 then, and Handle is not called).
	Cancelled *Request
	tx        *serverTx
	e         *Endpoint
}

type serverTx struct {
	key      string
	invite   bool
	mu       sync.Mutex
	last     []byte
	final    bool
	done     chan struct{}
	doneOnce sync.Once
	request  *Request
}

func (tx *serverTx) stop() { tx.doneOnce.Do(func() { close(tx.done) }) }

type pending2xx struct {
	// peer: where the 2xx went; only its ACK stops the retransmissions.
	peer    Source
	done    chan struct{}
	once    sync.Once
	acked   atomic.Bool
	timeout func()
}

func (p *pending2xx) stopOnce() { p.once.Do(func() { close(p.done) }) }

func txKey(branch, method string) string {
	if method == "ACK" {
		method = "INVITE"
	}
	return branch + "|" + method
}

func dialogKey(callID string, cseq uint32) string {
	return callID + "|" + strconv.FormatUint(uint64(cseq), 10)
}

func (e *Endpoint) dispatch(m *Message, src Source) {
	if !m.IsRequest() {
		e.dispatchResponse(m)
		return
	}
	via, err := m.TopVia()
	if err != nil {
		return
	}
	branch := via.Branch()
	if !strings.HasPrefix(branch, "z9hG4bK") {
		// RFC 2543 peers: match on Call-ID, CSeq and From tag instead.
		branch = "2543|" + m.CallID() + "|" + m.Get("CSeq") + "|" + m.FromTag()
		if m.Method == "ACK" {
			n, _, _ := m.CSeq()
			branch = "2543|" + m.CallID() + "|" + strconv.FormatUint(uint64(n), 10) + " INVITE|" + m.FromTag()
		}
	}
	// Server transactions belong to the source too (RFC 3261 17.2.3 matches the Via
	// sent-by as well): a request from elsewhere with a known branch is not taken as
	// a retransmission, and a CANCEL from elsewhere matches no INVITE.
	branch += "|" + src.Transport + "|" + src.Remote.String()
	switch m.Method {
	case "ACK":
		e.mu.Lock()
		tx := e.server[txKey(branch, "ACK")]
		n, _, _ := m.CSeq()
		p := e.pending[dialogKey(m.CallID(), n)]
		e.mu.Unlock()
		if tx != nil && tx.isFinalNon2xx() {
			tx.stop()
			return
		}
		if p != nil && p.peer.Remote == src.Remote && p.peer.Transport == src.Transport {
			p.acked.Store(true)
			p.stopOnce()
		}
		if e.cfg.Handle != nil {
			e.cfg.Handle(&Request{Msg: m, Source: src, e: e})
		}
		return
	case "CANCEL":
		e.mu.Lock()
		if tx := e.server[txKey(branch, "CANCEL")]; tx != nil {
			e.mu.Unlock()
			tx.retransmit(e, src)
			return
		}
		invite := e.server[txKey(branch, "INVITE")]
		tx := &serverTx{key: txKey(branch, "CANCEL"), done: make(chan struct{})}
		e.server[tx.key] = tx
		e.mu.Unlock()
		r := &Request{Msg: m, Source: src, tx: tx, e: e}
		tx.request = r
		if invite == nil || invite.isFinal() {
			_ = r.Respond(NewResponse(m, 481, NewTag()))
			return
		}
		r.Cancelled = invite.request
		if e.cfg.Handle != nil {
			e.cfg.Handle(r)
		}
		return
	}
	key := txKey(branch, m.Method)
	e.mu.Lock()
	if tx := e.server[key]; tx != nil {
		e.mu.Unlock()
		tx.retransmit(e, src)
		return
	}
	tx := &serverTx{key: key, invite: m.Method == "INVITE", done: make(chan struct{})}
	e.server[key] = tx
	e.mu.Unlock()
	r := &Request{Msg: m, Source: src, tx: tx, e: e}
	tx.request = r
	// A transaction nobody answers is dropped after a while.
	time.AfterFunc(5*time.Minute, func() { e.forget(tx) })
	if e.cfg.Handle != nil {
		e.cfg.Handle(r)
	}
}

func (tx *serverTx) isFinal() bool {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.final
}

func (tx *serverTx) isFinalNon2xx() bool {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.final && tx.last != nil && !bytes.HasPrefix(tx.last, []byte("SIP/2.0 2"))
}

func (tx *serverTx) retransmit(e *Endpoint, src Source) {
	tx.mu.Lock()
	last := tx.last
	tx.mu.Unlock()
	if last != nil {
		_ = e.Send(src, last)
	}
}

func (e *Endpoint) forget(tx *serverTx) {
	e.mu.Lock()
	if e.server[tx.key] == tx {
		delete(e.server, tx.key)
	}
	e.mu.Unlock()
	tx.stop()
}

// Respond sends a response in the request's transaction. A final non-2xx to an
// INVITE over UDP is retransmitted until the ACK.
func (r *Request) Respond(resp *Message) error {
	if r.tx == nil {
		// ACK has no transaction.
		return nil
	}
	if err := resp.Validate(); err != nil {
		return err
	}
	data := resp.Bytes()
	tx := r.tx
	tx.mu.Lock()
	if tx.final {
		tx.mu.Unlock()
		return nil
	}
	tx.last = data
	final := resp.StatusCode >= 200
	tx.final = final
	tx.mu.Unlock()
	err := r.e.Send(r.Source, data)
	if !final {
		return err
	}
	if tx.invite && resp.StatusCode >= 300 && r.Source.Transport == "UDP" {
		go r.e.retransmitUntil(tx.done, r.Source, data, func() {})
	}
	time.AfterFunc(txLinger, func() { r.e.forget(tx) })
	return err
}

// RespondOK sends a 2xx to an INVITE and retransmits it over UDP until the ACK
// (RFC 3261 13.3.1.4); timeout runs when no ACK came in 64*T1.
func (r *Request) RespondOK(resp *Message, timeout func()) error {
	n, _, _ := r.Msg.CSeq()
	key := dialogKey(r.Msg.CallID(), n)
	p := &pending2xx{peer: r.Source, done: make(chan struct{}), timeout: timeout}
	r.e.mu.Lock()
	r.e.pending[key] = p
	r.e.mu.Unlock()
	if err := r.Respond(resp); err != nil {
		return err
	}
	data := resp.Bytes()
	go func() {
		defer func() {
			r.e.mu.Lock()
			if r.e.pending[key] == p {
				delete(r.e.pending, key)
			}
			r.e.mu.Unlock()
		}()
		resend := r.Source.Transport == "UDP"
		r.e.retransmitUntil(p.done, r.Source, data, func() {
			if !p.acked.Load() && timeout != nil {
				timeout()
			}
		}, resend)
	}()
	return nil
}

// retransmitUntil resends data at T1, doubling to T2, until done closes or 64*T1
// passed (then expired runs). With resend false it only waits.
func (e *Endpoint) retransmitUntil(done <-chan struct{}, dst Source, data []byte, expired func(), resend ...bool) {
	send := len(resend) == 0 || resend[0]
	interval := T1
	deadline := time.NewTimer(64 * T1)
	defer deadline.Stop()
	for {
		tick := time.NewTimer(interval)
		select {
		case <-done:
			tick.Stop()
			return
		case <-deadline.C:
			tick.Stop()
			expired()
			return
		case <-tick.C:
			if send {
				_ = e.Send(dst, data)
			}
			interval = min(interval*2, T2)
		}
	}
}

func (e *Endpoint) dispatchResponse(m *Message) {
	via, err := m.TopVia()
	if err != nil {
		return
	}
	_, method, err := m.CSeq()
	if err != nil {
		return
	}
	e.mu.Lock()
	tx := e.client[txKey(via.Branch(), method)]
	e.mu.Unlock()
	if tx != nil {
		tx.receive(m)
	}
}

// ClientTx is one request we sent and its responses.
type ClientTx struct {
	e         *Endpoint
	key       string
	request   *Message
	dst       Source
	Responses chan *Message
	mu        sync.Mutex
	gotAny    bool
	final     bool
	ack       []byte
	done      chan struct{}
	doneOnce  sync.Once
}

// Request sends a request in a new client transaction. A Via for dst's local address
// and a fresh branch go on top; Max-Forwards and User-Agent are added when missing.
// Responses arrive on the returned transaction's channel, which closes after the
// final one (a 408 is made up when none came).
func (e *Endpoint) Request(m *Message, dst Source) (*ClientTx, error) {
	return e.request(m, dst, NewBranch())
}

func (e *Endpoint) request(m *Message, dst Source, branch string) (*ClientTx, error) {
	m = m.Clone()
	m.Headers = append([]Header{{"Via", "SIP/2.0/" + dst.Transport + " " +
		HostPort(dst.Local.Addr().String(), int(dst.Local.Port())) + ";branch=" + branch + ";rport"}}, m.Headers...)
	if m.Get("Max-Forwards") == "" {
		m.Add("Max-Forwards", "70")
	}
	if m.Get("User-Agent") == "" {
		m.Add("User-Agent", UserAgent)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	tx := &ClientTx{e: e, key: txKey(branch, m.Method), request: m, dst: dst,
		Responses: make(chan *Message, 16), done: make(chan struct{})}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, ErrClosed
	}
	e.client[tx.key] = tx
	e.mu.Unlock()
	data := m.Bytes()
	if err := e.Send(dst, data); err != nil {
		e.mu.Lock()
		delete(e.client, tx.key)
		e.mu.Unlock()
		return nil, err
	}
	go tx.run(data)
	return tx, nil
}

// Message is the request as sent (with our Via).
func (tx *ClientTx) Message() *Message { return tx.request }

func (tx *ClientTx) run(data []byte) {
	interval := T1
	deadline := time.NewTimer(64 * T1)
	defer deadline.Stop()
	invite := tx.request.Method == "INVITE"
	for {
		tick := time.NewTimer(interval)
		select {
		case <-tx.done:
			tick.Stop()
			return
		case <-deadline.C:
			tick.Stop()
			tx.mu.Lock()
			got := tx.gotAny
			tx.mu.Unlock()
			if invite && got {
				// A ringing INVITE waits for its final answer (the caller cancels it),
				// but not forever.
				select {
				case <-tx.done:
				case <-time.After(3 * time.Minute):
					tx.finish(NewResponse(tx.request, 408, ""))
				}
				return
			}
			timeout := NewResponse(tx.request, 408, "")
			tx.finish(timeout)
			return
		case <-tick.C:
			tx.mu.Lock()
			got := tx.gotAny
			tx.mu.Unlock()
			if tx.dst.Transport == "UDP" && !(invite && got) {
				_ = tx.e.Send(tx.dst, data)
			}
			if invite {
				interval *= 2
			} else {
				interval = min(interval*2, T2)
			}
		}
	}
}

func (tx *ClientTx) receive(m *Message) {
	tx.mu.Lock()
	if tx.final {
		ack := tx.ack
		tx.mu.Unlock()
		// A retransmitted final: ACK it again.
		if ack != nil {
			_ = tx.e.Send(tx.dst, ack)
		}
		return
	}
	tx.gotAny = true
	final := m.StatusCode >= 200
	tx.mu.Unlock()
	if final && tx.request.Method == "INVITE" && m.StatusCode >= 300 {
		ack := tx.nonOKAck(m)
		tx.mu.Lock()
		tx.ack = ack
		tx.mu.Unlock()
		_ = tx.e.Send(tx.dst, ack)
	}
	if !final {
		select {
		case tx.Responses <- m:
		default:
		}
		return
	}
	tx.finish(m)
}

// finish delivers the final response (nil: none) and closes the channel; the
// transaction lingers to absorb retransmissions.
func (tx *ClientTx) finish(m *Message) {
	tx.mu.Lock()
	if tx.final {
		tx.mu.Unlock()
		return
	}
	tx.final = true
	tx.mu.Unlock()
	if m != nil {
		select {
		case tx.Responses <- m:
		default:
			// Make room: the final matters most.
			select {
			case <-tx.Responses:
			default:
			}
			tx.Responses <- m
		}
	}
	close(tx.Responses)
	tx.doneOnce.Do(func() { close(tx.done) })
	time.AfterFunc(txLinger, func() {
		tx.e.mu.Lock()
		if tx.e.client[tx.key] == tx {
			delete(tx.e.client, tx.key)
		}
		tx.e.mu.Unlock()
	})
}

// SetAck remembers the ACK for a 2xx, sent again if the 2xx is retransmitted.
func (tx *ClientTx) SetAck(ack *Message) {
	tx.mu.Lock()
	tx.ack = ack.Bytes()
	tx.mu.Unlock()
}

// nonOKAck is the ACK for a non-2xx final (RFC 3261 17.1.1.3): same branch, To from
// the response.
func (tx *ClientTx) nonOKAck(resp *Message) []byte {
	ack := &Message{Method: "ACK", RequestURI: tx.request.RequestURI}
	ack.Add("Via", tx.request.Get("Via"))
	for _, r := range tx.request.Values("Route") {
		ack.Add("Route", r)
	}
	ack.Add("From", tx.request.Get("From"))
	ack.Add("To", resp.Get("To"))
	ack.Add("Call-ID", tx.request.CallID())
	n, _, _ := tx.request.CSeq()
	ack.Add("CSeq", strconv.FormatUint(uint64(n), 10)+" ACK")
	ack.Add("Max-Forwards", "70")
	return ack.Bytes()
}

// Cancel sends a CANCEL for an INVITE that has no final answer yet; reason goes in a
// Reason header when set.
func (tx *ClientTx) Cancel(reason string) {
	tx.mu.Lock()
	final := tx.final
	tx.mu.Unlock()
	if final || tx.request.Method != "INVITE" {
		return
	}
	c := &Message{Method: "CANCEL", RequestURI: tx.request.RequestURI}
	for _, r := range tx.request.Values("Route") {
		c.Add("Route", r)
	}
	c.Add("From", tx.request.Get("From"))
	c.Add("To", tx.request.Get("To"))
	c.Add("Call-ID", tx.request.CallID())
	n, _, _ := tx.request.CSeq()
	c.Add("CSeq", strconv.FormatUint(uint64(n), 10)+" CANCEL")
	if reason != "" {
		c.Add("Reason", reason)
	}
	via, err := tx.request.TopVia()
	if err != nil {
		return
	}
	ctx, err := tx.e.request(c, tx.dst, via.Branch())
	if err != nil {
		return
	}
	go func() {
		for range ctx.Responses {
		}
	}()
}

// Done is closed after the final response.
func (tx *ClientTx) Done() <-chan struct{} { return tx.done }
