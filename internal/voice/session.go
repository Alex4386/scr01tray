package voice

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Datagram is one downlink RTP packet and the local port it came to.
type Datagram struct {
	Port   uint16
	Packet []byte
}

// Link is the voice helper: downlink RTP from it, uplink payloads to it.
type Link interface {
	Downlink() <-chan Datagram
	Uplink(port uint16, payload []byte) error
}

// Codec is one open AMR-WB decoder or encoder: an input in, whatever came out.
type Codec interface {
	Process(in []byte) ([][]byte, error)
	Close() error
}

// Codecs opens AMR-WB codecs (the app's MediaCodec).
type Codecs interface {
	Decoder() (Codec, error)
	Encoder(bitRate int) (Codec, error)
}

// Status is what a listener is told about the call's media.
type Status struct {
	Media bool
	Codec string
	// Detail says why there is media but no sound.
	Detail string
}

// KeepaliveSetter is a Link that takes the keepalive the helper sends when nothing
// else is queued: repacked once the stream's payload format is known.
type KeepaliveSetter interface {
	SetKeepalive(payload []byte) error
}

// UnplayableDetail is the status detail for a stream that is not AMR-WB.
const UnplayableDetail = "This call uses a codec SCR01 Tray can't play yet"

// unplayableAfter packets in a row in no known format give UnplayableDetail.
const unplayableAfter = 25

// histogramPackets is how many first packets the length histogram counts.
const histogramPackets = 50

// ErrLinkClosed: the helper's downlink ended.
var ErrLinkClosed = errors.New("voice: the helper's link closed")

// Session timing; variables so tests can shorten them.
var (
	frameEvery = 20 * time.Millisecond
	// closeAfter is how long codecs stay open once no one listens.
	closeAfter = 2 * time.Second
)

// maxErrors in a row stop a codec.
const maxErrors = 3

// Session is the companion's side of one call's audio.
type Session struct {
	link   Link
	codecs Codecs
	mixer  *Mixer
	pcm    func([]byte)
	status func(Status)

	mu          sync.Mutex
	jitter      *Jitter
	mode        *ModeChooser
	port        uint16
	listening   bool
	quietSince  time.Time
	current     Status
	speechFT    int
	codecChange time.Time
	// formats is each SSRC's payload format, fixed on its first exact packet;
	// format is the one the uplink packs in.
	formats    map[uint32]PayloadFormat
	format     PayloadFormat
	keepalive  *Frame
	unknownRun int
	stats      func(string)
	// tap gets every downlink packet (SIP passthrough); called outside mu.
	tap func(Tap)
	// upQueue are ready uplink payloads (SIP passthrough), sent one per tick while
	// no one listens to PCM.
	upQueue  [][]byte
	upPrimed bool
	counts   counts
	lengths  map[int]int
}

// counts are the session's numbers for the debug log: no addresses, no audio.
type counts struct {
	rx, parsed, bad, speech, sid, nodata int
	decoded, decErr, pcmOut, enc, encErr int
	cmr, ft                              int
}

// NewSession makes a session: pcm gets the far side in 640-byte pieces while
// someone listens, status each change of the media.
func NewSession(link Link, codecs Codecs, mixer *Mixer, pcm func([]byte), status func(Status)) *Session {
	return &Session{
		link: link, codecs: codecs, mixer: mixer, pcm: pcm, status: status,
		jitter: NewJitter(0, 0), mode: NewModeChooser(), speechFT: -1, quietSince: time.Now(),
		formats: map[uint32]PayloadFormat{}, lengths: map[int]int{},
	}
}

// SetKeepalive is the frame the helper sends when nothing else is queued, repacked
// for the link (KeepaliveSetter) once the stream's format is known. Before Run.
func (s *Session) SetKeepalive(f Frame) {
	s.mu.Lock()
	s.keepalive = &f
	s.mu.Unlock()
}

// Tap is one downlink packet as the session read it. Frames is set when it parsed
// as AMR-WB; Payload is always the packet's payload (copied).
type Tap struct {
	PT uint8
	// Timestamp, Seq, SSRC and Marker are the IMS packet's RTP header (16 kHz clock).
	Timestamp uint32
	Seq       uint16
	SSRC      uint32
	Marker    bool
	Payload   []byte
	Format    PayloadFormat
	CMR       uint8
	Frames    []Frame
	Parsed    bool
}

