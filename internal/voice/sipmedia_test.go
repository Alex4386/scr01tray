package voice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sync"
	"testing"
	"time"
)

func sine(freq float64, rate, n int, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

func rms(x []int16) float64 {
	sum := 0.0
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(max(len(x), 1)))
}

// tonePower is the power of x at freq (Goertzel), normalised.
func tonePower(x []int16, freq float64, rate int) float64 {
	k := 2 * math.Cos(2*math.Pi*freq/float64(rate))
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + k*s1 - s2
		s2, s1 = s1, s0
	}
	return math.Sqrt(s1*s1+s2*s2-k*s1*s2) / float64(len(x)) * 2
}

func TestG711RoundTrip(t *testing.T) {
	for code := 0; code < 256; code++ {
		if c := LinearToALaw(ALawToLinear(byte(code))); c != byte(code) {
			t.Fatalf("A-law %#x -> %#x", code, c)
		}
		if code == 0x7f {
			// µ-law has two zeros: 0x7f (-0) comes back as 0xff.
			continue
		}
		if c := LinearToMuLaw(MuLawToLinear(byte(code))); c != byte(code) {
			t.Fatalf("µ-law %#x -> %#x", code, c)
		}
	}
	if MuLawToLinear(0xff) != 0 || ALawToLinear(0xd5) != 8 {
		t.Fatal("zero codes")
	}
}

// snrAligned is the SNR of out against in at the best delay.
func snrAligned(in, out []int16, maxDelay int) (float64, int) {
	best, bestDelay := -math.MaxFloat64, 0
	for d := 0; d <= maxDelay; d++ {
		var sig, noise float64
		for i := 2000; i < len(in)-maxDelay; i++ {
			e := float64(out[i+d]) - float64(in[i])
			sig += float64(in[i]) * float64(in[i])
			noise += e * e
		}
		if snr := 10 * math.Log10(sig/math.Max(noise, 1)); snr > best {
			best, bestDelay = snr, d
		}
	}
	return best, bestDelay
}

func TestG722(t *testing.T) {
	in := sine(1000, 16000, 16000, 8000)
	enc, dec := NewG722Encoder(), NewG722Decoder()
	var out []int16
	var coded []byte
	for i := 0; i < len(in); i += FrameSamples {
		c := enc.Encode(in[i : i+FrameSamples])
		if len(c) != 160 {
			t.Fatal("frame size", len(c))
		}
		coded = append(coded, c...)
		out = append(out, dec.Decode(c)...)
	}
	snr, delay := snrAligned(in, out, 64)
	if snr < 30 {
		t.Fatalf("1 kHz SNR %.1f dB at delay %d", snr, delay)
	}
	// Wideband: a 6 kHz tone survives.
	in6 := sine(6000, 16000, 16000, 8000)
	enc, dec = NewG722Encoder(), NewG722Decoder()
	out6 := dec.Decode(enc.Encode(in6))
	if p := tonePower(out6[2000:], 6000, 16000); p < 4000 {
		t.Fatalf("6 kHz tone lost: %.0f", p)
	}
	// Silence stays quiet.
	enc, dec = NewG722Encoder(), NewG722Decoder()
	if r := rms(dec.Decode(enc.Encode(make([]int16, 3200)))); r > 20 {
		t.Fatalf("silence rms %.1f", r)
	}
	sum := sha256.Sum256(coded)
	t.Logf("G.722 1 kHz golden: %s (SNR %.1f dB, delay %d)", hex.EncodeToString(sum[:8]), snr, delay)
	enc2 := NewG722Encoder()
	var again []byte
	for i := 0; i < len(in); i += FrameSamples {
		again = append(again, enc2.Encode(in[i:i+FrameSamples])...)
	}
	if !bytes.Equal(again, coded) {
		t.Fatal("encoder not deterministic")
	}
}

func gain(r *Resampler, freq float64, from, to int) float64 {
	in := sine(freq, from, from, 10000)
	out := r.Process(in)
	return 20 * math.Log10(tonePower(out[len(out)/4:], freq, to)/10000)
}

