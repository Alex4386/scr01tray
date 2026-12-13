//go:build linux

package rtprelay

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Alex4386/scr01tray/internal/voice"
)

// helper is the running voice helper.
type helper struct {
	out      *Writer
	detached atomic.Bool

	mu        sync.Mutex
	stop      chan struct{} // non-nil while media is on
	pacer     *voice.Pacer
	keepalive []byte
	sockets   map[string]*rtpSocket
	remotes   map[uint16]remote
	reported  map[string]bool
}

type rtpSocket struct {
	conn *net.UDPConn
	port uint16
}

// remote is where a port's downlink came from, and the socket it came to: the
// uplink goes back the same way (symmetric RTP).
type remote struct {
	conn *net.UDPConn
	addr *net.UDPAddr
}

// ServeVoice is the voice helper (`scr01pty voice`, as root): frames from the
// companion on in, its own on out. When in ends, it keeps any call alive, waits for
// it to end, disarms and returns.
func ServeVoice(in io.Reader, out io.Writer) error {
	// A dead companion's pipes then fail writes instead of killing the helper.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	signal.Ignore(syscall.SIGHUP)

	h := &helper{out: NewWriter(out), pacer: voice.NewPacer(), sockets: map[string]*rtpSocket{}, remotes: map[uint16]remote{}}
	g := newGuard(func(kind byte, payload []byte) { h.send(kind, 0, payload) })
	hello := g.start()
	onTerm(h.closeSockets)
	h.send(KindHello, 0, hello.Encode())
	go g.watchIMS(hello.IMSPid)

	for {
		frame, err := ReadFrame(in)
		if err != nil {
			break
		}
		switch frame.Kind {
		case KindKeepAlive:
			h.mu.Lock()
			h.keepalive = frame.Payload
			h.pacer.SetKeepalive(frame.Payload)
			h.mu.Unlock()
		case KindUplink:
			h.mu.Lock()
			h.pacer.Queue(frame.Port, frame.Payload)
			h.mu.Unlock()
		case KindMediaOn:
			h.mediaOn()
		case KindMediaOff:
			h.mediaOff()
		case KindArm:
			go g.arm(g.request())
		case KindDisarm:
			go g.disarm(g.request())
		}
	}

	// The companion is gone: hold the call with the keepalive until it ends.
	h.detached.Store(true)
	if !callIdle() {
		h.mediaOn()
		waitIdle()
	}
	h.mediaOff()
	g.finish()
	return nil
}

// send writes a frame while the companion is there.
func (h *helper) send(kind byte, port uint16, payload []byte) {
	if !h.detached.Load() {
		_ = h.out.Write(kind, port, payload)
	}
}

// report sends an error once per media session; the caller holds mu.
func (h *helper) report(key, text string) {
	if h.reported[key] {
		return
	}
	h.reported[key] = true
	go h.send(KindError, 0, []byte(text))
}

func (h *helper) mediaOn() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != nil {
		return
	}
	h.stop = make(chan struct{})
	h.reported = map[string]bool{}
	go h.run(h.stop)
}

func (h *helper) mediaOff() {
	h.mu.Lock()
	if h.stop != nil {
		close(h.stop)
		h.stop = nil
	}
	sockets := h.sockets
	h.sockets = map[string]*rtpSocket{}
	h.remotes = map[uint16]remote{}
	h.pacer = voice.NewPacer()
	h.pacer.SetKeepalive(h.keepalive)
	h.mu.Unlock()
	for _, s := range sockets {
		_ = s.conn.Close()
	}
}

func (h *helper) closeSockets() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sockets {
		_ = s.conn.Close()
	}
}

// run binds and paces while media is on.
func (h *helper) run(stop chan struct{}) {
	h.scan(stop)
	rescan := time.NewTicker(time.Second)
	defer rescan.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-rescan.C:
			h.scan(stop)
		case <-tick.C:
			h.tick(time.Now())
		}
	}
}

// rtpInterface: the modem's interfaces, rmnet on Qualcomm and ccmni on MediaTek.
func rtpInterface(iface net.Interface) bool {
	return iface.Flags&net.FlagUp != 0 && (strings.HasPrefix(iface.Name, "rmnet") || strings.HasPrefix(iface.Name, "ccmni"))
}

// scan binds the RTP ports on each modem interface that is up, and closes the
// sockets of those that went away.
func (h *helper) scan(stop chan struct{}) {
	interfaces, err := net.Interfaces()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != stop {
		return
	}
	if err != nil {
		h.report("interfaces", "interfaces: "+ErrnoName(err))
		return
	}
	wanted := map[string]bool{}
	for _, iface := range interfaces {
		if !rtpInterface(iface) {
			continue
		}
		for port := voice.RTPFirstPort; port <= voice.RTPLastPort; port++ {
			key := fmt.Sprintf("%s/%d/%d", iface.Name, iface.Index, port)
			wanted[key] = true
			if h.sockets[key] != nil {
				continue
			}
			conn, err := listen(iface.Name, port)
			if err != nil {
				h.report(key, "bind "+iface.Name+" "+strconv.Itoa(port)+": "+ErrnoName(err))
				continue
			}
			s := &rtpSocket{conn: conn, port: uint16(port)}
			h.sockets[key] = s
			go h.read(key, s)
		}
	}
	for key, s := range h.sockets {
		if !wanted[key] {
			_ = s.conn.Close()
			delete(h.sockets, key)
		}
	}
}

// listen binds [::]:port on one interface only, for IPv4 and IPv6.
func listen(iface string, port int) (*net.UDPConn, error) {
	fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_UDP)
	if err != nil {
		return nil, err
	}
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	_ = syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 0)
	if err := syscall.BindToDevice(fd, iface); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet6{Port: port}); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "rtp")
	defer f.Close()
	conn, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

// read passes a socket's RTP to the companion, and notes where it came from.
func (h *helper) read(key string, s *rtpSocket) {
	buffer := make([]byte, MaxPayload+1)
	for {
		n, from, err := s.conn.ReadFromUDP(buffer)
		if err != nil {
			h.mu.Lock()
			if h.sockets[key] == s {
				delete(h.sockets, key)
			}
			h.mu.Unlock()
			_ = s.conn.Close()
			return
		}
		packet := buffer[:n]
		if n > MaxPayload || voice.IsRTCP(packet) {
			continue
		}
		parsed, err := voice.Parse(packet)
		if err != nil {
			continue
		}
		h.mu.Lock()
		if h.sockets[key] != s {
			h.mu.Unlock()
			return
		}
		h.remotes[s.port] = remote{conn: s.conn, addr: from}
		h.pacer.Received(s.port, parsed, time.Now())
		h.mu.Unlock()
		h.send(KindPacket, s.port, packet)
	}
}

// tick sends this 20 ms's uplink, one packet per port with downlink.
func (h *helper) tick(now time.Time) {
	h.mu.Lock()
	outs := h.pacer.Tick(now)
	targets := make([]remote, len(outs))
	for i, out := range outs {
		targets[i] = h.remotes[out.Port]
	}
	h.mu.Unlock()
	for i, out := range outs {
		target := targets[i]
		if target.conn == nil {
			continue
		}
		if _, err := target.conn.WriteToUDP(out.Packet, target.addr); err != nil {
			name := ErrnoName(err)
			h.mu.Lock()
			h.report("send "+strconv.Itoa(int(out.Port))+" "+name, "send "+strconv.Itoa(int(out.Port))+": "+name)
			h.mu.Unlock()
		}
	}
}