// SetTap sets (nil: clears) what gets every downlink packet. It runs on the
// session's goroutine and must only copy and return.
func (s *Session) SetTap(tap func(Tap)) {
	s.mu.Lock()
	s.tap = tap
	s.mu.Unlock()
}

// Upload limits for QueueUplink.
const (
	upQueuePrefill = 2
	upQueueMax     = 6
)

// QueueUplink queues one 20 ms payload, already in the stream's format, for the
// uplink: sent one per tick while no one listens (SIP passthrough). When anyone
// listens the mix is encoded instead and the queue is dropped.
func (s *Session) QueueUplink(payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upQueue = append(s.upQueue, append([]byte(nil), payload...))
	if len(s.upQueue) > upQueueMax {
		s.upQueue = s.upQueue[len(s.upQueue)-upQueueMax:]
	}
}

// nextQueued is the next passthrough payload, after a prefill of two.
func (s *Session) nextQueued() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.upPrimed {
		if len(s.upQueue) < upQueuePrefill {
			return nil
		}
		s.upPrimed = true
	}
	if len(s.upQueue) == 0 {
		s.upPrimed = false
		return nil
	}
	p := s.upQueue[0]
	s.upQueue = s.upQueue[1:]
	return p
}

// SetStats gets debug lines: the first packet's shape, its length histogram, and
// the counters at 3 s, 10 s and the end. Before Run.
func (s *Session) SetStats(stats func(string)) {
	s.mu.Lock()
	s.stats = stats
	s.mu.Unlock()
}

// Format is the payload format the session found, FormatUnknown before.
func (s *Session) Format() PayloadFormat {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.format
}

func (s *Session) report(line string) {
	s.mu.Lock()
	stats := s.stats
	s.mu.Unlock()
	if stats != nil {
		stats(line)
	}
}

// countersLine is the counters as one debug line.
func (s *Session) countersLine(at string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.counts
	return fmt.Sprintf("session: %s rx=%d parsed=%d bad=%d speech=%d sid=%d nodata=%d decoded=%d decErr=%d pcmOut=%d enc=%d encErr=%d cmr=%d ft=%d mode=%d format=%s listening=%t",
		at, c.rx, c.parsed, c.bad, c.speech, c.sid, c.nodata, c.decoded, c.decErr, c.pcmOut, c.enc, c.encErr,
		c.cmr, c.ft, s.mode.Wanted(), s.format, s.listening)
}

// histogramLine is the most common packet lengths of the first packets.
func (s *Session) histogramLine() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	type entry struct{ length, n int }
	var list []entry
	for length, n := range s.lengths {
		list = append(list, entry{length, n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].length < list[j].length
	})
	var parts []string
	for i, e := range list {
		if i == 4 {
			break
		}
		parts = append(parts, fmt.Sprintf("%d:%d", e.length, e.n))
	}
	return "session: lengths " + strings.Join(parts, " ")
}

// SetListening says whether any client listens: the codecs run only then.
func (s *Session) SetListening(listening bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listening && !listening {
		s.quietSince = time.Now()
	}
	s.listening = listening
}

// Run serves the call until ctx ends or the downlink closes.
func (s *Session) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.downlink(ctx) }()
	go func() { defer wg.Done(); s.uplink(ctx) }()
	defer wg.Wait()
	defer cancel()
	defer func() { s.report(s.countersLine("end")) }()
	at3, at10 := time.NewTimer(3*time.Second), time.NewTimer(10*time.Second)
	defer at3.Stop()
	defer at10.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-at3.C:
			s.report(s.countersLine("3s"))
		case <-at10.C:
			s.report(s.countersLine("10s"))
		case d, ok := <-s.link.Downlink():
			if !ok {
				return ErrLinkClosed
			}
			s.receive(d, time.Now())
		}
	}
}