func TestResamplers(t *testing.T) {
	for _, f := range []float64{300, 1000, 3400} {
		if g := gain(NewDownsampler16To8(), f, 16000, 8000); math.Abs(g) > 0.5 {
			t.Errorf("16->8 at %.0f Hz: %.2f dB", f, g)
		}
		if g := gain(NewUpsampler8To16(), f, 8000, 16000); math.Abs(g) > 0.5 {
			t.Errorf("8->16 at %.0f Hz: %.2f dB", f, g)
		}
	}
	for _, f := range []float64{300, 3000, 7000} {
		if g := gain(NewDownsampler48To16(), f, 48000, 16000); math.Abs(g) > 0.5 {
			t.Errorf("48->16 at %.0f Hz: %.2f dB", f, g)
		}
	}
	// Stopband: what would alias.
	in := sine(5000, 16000, 16000, 10000)
	out := NewDownsampler16To8().Process(in)
	if r := rms(out[len(out)/4:]); 20*math.Log10(r/7071) > -40 {
		t.Errorf("16->8 stopband at 5 kHz: %.1f dB", 20*math.Log10(r/7071))
	}
	in = sine(10000, 48000, 48000, 10000)
	out = NewDownsampler48To16().Process(in)
	if r := rms(out[len(out)/4:]); 20*math.Log10(r/7071) > -40 {
		t.Errorf("48->16 stopband at 10 kHz: %.1f dB", 20*math.Log10(r/7071))
	}
	// Steady lengths per frame.
	r := NewDownsampler16To8()
	for i := 0; i < 5; i++ {
		if n := len(r.Process(make([]int16, 320))); n != 160 {
			t.Fatal("length", n)
		}
	}
}

func TestOpusHeadAndRTCP(t *testing.T) {
	head := OpusHead(312, 16000)
	want := []byte{'O', 'p', 'u', 's', 'H', 'e', 'a', 'd', 1, 1, 0x38, 0x01, 0x80, 0x3e, 0, 0, 0, 0, 0}
	if !bytes.Equal(head, want) {
		t.Fatalf("%x", head)
	}
	if OpusPreSkipNs(312) != 6_500_000 {
		t.Fatal(OpusPreSkipNs(312))
	}
	sr := SenderReport(0x11223344, time.Unix(1_800_000_000, 0), 1000, 5, 800, "abc")
	if len(sr)%4 != 0 || sr[1] != 200 || !IsRTCP(sr) || RTCPBye(sr) {
		t.Fatalf("%x", sr)
	}
	bye := append(append([]byte(nil), sr...), 0x81, 203, 0, 1, 0x11, 0x22, 0x33, 0x44)
	if !RTCPBye(bye) {
		t.Fatal("bye")
	}
}

func TestDTMF(t *testing.T) {
	e := TelephoneEvent{Event: 5, End: true, Volume: 10, Duration: 1600}
	got, err := ParseTelephoneEvent(e.Marshal())
	if err != nil || got != e {
		t.Fatal(got, err)
	}
	var tr EventTracker
	starts, ends := 0, 0
	for i := 0; i < 6; i++ {
		s, en, _ := tr.Observe(1000, TelephoneEvent{Event: 5, End: i >= 3, Duration: uint16(160 * i)})
		if s {
			starts++
		}
		if en {
			ends++
		}
	}
	if starts != 1 || ends != 1 {
		t.Fatal(starts, ends)
	}
	if s, _, _ := tr.Observe(2000, TelephoneEvent{Event: 1}); !s {
		t.Fatal("next digit")
	}
	g := NewToneGenerator(5) // 770 + 1336
	frame := append(g.Frame(), g.Frame()...)
	if tonePower(frame, 770, 16000) < 3000 || tonePower(frame, 1336, 16000) < 3000 || tonePower(frame, 941, 16000) > 1000 {
		t.Fatal("tone")
	}
	if ev, ok := DigitEvent('#'); !ok || ev != 11 {
		t.Fatal(ev)
	}
	if lvl, ok := CNLevel([]byte{40}); !ok || lvl != 40 {
		t.Fatal(lvl)
	}
	if r := rms(NoiseFrame(40)); r < 200 || r > 450 {
		t.Fatal("noise", r)
	}
}

// fakeIMS records what the bridge does to the call.
type fakeIMS struct {
	mu      sync.Mutex
	format  PayloadFormat
	pcmOn   bool
	clients int
	written [][]byte
	queued  [][]byte
}

