package voice

// G.711 (ITU-T) A-law and µ-law, sample by sample, after the public-domain Sun
// Microsystems reference (g711.c).

var (
	segAEnd = [8]int{0x1F, 0x3F, 0x7F, 0xFF, 0x1FF, 0x3FF, 0x7FF, 0xFFF}
	segUEnd = [8]int{0x3F, 0x7F, 0xFF, 0x1FF, 0x3FF, 0x7FF, 0xFFF, 0x1FFF}
)

func segment(v int, table *[8]int) int {
	for i, end := range table {
		if v <= end {
			return i
		}
	}
	return 8
}

// LinearToALaw encodes one 16-bit sample.
func LinearToALaw(sample int16) byte {
	v := int(sample) >> 3
	mask := 0xD5
	if v < 0 {
		mask = 0x55
		v = -v - 1
	}
	seg := segment(v, &segAEnd)
	if seg >= 8 {
		return byte(0x7F ^ mask)
	}
	a := seg << 4
	if seg < 2 {
		a |= (v >> 1) & 0x0F
	} else {
		a |= (v >> seg) & 0x0F
	}
	return byte(a ^ mask)
}

// ALawToLinear decodes one A-law byte.
func ALawToLinear(code byte) int16 {
	a := int(code) ^ 0x55
	t := (a & 0x0F) << 4
	seg := (a & 0x70) >> 4
	switch seg {
	case 0:
		t += 8
	case 1:
		t += 0x108
	default:
		t += 0x108
		t <<= seg - 1
	}
	if a&0x80 != 0 {
		return int16(t)
	}
	return int16(-t)
}

const (
	ulawBias = 0x84
	ulawClip = 8159
)

// LinearToMuLaw encodes one 16-bit sample.
func LinearToMuLaw(sample int16) byte {
	v := int(sample) >> 2
	mask := 0xFF
	if v < 0 {
		v = -v
		mask = 0x7F
	}
	if v > ulawClip {
		v = ulawClip
	}
	v += ulawBias >> 2
	seg := segment(v, &segUEnd)
	if seg >= 8 {
		return byte(0x7F ^ mask)
	}
	u := seg<<4 | (v>>(seg+1))&0x0F
	return byte(u ^ mask)
}

// MuLawToLinear decodes one µ-law byte.
func MuLawToLinear(code byte) int16 {
	u := int(^code)
	t := ((u & 0x0F) << 3) + ulawBias
	t <<= (u & 0x70) >> 4
	if u&0x80 != 0 {
		return int16(ulawBias - t)
	}
	return int16(t - ulawBias)
}

// G711 is one direction of G.711 at 8 kHz.
type G711 struct{ ALaw bool }

// Encode encodes 8 kHz samples.
func (g G711) Encode(samples []int16) []byte {
	out := make([]byte, len(samples))
	for i, s := range samples {
		if g.ALaw {
			out[i] = LinearToALaw(s)
		} else {
			out[i] = LinearToMuLaw(s)
		}
	}
	return out
}

// Decode decodes to 8 kHz samples.
func (g G711) Decode(payload []byte) []int16 {
	out := make([]int16, len(payload))
	for i, c := range payload {
		if g.ALaw {
			out[i] = ALawToLinear(c)
		} else {
			out[i] = MuLawToLinear(c)
		}
	}
	return out
}
