package voice

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeLink struct {
	down chan Datagram
	mu   sync.Mutex
	up   []Datagram
}

func newFakeLink() *fakeLink { return &fakeLink{down: make(chan Datagram, 1024)} }

func (l *fakeLink) Downlink() <-chan Datagram { return l.down }

func (l *fakeLink) Uplink(port uint16, payload []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.up = append(l.up, Datagram{Port: port, Packet: append([]byte(nil), payload...)})
	return nil
}

func (l *fakeLink) uplinks() []Datagram {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Datagram(nil), l.up...)
}

type fakeCodec struct {
	codecs *fakeCodecs
	rate   int
}

func (c *fakeCodec) Process(in []byte) ([][]byte, error) {
	c.codecs.mu.Lock()
	defer c.codecs.mu.Unlock()
	if c.rate == 0 {
		c.codecs.decoded = append(c.codecs.decoded, append([]byte(nil), in...))
		return [][]byte{bytes.Repeat([]byte{0x11}, FramePCMBytes)}, nil
	}
	mode := 0
	for i, r := range BitRates {
		if r == c.rate {
			mode = i
		}
	}
	return [][]byte{Frame{Type: uint8(mode), Good: true, Data: make([]byte, speechBytes[mode])}.Storage()}, nil
}

func (c *fakeCodec) Close() error {
	c.codecs.mu.Lock()
	defer c.codecs.mu.Unlock()
	c.codecs.closed++
	return nil
}

type fakeCodecs struct {
	mu       sync.Mutex
	failOpen bool
	decoders int
	rates    []int
	decoded  [][]byte
	closed   int
}

func (f *fakeCodecs) Decoder() (Codec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decoders++
	return &fakeCodec{codecs: f}, nil
}

func (f *fakeCodecs) Encoder(rate int) (Codec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOpen {
		return nil, errors.New("no encoder")
	}
	f.rates = append(f.rates, rate)
	return &fakeCodec{codecs: f, rate: rate}, nil
}

func (f *fakeCodecs) snapshot() (decoders int, rates []int, decoded [][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.decoders, append([]int(nil), f.rates...), append([][]byte(nil), f.decoded...)
}

// rtpSender makes the far side's packets.
type rtpSender struct {
	seq uint16
	ts  uint32
}

func (r *rtpSender) packet(cmr uint8, f Frame) []byte {
	r.seq++
	r.ts += FrameTicks
	return Packet{PayloadType: 100, Seq: r.seq, Timestamp: r.ts, SSRC: 42, Payload: PackOctetAligned(cmr, []Frame{f})}.Marshal()
}

func mode(ft uint8) Frame { return Frame{Type: ft, Good: true, Data: make([]byte, speechBytes[ft])} }

type harness struct {
	link    *fakeLink
	codecs  *fakeCodecs
	session *Session
	mu      sync.Mutex
	pcm     [][]byte
	status  []Status
	done    chan error
	cancel  context.CancelFunc
}

func newHarness(t *testing.T, listening bool) *harness {
	h := &harness{link: newFakeLink(), codecs: &fakeCodecs{}, done: make(chan error, 1)}
	h.session = NewSession(h.link, h.codecs, NewMixer(),
		func(b []byte) { h.mu.Lock(); h.pcm = append(h.pcm, b); h.mu.Unlock() },
		func(s Status) { h.mu.Lock(); h.status = append(h.status, s); h.mu.Unlock() })
	h.session.SetListening(listening)
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.done <- h.session.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-h.done })
	return h
}

func (h *harness) send(port uint16, packet []byte) {
	h.link.down <- Datagram{Port: port, Packet: packet}
}

func (h *harness) pcmChunks() [][]byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([][]byte(nil), h.pcm...)
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSessionDecodesSpeech(t *testing.T) {
	h := newHarness(t, true)
	var far rtpSender
	for i := 0; i < 3; i++ {
		h.send(1230, far.packet(NoRequest, mode(2)))
	}
	eventually(t, "pcm", func() bool { return len(h.pcmChunks()) > 0 })
	chunk := h.pcmChunks()[0]
	if len(chunk) != FramePCMBytes || chunk[0] != 0x11 {
		t.Fatalf("pcm %d % x", len(chunk), chunk[:2])
	}
	_, _, decoded := h.codecs.snapshot()
	if len(decoded) == 0 || len(decoded[0]) != 33 || decoded[0][0] != 0x14 {
		t.Fatalf("decoder input %v", decoded)
	}
}

