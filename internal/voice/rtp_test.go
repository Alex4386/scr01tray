package voice

import (
	"bytes"
	"testing"
)

func TestRTPRoundTrip(t *testing.T) {
	p := Packet{PayloadType: 100, Marker: true, Seq: 65535, Timestamp: 0xFFFFFF00, SSRC: 0xDEADBEEF, Payload: []byte{0xF0, 0x7C}}
	got, err := Parse(p.Marshal())
	if err != nil || got.PayloadType != 100 || !got.Marker || got.Seq != 65535 || got.Timestamp != p.Timestamp ||
		got.SSRC != p.SSRC || !bytes.Equal(got.Payload, p.Payload) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestRTPSkipsCSRCExtensionAndPadding(t *testing.T) {
	b := []byte{0x80 | 0x20 | 0x10 | 2, 100, 0, 1, 0, 0, 1, 0, 0, 0, 0, 7}
	b = append(b, 1, 1, 1, 1, 2, 2, 2, 2) // two CSRCs
	b = append(b, 0xBE, 0xDE, 0, 1, 9, 9, 9, 9)
	b = append(b, 0xF0, 0x7C)
	b = append(b, 0, 0, 3) // three bytes of padding
	got, err := Parse(b)
	if err != nil || !bytes.Equal(got.Payload, []byte{0xF0, 0x7C}) || got.SSRC != 7 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Parse(b[:14]); err == nil {
		t.Error("cut extension accepted")
	}
	if _, err := Parse([]byte{0x40, 100, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Error("version 1 accepted")
	}
}

func TestIsRTCP(t *testing.T) {
	if !IsRTCP([]byte{0x80, 0xC8, 0, 6}) {
		t.Error("SR not RTCP")
	}
	if IsRTCP(Packet{PayloadType: 100}.Marshal()) || IsRTCP(Packet{PayloadType: 100, Marker: true}.Marshal()) {
		t.Error("PT 100 is RTCP")
	}
}

func TestSender(t *testing.T) {
	s := NewSender(100)
	first, _ := Parse(s.Next([]byte{1}))
	second, _ := Parse(s.Next([]byte{2}))
	third, _ := Parse(s.Next([]byte{3}))
	if !first.Marker || second.Marker || third.Marker {
		t.Error("marker not only on the first")
	}
	if second.Seq != first.Seq+1 || third.Seq != first.Seq+2 {
		t.Errorf("seq %d %d %d", first.Seq, second.Seq, third.Seq)
	}
	if second.Timestamp != first.Timestamp+320 || third.Timestamp != first.Timestamp+640 {
		t.Errorf("ts %d %d %d", first.Timestamp, second.Timestamp, third.Timestamp)
	}
	if first.SSRC != s.SSRC() || first.PayloadType != 100 {
		t.Errorf("%+v", first)
	}
}