func (s *Session) receive(d Datagram, now time.Time) {
	pkt, err := Parse(d.Packet)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.counts.rx++
	first := s.counts.rx == 1
	if s.counts.rx <= histogramPackets {
		s.lengths[len(pkt.Payload)]++
	}
	hint := s.formats[pkt.SSRC]
	format, cmr, frames, err := ParsePayload(pkt.Payload, hint)
	exact := err == nil && hint == FormatUnknown && s.exact(pkt.Payload, format)
	var lines []string
	if first {
		head := []byte{0, 0}
		copy(head, pkt.Payload)
		lines = append(lines, fmt.Sprintf("session: first port=%d pt=%d len=%d head=%02x%02x format=%s",
			d.Port, pkt.PayloadType, len(pkt.Payload), head[0], head[1], format))
	}
	if s.counts.rx == histogramPackets {
		s.mu.Unlock()
		lines = append(lines, s.histogramLine())
		s.mu.Lock()
	}
	var keepalive []byte
	if exact {
		s.formats[pkt.SSRC] = format
		if s.format != format {
			s.format = format
			lines = append(lines, "session: format "+format.String())
			if s.keepalive != nil {
				keepalive = format.Pack(NoRequest, []Frame{*s.keepalive})
			}
		}
	}
	tap := s.tap
	if tap != nil {
		t := Tap{PT: pkt.PayloadType, Timestamp: pkt.Timestamp, Seq: pkt.Seq, SSRC: pkt.SSRC, Marker: pkt.Marker,
			Payload: append([]byte(nil), pkt.Payload...), Format: format, CMR: cmr, Parsed: err == nil}
		for _, f := range frames {
			t.Frames = append(t.Frames, Frame{Type: f.Type, Good: f.Good, Data: append([]byte(nil), f.Data...)})
		}
		defer tap(t)
	}
	if err != nil {
		// Not AMR-WB (EVS, say): the uplink still needs the IMS port to send
		// passed-through frames to.
		if s.port == 0 {
			s.port = d.Port
		}
		s.counts.bad++
		s.unknownRun++
		unplayable := s.unknownRun == unplayableAfter
		next := Status{Media: true, Detail: UnplayableDetail}
		if unplayable {
			s.current, s.codecChange = next, now
		}
		s.mu.Unlock()
		for _, line := range lines {
			s.report(line)
		}
		if unplayable {
			s.report(fmt.Sprintf("session: %d packets in no known format, pt=%d", unplayableAfter, pkt.PayloadType))
			s.report(s.histogramLine())
			if s.status != nil {
				s.status(next)
			}
		}
		return
	}
	s.unknownRun = 0
	s.counts.parsed++
	s.counts.cmr = int(cmr)
	speech := false
	for i, f := range frames {
		s.mode.Observe(cmr, f.Type)
		s.jitter.Put(pkt.SSRC, pkt.Timestamp+uint32(i*FrameTicks), f, now)
		s.counts.ft = int(f.Type)
		switch {
		case f.Speech():
			speech = true
			s.speechFT = int(f.Type)
			s.counts.speech++
		case f.Type == FTSID:
			s.counts.sid++
		default:
			s.counts.nodata++
		}
	}
	if speech || s.port == 0 {
		s.port = d.Port
	}
	next := Status{Media: true, Codec: Describe(s.speechFT)}
	changed := next != s.current && (!s.current.Media || s.current.Detail != "" || now.Sub(s.codecChange) >= time.Second)
	if changed {
		s.current = next
		s.codecChange = now
	}
	s.mu.Unlock()
	for _, line := range lines {
		s.report(line)
	}
	if keepalive != nil {
		if setter, ok := s.link.(KeepaliveSetter); ok {
			_ = setter.SetKeepalive(keepalive)
		}
	}
	if changed && s.status != nil {
		s.status(next)
	}
}

// exact says whether payload parses exactly in format (not only leniently): only
// then does it fix the stream's format.
func (s *Session) exact(payload []byte, format PayloadFormat) bool {
	switch format {
	case FormatOctetAligned:
		_, _, err := exactOctetAligned(payload)
		return err == nil
	case FormatBandwidthEfficient:
		return true
	}
	return false
}

// listen reports whether someone listens, and whether codecs should close now.
func (s *Session) listen(now time.Time) (listening, closeNow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listening, !s.listening && now.Sub(s.quietSince) >= closeAfter
}

// codec is one codec's state in its own goroutine.
type codec struct {
	open     Codec
	rate     int
	errors   int
	reopened bool
	stopped  bool
}

