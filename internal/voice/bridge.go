package voice

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// BridgeCodec is the SIP leg's codec.
type BridgeCodec int

const (
	BridgeAMRWB BridgeCodec = iota + 1
	BridgeEVS
	BridgeOpus
	BridgeG722
	BridgePCMA
	BridgePCMU
)

func (c BridgeCodec) String() string {
	return [...]string{"?", "AMR-WB", "EVS", "Opus", "G.722", "G.711 A-law", "G.711 µ-law"}[min(int(c), 6)]
}

// dtmfGapFrames is the silence between two in-band DTMF digits (60 ms).
const dtmfGapFrames = 3

// ticks is 20 ms at the codec's RTP clock.
func (c BridgeCodec) ticks() uint32 {
	switch c {
	case BridgeAMRWB, BridgeEVS:
		return FrameTicks
	case BridgeOpus:
		return OpusFrameTicks
	}
	return 160
}

// CodecKind is a MediaCodec the bridge asks the app for.
type CodecKind int

const (
	KindAMRWBDecoder CodecKind = iota + 1
	KindAMRWBEncoder
	KindOpusDecoder
	KindOpusEncoder
)

// CodecOpener opens an app codec; rate is the decoder's output rate (0: 16000).
type CodecOpener func(kind CodecKind, bitRate int) (codec Codec, rate int, err error)

// IMSPort is the VoLTE call's audio as the bridge uses it (the companion's call
// session). Its methods must not block, and must not call into the bridge: the
// bridge calls SetPCM and Clients with its own lock held.
type IMSPort interface {
	// Format is the IMS stream's AMR-WB payload format, FormatUnknown before media.
	Format() PayloadFormat
	// SetPCM turns the PCM path on or off: downlink PCM to Bridge.PCM, and the mix
	// (WritePCM) encoded into the uplink.
	SetPCM(on bool)
	WritePCM(pcm []byte)
	// QueueUplink queues one 20 ms payload in the IMS format (passthrough).
	QueueUplink(payload []byte)
	// Clients is how many app clients listen to the call besides SIP.
	Clients() int
}

// BridgePT is a payload type the peer may send and its codec.
type BridgePT struct {
	PT         uint8
	Codec      BridgeCodec
	OctetAlign bool
}

// BridgeConfig is one SIP call's media.
type BridgeConfig struct {
	Codec      BridgeCodec
	PT         uint8
	OctetAlign bool
	// ModeSet is the peer's AMR-WB mode-set; empty: all.
	ModeSet []int
	// EventPT is the peer's telephone-event PT, -1 when none.
	EventPT int
	// CNPT is the peer's comfort noise PT, -1 when none.
	CNPT int
	// Alternates are other PTs the peer may send (our offer's answer kept them).
	Alternates []BridgePT
	IMS        IMSPort
	Open       CodecOpener
	// Send writes an RTP packet to the peer; it is called from the bridge's goroutine.
	Send func(packet []byte)
	// Status gets a line for the debug log on each change (no audio, no addresses).
	Status func(string)
}

// Bridge carries one SIP call's audio to and from the VoLTE call: AMR-WB passed
// through untouched when both sides allow it, otherwise transcoded through the
// call's 16 kHz PCM.
type Bridge struct {
	cfg  BridgeConfig
	down chan bridgeItem

	mu        sync.Mutex
	started   chan struct{}
	startOnce sync.Once
	downPass  bool
	upPass    bool
	pcmOn     bool
	uplink    bool
	hold      bool
	lastRTP   time.Time
	decoders  map[BridgeCodec]*bridgeDecoder
	events    EventTracker
	tones     []*toneJob
	// gap: silent frames still to play after a DTMF digit, before the next one.
	gap        int
	noiseLevel int
	noise      bool
	sender     bridgeSender
	dropped    atomic.Int64
	closed     bool
}

type bridgeItem struct {
	pcm []byte
	tap *Tap
}

type toneJob struct {
	gen    *ToneGenerator
	frames int
	ended  bool
}

// bridgeDecoder is one SIP codec's decoder to 16 kHz. mu serialises decoding with
// close (Run's exit and eviction run on other goroutines than FromSIP).
type bridgeDecoder struct {
	mu       sync.Mutex
	closed   bool
	codec    BridgeCodec
	g722     *G722Decoder
	media    Codec
	resample *Resampler
	failed   bool
}

type bridgeSender struct {
	ssrc    uint32
	seq     uint16
	ts      uint32
	marker  bool
	packets uint32
	octets  uint32
	// Passthrough timing: the IMS stream's timestamps mapped onto ours, so DTX
	// silences and IMS-side losses keep their length at the peer.
	imsOK   bool
	imsSSRC uint32
	imsLast uint32
	imsOut  uint32
	imsNext uint32
}