func TestSessionSIDIsSilenceWithoutTheCodec(t *testing.T) {
	h := newHarness(t, true)
	var far rtpSender
	h.send(1230, far.packet(NoRequest, mode(FTSID)))
	eventually(t, "pcm", func() bool { return len(h.pcmChunks()) >= 3 })
	for _, chunk := range h.pcmChunks() {
		if !bytes.Equal(chunk, make([]byte, FramePCMBytes)) {
			t.Fatal("not silence")
		}
	}
	if decoders, _, _ := h.codecs.snapshot(); decoders != 0 {
		t.Fatal("decoder opened for SID")
	}
}

func TestSessionIdleWithoutListeners(t *testing.T) {
	h := newHarness(t, false)
	var far rtpSender
	for i := 0; i < 10; i++ {
		h.send(1230, far.packet(NoRequest, mode(8)))
	}
	time.Sleep(200 * time.Millisecond)
	decoders, rates, _ := h.codecs.snapshot()
	if decoders != 0 || len(rates) != 0 || len(h.link.uplinks()) != 0 || len(h.pcmChunks()) != 0 {
		t.Fatalf("worked for no one: %d %v", decoders, rates)
	}
}

func TestSessionUplinkToTheSpeechPort(t *testing.T) {
	h := newHarness(t, true)
	var far rtpSender
	h.send(1236, far.packet(NoRequest, mode(FTSID)))
	h.send(1234, far.packet(NoRequest, mode(2)))
	h.send(1236, far.packet(NoRequest, mode(FTSID)))
	time.Sleep(10 * time.Millisecond)
	start := len(h.link.uplinks())
	eventually(t, "uplink", func() bool { return len(h.link.uplinks()) > start+2 })
	up := h.link.uplinks()
	last := up[len(up)-1]
	if last.Port != 1234 {
		t.Fatalf("uplink to %d", last.Port)
	}
	if cmr, frames, err := ParseOctetAligned(last.Packet); err != nil || cmr != NoRequest || len(frames) != 1 || frames[0].Type != 2 {
		t.Fatalf("%d %v %v", cmr, frames, err)
	}
}

func TestSessionModeFollowsDownlink(t *testing.T) {
	h := newHarness(t, true)
	var far rtpSender
	for i := 0; i < stableFrames-1; i++ {
		h.send(1230, far.packet(NoRequest, mode(8)))
	}
	eventually(t, "mode 2", func() bool { _, rates, _ := h.codecs.snapshot(); return len(rates) == 1 })
	time.Sleep(50 * time.Millisecond)
	if _, rates, _ := h.codecs.snapshot(); len(rates) != 1 || rates[0] != 12650 {
		t.Fatalf("before 50 frames: %v", rates)
	}
	h.send(1230, far.packet(NoRequest, mode(8)))
	eventually(t, "mode 8", func() bool {
		_, rates, _ := h.codecs.snapshot()
		return len(rates) == 2 && rates[1] == 23850
	})
}

func TestSessionCMRReopensTheEncoder(t *testing.T) {
	h := newHarness(t, true)
	var far rtpSender
	h.send(1230, far.packet(NoRequest, mode(2)))
	eventually(t, "encoder", func() bool { _, rates, _ := h.codecs.snapshot(); return len(rates) == 1 })
	h.send(1230, far.packet(1, mode(2)))
	eventually(t, "reopened", func() bool {
		_, rates, _ := h.codecs.snapshot()
		return len(rates) == 2 && rates[1] == 8850
	})
}

func TestSessionStopsUplinkWhenTheEncoderFails(t *testing.T) {
	h := newHarness(t, true)
	h.codecs.mu.Lock()
	h.codecs.failOpen = true
	h.codecs.mu.Unlock()
	var far rtpSender
	h.send(1230, far.packet(NoRequest, mode(2)))
	time.Sleep(200 * time.Millisecond)
	if n := len(h.link.uplinks()); n != 0 {
		t.Fatalf("%d uplinks", n)
	}
}

