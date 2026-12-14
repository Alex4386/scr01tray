// Package voice is the logic of the SCR01's call audio: RTP, AMR-WB framing
// (RFC 4867, octet-aligned and bandwidth-efficient), the jitter buffer, the uplink mixer, mode choice and
// pacing, and the commands that set Android up for it. It has no I/O of its own.
package voice

import (
	"errors"
	"fmt"
)

// AMR-WB's frame: 20 ms of 16 kHz mono.
const (
	SampleRate    = 16000
	FrameSamples  = 320
	FramePCMBytes = 640
	// FrameTicks is one frame in RTP timestamp units.
	FrameTicks = 320
)

// Frame types and the CMR that requests nothing.
const (
	FTSID        = 9
	FTSpeechLost = 14
	FTNoData     = 15
	NoRequest    = 15
)

// speechBytes is each frame type's data size; -1 is reserved.
var speechBytes = [16]int{17, 23, 32, 36, 40, 46, 50, 58, 60, 5, -1, -1, -1, -1, 0, 0}

// speechBits is each frame type's data size in bits, as bandwidth-efficient packs it.
var speechBits = [16]int{132, 177, 253, 285, 317, 365, 397, 461, 477, 40, -1, -1, -1, -1, 0, 0}

// BitRates are modes 0-8 in bits per second.
var BitRates = [9]int{6600, 8850, 12650, 14250, 15850, 18250, 19850, 23050, 23850}

// Frame is one AMR-WB frame: its type, its Q bit, and its data.
type Frame struct {
	Type uint8
	Good bool
	Data []byte
}

var (
	errShort    = errors.New("amr-wb: short payload")
	errReserved = errors.New("amr-wb: reserved frame type")
)

// NoData is the frame sent when there is nothing to send.
func NoData() Frame { return Frame{Type: FTNoData, Good: true} }

// Speech reports a speech frame (modes 0-8).
func (f Frame) Speech() bool { return f.Type <= 8 }

func (f Frame) header() byte {
	b := (f.Type & 0x0f) << 3
	if f.Good {
		b |= 0x04
	}
	return b
}

// Storage is the frame in storage format (RFC 4867 section 5.3), as MediaCodec takes it.
func (f Frame) Storage() []byte {
	return append([]byte{f.header()}, f.Data...)
}

// frameSize checks a frame type and gives its data size.
func frameSize(ft uint8) (int, error) {
	size := speechBytes[ft&0x0f]
	if size < 0 {
		return 0, errReserved
	}
	return size, nil
}

// ParseOctetAligned splits an octet-aligned RTP payload, without CRC or
// interleaving, into its CMR and frames. Trailing padding is ignored.
func ParseOctetAligned(payload []byte) (cmr uint8, frames []Frame, err error) {
	if len(payload) < 2 {
		return 0, nil, errShort
	}
	cmr = payload[0] >> 4
	i := 1
	var tocs []byte
	for {
		if i >= len(payload) {
			return 0, nil, errShort
		}
		toc := payload[i]
		i++
		tocs = append(tocs, toc)
		if toc&0x80 == 0 {
			break
		}
	}
	for _, toc := range tocs {
		ft := (toc >> 3) & 0x0f
		size, err := frameSize(ft)
		if err != nil {
			return 0, nil, err
		}
		if i+size > len(payload) {
			return 0, nil, errShort
		}
		frames = append(frames, Frame{Type: ft, Good: toc&0x04 != 0, Data: payload[i : i+size]})
		i += size
	}
	return cmr, frames, nil
}

// PackOctetAligned makes an octet-aligned RTP payload of frames.
func PackOctetAligned(cmr uint8, frames []Frame) []byte {
	out := []byte{cmr << 4}
	for i, f := range frames {
		toc := f.header()
		if i < len(frames)-1 {
			toc |= 0x80
		}
		out = append(out, toc)
	}
	for _, f := range frames {
		out = append(out, f.Data...)
	}
	return out
}

// PayloadFormat is how a stream packs AMR-WB (RFC 4867 section 4.3 or 4.4).
type PayloadFormat uint8

const (
	FormatUnknown PayloadFormat = iota
	FormatOctetAligned
	FormatBandwidthEfficient
)

func (f PayloadFormat) String() string {
	switch f {
	case FormatOctetAligned:
		return "octet-aligned"
	case FormatBandwidthEfficient:
		return "bandwidth-efficient"
	}
	return "unknown"
}

// Pack makes a payload of frames in the format; unknown packs octet-aligned.
func (f PayloadFormat) Pack(cmr uint8, frames []Frame) []byte {
	if f == FormatBandwidthEfficient {
		return PackBandwidthEfficient(cmr, frames)
	}
	return PackOctetAligned(cmr, frames)
}

// maxFrames bounds the frames one payload may carry.
const maxFrames = 16

// exactOctetAligned is ParseOctetAligned that refuses what only looks octet-aligned:
// nonzero reserved bits, or a length that is not the frames' (3 bytes of padding
// allowed).
func exactOctetAligned(payload []byte) (uint8, []Frame, error) {
	if len(payload) < 2 || payload[0]&0x0f != 0 {
		return 0, nil, errShort
	}
	size := 1
	for i := 1; ; i++ {
		if i >= len(payload) || i > maxFrames {
			return 0, nil, errShort
		}
		toc := payload[i]
		if toc&0x03 != 0 {
			return 0, nil, errReserved
		}
		n, err := frameSize((toc >> 3) & 0x0f)
		if err != nil {
			return 0, nil, err
		}
		size += 1 + n
		if toc&0x80 == 0 {
			break
		}
	}
	if len(payload) < size || len(payload) > size+3 {
		return 0, nil, errShort
	}
	return ParseOctetAligned(payload)
}

