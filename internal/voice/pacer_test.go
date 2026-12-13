package voice

import (
	"bytes"
	"testing"
	"time"
)

func received(pt uint8) Packet { return Packet{PayloadType: pt, Payload: []byte{0xF0, 0x7C}} }

func parsed(t *testing.T, b []byte) Packet {
	t.Helper()
	p, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPacerWaitsForRTP(t *testing.T) {
	p := NewPacer()
	p.SetKeepalive([]byte{1, 2})
	p.Queue(1230, []byte{3})
	if out := p.Tick(time.Now()); len(out) != 0 {
		t.Fatalf("%v", out)
	}
}

func TestPacerOnePacketPerPortPerTick(t *testing.T) {
	p := NewPacer()
	now := time.Now()
	p.Received(1230, received(100), now)
	p.Received(1232, received(101), now)
	var first [2]Packet
	for tick := 0; tick < 3; tick++ {
		out := p.Tick(now)
		if len(out) != 2 || out[0].Port != 1230 || out[1].Port != 1232 {
			t.Fatalf("tick %d: %v", tick, out)
		}
		for i, o := range out {
			pkt := parsed(t, o.Packet)
			if !bytes.Equal(pkt.Payload, noDataPayload) {
				t.Errorf("payload % x", pkt.Payload)
			}
			if tick == 0 {
				first[i] = pkt
				if !pkt.Marker {
					t.Error("no marker on the first")
				}
				continue
			}
			if pkt.Marker || pkt.Seq != first[i].Seq+uint16(tick) || pkt.Timestamp != first[i].Timestamp+uint32(tick*320) {
				t.Errorf("tick %d: %+v", tick, pkt)
			}
		}
	}
	if first[0].PayloadType != 100 || first[1].PayloadType != 101 {
		t.Errorf("PT %d %d", first[0].PayloadType, first[1].PayloadType)
	}
	if first[0].SSRC == first[1].SSRC {
		t.Error("ports share an SSRC")
	}
}

func TestPacerQueueThenKeepalive(t *testing.T) {
	p := NewPacer()
	now := time.Now()
	p.Received(1230, received(100), now)
	p.SetKeepalive([]byte{9})
	for i := byte(1); i <= 6; i++ {
		p.Queue(1230, []byte{i})
	}
	var got []byte
	for i := 0; i < 5; i++ {
		got = append(got, parsed(t, p.Tick(now)[0].Packet).Payload...)
	}
	// Capped at 4, the oldest dropped; then the keepalive.
	if string(got) != "\x03\x04\x05\x06\x09" {
		t.Errorf("% x", got)
	}
}

func TestPacerTrimsAStandingQueue(t *testing.T) {
	p := NewPacer()
	now := time.Now()
	p.Received(1230, received(100), now)
	p.Queue(1230, []byte{1})
	p.Queue(1230, []byte{1})
	for i := 0; i < trimAfter; i++ {
		p.Queue(1230, []byte{1})
		p.Tick(now)
	}
	if n := len(p.ports[1230].queue); n != 1 {
		t.Errorf("queue %d", n)
	}
}

func TestPacerStopsForASilentPort(t *testing.T) {
	p := NewPacer()
	now := time.Now()
	p.Received(1230, received(100), now)
	if len(p.Tick(now.Add(10*time.Second))) != 1 {
		t.Fatal("stopped at 10 s")
	}
	if out := p.Tick(now.Add(10*time.Second + time.Millisecond)); len(out) != 0 {
		t.Fatalf("still sending: %v", out)
	}
}

func TestPacerKeepsFirstPayloadType(t *testing.T) {
	p := NewPacer()
	now := time.Now()
	p.Received(1230, received(100), now)
	p.Received(1230, received(101), now) // a telephone-event
	if out := p.Tick(now); len(out) != 1 || parsed(t, out[0].Packet).PayloadType != 100 {
		t.Fatalf("%v", out)
	}
}