// passTS is the timestamp for a passed-through IMS packet of span ticks, and whether
// it starts a talkspurt (a gap in the IMS timestamps, or the IMS marker).
func (s *bridgeSender) passTS(t *Tap, span uint32) (uint32, bool) {
	delta := int32(t.Timestamp - s.imsLast)
	if !s.imsOK || t.SSRC != s.imsSSRC || delta < -SampleRate || delta > 60*SampleRate {
		// The first packet, a new IMS stream or a jump: carry on from our own clock.
		s.imsOK, s.imsSSRC = true, t.SSRC
		s.imsLast, s.imsOut, s.imsNext = t.Timestamp, s.ts, t.Timestamp+span
		return s.ts, true
	}
	ts := s.imsOut + uint32(delta)
	if delta < 0 {
		// Reordered: its own place in time, no marker.
		return ts, false
	}
	talkspurt := t.Marker || int32(t.Timestamp-s.imsNext) > 0
	s.imsLast, s.imsOut, s.imsNext = t.Timestamp, ts, t.Timestamp+span
	return ts, talkspurt
}

// NewBridge makes a bridge; Run starts it.
func NewBridge(cfg BridgeConfig) *Bridge {
	var b [10]byte
	_, _ = rand.Read(b[:])
	pass := cfg.Codec == BridgeAMRWB || cfg.Codec == BridgeEVS
	return &Bridge{
		cfg: cfg, down: make(chan bridgeItem, 32), started: make(chan struct{}),
		downPass: pass, upPass: pass, decoders: map[BridgeCodec]*bridgeDecoder{},
		sender: bridgeSender{ssrc: binary.BigEndian.Uint32(b[:]), seq: binary.BigEndian.Uint16(b[4:]),
			ts: binary.BigEndian.Uint32(b[6:]), marker: true},
	}
}

func (b *Bridge) status(format string, args ...any) {
	if b.cfg.Status != nil {
		b.cfg.Status(fmt.Sprintf(format, args...))
	}
}

// Started is closed at the first IMS packet.
func (b *Bridge) Started() <-chan struct{} { return b.started }

// Passthrough says which directions pass AMR-WB through.
func (b *Bridge) Passthrough() (down, up bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.downPass, b.upPass
}

// LastRTP is when the peer last sent RTP (zero before).
func (b *Bridge) LastRTP() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastRTP
}

// SenderStats are for RTCP.
func (b *Bridge) SenderStats() (ssrc, ts, packets, octets uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sender.ssrc, b.sender.ts, b.sender.packets, b.sender.octets
}

// SetUplink lets SIP audio into the VoLTE call (after the ACK).
func (b *Bridge) SetUplink(on bool) {
	b.mu.Lock()
	b.uplink = on
	b.mu.Unlock()
}

// SetHold stops sending to a peer that holds the call.
func (b *Bridge) SetHold(on bool) {
	b.mu.Lock()
	b.hold = on
	b.mu.Unlock()
}

// updatePCMLocked turns the IMS PCM path on when anything needs it. b.mu is held.
func (b *Bridge) updatePCMLocked() {
	want := !b.downPass || !b.upPass || len(b.tones) > 0 || b.gap > 0
	if want != b.pcmOn {
		b.pcmOn = want
		b.cfg.IMS.SetPCM(want)
	}
}

// Start sets up the PCM path for the codec; call before attaching to the session.
func (b *Bridge) Start() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updatePCMLocked()
	b.status("bridge: %s down=%s up=%s", b.cfg.Codec, passName(b.downPass), passName(b.upPass))
}

func passName(pass bool) string {
	if pass {
		return "passthrough"
	}
	return "transcode"
}

func (b *Bridge) push(item bridgeItem) {
	for {
		select {
		case b.down <- item:
			return
		default:
		}
		select {
		case <-b.down:
			b.dropped.Add(1)
		default:
		}
	}
}

// PCM is 20 ms of the VoLTE call's far side at 16 kHz (while the PCM path is on). It
// only queues.
func (b *Bridge) PCM(pcm []byte) {
	b.push(bridgeItem{pcm: append([]byte(nil), pcm...)})
}

// Tap is one IMS downlink packet. It only queues.
func (b *Bridge) Tap(t Tap) {
	b.startOnce.Do(func() { close(b.started) })
	b.push(bridgeItem{tap: &t})
}

