package voice

import "math"

// Resampler changes the rate of a mono stream by a whole factor, up or down, through a
// windowed-sinc (Blackman) low-pass FIR. It keeps its history between calls.
type Resampler struct {
	up, down int
	taps     []float64
	history  []float64
}

func lowPass(n int, cutoff float64, gain float64) []float64 {
	taps := make([]float64, n)
	m := float64(n - 1)
	sum := 0.0
	for i := range taps {
		x := float64(i) - m/2
		sinc := 2 * cutoff
		if x != 0 {
			sinc = math.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
		}
		w := 0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/m) + 0.08*math.Cos(4*math.Pi*float64(i)/m)
		taps[i] = sinc * w
		sum += taps[i]
	}
	for i := range taps {
		taps[i] *= gain / sum
	}
	return taps
}

// newResampler starts with silence in the filter, so every call gives a steady
// number of samples.
func newResampler(up, down int, taps []float64) *Resampler {
	return &Resampler{up: up, down: down, taps: taps, history: make([]float64, len(taps)-1)}
}

// NewDownsampler16To8 halves 16 kHz to 8 kHz, flat to 3.4 kHz.
func NewDownsampler16To8() *Resampler {
	return newResampler(1, 2, lowPass(95, 3900.0/16000, 1))
}

// NewUpsampler8To16 doubles 8 kHz to 16 kHz.
func NewUpsampler8To16() *Resampler {
	return newResampler(2, 1, lowPass(95, 3900.0/16000, 2))
}

// NewDownsampler48To16 takes 48 kHz (an Opus decoder's output) to 16 kHz, flat to 7 kHz.
func NewDownsampler48To16() *Resampler {
	return newResampler(1, 3, lowPass(241, 7600.0/48000, 1))
}

// NewResampler is for a rate pair it knows (16000<->8000, 48000->16000); nil for the
// same rate or one it does not.
func NewResampler(from, to int) *Resampler {
	switch {
	case from == 16000 && to == 8000:
		return NewDownsampler16To8()
	case from == 8000 && to == 16000:
		return NewUpsampler8To16()
	case from == 48000 && to == 16000:
		return NewDownsampler48To16()
	}
	return nil
}

// Process converts the next samples. Downsampling by d wants len(in) a multiple of d
// for a steady output length; any rest carries over.
func (r *Resampler) Process(in []int16) []int16 {
	n := len(r.taps)
	// Upsampling: zero-stuff first.
	for _, s := range in {
		r.history = append(r.history, float64(s))
		for k := 1; k < r.up; k++ {
			r.history = append(r.history, 0)
		}
	}
	var out []int16
	pos := n - 1
	for pos < len(r.history) {
		acc := 0.0
		window := r.history[pos-n+1 : pos+1]
		for i, t := range r.taps {
			acc += window[n-1-i] * t
		}
		out = append(out, int16(math.Max(-32768, math.Min(32767, math.Round(acc)))))
		pos += r.down
	}
	// Keep the last n-1 inputs that the next output needs.
	keep := pos - (n - 1)
	if keep > len(r.history) {
		keep = len(r.history)
	}
	r.history = append([]float64(nil), r.history[keep:]...)
	return out
}

// Samples reads PCM16 little-endian.
func Samples(pcm []byte) []int16 {
	out := make([]int16, len(pcm)/2)
	for i := range out {
		out[i] = int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8)
	}
	return out
}