func (f *fakeIMS) Format() PayloadFormat { f.mu.Lock(); defer f.mu.Unlock(); return f.format }
func (f *fakeIMS) SetPCM(on bool)        { f.mu.Lock(); f.pcmOn = on; f.mu.Unlock() }
func (f *fakeIMS) WritePCM(pcm []byte) {
	f.mu.Lock()
	f.written = append(f.written, append([]byte(nil), pcm...))
	f.mu.Unlock()
}
func (f *fakeIMS) QueueUplink(p []byte) {
	f.mu.Lock()
	f.queued = append(f.queued, append([]byte(nil), p...))
	f.mu.Unlock()
}
func (f *fakeIMS) Clients() int { f.mu.Lock(); defer f.mu.Unlock(); return f.clients }

type sink struct {
	mu   sync.Mutex
	pkts [][]byte
}

func (s *sink) send(p []byte) { s.mu.Lock(); s.pkts = append(s.pkts, p); s.mu.Unlock() }
func (s *sink) list() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.pkts...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// speechFrame is a frame whose padding bits are zero, as a real encoder's are.
func speechFrame(ft uint8, fill byte) Frame {
	data := bytes.Repeat([]byte{fill}, speechBytes[ft])
	if pad := len(data)*8 - speechBits[ft]; pad > 0 {
		data[len(data)-1] &= byte(0xff << pad)
	}
	return Frame{Type: ft, Good: true, Data: data}
}

