package voice

// stableFrames is how many downlink speech frames in a row of one mode make it the
// uplink's: one second.
const stableFrames = 50

// startMode, 12.65 kbit/s, is in every AMR-WB mode-set.
const startMode = 2

// ModeChooser picks the uplink's AMR-WB mode from what the downlink says.
type ModeChooser struct {
	wanted    int
	requested bool
	candidate int
	run       int
}

func NewModeChooser() *ModeChooser { return &ModeChooser{wanted: startMode, candidate: -1} }

// Observe takes one downlink frame's CMR and frame type. An explicit request wins
// at once, and from then on; without one, a speech mode held for a second does.
func (m *ModeChooser) Observe(cmr, ft uint8) {
	if cmr <= 8 {
		m.wanted = int(cmr)
		m.requested = true
	}
	if ft > 8 {
		return
	}
	if int(ft) == m.candidate {
		m.run++
	} else {
		m.candidate, m.run = int(ft), 1
	}
	if !m.requested && m.run >= stableFrames {
		m.wanted = m.candidate
	}
}

// Wanted is the mode to send, 0-8.
func (m *ModeChooser) Wanted() int { return m.wanted }