// Run sends to the peer until ctx ends, and plays DTMF tones and comfort noise into
// the uplink every 20 ms.
func (b *Bridge) Run(ctx context.Context) {
	ticker := time.NewTicker(frameEvery)
	defer ticker.Stop()
	enc := &bridgeEncoder{codec: b.cfg.Codec, octet: b.cfg.OctetAlign, modeSet: b.cfg.ModeSet, open: b.cfg.Open}
	defer enc.close()
	defer b.closeDecoders()
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			b.closed = true
			b.mu.Unlock()
			return
		case item := <-b.down:
			b.downlink(item, enc)
		case <-ticker.C:
			b.tick()
		}
	}
}

func (b *Bridge) downlink(item bridgeItem, enc *bridgeEncoder) {
	b.mu.Lock()
	pass, hold := b.downPass, b.hold
	b.mu.Unlock()
	if item.tap != nil {
		if !pass {
			return
		}
		t := item.tap
		switch b.cfg.Codec {
		case BridgeEVS:
			b.send(t.Payload, 1, hold, t)
		case BridgeAMRWB:
			if !t.Parsed {
				return
			}
			for _, f := range t.Frames {
				if f.Speech() && !inModeSet(b.cfg.ModeSet, int(f.Type)) {
					b.mu.Lock()
					b.downPass = false
					// The PCM path is on now, and with it the session encodes the mix
					// every 20 ms and drops queued frames: the uplink must go through
					// the mix too, or the VoLTE side hears nothing.
					upWas := b.upPass
					b.upPass = false
					b.updatePCMLocked()
					b.mu.Unlock()
					b.status("bridge: down switches to transcode: mode %d is outside the peer's mode-set", f.Type)
					if upWas {
						b.status("bridge: up switches to transcode with it")
					}
					return
				}
			}
			payload := packAMR(b.cfg.OctetAlign, t.CMR, t.Frames)
			b.send(payload, uint32(len(t.Frames)), hold, t)
		}
		return
	}
	if pass {
		return
	}
	payloads, err := enc.encode(item.pcm)
	if err != nil {
		return
	}
	for _, p := range payloads {
		b.send(p, 1, hold, nil)
	}
}

func packAMR(octet bool, cmr uint8, frames []Frame) []byte {
	if octet {
		return PackOctetAligned(cmr, frames)
	}
	return PackBandwidthEfficient(cmr, frames)
}

func inModeSet(modeSet []int, ft int) bool {
	if ft > 8 || len(modeSet) == 0 {
		return true
	}
	for _, m := range modeSet {
		if m == ft {
			return true
		}
	}
	return false
}

// send numbers a payload of n frames and sends it (not while the peer holds). A
// passed-through packet (tap set) keeps the IMS stream's timing.
func (b *Bridge) send(payload []byte, n uint32, hold bool, tap *Tap) {
	b.mu.Lock()
	s := &b.sender
	span := n * b.cfg.Codec.ticks()
	ts, marker := s.ts, s.marker
	if tap != nil {
		var talkspurt bool
		ts, talkspurt = s.passTS(tap, span)
		marker = marker || talkspurt
	}
	pkt := Packet{PayloadType: b.cfg.PT, Marker: marker, Seq: s.seq, Timestamp: ts, SSRC: s.ssrc, Payload: payload}
	s.seq++
	if end := ts + span; int32(end-s.ts) > 0 {
		s.ts = end
	}
	if hold {
		s.marker = true
		b.mu.Unlock()
		return
	}
	s.marker = false
	s.packets++
	s.octets += uint32(len(payload))
	b.mu.Unlock()
	if b.cfg.Send != nil {
		b.cfg.Send(pkt.Marshal())
	}
}

// tick plays a DTMF tone or comfort noise into the uplink.
func (b *Bridge) tick() {
	b.mu.Lock()
	if !b.uplink {
		b.mu.Unlock()
		return
	}
	var frame []int16
	if b.gap > 0 {
		b.gap--
		frame = make([]int16, FrameSamples)
	} else if len(b.tones) > 0 {
		job := b.tones[0]
		frame = job.gen.Frame()
		job.frames++
		// At least 100 ms, at most 2 s; then 60 ms of silence between digits, so a
		// repeated digit is heard twice.
		if (job.ended && job.frames >= 5) || job.frames >= 100 {
			b.tones = b.tones[1:]
			b.gap = dtmfGapFrames
		}
	} else if b.noise && !b.upPass {
		frame = NoiseFrame(b.noiseLevel)
	}
	if len(b.tones) == 0 && b.gap == 0 {
		b.updatePCMLocked()
	}
	b.mu.Unlock()
	if frame != nil {
		b.cfg.IMS.WritePCM(Bytes(frame))
	}
}

