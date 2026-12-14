package voice

import (
	"sort"
	"time"
)

// Pacer limits.
const (
	// activeFor is how long a port keeps getting uplink after its last downlink.
	activeFor = 10 * time.Second
	pacerCap  = 4
	pacerHigh = 2
)

// noDataPayload is CMR 15 and one NO_DATA frame, octet-aligned: used only until
// the companion sends a keepalive (KeepAlive), which it repacks in the stream's
// format once the session knows it (voice.KeepaliveSetter).
var noDataPayload = []byte{0xF0, 0x7C}

// Out is one uplink packet for a port.
type Out struct {
	Port   uint16
	Packet []byte
}

// Pacer is the uplink's clock: every 20 ms each port the far side sends to gets one
// packet, of queued audio, else the keepalive, else NO_DATA. The network hangs up
// a call whose uplink stops (no_rtp) after about 10 s.
type Pacer struct {
	ports     map[uint16]*pacerPort
	keepalive []byte
}

type pacerPort struct {
	sender *Sender
	lastRx time.Time
	queue  [][]byte
	high   int
}

func NewPacer() *Pacer { return &Pacer{ports: map[uint16]*pacerPort{}} }

// Received records downlink RTP on a port. The port's first packet sets the
// uplink's payload type: a later telephone-event (DTMF) must not relabel the speech.
func (p *Pacer) Received(port uint16, pkt Packet, now time.Time) {
	pp := p.ports[port]
	if pp == nil {
		pp = &pacerPort{sender: NewSender(pkt.PayloadType)}
		p.ports[port] = pp
	}
	pp.lastRx = now
}

// SetKeepalive sets what a port gets when nothing is queued.
func (p *Pacer) SetKeepalive(payload []byte) {
	p.keepalive = append([]byte(nil), payload...)
}

// Queue adds an uplink payload for a port that has had downlink.
func (p *Pacer) Queue(port uint16, payload []byte) {
	pp := p.ports[port]
	if pp == nil {
		return
	}
	pp.queue = append(pp.queue, append([]byte(nil), payload...))
	if len(pp.queue) > pacerCap {
		pp.queue = pp.queue[1:]
	}
}

// Tick gives this tick's packets, by port.
func (p *Pacer) Tick(now time.Time) []Out {
	var out []Out
	for port, pp := range p.ports {
		if now.Sub(pp.lastRx) > activeFor {
			continue
		}
		if len(pp.queue) > pacerHigh {
			pp.high++
			if pp.high >= trimAfter {
				pp.queue = pp.queue[1:]
				pp.high = 0
			}
		} else {
			pp.high = 0
		}
		payload := p.keepalive
		if len(pp.queue) > 0 {
			payload = pp.queue[0]
			pp.queue = pp.queue[1:]
		}
		if len(payload) == 0 {
			payload = noDataPayload
		}
		out = append(out, Out{Port: port, Packet: pp.sender.Next(payload)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}