func (c *codec) close() {
	if c.open != nil {
		_ = c.open.Close()
		c.open = nil
	}
}

func (s *Session) downlink(ctx context.Context) {
	ticker := time.NewTicker(frameEvery)
	defer ticker.Stop()
	var dec codec
	defer dec.close()
	var pending []byte
	silence := make([]byte, FramePCMBytes)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()
		s.mu.Lock()
		f, ok := s.jitter.Next(now)
		s.mu.Unlock()
		listening, closeNow := s.listen(now)
		if closeNow {
			dec.close()
		}
		if !ok || !listening {
			continue
		}
		out := silence
		if f.Speech() && !dec.stopped {
			decoded, ok := s.decode(&dec, f)
			s.mu.Lock()
			if ok {
				out = decoded
				s.counts.decoded++
			} else {
				s.counts.decErr++
			}
			s.mu.Unlock()
		}
		pending = append(pending, out...)
		for len(pending) >= FramePCMBytes {
			chunk := append([]byte(nil), pending[:FramePCMBytes]...)
			pending = pending[FramePCMBytes:]
			if s.pcm != nil {
				s.pcm(chunk)
			}
			s.mu.Lock()
			s.counts.pcmOut++
			s.mu.Unlock()
		}
		pending = append([]byte(nil), pending...)
	}
}

// decode runs one speech frame through the decoder, opened on first use. After
// maxErrors in a row it opens a new one once, and after that gives up.
func (s *Session) decode(dec *codec, f Frame) ([]byte, bool) {
	var err error
	if dec.open == nil {
		dec.open, err = s.codecs.Decoder()
	}
	var outs [][]byte
	if err == nil {
		outs, err = dec.open.Process(f.Storage())
	}
	if err != nil {
		dec.errors++
		if dec.errors >= maxErrors {
			dec.close()
			dec.errors = 0
			if dec.reopened {
				dec.stopped = true
			}
			dec.reopened = true
		}
		return nil, false
	}
	dec.errors = 0
	var joined []byte
	for _, out := range outs {
		joined = append(joined, out...)
	}
	return joined, true
}

func (s *Session) uplink(ctx context.Context) {
	ticker := time.NewTicker(frameEvery)
	defer ticker.Stop()
	var enc codec
	defer enc.close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		listening, closeNow := s.listen(time.Now())
		if closeNow {
			enc.close()
		}
		s.mu.Lock()
		port, rate := s.port, BitRates[s.mode.Wanted()]
		if listening {
			s.upQueue, s.upPrimed = nil, false
		}
		s.mu.Unlock()
		if !listening && port != 0 {
			if payload := s.nextQueued(); payload != nil {
				_ = s.link.Uplink(port, payload)
			}
		}
		if !listening || port == 0 {
			continue
		}
		samples, _ := s.mixer.Next()
		if enc.stopped {
			continue
		}
		if enc.open == nil || enc.rate != rate {
			opened, err := s.codecs.Encoder(rate)
			if err != nil {
				s.encodeFailed(&enc)
				continue
			}
			switched := enc.open != nil
			enc.close()
			enc.open, enc.rate = opened, rate
			if switched {
				// The helper's keepalive covers this tick.
				continue
			}
		}
		if err := s.encode(enc.open, port, Bytes(samples)); err != nil {
			s.encodeFailed(&enc)
			s.mu.Lock()
			s.counts.encErr++
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		s.counts.enc++
		s.mu.Unlock()
		enc.errors = 0
	}
}

func (s *Session) encodeFailed(enc *codec) {
	enc.errors++
	if enc.errors >= maxErrors {
		enc.close()
		enc.stopped = true
	}
}

// encode packs in the stream's format: octet-aligned until one is known.
func (s *Session) encode(enc Codec, port uint16, pcm []byte) error {
	outs, err := enc.Process(pcm)
	if err != nil {
		return err
	}
	s.mu.Lock()
	format := s.format
	s.mu.Unlock()
	for _, out := range outs {
		frames, err := ParseStorage(out)
		if err != nil {
			return err
		}
		for _, f := range frames {
			_ = s.link.Uplink(port, format.Pack(NoRequest, []Frame{f}))
		}
	}
	return nil
}