// bits reads a payload MSB first.
type bits struct {
	data []byte
	pos  int
}

func (b *bits) left() int { return len(b.data)*8 - b.pos }

func (b *bits) read(n int) uint8 {
	var v uint8
	for i := 0; i < n; i++ {
		bit := (b.data[b.pos/8] >> (7 - uint(b.pos%8))) & 1
		v = v<<1 | bit
		b.pos++
	}
	return v
}

// ParseBandwidthEfficient splits a bandwidth-efficient payload: a 4-bit CMR, 6-bit
// ToC entries, then each frame's bits, then padding to the octet. Only an exact
// length is accepted.
func ParseBandwidthEfficient(payload []byte) (cmr uint8, frames []Frame, err error) {
	b := &bits{data: payload}
	if b.left() < 10 {
		return 0, nil, errShort
	}
	cmr = b.read(4)
	type toc struct {
		ft   uint8
		good bool
	}
	var tocs []toc
	total := 4
	for {
		if b.left() < 6 || len(tocs) >= maxFrames {
			return 0, nil, errShort
		}
		more := b.read(1) == 1
		ft := b.read(4)
		good := b.read(1) == 1
		if speechBits[ft] < 0 {
			return 0, nil, errReserved
		}
		tocs = append(tocs, toc{ft, good})
		total += 6 + speechBits[ft]
		if !more {
			break
		}
	}
	if (total+7)/8 != len(payload) {
		return 0, nil, errShort
	}
	for _, t := range tocs {
		n := speechBits[t.ft]
		data := make([]byte, speechBytes[t.ft])
		for i := 0; i < n; i++ {
			data[i/8] |= b.read(1) << (7 - uint(i%8))
		}
		frames = append(frames, Frame{Type: t.ft, Good: t.good, Data: data})
	}
	return cmr, frames, nil
}

// PackBandwidthEfficient makes a bandwidth-efficient payload of frames.
func PackBandwidthEfficient(cmr uint8, frames []Frame) []byte {
	var out []byte
	pos := 0
	write := func(v uint8, n int) {
		for i := n - 1; i >= 0; i-- {
			if pos%8 == 0 {
				out = append(out, 0)
			}
			out[pos/8] |= ((v >> uint(i)) & 1) << (7 - uint(pos%8))
			pos++
		}
	}
	write(cmr, 4)
	for i, f := range frames {
		more := uint8(0)
		if i < len(frames)-1 {
			more = 1
		}
		good := uint8(0)
		if f.Good {
			good = 1
		}
		write(more, 1)
		write(f.Type&0x0f, 4)
		write(good, 1)
	}
	for _, f := range frames {
		n := speechBits[f.Type&0x0f]
		for i := 0; i < n && i/8 < len(f.Data); i++ {
			write((f.Data[i/8]>>(7-uint(i%8)))&1, 1)
		}
	}
	return out
}

// ParsePayload reads a payload whose format is hint, or with FormatUnknown finds
// it: an exact octet-aligned payload first (what our own calls use), then an exact
// bandwidth-efficient one, then octet-aligned as leniently as before.
func ParsePayload(payload []byte, hint PayloadFormat) (PayloadFormat, uint8, []Frame, error) {
	switch hint {
	case FormatOctetAligned:
		cmr, frames, err := ParseOctetAligned(payload)
		return FormatOctetAligned, cmr, frames, err
	case FormatBandwidthEfficient:
		cmr, frames, err := ParseBandwidthEfficient(payload)
		return FormatBandwidthEfficient, cmr, frames, err
	}
	if cmr, frames, err := exactOctetAligned(payload); err == nil {
		return FormatOctetAligned, cmr, frames, nil
	}
	if cmr, frames, err := ParseBandwidthEfficient(payload); err == nil {
		return FormatBandwidthEfficient, cmr, frames, nil
	}
	cmr, frames, err := ParseOctetAligned(payload)
	if err != nil {
		return FormatUnknown, 0, nil, err
	}
	return FormatOctetAligned, cmr, frames, nil
}

// ParseStorage splits storage-format frames, as an encoder gives them.
func ParseStorage(data []byte) ([]Frame, error) {
	var frames []Frame
	for i := 0; i < len(data); {
		header := data[i]
		ft := (header >> 3) & 0x0f
		size, err := frameSize(ft)
		if err != nil {
			return nil, err
		}
		if i+1+size > len(data) {
			return nil, errShort
		}
		frames = append(frames, Frame{Type: ft, Good: header&0x04 != 0, Data: data[i+1 : i+1+size]})
		i += 1 + size
	}
	return frames, nil
}

// Describe names a frame type's codec as people read it.
func Describe(ft int) string {
	if ft < 0 || ft > 8 {
		return "AMR-WB"
	}
	rate := BitRates[ft]
	return fmt.Sprintf("AMR-WB %d.%02d kbit/s", rate/1000, rate%1000/10)
}