// DTMF plays a digit into the VoLTE call as an in-band Q.23 tone (SIP INFO, or a
// finished RFC 4733 event). Android has no DTMF API for an app that is not the dialer.
func (b *Bridge) DTMF(digit byte) {
	event, ok := DigitEvent(digit)
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tones) >= 32 {
		return
	}
	b.tones = append(b.tones, &toneJob{gen: NewToneGenerator(event), ended: true})
	b.updatePCMLocked()
}

// FromSIP is one RTP packet from the peer (already checked to come from it).
func (b *Bridge) FromSIP(packet []byte) {
	pkt, err := Parse(packet)
	if err != nil {
		return
	}
	b.mu.Lock()
	b.lastRTP = time.Now()
	uplink := b.uplink
	b.mu.Unlock()
	pt := int(pkt.PayloadType)
	switch {
	case pt == b.cfg.EventPT && b.cfg.EventPT >= 0:
		b.telephoneEvent(pkt)
		return
	case pt == b.cfg.CNPT && b.cfg.CNPT >= 0:
		if level, ok := CNLevel(pkt.Payload); ok {
			b.mu.Lock()
			b.noise, b.noiseLevel = true, level
			b.mu.Unlock()
		}
		return
	}
	if !uplink {
		return
	}
	codec, octet, ok := b.codecFor(pkt.PayloadType)
	if !ok {
		return
	}
	b.mu.Lock()
	b.noise = false
	if b.upPass && b.cfg.IMS.Clients() > 0 {
		// A client listens: the session encodes the mix every 20 ms, so passed-through
		// frames would double the uplink. Decode into the mix from now on.
		b.upPass = false
		b.updatePCMLocked()
		b.mu.Unlock()
		b.status("bridge: up switches to transcode: a client joined")
		b.mu.Lock()
	}
	pass := b.upPass && codec == b.cfg.Codec
	tones := len(b.tones) > 0 || b.gap > 0
	b.mu.Unlock()
	if tones {
		return
	}
	if pass {
		b.passUp(codec, octet, pkt.Payload)
		return
	}
	for _, pcm := range b.decode(codec, octet, pkt.Payload) {
		b.cfg.IMS.WritePCM(pcm)
	}
}

func (b *Bridge) codecFor(pt uint8) (BridgeCodec, bool, bool) {
	if pt == b.cfg.PT {
		return b.cfg.Codec, b.cfg.OctetAlign, true
	}
	for _, alt := range b.cfg.Alternates {
		if alt.PT == pt {
			return alt.Codec, alt.OctetAlign, true
		}
	}
	return 0, false, false
}

// passUp splits the peer's AMR-WB packet into 20 ms payloads in the IMS format.
func (b *Bridge) passUp(codec BridgeCodec, octet bool, payload []byte) {
	if codec == BridgeEVS {
		b.cfg.IMS.QueueUplink(payload)
		return
	}
	format := FormatBandwidthEfficient
	if octet {
		format = FormatOctetAligned
	}
	_, cmr, frames, err := ParsePayload(payload, format)
	if err != nil {
		return
	}
	ims := b.cfg.IMS.Format()
	if ims == FormatUnknown {
		ims = FormatOctetAligned
	}
	for _, f := range frames {
		b.cfg.IMS.QueueUplink(ims.Pack(cmr, []Frame{f}))
	}
}

func (b *Bridge) telephoneEvent(pkt Packet) {
	e, err := ParseTelephoneEvent(pkt.Payload)
	if err != nil || e.Event > 15 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	start, end, _ := b.events.Observe(pkt.Timestamp, e)
	if start && len(b.tones) < 32 {
		b.tones = append(b.tones, &toneJob{gen: NewToneGenerator(e.Event)})
		b.updatePCMLocked()
	}
	if end {
		for _, job := range b.tones {
			job.ended = true
		}
	}
}

// decode turns a peer payload into 20 ms pieces of 16 kHz PCM.
func (b *Bridge) decode(codec BridgeCodec, octet bool, payload []byte) [][]byte {
	b.mu.Lock()
	if b.closed {
		// Run has exited and closed the decoders: open no new app codec.
		b.mu.Unlock()
		return nil
	}
	d := b.decoders[codec]
	if d == nil {
		if len(b.decoders) >= 2 {
			// At most two open at once.
			for k, old := range b.decoders {
				old.close()
				delete(b.decoders, k)
				break
			}
		}
		d = &bridgeDecoder{codec: codec}
		b.decoders[codec] = d
	}
	b.mu.Unlock()
	pcm := d.decode(b.cfg.Open, octet, payload)
	var out [][]byte
	raw := Bytes(pcm)
	for len(raw) >= FramePCMBytes {
		out = append(out, raw[:FramePCMBytes])
		raw = raw[FramePCMBytes:]
	}
	if len(raw) > 0 {
		out = append(out, raw)
	}
	return out
}

