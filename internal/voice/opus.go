package voice

import "encoding/binary"

// Opus over SIP: RTP clock 48 kHz whatever the audio's rate (RFC 7587); we run it
// mono at 16 kHz through the app's MediaCodec.
const (
	OpusClock = 48000
	// OpusFrameTicks is 20 ms at the RTP clock.
	OpusFrameTicks = 960
	// OpusSeekPreRollNs is csd-2: 80 ms (RFC 7845 section 4.6).
	OpusSeekPreRollNs = 80_000_000
)

// OpusHead is the 19-byte identification header (RFC 7845 section 5.1) that Android's
// Opus decoder takes as csd-0: version 1, mono, pre-skip, the input rate, no gain,
// mapping family 0.
func OpusHead(preSkip uint16, inputRate uint32) []byte {
	b := make([]byte, 19)
	copy(b, "OpusHead")
	b[8] = 1
	b[9] = 1
	binary.LittleEndian.PutUint16(b[10:], preSkip)
	binary.LittleEndian.PutUint32(b[12:], inputRate)
	return b
}

// OpusPreSkipNs is csd-1 for a pre-skip in 48 kHz samples.
func OpusPreSkipNs(preSkip uint16) int64 { return int64(preSkip) * 1_000_000_000 / OpusClock }
