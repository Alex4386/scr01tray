// Package voice is the logic of the SCR01's call audio: RTP, AMR-WB framing
// (RFC 4867, octet-aligned), the jitter buffer, the uplink mixer, mode choice and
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
