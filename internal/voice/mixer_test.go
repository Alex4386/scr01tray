package voice

import "testing"

// pcm is n frames of one sample value.
func pcm(value int16, n int) []byte {
	samples := make([]int16, FrameSamples*n)
	for i := range samples {
		samples[i] = value
	}
	return Bytes(samples)
}

func TestMixerSingleInputAfterPrefill(t *testing.T) {
	m := NewMixer()
	in := m.Input()
	in.Write(pcm(100, 1))
	if out, ok := m.Next(); ok || out[0] != 0 {
		t.Fatal("played before two frames")
	}
	in.Write(pcm(200, 1)[:300])
	in.Write(pcm(200, 1)[300:])
	if out, ok := m.Next(); !ok || out[0] != 100 || out[319] != 100 {
		t.Fatalf("%v %v", out[0], ok)
	}
	if out, ok := m.Next(); !ok || out[0] != 200 {
		t.Fatalf("%v %v", out[0], ok)
	}
	if _, ok := m.Next(); ok {
		t.Fatal("empty input contributed")
	}
	in.Write(pcm(300, 1))
	if _, ok := m.Next(); ok {
		t.Fatal("did not prefill again after running dry")
	}
}

func TestMixerSumsAndClips(t *testing.T) {
	m := NewMixer()
	a, b := m.Input(), m.Input()
	a.Write(pcm(1000, 2))
	b.Write(pcm(-300, 2))
	if out, ok := m.Next(); !ok || out[5] != 700 {
		t.Fatalf("sum %v", out[5])
	}
	a.Write(pcm(30000, 2))
	b.Write(pcm(30000, 2))
	m.Next()
	if out, _ := m.Next(); out[0] != 32767 {
		t.Fatalf("clip %v", out[0])
	}
	a.Write(pcm(-30000, 2))
	b.Write(pcm(-30000, 2))
	m.Next()
	if out, _ := m.Next(); out[0] != -32768 {
		t.Fatalf("clip %v", out[0])
	}
}

func TestMixerCapsAndTrims(t *testing.T) {
	m := NewMixer()
	in := m.Input()
	for i := int16(1); i <= 8; i++ {
		in.Write(pcm(i, 1))
	}
	// Capped at 6: frames 1 and 2 dropped.
	if out, _ := m.Next(); out[0] != 3 {
		t.Fatalf("cap: first %v", out[0])
	}

	m = NewMixer()
	in = m.Input()
	in.Write(pcm(1, 5))
	for i := 0; i < trimAfter-1; i++ {
		in.Write(pcm(1, 1))
		m.Next()
	}
	if n := len(in.frames); n != 5 {
		t.Fatalf("before trimming: %d", n)
	}
	in.Write(pcm(1, 1))
	m.Next()
	if n := len(in.frames); n != 4 {
		t.Fatalf("after trimming: %d", n)
	}
}

func TestMixerRemovesClosedInput(t *testing.T) {
	m := NewMixer()
	in := m.Input()
	in.Write(pcm(5, 3))
	in.Close()
	if _, ok := m.Next(); ok || len(m.inputs) != 0 {
		t.Fatal("closed input still mixed")
	}
	in.Write(pcm(5, 3))
	if _, ok := m.Next(); ok {
		t.Fatal("write after close mixed")
	}
}
