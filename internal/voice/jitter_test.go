package voice

import (
	"testing"
	"time"
)

func speech(n byte) Frame { return Frame{Type: 2, Good: true, Data: []byte{n}} }

func sid() Frame { return Frame{Type: FTSID, Good: true, Data: make([]byte, 5)} }

// play takes n frames and gives the first data byte of each (0 for NoData).
func play(t *testing.T, j *Jitter, now time.Time, n int) []byte {
	t.Helper()
	var out []byte
	for i := 0; i < n; i++ {
		f, ok := j.Next(now)
		if !ok {
			t.Fatalf("frame %d: still filling", i)
		}
		if f.Type == FTNoData {
			out = append(out, 0)
		} else {
			out = append(out, f.Data[0])
		}
	}
	return out
}

func TestJitterInOrder(t *testing.T) {
	j := NewJitter(0, 0)
	now := time.Now()
	j.Put(1, 1000, speech(1), now)
	if _, ok := j.Next(now); ok {
		t.Fatal("played before filling")
	}
	j.Put(1, 1320, speech(2), now)
	j.Put(1, 1640, speech(3), now)
	if got := play(t, j, now, 4); string(got) != "\x01\x02\x03\x00" {
		t.Errorf("% x", got)
	}
}

func TestJitterReordersAndFillsLoss(t *testing.T) {
	j := NewJitter(3, 10)
	now := time.Now()
	for _, ts := range []uint32{640, 0, 1280, 320} {
		j.Put(9, ts, speech(byte(ts/320+1)), now)
	}
	if got := play(t, j, now, 5); string(got) != "\x01\x02\x03\x00\x05" {
		t.Errorf("% x", got)
	}
}

func TestJitterDropsLateAndDuplicates(t *testing.T) {
	j := NewJitter(3, 10)
	now := time.Now()
	for i := uint32(0); i < 3; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	j.Put(9, 320, speech(9), now) // duplicate
	play(t, j, now, 2)
	j.Put(9, 0, speech(8), now) // late
	if got := play(t, j, now, 2); string(got) != "\x03\x00" {
		t.Errorf("% x", got)
	}
}

func TestJitterTrimsOverflow(t *testing.T) {
	j := NewJitter(3, 10)
	now := time.Now()
	for i := uint32(0); i < 3; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	play(t, j, now, 1)
	for i := uint32(3); i < 12; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	// newest is 11 frames in, playout at 1: trimmed to newest - 3.
	if got := play(t, j, now, 3); string(got) != "\x09\x0a\x0b" {
		t.Errorf("% x", got)
	}
}

func TestJitterResetsOnNewSSRC(t *testing.T) {
	j := NewJitter(3, 10)
	now := time.Now()
	for i := uint32(0); i < 3; i++ {
		j.Put(9, i*320, speech(1), now)
	}
	play(t, j, now, 1)
	j.Put(10, 50000, speech(7), now)
	if _, ok := j.Next(now); ok {
		t.Fatal("new stream played without filling")
	}
	if got := play(t, j, now.Add(60*time.Millisecond), 1); got[0] != 7 {
		t.Errorf("% x", got)
	}
}

func TestJitterStartsBySIDTime(t *testing.T) {
	j := NewJitter(3, 10)
	start := time.Now()
	j.Put(9, 0, sid(), start)
	if _, ok := j.Next(start.Add(40 * time.Millisecond)); ok {
		t.Fatal("started before 60 ms")
	}
	f, ok := j.Next(start.Add(60 * time.Millisecond))
	if !ok || f.Type != FTSID {
		t.Fatalf("not started at 60 ms: %v %v", f, ok)
	}
	for i := 1; i < 8; i++ {
		if f, _ := j.Next(start); f.Type != FTNoData {
			t.Fatalf("frame %d: %v", i, f.Type)
		}
	}
}

func TestJitterResyncsWhenAlwaysLate(t *testing.T) {
	j := NewJitter(3, 10)
	now := time.Now()
	for i := uint32(0); i < 3; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	// Playout runs 10 frames on while the stream stalls, then the stream goes on
	// from where it was: every packet is late from now on.
	play(t, j, now, 10)
	for i := uint32(3); i < 3+lateResync; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	if _, ok := j.Next(now); ok {
		t.Fatal("played without filling again")
	}
	for i := uint32(3 + lateResync); i < 5+lateResync; i++ {
		j.Put(9, i*320, speech(byte(i+1)), now)
	}
	if got := play(t, j, now, 3); string(got) != "\x08\x09\x0a" {
		t.Errorf("% x", got)
	}
}
