package voice

import "time"

// maxJump is how far a timestamp may move before the stream counts as new.
const maxJump = 50 * FrameTicks

// lateResync late packets in a row mean playout ran ahead of the stream (a delay
// step, or clock drift): the buffer fills again rather than drop everything.
const lateResync = 5

// Jitter is the downlink's jitter buffer, in frames of 20 ms keyed by RTP timestamp.
type Jitter struct {
	target, max int

	ssrc         uint32
	frames       map[uint32]Frame
	firstArrival time.Time
	newest       uint32
	playing      bool
	playout      uint32
	late         int
}

// NewJitter buffers target frames before playout, and trims to target once max
// frames are waiting. Zero means the defaults, 3 and 10.
func NewJitter(target, max int) *Jitter {
	if target <= 0 {
		target = 3
	}
	if max <= target {
		max = 10
	}
	return &Jitter{target: target, max: max, frames: map[uint32]Frame{}}
}

func (j *Jitter) reset(ssrc uint32) {
	j.ssrc = ssrc
	j.frames = map[uint32]Frame{}
	j.playing = false
	j.late = 0
}

// Put adds a frame. For a packet of several frames, frame i has ts + i*320.
func (j *Jitter) Put(ssrc, ts uint32, f Frame, now time.Time) {
	if ssrc != j.ssrc {
		j.reset(ssrc)
	}
	switch {
	case j.playing:
		ahead := int32(ts - j.playout)
		if ahead > maxJump || ahead < -maxJump {
			j.reset(ssrc)
		} else if ahead < 0 {
			if j.late++; j.late < lateResync {
				return
			}
			j.reset(ssrc)
		} else {
			j.late = 0
		}
	case len(j.frames) > 0:
		if d := int32(ts - j.newest); d > maxJump || d < -maxJump {
			j.reset(ssrc)
		}
	}
	if _, dup := j.frames[ts]; dup {
		return
	}
	if len(j.frames) == 0 && !j.playing {
		j.firstArrival = now
		j.newest = ts
	}
	j.frames[ts] = Frame{Type: f.Type, Good: f.Good, Data: append([]byte(nil), f.Data...)}
	if int32(ts-j.newest) > 0 {
		j.newest = ts
	}
	if j.playing && int32(j.newest-j.playout) >= int32(j.max*FrameTicks) {
		j.playout = j.newest - uint32(j.target*FrameTicks)
		for key := range j.frames {
			if int32(key-j.playout) < 0 {
				delete(j.frames, key)
			}
		}
	}
}

// lowest is the earliest buffered timestamp.
func (j *Jitter) lowest() uint32 {
	low := j.newest
	for ts := range j.frames {
		if int32(ts-low) < 0 {
			low = ts
		}
	}
	return low
}

// Next is the frame to play now: false while filling; then every call gives the
// frame due, or NoData when it is missing.
func (j *Jitter) Next(now time.Time) (Frame, bool) {
	if !j.playing {
		if len(j.frames) == 0 {
			return Frame{}, false
		}
		low := j.lowest()
		filled := now.Sub(j.firstArrival) >= time.Duration(j.target)*20*time.Millisecond ||
			int(j.newest-low)+FrameTicks >= j.target*FrameTicks
		if !filled {
			return Frame{}, false
		}
		j.playing = true
		j.playout = low
	}
	f, ok := j.frames[j.playout]
	if ok {
		delete(j.frames, j.playout)
	} else {
		f = NoData()
	}
	j.playout += FrameTicks
	return f, true
}
