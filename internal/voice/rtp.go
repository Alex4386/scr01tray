package voice

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
)

// Packet is one RTP packet (RFC 3550).
type Packet struct {
	PayloadType uint8
	Marker      bool
	Seq         uint16
	Timestamp   uint32
	SSRC        uint32
	Payload     []byte
}

var errNotRTP = errors.New("rtp: not an RTP packet")

// Parse reads an RTP packet, skipping CSRCs and the header extension and stripping
// padding. Payload shares b.
func Parse(b []byte) (Packet, error) {
	if len(b) < 12 || b[0]>>6 != 2 {
		return Packet{}, errNotRTP
	}
	header := 12 + 4*int(b[0]&0x0f)
	if b[0]&0x10 != 0 {
		if len(b) < header+4 {
			return Packet{}, errNotRTP
		}
		header += 4 + 4*int(binary.BigEndian.Uint16(b[header+2:]))
	}
	end := len(b)
	if b[0]&0x20 != 0 && end > 0 {
		end -= int(b[end-1])
	}
	if header > end || end > len(b) {
		return Packet{}, errNotRTP
	}
	return Packet{
		PayloadType: b[1] & 0x7f,
		Marker:      b[1]&0x80 != 0,
		Seq:         binary.BigEndian.Uint16(b[2:]),
		Timestamp:   binary.BigEndian.Uint32(b[4:]),
		SSRC:        binary.BigEndian.Uint32(b[8:]),
		Payload:     b[header:end],
	}, nil
}

// Marshal writes the packet with a plain 12-byte header.
func (p Packet) Marshal() []byte {
	b := make([]byte, 12+len(p.Payload))
	b[0] = 0x80
	b[1] = p.PayloadType & 0x7f
	if p.Marker {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:], p.Seq)
	binary.BigEndian.PutUint32(b[4:], p.Timestamp)
	binary.BigEndian.PutUint32(b[8:], p.SSRC)
	copy(b[12:], p.Payload)
	return b
}

// IsRTCP reports an RTCP packet: on a shared port its second byte, less the marker
// bit, falls in 64-95 (RFC 5761).
func IsRTCP(b []byte) bool {
	if len(b) < 2 || b[0]>>6 != 2 {
		return false
	}
	pt := b[1] & 0x7f
	return pt >= 64 && pt <= 95
}

// Sender numbers one RTP stream: one packet per 20 ms frame.
type Sender struct {
	PayloadType uint8
	ssrc        uint32
	seq         uint16
	ts          uint32
	started     bool
}

// NewSender starts a stream with a random SSRC, sequence and timestamp.
func NewSender(pt uint8) *Sender {
	var r [10]byte
	_, _ = rand.Read(r[:])
	return &Sender{
		PayloadType: pt,
		ssrc:        binary.BigEndian.Uint32(r[0:]),
		seq:         binary.BigEndian.Uint16(r[4:]),
		ts:          binary.BigEndian.Uint32(r[6:]),
	}
}

// SSRC is the stream's source id.
func (s *Sender) SSRC() uint32 { return s.ssrc }

// Next is the stream's next packet: the marker on the first, then seq + 1 and one
// frame later.
func (s *Sender) Next(payload []byte) []byte {
	if s.started {
		s.seq++
		s.ts += FrameTicks
	}
	p := Packet{PayloadType: s.PayloadType, Marker: !s.started, Seq: s.seq, Timestamp: s.ts, SSRC: s.ssrc, Payload: payload}
	s.started = true
	return p.Marshal()
}
