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
	// rx and tx count packets by port while media is on, for the stats.
	rx, tx map[uint16]int64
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
	h.rx, h.tx = map[uint16]int64{}, map[uint16]int64{}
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
	started := time.Now()
	base := readCounters()
	h.scan(stop)
	rescan := time.NewTicker(time.Second)
	defer rescan.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	stats := time.NewTimer(nextStats(0))
	defer stats.Stop()
	for {
		select {
		case <-stop:
			return
		case <-rescan.C:
			h.scan(stop)
		case <-tick.C:
			h.tick(time.Now())
		case <-stats.C:
			elapsed := time.Since(started)
			h.stats(stop, elapsed, base)
			stats.Reset(nextStats(elapsed))
		}
	}
}

// counters are the kernel's: UDP datagrams to no socket, and the modem
// interfaces' received packets.
type counters struct {
	noPorts4, noPorts6 int64
	interfaceRx        map[string]int64
}

func readCounters() counters {
	c := counters{noPorts4: -1, noPorts6: -1, interfaceRx: map[string]int64{}}
	if b, err := os.ReadFile("/proc/net/snmp"); err == nil {
		c.noPorts4 = udpNoPorts(string(b))
	}
	if b, err := os.ReadFile("/proc/net/snmp6"); err == nil {
		c.noPorts6 = udp6NoPorts(string(b))
	}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if !rtpInterface(iface) {
			continue
		}
		b, err := os.ReadFile("/sys/class/net/" + iface.Name + "/statistics/rx_packets")
		if err != nil {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			c.interfaceRx[iface.Name] = n
		}
	}
	return c
}

// stats sends a KindStats frame: ports, counts and interface names, no addresses.
func (h *helper) stats(stop chan struct{}, elapsed time.Duration, base counters) {
	now := readCounters()
	line := statsLine{elapsed: elapsed, noPorts4: delta(now.noPorts4, base.noPorts4),
		noPorts6: delta(now.noPorts6, base.noPorts6), interfaceRx: map[string]int64{},
		rx: map[uint16]int64{}, tx: map[uint16]int64{}}
	for name, n := range now.interfaceRx {
		line.interfaceRx[name] = delta(n, base.interfaceRx[name])
	}
	h.mu.Lock()
	if h.stop != stop {
		h.mu.Unlock()
		return
	}
	seen := map[string]bool{}
	for key := range h.sockets {
		line.bound++
		if name, _, ok := strings.Cut(key, "/"); ok && !seen[name] {
			seen[name] = true
			line.ifaces = append(line.ifaces, name)
		}
	}
	for port, n := range h.rx {
		line.rx[port] = n
	}
	for port, n := range h.tx {
		line.tx[port] = n
	}
	h.mu.Unlock()
	h.send(KindStats, 0, []byte(line.String()))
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
		if h.rx != nil {
			h.rx[s.port]++
		}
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
			continue
		}
		h.mu.Lock()
		if h.tx != nil {
			h.tx[out.Port]++
		}
		h.mu.Unlock()
	}
}
