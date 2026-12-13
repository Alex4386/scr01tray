package voice

import (
	"context"
	"errors"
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
}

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
}

// NewSession makes a session: pcm gets the far side in 640-byte pieces while
// someone listens, status each change of the media.
func NewSession(link Link, codecs Codecs, mixer *Mixer, pcm func([]byte), status func(Status)) *Session {
	return &Session{
		link: link, codecs: codecs, mixer: mixer, pcm: pcm, status: status,
		jitter: NewJitter(0, 0), mode: NewModeChooser(), speechFT: -1, quietSince: time.Now(),
	}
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
	for {
		select {
		case <-ctx.Done():
			return nil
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
	cmr, frames, err := ParseOctetAligned(pkt.Payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	speech := false
	for i, f := range frames {
		s.mode.Observe(cmr, f.Type)
		s.jitter.Put(pkt.SSRC, pkt.Timestamp+uint32(i*FrameTicks), f, now)
		if f.Speech() {
			speech = true
			s.speechFT = int(f.Type)
		}
	}
	if speech || s.port == 0 {
		s.port = d.Port
	}
	next := Status{Media: true, Codec: Describe(s.speechFT)}
	changed := next != s.current && (!s.current.Media || now.Sub(s.codecChange) >= time.Second)
	if changed {
		s.current = next
		s.codecChange = now
	}
	s.mu.Unlock()
	if changed && s.status != nil {
		s.status(next)
	}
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
			if decoded, ok := s.decode(&dec, f); ok {
				out = decoded
			}
		}
		pending = append(pending, out...)
		for len(pending) >= FramePCMBytes {
			chunk := append([]byte(nil), pending[:FramePCMBytes]...)
			pending = pending[FramePCMBytes:]
			if s.pcm != nil {
				s.pcm(chunk)
			}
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
		s.mu.Unlock()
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
			continue
		}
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

func (s *Session) encode(enc Codec, port uint16, pcm []byte) error {
	outs, err := enc.Process(pcm)
	if err != nil {
		return err
	}
	for _, out := range outs {
		frames, err := ParseStorage(out)
		if err != nil {
			return err
		}
		for _, f := range frames {
			_ = s.link.Uplink(port, PackOctetAligned(NoRequest, []Frame{f}))
		}
	}
	return nil
}
