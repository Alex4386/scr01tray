package voice

// G.722 at 64 kbit/s (ITU-T G.722: sub-band ADPCM with a 24-tap QMF), 16 kHz mono in
// and out, one byte per two samples.
//
// Written from the ITU-T recommendation's block structure, following the layout of
// the public-domain reference by Steve Underwood (2005), itself based on the CMU 1993
// implementation, which carries no restriction. Only that public-domain code's
// structure is used; nothing of spandsp's LGPL files.

var (
	g722QMF  = [12]int{3, -11, 12, 32, -210, 951, 3876, -805, 362, -156, 53, -11}
	g722Q6   = [32]int{0, 35, 72, 110, 150, 190, 233, 276, 323, 370, 422, 473, 530, 587, 650, 714, 786, 858, 940, 1023, 1121, 1219, 1339, 1458, 1612, 1765, 1980, 2195, 2557, 2919, 0, 0}
	g722ILN  = [32]int{0, 63, 62, 31, 30, 29, 28, 27, 26, 25, 24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 0}
	g722ILP  = [32]int{0, 61, 60, 59, 58, 57, 56, 55, 54, 53, 52, 51, 50, 49, 48, 47, 46, 45, 44, 43, 42, 41, 40, 39, 38, 37, 36, 35, 34, 33, 32, 0}
	g722WL   = [8]int{-60, -30, 58, 172, 334, 538, 1198, 3042}
	g722RL42 = [16]int{0, 7, 6, 5, 4, 3, 2, 1, 7, 6, 5, 4, 3, 2, 1, 0}
	g722ILB  = [32]int{2048, 2093, 2139, 2186, 2233, 2282, 2332, 2383, 2435, 2489, 2543, 2599, 2656, 2714, 2774, 2834, 2896, 2960, 3025, 3091, 3158, 3228, 3298, 3371, 3444, 3520, 3597, 3676, 3756, 3838, 3922, 4008}
	g722QM4  = [16]int{0, -20456, -12896, -8968, -6288, -4240, -2584, -1200, 20456, 12896, 8968, 6288, 4240, 2584, 1200, 0}
	g722QM2  = [4]int{-7408, -1616, 7408, 1616}
	g722QM6  = [64]int{
		-136, -136, -136, -136, -24808, -21904, -19008, -16704,
		-14984, -13512, -12280, -11192, -10232, -9360, -8576, -7856,
		-7192, -6576, -6000, -5456, -4944, -4464, -4008, -3576,
		-3168, -2776, -2400, -2032, -1688, -1360, -1040, -728,
		24808, 21904, 19008, 16704, 14984, 13512, 12280, 11192,
		10232, 9360, 8576, 7856, 7192, 6576, 6000, 5456,
		4944, 4464, 4008, 3576, 3168, 2776, 2400, 2032,
		1688, 1360, 1040, 728, 432, 136, -432, -136,
	}
	g722IHN = [3]int{0, 1, 0}
	g722IHP = [3]int{0, 3, 2}
	g722WH  = [3]int{0, -214, 798}
	g722RH2 = [4]int{2, 1, 2, 1}
)

func sat16(v int) int {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return v
}

// g722Band is one sub-band's ADPCM predictor.
type g722Band struct {
	s, sp, sz int
	r, a, ap  [3]int
	p         [3]int
	d, b, bp  [7]int
	sg        [7]int
	nb, det   int
}

// block4 updates the predictor with the quantised difference d (blocks 4L/4H).
func (band *g722Band) block4(d int) {
	band.d[0] = d
	band.r[0] = sat16(band.s + d)
	band.p[0] = sat16(band.sz + d)

	// UPPOL2
	for i := 0; i < 3; i++ {
		band.sg[i] = band.p[i] >> 15
	}
	wd1 := sat16(band.a[1] << 2)
	wd2 := wd1
	if band.sg[0] == band.sg[1] {
		wd2 = -wd1
	}
	if wd2 > 32767 {
		wd2 = 32767
	}
	wd3 := wd2 >> 7
	if band.sg[0] == band.sg[2] {
		wd3 += 128
	} else {
		wd3 -= 128
	}
	wd3 += (band.a[2] * 32512) >> 15
	wd3 = min(max(wd3, -12288), 12288)
	band.ap[2] = wd3

	// UPPOL1
	band.sg[0] = band.p[0] >> 15
	band.sg[1] = band.p[1] >> 15
	wd1 = -192
	if band.sg[0] == band.sg[1] {
		wd1 = 192
	}
	wd2 = (band.a[1] * 32640) >> 15
	band.ap[1] = sat16(wd1 + wd2)
	wd3 = sat16(15360 - band.ap[2])
	band.ap[1] = min(max(band.ap[1], -wd3), wd3)

	// UPZERO
	wd1 = 128
	if d == 0 {
		wd1 = 0
	}
	band.sg[0] = d >> 15
	for i := 1; i < 7; i++ {
		band.sg[i] = band.d[i] >> 15
		wd2 = -wd1
		if band.sg[i] == band.sg[0] {
			wd2 = wd1
		}
		wd3 = (band.b[i] * 32640) >> 15
		band.bp[i] = sat16(wd2 + wd3)
	}

	// DELAYA
	for i := 6; i > 0; i-- {
		band.d[i] = band.d[i-1]
		band.b[i] = band.bp[i]
	}
	for i := 2; i > 0; i-- {
		band.r[i] = band.r[i-1]
		band.p[i] = band.p[i-1]
		band.a[i] = band.ap[i]
	}

	// FILTEP
	wd1 = sat16(band.r[1] + band.r[1])
	wd1 = (band.a[1] * wd1) >> 15
	wd2 = sat16(band.r[2] + band.r[2])
	wd2 = (band.a[2] * wd2) >> 15
	band.sp = sat16(wd1 + wd2)

	// FILTEZ
	band.sz = 0
	for i := 6; i > 0; i-- {
		wd1 = sat16(band.d[i] + band.d[i])
		band.sz += (band.b[i] * wd1) >> 15
	}
	band.sz = sat16(band.sz)

	// PREDIC
	band.s = sat16(band.sp + band.sz)
}