func TestBridgeAMRPassthrough(t *testing.T) {
	ims := &fakeIMS{format: FormatBandwidthEfficient}
	out := &sink{}
	b := NewBridge(BridgeConfig{Codec: BridgeAMRWB, PT: 97, OctetAlign: true, ModeSet: []int{2, 8}, EventPT: -1, CNPT: -1,
		IMS: ims, Send: out.send})
	b.Start()
	if ims.pcmOn {
		t.Fatal("PCM on for passthrough")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	frames := []Frame{speechFrame(2, 0x5a), speechFrame(8, 0x3c)}
	b.Tap(Tap{PT: 104, Parsed: true, Format: FormatBandwidthEfficient, CMR: 2, Frames: frames})
	waitFor(t, "a packet", func() bool { return len(out.list()) == 1 })
	pkt, _ := Parse(out.list()[0])
	cmr, got, err := ParseOctetAligned(pkt.Payload)
	if err != nil || pkt.PayloadType != 97 || cmr != 2 || len(got) != 2 || !bytes.Equal(got[1].Data, frames[1].Data) || !pkt.Marker {
		t.Fatalf("%+v %v %v", pkt, got, err)
	}
	// Uplink: before the ACK nothing; then octet-aligned from the peer -> BE to IMS.
	peer := Packet{PayloadType: 97, Seq: 1, Timestamp: 320, SSRC: 9, Payload: PackOctetAligned(15, frames)}
	b.FromSIP(peer.Marshal())
	if len(ims.queued) != 0 {
		t.Fatal("uplink before ACK")
	}
	b.SetUplink(true)
	b.FromSIP(peer.Marshal())
	if len(ims.queued) != 2 {
		t.Fatal("queued", len(ims.queued))
	}
	_, f, err := ParseBandwidthEfficient(ims.queued[1])
	if err != nil || !bytes.Equal(f[0].Data, frames[1].Data) {
		t.Fatal("repacked", err)
	}
	// A client joins: decode into the mix, no more queued frames.
	ims.mu.Lock()
	ims.clients = 1
	ims.mu.Unlock()
	opened := 0
	b.cfg.Open = func(kind CodecKind, _ int) (Codec, int, error) {
		opened++
		return pcmCodec{}, 16000, nil
	}
	b.FromSIP(peer.Marshal())
	if len(ims.queued) != 2 || len(ims.written) != 2 || !ims.pcmOn || opened != 1 {
		t.Fatalf("after join queued=%d written=%d pcm=%t opened=%d", len(ims.queued), len(ims.written), ims.pcmOn, opened)
	}
	// A mode outside the peer's mode-set switches the downlink to transcoding.
	b.Tap(Tap{Parsed: true, Frames: []Frame{speechFrame(5, 1)}})
	waitFor(t, "downlink switch", func() bool { d, _ := b.Passthrough(); return !d })
}

type pcmCodec struct{}

func (pcmCodec) Process([]byte) ([][]byte, error) { return [][]byte{make([]byte, FramePCMBytes)}, nil }
func (pcmCodec) Close() error                     { return nil }

func TestBridgeTranscodeG722(t *testing.T) {
	ims := &fakeIMS{}
	out := &sink{}
	b := NewBridge(BridgeConfig{Codec: BridgeG722, PT: 9, EventPT: 101, CNPT: -1, IMS: ims, Send: out.send,
		Alternates: []BridgePT{{PT: 0, Codec: BridgePCMU}}})
	b.Start()
	if !ims.pcmOn {
		t.Fatal("PCM off for transcoding")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	tone := sine(1000, 16000, 3200, 8000)
	for i := 0; i < len(tone); i += FrameSamples {
		b.PCM(Bytes(tone[i : i+FrameSamples]))
	}
	waitFor(t, "packets", func() bool { return len(out.list()) == 10 })
	var decoded []int16
	dec := NewG722Decoder()
	var lastTS uint32
	for i, raw := range out.list() {
		pkt, _ := Parse(raw)
		if len(pkt.Payload) != 160 || (i > 0 && pkt.Timestamp-lastTS != 160) {
			t.Fatalf("packet %d: len %d ts step %d", i, len(pkt.Payload), pkt.Timestamp-lastTS)
		}
		lastTS = pkt.Timestamp
		decoded = append(decoded, dec.Decode(pkt.Payload)...)
	}
	if tonePower(decoded[800:], 1000, 16000) < 4000 {
		t.Fatal("no tone at the peer")
	}
	b.SetUplink(true)
	// The peer sends PCMU (an alternate): still heard.
	mu := G711{}.Encode(sine(1000, 8000, 160, 8000))
	b.FromSIP(Packet{PayloadType: 0, Seq: 1, Timestamp: 160, SSRC: 3, Payload: mu}.Marshal())
	g := NewG722Encoder().Encode(sine(1000, 16000, 320, 8000))
	b.FromSIP(Packet{PayloadType: 9, Seq: 2, Timestamp: 320, SSRC: 3, Payload: g}.Marshal())
	ims.mu.Lock()
	n := len(ims.written)
	ims.mu.Unlock()
	if n != 2 {
		t.Fatal("written", n)
	}
	// RFC 4733 "5": a tone goes into the uplink.
	for i := 0; i < 4; i++ {
		b.FromSIP(Packet{PayloadType: 101, Seq: uint16(3 + i), Timestamp: 480, SSRC: 3,
			Payload: TelephoneEvent{Event: 5, End: i == 3, Duration: uint16(160 * (i + 1))}.Marshal()}.Marshal())
	}
	waitFor(t, "tone frames", func() bool {
		ims.mu.Lock()
		defer ims.mu.Unlock()
		return len(ims.written) >= 2+5
	})
	ims.mu.Lock()
	toneFrame := Samples(ims.written[3])
	ims.mu.Unlock()
	if tonePower(toneFrame, 770, 16000) < 2000 {
		t.Fatal("DTMF tone missing")
	}
	// Hold: nothing more is sent.
	b.SetHold(true)
	before := len(out.list())
	b.PCM(make([]byte, FramePCMBytes))
	time.Sleep(50 * time.Millisecond)
	if len(out.list()) != before {
		t.Fatal("sent while on hold")
	}
}

// The downlink leaving passthrough turns the IMS PCM path on; the peer's audio must
// then reach the mix, not the passthrough queue the session drops.
func TestBridgeUplinkAfterDownlinkTranscodes(t *testing.T) {
	ims := &fakeIMS{format: FormatOctetAligned}
	b := NewBridge(BridgeConfig{Codec: BridgeAMRWB, PT: 97, OctetAlign: true, ModeSet: []int{2}, EventPT: -1, CNPT: -1,
		IMS: ims, Send: (&sink{}).send,
		Open: func(CodecKind, int) (Codec, int, error) { return pcmCodec{}, 16000, nil }})
	b.Start()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	b.SetUplink(true)
	b.Tap(Tap{Parsed: true, Frames: []Frame{speechFrame(8, 1)}})
	waitFor(t, "downlink switch", func() bool { d, _ := b.Passthrough(); return !d })
	if _, up := b.Passthrough(); up {
		t.Fatal("uplink still passthrough")
	}
	peer := Packet{PayloadType: 97, Seq: 1, Timestamp: 320, SSRC: 9, Payload: PackOctetAligned(15, []Frame{speechFrame(2, 0x5a)})}
	b.FromSIP(peer.Marshal())
	ims.mu.Lock()
	defer ims.mu.Unlock()
	if len(ims.written) == 0 || len(ims.queued) != 0 || !ims.pcmOn {
		t.Fatalf("written=%d queued=%d pcm=%t", len(ims.written), len(ims.queued), ims.pcmOn)
	}
}

// Passed-through packets keep the IMS timing: a DTX gap stays a gap, with a marker.
func TestBridgePassthroughTimestamps(t *testing.T) {
	ims := &fakeIMS{format: FormatBandwidthEfficient}
	out := &sink{}
	b := NewBridge(BridgeConfig{Codec: BridgeAMRWB, PT: 97, EventPT: -1, CNPT: -1, IMS: ims, Send: out.send})
	b.Start()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	for _, ts := range []uint32{1000, 1320, 1640, 1640 + 8*320, 1640 + 9*320} {
		b.Tap(Tap{Parsed: true, Timestamp: ts, SSRC: 5, Frames: []Frame{speechFrame(8, 2)}})
	}
	waitFor(t, "packets", func() bool { return len(out.list()) == 5 })
	var pkts []Packet
	for _, raw := range out.list() {
		p, _ := Parse(raw)
		pkts = append(pkts, p)
	}
	steps := []uint32{320, 320, 8 * 320, 320}
	markers := []bool{true, false, false, true, false}
	for i, p := range pkts {
		if p.Marker != markers[i] {
			t.Errorf("packet %d marker %t", i, p.Marker)
		}
		if i > 0 && p.Timestamp-pkts[i-1].Timestamp != steps[i-1] {
			t.Errorf("packet %d step %d", i, p.Timestamp-pkts[i-1].Timestamp)
		}
		if i > 0 && p.Seq != pkts[i-1].Seq+1 {
			t.Errorf("packet %d seq", i)
		}
	}
}

// A repeated digit is two tones with silence between them.
func TestBridgeDTMFGap(t *testing.T) {
	ims := &fakeIMS{}
	b := NewBridge(BridgeConfig{Codec: BridgeG722, PT: 9, EventPT: -1, CNPT: -1, IMS: ims, Send: (&sink{}).send})
	b.Start()
	b.SetUplink(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	b.DTMF('0')
	b.DTMF('0')
	waitFor(t, "two tones", func() bool {
		ims.mu.Lock()
		defer ims.mu.Unlock()
		return len(ims.written) >= 5+dtmfGapFrames+5
	})
	ims.mu.Lock()
	defer ims.mu.Unlock()
	for i := 0; i < 5+dtmfGapFrames+5; i++ {
		silent := rms(Samples(ims.written[i])) == 0
		if want := i >= 5 && i < 5+dtmfGapFrames; silent != want {
			t.Fatalf("frame %d silent=%t", i, silent)
		}
	}
}

// After Run exits, a late packet from the peer opens no app decoder.
func TestBridgeNoDecoderAfterRun(t *testing.T) {
	ims := &fakeIMS{}
	opened := 0
	var mu sync.Mutex
	b := NewBridge(BridgeConfig{Codec: BridgeOpus, PT: 111, EventPT: -1, CNPT: -1, IMS: ims, Send: (&sink{}).send,
		Open: func(CodecKind, int) (Codec, int, error) {
			mu.Lock()
			opened++
			mu.Unlock()
			return pcmCodec{}, 16000, nil
		}})
	b.Start()
	b.SetUplink(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	cancel()
	<-done
	b.FromSIP(Packet{PayloadType: 111, Seq: 1, Timestamp: 960, SSRC: 4, Payload: []byte{1, 2, 3}}.Marshal())
	mu.Lock()
	defer mu.Unlock()
	if opened != 0 {
		t.Fatal("decoder opened after Run")
	}
}
