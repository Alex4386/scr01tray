package voice

import (
	"bytes"
	"testing"
)

func payload(head []byte, n int) []byte {
	out := append([]byte(nil), head...)
	for i := 0; i < n; i++ {
		out = append(out, byte(i+1))
	}
	return out
}

func TestParseOctetAligned(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []byte
		ft   uint8
		size int
	}{
		{"74-byte packet, mode 8", payload([]byte{0xF0, 0x44}, 60), 8, 60},
		{"46-byte packet, mode 2", payload([]byte{0xF0, 0x14}, 32), 2, 32},
		{"SID", payload([]byte{0xF0, 0x4C}, 5), FTSID, 5},
	} {
		cmr, frames, err := ParseOctetAligned(tc.in)
		if err != nil || cmr != NoRequest || len(frames) != 1 {
			t.Fatalf("%s: %d %v %v", tc.name, cmr, frames, err)
		}
		f := frames[0]
		if f.Type != tc.ft || !f.Good || len(f.Data) != tc.size || f.Data[0] != 1 {
			t.Errorf("%s: %+v", tc.name, f)
		}
		if f.Speech() != (tc.ft <= 8) {
			t.Errorf("%s: speech %v", tc.name, f.Speech())
		}
	}
}

func TestPackAndParseSeveralFrames(t *testing.T) {
	frames := []Frame{
		{Type: 2, Good: true, Data: bytes.Repeat([]byte{2}, 32)},
		{Type: FTSID, Good: true, Data: bytes.Repeat([]byte{9}, 5)},
		NoData(),
	}
	packed := PackOctetAligned(3, frames)
	if len(packed) != 1+3+32+5 || packed[0] != 0x30 || packed[1]&0x80 == 0 || packed[3]&0x80 != 0 {
		t.Fatalf("packed % x", packed[:4])
	}
	cmr, got, err := ParseOctetAligned(append(packed, 0, 0))
	if err != nil || cmr != 3 || len(got) != 3 {
		t.Fatalf("%d %v %v", cmr, got, err)
	}
	for i := range frames {
		if got[i].Type != frames[i].Type || !bytes.Equal(got[i].Data, frames[i].Data) {
			t.Errorf("frame %d: %+v", i, got[i])
		}
	}
}

func TestParseRefusesBadPayloads(t *testing.T) {
	for name, in := range map[string][]byte{
		"reserved type": {0xF0, 0x54, 1, 2, 3},
		"short frame":   payload([]byte{0xF0, 0x44}, 59),
		"no toc":        {0xF0},
		"toc runs out":  {0xF0, 0xC4},
	} {
		if _, _, err := ParseOctetAligned(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStorageRoundTrip(t *testing.T) {
	f := Frame{Type: 8, Good: true, Data: bytes.Repeat([]byte{7}, 60)}
	storage := f.Storage()
	if storage[0] != 0x44 || len(storage) != 61 {
		t.Fatalf("% x", storage[:1])
	}
	frames, err := ParseStorage(append(storage, Frame{Type: 2, Good: true, Data: make([]byte, 32)}.Storage()...))
	if err != nil || len(frames) != 2 || frames[0].Type != 8 || frames[1].Type != 2 || !bytes.Equal(frames[0].Data, f.Data) {
		t.Fatalf("%v %v", frames, err)
	}
	if _, err := ParseStorage(storage[:30]); err == nil {
		t.Error("short storage accepted")
	}
}

func TestNoDataPayload(t *testing.T) {
	if got := PackOctetAligned(NoRequest, []Frame{NoData()}); !bytes.Equal(got, []byte{0xF0, 0x7C}) {
		t.Errorf("% x", got)
	}
}

func TestDescribe(t *testing.T) {
	if got := Describe(8); got != "AMR-WB 23.85 kbit/s" {
		t.Error(got)
	}
	if got := Describe(0); got != "AMR-WB 6.60 kbit/s" {
		t.Error(got)
	}
	if got := Describe(FTSID); got != "AMR-WB" {
		t.Error(got)
	}
}
