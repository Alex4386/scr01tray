package voice

import "testing"

func TestModeFollowsStableDownlink(t *testing.T) {
	m := NewModeChooser()
	if m.Wanted() != 2 {
		t.Fatalf("starts at %d", m.Wanted())
	}
	for i := 0; i < 100; i++ {
		m.Observe(NoRequest, 2)
	}
	for i := 0; i < stableFrames-1; i++ {
		m.Observe(NoRequest, 8)
		if i%5 == 0 {
			m.Observe(NoRequest, FTSID) // SID neither counts nor breaks the run
		}
	}
	if m.Wanted() != 2 {
		t.Fatalf("moved after %d frames", stableFrames-1)
	}
	m.Observe(NoRequest, 8)
	if m.Wanted() != 8 {
		t.Fatalf("still %d", m.Wanted())
	}
}

func TestModeSIDDoesNotCount(t *testing.T) {
	m := NewModeChooser()
	for i := 0; i < 200; i++ {
		m.Observe(NoRequest, FTSID)
		m.Observe(NoRequest, FTNoData)
	}
	if m.Wanted() != 2 {
		t.Fatalf("moved to %d", m.Wanted())
	}
}

func TestModeCMROverrides(t *testing.T) {
	m := NewModeChooser()
	m.Observe(1, 8)
	if m.Wanted() != 1 {
		t.Fatalf("%d", m.Wanted())
	}
	for i := 0; i < 100; i++ {
		m.Observe(NoRequest, 8)
	}
	if m.Wanted() != 1 {
		t.Fatalf("request lost: %d", m.Wanted())
	}
}
