package voice

import (
	"encoding/binary"
	"errors"
	"math"
)

// DTMF events (RFC 4733 section 3.2): 0-9, * (10), # (11), A-D (12-15).
const dtmfDigits = "0123456789*#ABCD"

// DigitEvent is a digit's event number; false for anything else.
func DigitEvent(digit byte) (uint8, bool) {
	for i := 0; i < len(dtmfDigits); i++ {
		if dtmfDigits[i] == digit || (digit >= 'a' && digit <= 'd' && dtmfDigits[i] == digit-32) {
			return uint8(i), true
		}
	}
	return 0, false
}

// EventDigit is an event's digit.
func EventDigit(event uint8) byte {
	if int(event) < len(dtmfDigits) {
		return dtmfDigits[event]
	}
	return 0
}

// TelephoneEvent is one RFC 4733 payload.
type TelephoneEvent struct {
	Event    uint8
	End      bool
	Volume   uint8
	Duration uint16
}

var errEvent = errors.New("rfc4733: short payload")

// ParseTelephoneEvent reads the first event of a payload.
func ParseTelephoneEvent(p []byte) (TelephoneEvent, error) {
	if len(p) < 4 {
		return TelephoneEvent{}, errEvent
	}
	return TelephoneEvent{Event: p[0], End: p[1]&0x80 != 0, Volume: p[1] & 0x3f,
		Duration: binary.BigEndian.Uint16(p[2:])}, nil
}

// Marshal is the 4-byte payload.
func (e TelephoneEvent) Marshal() []byte {
	b := []byte{e.Event, e.Volume & 0x3f, 0, 0}
	if e.End {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:], e.Duration)
	return b
}

// EventTracker turns RFC 4733 packets (resent many times) into digit starts and ends.
type EventTracker struct {
	started bool
	ts      uint32
	ended   bool
	event   uint8
}

// Observe takes one event packet with its RTP timestamp. It reports a new digit
// (start) and that its end was first seen with its length in clock ticks.
func (t *EventTracker) Observe(ts uint32, e TelephoneEvent) (start, end bool, ticks uint16) {
	if !t.started || ts != t.ts {
		t.started, t.ts, t.ended, t.event = true, ts, false, e.Event
		start = true
	}
	if e.End && !t.ended {
		t.ended = true
		end, ticks = true, e.Duration
	}
	return start, end, ticks
}

// dtmfFreqs are the Q.23 row and column frequencies of each event.
var dtmfRows = [4]float64{697, 770, 852, 941}
var dtmfCols = [4]float64{1209, 1336, 1477, 1633}

func dtmfPair(event uint8) (float64, float64) {
	// Keypad layout: 1 2 3 A / 4 5 6 B / 7 8 9 C / * 0 # D.
	pos := map[byte][2]int{
		'1': {0, 0}, '2': {0, 1}, '3': {0, 2}, 'A': {0, 3},
		'4': {1, 0}, '5': {1, 1}, '6': {1, 2}, 'B': {1, 3},
		'7': {2, 0}, '8': {2, 1}, '9': {2, 2}, 'C': {2, 3},
		'*': {3, 0}, '0': {3, 1}, '#': {3, 2}, 'D': {3, 3},
	}[EventDigit(event)]
	return dtmfRows[pos[0]], dtmfCols[pos[1]]
}

// ToneGenerator makes a digit's in-band tone at 16 kHz, continuous across frames.
type ToneGenerator struct {
	low, high float64
	n         int
}

// NewToneGenerator is for one event.
func NewToneGenerator(event uint8) *ToneGenerator {
	low, high := dtmfPair(event)
	return &ToneGenerator{low: low, high: high}
}

// Frame is the next 20 ms (320 samples) of the tone, each component about -9 dBm0.
func (g *ToneGenerator) Frame() []int16 {
	out := make([]int16, FrameSamples)
	for i := range out {
		t := float64(g.n) / SampleRate
		v := 5500*math.Sin(2*math.Pi*g.low*t) + 5500*math.Sin(2*math.Pi*g.high*t)
		out[i] = int16(v)
		g.n++
	}
	return out
}