func (b *Bridge) closeDecoders() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range b.decoders {
		d.close()
	}
	b.decoders = map[BridgeCodec]*bridgeDecoder{}
}

func (d *bridgeDecoder) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.media != nil {
		_ = d.media.Close()
		d.media = nil
	}
}

func (d *bridgeDecoder) decode(open CodecOpener, octet bool, payload []byte) []int16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	switch d.codec {
	case BridgeG722:
		if d.g722 == nil {
			d.g722 = NewG722Decoder()
		}
		return d.g722.Decode(payload)
	case BridgePCMA, BridgePCMU:
		if d.resample == nil {
			d.resample = NewUpsampler8To16()
		}
		return d.resample.Process(G711{ALaw: d.codec == BridgePCMA}.Decode(payload))
	case BridgeAMRWB:
		format := FormatBandwidthEfficient
		if octet {
			format = FormatOctetAligned
		}
		_, _, frames, err := ParsePayload(payload, format)
		if err != nil {
			return nil
		}
		var out []int16
		for _, f := range frames {
			if !f.Speech() {
				out = append(out, make([]int16, FrameSamples)...)
				continue
			}
			out = append(out, d.media1(open, KindAMRWBDecoder, f.Storage())...)
		}
		return out
	case BridgeOpus:
		return d.media1(open, KindOpusDecoder, payload)
	}
	return nil
}

// media1 runs one input through an app decoder, opened on first use; 16 kHz out.
func (d *bridgeDecoder) media1(open CodecOpener, kind CodecKind, in []byte) []int16 {
	if d.failed || open == nil {
		return make([]int16, FrameSamples)
	}
	if d.media == nil {
		codec, rate, err := open(kind, 0)
		if err != nil {
			d.failed = true
			return make([]int16, FrameSamples)
		}
		d.media = codec
		if rate != 0 && rate != SampleRate {
			d.resample = NewResampler(rate, SampleRate)
		}
	}
	outs, err := d.media.Process(in)
	if err != nil {
		return make([]int16, FrameSamples)
	}
	var pcm []int16
	for _, o := range outs {
		pcm = append(pcm, Samples(o)...)
	}
	if d.resample != nil {
		pcm = d.resample.Process(pcm)
	}
	return pcm
}

// bridgeEncoder turns 16 kHz PCM into the peer's codec.
type bridgeEncoder struct {
	codec   BridgeCodec
	octet   bool
	modeSet []int
	open    CodecOpener
	g722    *G722Encoder
	down    *Resampler
	media   Codec
	failed  bool
}

func (e *bridgeEncoder) close() {
	if e.media != nil {
		_ = e.media.Close()
		e.media = nil
	}
}

func (e *bridgeEncoder) encode(pcm []byte) ([][]byte, error) {
	samples := Samples(pcm)
	switch e.codec {
	case BridgeG722:
		if e.g722 == nil {
			e.g722 = NewG722Encoder()
		}
		return [][]byte{e.g722.Encode(samples)}, nil
	case BridgePCMA, BridgePCMU:
		if e.down == nil {
			e.down = NewDownsampler16To8()
		}
		return [][]byte{G711{ALaw: e.codec == BridgePCMA}.Encode(e.down.Process(samples))}, nil
	case BridgeAMRWB, BridgeOpus:
		if e.failed || e.open == nil {
			return nil, fmt.Errorf("no encoder")
		}
		if e.media == nil {
			kind, rate := KindOpusEncoder, 24000
			if e.codec == BridgeAMRWB {
				kind, rate = KindAMRWBEncoder, BitRates[8]
				if len(e.modeSet) > 0 {
					rate = BitRates[e.modeSet[len(e.modeSet)-1]]
				}
			}
			codec, _, err := e.open(kind, rate)
			if err != nil {
				e.failed = true
				return nil, err
			}
			e.media = codec
		}
		outs, err := e.media.Process(pcm)
		if err != nil {
			return nil, err
		}
		if e.codec == BridgeOpus {
			return outs, nil
		}
		var payloads [][]byte
		for _, o := range outs {
			frames, err := ParseStorage(o)
			if err != nil {
				continue
			}
			for _, f := range frames {
				payloads = append(payloads, packAMR(e.octet, NoRequest, []Frame{f}))
			}
		}
		return payloads, nil
	}
	return nil, fmt.Errorf("no encoder for %s", e.codec)
}
