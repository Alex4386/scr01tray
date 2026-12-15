//go:build companion

package companion

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Alex4386/scr01tray/internal/sip"
	"github.com/Alex4386/scr01tray/internal/voice"
)

// latchWindow is how long the RTP destination may still move to where the peer's
// packets come from (symmetric RTP through NAT), and only from the signalling peer's IP.
const latchWindow = 2 * time.Second

// sipMedia is a SIP call's RTP and RTCP sockets on the local address the peer reached.
// RTP only ever goes to the signalling peer's IP: an SDP c= address elsewhere is not
// sent to (no reflection to a third party); we then wait for the peer's packets.
type sipMedia struct {
	rtp, rtcp *net.UDPConn
	local     netip.AddrPort
	signal    netip.Addr
	bridge    atomic.Pointer[voice.Bridge]
	cname     string

	mu         sync.Mutex
	peer       netip.AddrPort
	peerRTCP   netip.AddrPort
	mux        bool
	latchUntil time.Time
	closed     bool
}

var errNoRTPPort = errors.New("no free RTP port")

// newMedia binds an even RTP port and the next one for RTCP from the configured range.
func (s *SIP) newMedia(local, signal netip.Addr) (*sipMedia, error) {
	s.mu.Lock()
	lo, hi := int(s.settings.RtpPortMin), int(s.settings.RtpPortMax)
	s.mu.Unlock()
	if lo == 0 {
		lo = sipDefaultRTPMin
	}
	if hi == 0 {
		hi = sipDefaultRTPMax
	}
	lo += lo % 2
	pairs := (hi - lo) / 2
	if pairs <= 0 {
		return nil, errNoRTPPort
	}
	start := rand.IntN(pairs)
	for i := 0; i < pairs; i++ {
		port := lo + 2*((start+i)%pairs)
		rtp, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, uint16(port))))
		if err != nil {
			continue
		}
		rtcp, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, uint16(port+1))))
		if err != nil {
			_ = rtp.Close()
			continue
		}
		m := &sipMedia{rtp: rtp, rtcp: rtcp, local: netip.AddrPortFrom(local.Unmap(), uint16(port)),
			signal: signal.Unmap(), cname: sip.RandomToken(8)}
		go m.read(rtp, false)
		go m.read(rtcp, true)
		return m, nil
	}
	return nil, errNoRTPPort
}

// setRemote takes the peer's SDP address and port.
func (m *sipMedia) setRemote(choice sip.Choice) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mux = choice.RTCPMux
	m.latchUntil = time.Now().Add(latchWindow)
	addr, err := netip.ParseAddr(choice.RemoteAddr)
	if err != nil || addr.Unmap() != m.signal || choice.RemotePort == 0 {
		// Wait for the peer's first packet from its signalling address.
		return
	}
	m.peer = netip.AddrPortFrom(m.signal, uint16(choice.RemotePort))
	m.peerRTCP = netip.AddrPortFrom(m.signal, uint16(choice.RemotePort+1))
}

func (m *sipMedia) attach(b *voice.Bridge) { m.bridge.Store(b) }

func (m *sipMedia) read(conn *net.UDPConn, isRTCP bool) {
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if from.Addr() != m.signal {
			continue
		}
		packet := buf[:n]
		m.mu.Lock()
		if time.Now().Before(m.latchUntil) || !m.peer.IsValid() {
			if isRTCP {
				m.peerRTCP = from
			} else if !voice.IsRTCP(packet) {
				m.peer = from
				if m.mux {
					m.peerRTCP = from
				}
			}
		}
		m.mu.Unlock()
		if isRTCP || voice.IsRTCP(packet) {
			continue
		}
		if b := m.bridge.Load(); b != nil {
			b.FromSIP(append([]byte(nil), packet...))
		}
	}
}

// send writes RTP to the peer (nothing until its address is known).
func (m *sipMedia) send(packet []byte) {
	m.mu.Lock()
	peer, closed := m.peer, m.closed
	m.mu.Unlock()
	if closed || !peer.IsValid() {
		return
	}
	_, _ = m.rtp.WriteToUDPAddrPort(packet, peer)
}

// reports sends an RTCP sender report every 5 s while the bridge runs.
func (m *sipMedia) reports(ctx context.Context, b *voice.Bridge) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ssrc, ts, packets, octets := b.SenderStats()
		if packets == 0 {
			continue
		}
		report := voice.SenderReport(ssrc, time.Now(), ts, packets, octets, m.cname)
		m.mu.Lock()
		dst, mux, closed := m.peerRTCP, m.mux, m.closed
		m.mu.Unlock()
		if closed || !dst.IsValid() {
			continue
		}
		conn := m.rtcp
		if mux {
			conn = m.rtp
		}
		_, _ = conn.WriteToUDPAddrPort(report, dst)
	}
}

func (m *sipMedia) close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	_ = m.rtp.Close()
	_ = m.rtcp.Close()
}