func TestSessionStatusOncePerChange(t *testing.T) {
	h := newHarness(t, false)
	var far rtpSender
	for i := 0; i < 5; i++ {
		h.send(1230, far.packet(NoRequest, mode(FTSID)))
	}
	eventually(t, "status", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.status) == 1 })
	time.Sleep(50 * time.Millisecond)
	h.mu.Lock()
	got := append([]Status(nil), h.status...)
	h.mu.Unlock()
	if len(got) != 1 || got[0] != (Status{Media: true, Codec: "AMR-WB"}) {
		t.Fatalf("%v", got)
	}
}

func TestSessionEndsWhenTheLinkCloses(t *testing.T) {
	link := newFakeLink()
	s := NewSession(link, &fakeCodecs{}, NewMixer(), nil, nil)
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background()) }()
	close(link.down)
	select {
	case err := <-done:
		if !errors.Is(err, ErrLinkClosed) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("still running")
	}
}

// keepaliveLink records the keepalive the session sets.
type keepaliveLink struct {
	*fakeLink
	mu        sync.Mutex
	keepalive []byte
}

func (l *keepaliveLink) SetKeepalive(payload []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keepalive = append([]byte(nil), payload...)
	return nil
}

func (l *keepaliveLink) get() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.keepalive
}

func bePacket(seq uint16, f Frame) []byte {
	return Packet{PayloadType: 104, Seq: seq, Timestamp: uint32(seq) * FrameTicks, SSRC: 7, Payload: PackBandwidthEfficient(NoRequest, []Frame{f})}.Marshal()
}

func TestSessionBandwidthEfficientStream(t *testing.T) {
	link := &keepaliveLink{fakeLink: newFakeLink()}
	var mu sync.Mutex
	var lines []string
	s := NewSession(link, &fakeCodecs{}, NewMixer(), func([]byte) {}, nil)
	s.SetKeepalive(NoData())
	s.SetStats(func(line string) { mu.Lock(); lines = append(lines, line); mu.Unlock() })
	s.SetListening(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for i := uint16(1); i <= 5; i++ {
		link.down <- Datagram{Port: 1232, Packet: bePacket(i, mode(2))}
	}
	eventually(t, "format", func() bool { return s.Format() == FormatBandwidthEfficient })
	eventually(t, "keepalive", func() bool { return bytes.Equal(link.get(), PackBandwidthEfficient(NoRequest, []Frame{NoData()})) })
	eventually(t, "uplink", func() bool { return len(link.uplinks()) > 0 })
	for _, sent := range link.uplinks() {
		if _, _, err := ParseBandwidthEfficient(sent.Packet); err != nil {
			t.Fatalf("uplink not bandwidth-efficient: % x", sent.Packet)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "session: first port=1232 pt=104 len=33 ") || !strings.HasSuffix(lines[0], "format=bandwidth-efficient") {
		t.Errorf("first line: %q", lines)
	}
}

func TestSessionUnplayableCodec(t *testing.T) {
	h := newHarness(t, true)
	for i := uint16(1); i <= unplayableAfter; i++ {
		// A reserved frame type in both formats.
		h.send(1230, Packet{PayloadType: 99, Seq: i, SSRC: 9, Payload: []byte{0xF0, 0x54, 1, 2}}.Marshal())
	}
	eventually(t, "detail", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.status) > 0 && h.status[len(h.status)-1] == Status{Media: true, Detail: UnplayableDetail}
	})
}

// EVS (not AMR-WB, so unparseable here) still gives the uplink its port: frames the
// bridge queues for passthrough go out.
func TestSessionPassthroughUplinkWithUnparseableDownlink(t *testing.T) {
	h := newHarness(t, false)
	payload := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	if _, _, _, err := ParsePayload(payload, FormatUnknown); err == nil {
		t.Fatal("test payload parses")
	}
	h.send(1238, Packet{PayloadType: 110, Seq: 1, Timestamp: 320, SSRC: 7, Payload: payload}.Marshal())
	time.Sleep(20 * time.Millisecond)
	for i := 0; i < 4; i++ {
		h.session.QueueUplink([]byte{byte(i), 1, 2, 3})
	}
	eventually(t, "passthrough uplink", func() bool { return len(h.link.uplinks()) > 0 })
	if up := h.link.uplinks()[0]; up.Port != 1238 {
		t.Fatalf("uplink to %d", up.Port)
	}
}