// scale is SCALEL/SCALEH: det from nb.
func (band *g722Band) scale(shift int) {
	wd1 := (band.nb >> 6) & 31
	wd2 := shift - (band.nb >> 11)
	var wd3 int
	if wd2 < 0 {
		wd3 = g722ILB[wd1] << -wd2
	} else {
		wd3 = g722ILB[wd1] >> wd2
	}
	band.det = wd3 << 2
}

func newG722Bands() [2]g722Band {
	var bands [2]g722Band
	bands[0].det = 32
	bands[1].det = 8
	return bands
}

// G722Encoder encodes 16 kHz PCM.
type G722Encoder struct {
	band [2]g722Band
	x    [24]int
}

func NewG722Encoder() *G722Encoder { return &G722Encoder{band: newG722Bands()} }

// Encode takes an even number of samples and gives one byte per two.
func (e *G722Encoder) Encode(samples []int16) []byte {
	out := make([]byte, 0, len(samples)/2)
	for j := 0; j+1 < len(samples); j += 2 {
		copy(e.x[:22], e.x[2:])
		e.x[22], e.x[23] = int(samples[j]), int(samples[j+1])
		sumEven, sumOdd := 0, 0
		for i := 0; i < 12; i++ {
			sumOdd += e.x[2*i] * g722QMF[i]
			sumEven += e.x[2*i+1] * g722QMF[11-i]
		}
		xlow := (sumEven + sumOdd) >> 14
		xhigh := (sumEven - sumOdd) >> 14

		low := &e.band[0]
		el := sat16(xlow - low.s)
		wd := el
		if el < 0 {
			wd = -(el + 1)
		}
		i := 1
		for ; i < 30; i++ {
			if wd < (g722Q6[i]*low.det)>>12 {
				break
			}
		}
		ilow := g722ILP[i]
		if el < 0 {
			ilow = g722ILN[i]
		}
		ril := ilow >> 2
		dlow := (low.det * g722QM4[ril]) >> 15
		low.nb = min(max(((low.nb*127)>>7)+g722WL[g722RL42[ril]], 0), 18432)
		low.scale(8)
		low.block4(dlow)

		high := &e.band[1]
		eh := sat16(xhigh - high.s)
		wd = eh
		if eh < 0 {
			wd = -(eh + 1)
		}
		mih := 1
		if wd >= (564*high.det)>>12 {
			mih = 2
		}
		ihigh := g722IHP[mih]
		if eh < 0 {
			ihigh = g722IHN[mih]
		}
		dhigh := (high.det * g722QM2[ihigh]) >> 15
		high.nb = min(max(((high.nb*127)>>7)+g722WH[g722RH2[ihigh]], 0), 22528)
		high.scale(10)
		high.block4(dhigh)

		out = append(out, byte(ihigh<<6|ilow))
	}
	return out
}

// G722Decoder decodes to 16 kHz PCM.
type G722Decoder struct {
	band [2]g722Band
	x    [24]int
}

func NewG722Decoder() *G722Decoder { return &G722Decoder{band: newG722Bands()} }

// Decode gives two samples per byte.
func (d *G722Decoder) Decode(data []byte) []int16 {
	out := make([]int16, 0, 2*len(data))
	for _, code := range data {
		wd1 := int(code) & 0x3F
		ihigh := int(code>>6) & 0x03
		wd2 := g722QM6[wd1]
		wd1 >>= 2

		low := &d.band[0]
		rlow := low.s + ((low.det * wd2) >> 15)
		rlow = min(max(rlow, -16384), 16383)
		dlowt := (low.det * g722QM4[wd1]) >> 15
		low.nb = min(max(((low.nb*127)>>7)+g722WL[g722RL42[wd1]], 0), 18432)
		low.scale(8)
		low.block4(dlowt)

		high := &d.band[1]
		dhigh := (high.det * g722QM2[ihigh]) >> 15
		rhigh := min(max(dhigh+high.s, -16384), 16383)
		high.nb = min(max(((high.nb*127)>>7)+g722WH[g722RH2[ihigh]], 0), 22528)
		high.scale(10)
		high.block4(dhigh)

		copy(d.x[:22], d.x[2:])
		d.x[22], d.x[23] = rlow+rhigh, rlow-rhigh
		xout1, xout2 := 0, 0
		for i := 0; i < 12; i++ {
			xout2 += d.x[2*i] * g722QMF[i]
			xout1 += d.x[2*i+1] * g722QMF[11-i]
		}
		out = append(out, int16(sat16(xout1>>11)), int16(sat16(xout2>>11)))
	}
	return out
}
