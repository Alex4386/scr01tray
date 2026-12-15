package voice

import (
	"math"
	"math/rand/v2"
)

// CNLevel is a comfort noise payload's level (RFC 3389 section 3.1): -dBov, 0-127.
// False for an empty payload.
func CNLevel(payload []byte) (int, bool) {
	if len(payload) == 0 {
		return 0, false
	}
	return int(payload[0] & 0x7f), true
}

// NoiseFrame is 20 ms of white noise at 16 kHz at the given -dBov level.
func NoiseFrame(level int) []int16 {
	rms := 32767 * math.Pow(10, -float64(level)/20)
	out := make([]int16, FrameSamples)
	for i := range out {
		// Uniform noise has RMS of peak/sqrt(3).
		v := (rand.Float64()*2 - 1) * rms * math.Sqrt(3)
		out[i] = int16(math.Max(-32768, math.Min(32767, v)))
	}
	return out
}
