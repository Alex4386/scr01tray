package voice

import (
	"encoding/binary"
	"sync"
)

// Mixer limits, in frames.
const (
	mixerPrefill = 2
	mixerCap     = 6
	mixerHigh    = 3
	// trimAfter is how many ticks an input may stay above mixerHigh before one of
	// its frames is dropped.
	trimAfter = 50
)

// Mixer sums the clients' microphones, 20 ms at a time.
type Mixer struct {
	mu     sync.Mutex
	inputs map[*MixerInput]struct{}
}

func NewMixer() *Mixer { return &Mixer{inputs: map[*MixerInput]struct{}{}} }

// MixerInput is one client's microphone: 16 kHz mono PCM16 little-endian.
type MixerInput struct {
	mixer   *Mixer
	frames  [][]int16
	partial []byte
	primed  bool
	high    int
	closed  bool
}

// Input adds an input.
func (m *Mixer) Input() *MixerInput {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := &MixerInput{mixer: m}
	m.inputs[in] = struct{}{}
	return in
}

// Write queues PCM; any odd byte waits for the next write.
func (in *MixerInput) Write(pcm []byte) {
	m := in.mixer
	m.mu.Lock()
	defer m.mu.Unlock()
	if in.closed {
		return
	}
	in.partial = append(in.partial, pcm...)
	for len(in.partial) >= FramePCMBytes {
		frame := make([]int16, FrameSamples)
		for i := range frame {
			frame[i] = int16(binary.LittleEndian.Uint16(in.partial[2*i:]))
		}
		in.partial = in.partial[FramePCMBytes:]
		in.frames = append(in.frames, frame)
		if len(in.frames) > mixerCap {
			in.frames = in.frames[1:]
		}
	}
	in.partial = append([]byte(nil), in.partial...)
}

// Close removes the input.
func (in *MixerInput) Close() {
	m := in.mixer
	m.mu.Lock()
	defer m.mu.Unlock()
	in.closed = true
	delete(m.inputs, in)
}

// Next is the next 20 ms mixed, and whether any input gave to it.
func (m *Mixer) Next() ([]int16, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := make([]int32, FrameSamples)
	contributed := false
	for in := range m.inputs {
		if !in.primed {
			if len(in.frames) < mixerPrefill {
				continue
			}
			in.primed = true
		}
		if len(in.frames) == 0 {
			in.primed = false
			continue
		}
		if len(in.frames) > mixerHigh {
			in.high++
			if in.high >= trimAfter {
				in.frames = in.frames[1:]
				in.high = 0
			}
		} else {
			in.high = 0
		}
		frame := in.frames[0]
		in.frames = in.frames[1:]
		for i, s := range frame {
			sum[i] += int32(s)
		}
		contributed = true
	}
	out := make([]int16, FrameSamples)
	for i, s := range sum {
		out[i] = int16(max(-32768, min(32767, s)))
	}
	return out, contributed
}

// Bytes is a frame as PCM16 little-endian.
func Bytes(samples []int16) []byte {
	out := make([]byte, 2*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
	}
	return out
}
