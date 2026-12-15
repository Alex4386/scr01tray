package sip

import (
	"sort"
	"strconv"
	"strings"
)

// Codec is an audio codec on the SIP side; the values are proto's SipCodec.
type Codec int

const (
	CodecUnknown Codec = 0
	CodecAMRWB   Codec = 1
	CodecEVS     Codec = 2
	CodecOpus    Codec = 3
	CodecG722    Codec = 4
	CodecPCMA    Codec = 5
	CodecPCMU    Codec = 6
)

// DefaultOrder is the HD voice codecs closest to the VoLTE call's AMR-WB first:
// AMR-WB itself (passed through), EVS (passed through, only when the VoLTE call is
// EVS), Opus and G.722 (16 kHz, transcoded), then narrowband G.711.
var DefaultOrder = []Codec{CodecAMRWB, CodecEVS, CodecOpus, CodecG722, CodecPCMA, CodecPCMU}

func (c Codec) String() string {
	switch c {
	case CodecAMRWB:
		return "AMR-WB"
	case CodecEVS:
		return "EVS"
	case CodecOpus:
		return "Opus"
	case CodecG722:
		return "G.722"
	case CodecPCMA:
		return "G.711 A-law"
	case CodecPCMU:
		return "G.711 µ-law"
	}
	return "unknown"
}

// The payload types we offer.
const (
	PTAMRWB      = 96
	PTAMRWBOctet = 97
	PTEVS        = 98
	PTOpus       = 111
	PTG722       = 9
	PTPCMA       = 8
	PTPCMU       = 0
	PTEvent16k   = 101
	PTEvent8k    = 100
	PTEvent48k   = 102
	PTCN         = 13
)

// Order cleans a configured order: known codecs, each once, the missing ones
// appended in the default order.
func Order(configured []Codec) []Codec {
	seen := map[Codec]bool{}
	var out []Codec
	for _, c := range append(append([]Codec(nil), configured...), DefaultOrder...) {
		if c >= CodecAMRWB && c <= CodecPCMU && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// rtpClock is a codec's RTP clock rate (G.722's is 8000 by RFC 3551's mistake).
func rtpClock(c Codec) int {
	switch c {
	case CodecAMRWB, CodecEVS:
		return 16000
	case CodecOpus:
		return 48000
	}
	return 8000
}

// Clock is the codec's RTP clock rate.
func (c Codec) Clock() int { return rtpClock(c) }

// AMRParams are the AMR-WB fmtp parameters that matter (RFC 4867 section 8.1).
type AMRParams struct {
	OctetAlign bool
	ModeSet    []int
	// Unsupported: crc, robust-sorting, interleaving or more than one channel.
	Unsupported bool
}

// ParseAMRParams reads an AMR-WB fmtp and its rtpmap's channel count.
func ParseAMRParams(fmtp string, channels int) AMRParams {
	var p AMRParams
	params := fmtpParams(fmtp)
	p.OctetAlign = params["octet-align"] == "1"
	if ms := params["mode-set"]; ms != "" {
		for _, m := range strings.Split(ms, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(m)); err == nil && n >= 0 && n <= 8 {
				p.ModeSet = append(p.ModeSet, n)
			}
		}
		sort.Ints(p.ModeSet)
	}
	if params["crc"] == "1" || params["robust-sorting"] == "1" || params["interleaving"] != "" ||
		channels > 1 || (params["channels"] != "" && params["channels"] != "1") {
		p.Unsupported = true
	}
	return p
}

// fmtpParams reads `a=b;c=d` (keys lower-cased).
func fmtpParams(fmtp string) map[string]string {
	params := map[string]string{}
	for _, part := range strings.Split(fmtp, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" && len(params) < maxParams {
			params[name] = strings.TrimSpace(value)
		}
	}
	return params
}

// AMRFmtp is the fmtp we send for AMR-WB.
func AMRFmtp(octetAlign bool, modeSet []int) string {
	var parts []string
	if octetAlign {
		parts = append(parts, "octet-align=1")
	}
	if len(modeSet) > 0 {
		var modes []string
		for _, m := range modeSet {
			modes = append(modes, strconv.Itoa(m))
		}
		parts = append(parts, "mode-set="+strings.Join(modes, ","))
	}
	parts = append(parts, "mode-change-capability=2", "max-red=0")
	return strings.Join(parts, ";")
}

// OpusFmtp is the fmtp we offer for Opus: mono wideband at up to 32 kbit/s.
const OpusFmtp = "maxplaybackrate=16000;sprop-maxcapturerate=16000;stereo=0;sprop-stereo=0;useinbandfec=0;usedtx=0;maxaveragebitrate=32000"

// eventPT is our telephone-event payload type for a clock rate.
func eventPT(clock int) int {
	switch clock {
	case 16000:
		return PTEvent16k
	case 48000:
		return PTEvent48k
	}
	return PTEvent8k
}

// InMode reports whether frame type ft is allowed by a mode-set (empty: all).
func InMode(modeSet []int, ft int) bool {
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
