package sip

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SDP limits for what comes from the network.
const (
	maxSDPLines = 256
	maxMedia    = 8
	maxFormats  = 32
)

var (
	// ErrNoCodec: no codec in common (488 with Warning 305).
	ErrNoCodec = errors.New("sdp: no codec in common")
	// ErrNoAudio: no usable audio stream (488), e.g. SRTP only.
	ErrNoAudio = errors.New("sdp: no plain RTP audio stream")
)

// SDP is a session description, only what offer/answer needs.
type SDP struct {
	Origin string
	Conn   string
	Media  []Media
}

// Media is one m= section.
type Media struct {
	Type    string
	Port    int
	Proto   string
	Formats []string
	Conn    string
	Attrs   []Attr
}

// Attr is one a= line.
type Attr struct{ Key, Value string }

// Attr is the first value of an attribute; ok false when absent.
func (m Media) Attr(key string) (string, bool) {
	for _, a := range m.Attrs {
		if a.Key == key {
			return a.Value, true
		}
	}
	return "", false
}

// ParseSDP reads a session description.
func ParseSDP(body []byte) (*SDP, error) {
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	if len(lines) > maxSDPLines {
		return nil, ErrMalformed
	}
	s := &SDP{}
	var current *Media
	for _, line := range lines {
		line = strings.TrimRight(line, "\r ")
		if line == "" {
			continue
		}
		if len(line) < 2 || line[1] != '=' {
			return nil, ErrMalformed
		}
		kind, value := line[0], line[2:]
		switch kind {
		case 'o':
			s.Origin = value
		case 'c':
			addr, err := connAddress(value)
			if err != nil {
				return nil, err
			}
			if current != nil {
				current.Conn = addr
			} else {
				s.Conn = addr
			}
		case 'm':
			if len(s.Media) >= maxMedia {
				return nil, ErrMalformed
			}
			fields := strings.Fields(value)
			if len(fields) < 3 || len(fields) > 3+maxFormats {
				return nil, ErrMalformed
			}
			portText, _, _ := strings.Cut(fields[1], "/")
			port, err := strconv.Atoi(portText)
			if err != nil || port < 0 || port > 65535 {
				return nil, ErrMalformed
			}
			s.Media = append(s.Media, Media{Type: fields[0], Port: port, Proto: fields[2], Formats: fields[3:]})
			current = &s.Media[len(s.Media)-1]
		case 'a':
			if current == nil {
				continue
			}
			key, v, _ := strings.Cut(value, ":")
			current.Attrs = append(current.Attrs, Attr{Key: key, Value: v})
		}
	}
	if len(s.Media) == 0 {
		return nil, ErrMalformed
	}
	return s, nil
}

func connAddress(value string) (string, error) {
	fields := strings.Fields(value)
	if len(fields) != 3 || fields[0] != "IN" || (fields[1] != "IP4" && fields[1] != "IP6") {
		return "", ErrMalformed
	}
	addr, _, _ := strings.Cut(fields[2], "/")
	return addr, nil
}

// Conn is the media's connection address, or the session's.
func (s *SDP) ConnFor(m Media) string {
	if m.Conn != "" {
		return m.Conn
	}
	return s.Conn
}

// format is one payload type as an m= line describes it.
type format struct {
	pt       int
	name     string
	clock    int
	channels int
	fmtp     string
}

func (m Media) formats() []format {
	var out []format
	for _, f := range m.Formats {
		pt, err := strconv.Atoi(f)
		if err != nil || pt < 0 || pt > 127 {
			continue
		}
		fm := format{pt: pt, channels: 1}
		switch pt {
		case 0:
			fm.name, fm.clock = "PCMU", 8000
		case 8:
			fm.name, fm.clock = "PCMA", 8000
		case 9:
			fm.name, fm.clock = "G722", 8000
		case 13:
			fm.name, fm.clock = "CN", 8000
		}
		for _, a := range m.Attrs {
			ptText, rest, _ := strings.Cut(a.Value, " ")
			if ptText != f {
				continue
			}
			switch a.Key {
			case "rtpmap":
				parts := strings.Split(strings.TrimSpace(rest), "/")
				fm.name = parts[0]
				if len(parts) > 1 {
					fm.clock, _ = strconv.Atoi(parts[1])
				}
				if len(parts) > 2 {
					fm.channels, _ = strconv.Atoi(parts[2])
				}
			case "fmtp":
				fm.fmtp = strings.TrimSpace(rest)
			}
		}
		out = append(out, fm)
	}
	return out
}

func codecOf(f format) Codec {
	switch strings.ToUpper(f.name) {
	case "AMR-WB":
		if f.clock == 16000 {
			return CodecAMRWB
		}
	case "EVS":
		if f.clock == 16000 {
			return CodecEVS
		}
	case "OPUS":
		if f.clock == 48000 && f.channels == 2 {
			return CodecOpus
		}
	case "G722":
		if f.clock == 8000 {
			return CodecG722
		}
	case "PCMA":
		if f.clock == 8000 {
			return CodecPCMA
		}
	case "PCMU":
		if f.clock == 8000 {
			return CodecPCMU
		}
	}
	return CodecUnknown
}

// IMSMedia is what is known of the VoLTE call's media (imsmedia.go).
type IMSMedia struct {
	Codec      Codec
	OctetAlign bool
	ModeSet    []int
	// TelephoneEventPT is 0 when unknown.
	TelephoneEventPT    int
	TelephoneEventClock int
	Known               bool
}

// Local is our side of the media.
type Local struct {
	// Addr is the address the peer reached us at: c= and o=.
	Addr string
	// Port is our RTP port (RTCP on Port+1 unless rtcp-mux).
	Port  int
	Order []Codec
	// Opus is offered and accepted only when the app has its MediaCodecs.
	Opus      bool
	SessionID uint64
	Version   uint64
}

// Choice is the negotiated media.
type Choice struct {
	Codec      Codec
	PT         int
	Clock      int
	OctetAlign bool
	// ModeSet is the peer's AMR-WB mode-set (empty: all).
	ModeSet []int
	// EventPT and EventClock: telephone-event, 0 when none.
	EventPT    int
	EventClock int
	// CNPT is 13 with comfort noise, -1 without.
	CNPT int
	// Alternates are the other codecs an answer to our offer kept: the peer may
	// send any of them.
	Alternates []Choice
	RemoteAddr string
	RemotePort int
	// SendOnly/RecvOnly are from our side: the peer holds when we only receive.
	Direction string
	RTCPMux   bool
}

// Describe says what the choice is for the status line.
func (c Choice) Describe(passthrough bool) string {
	s := c.Codec.String()
	if c.Codec == CodecAMRWB {
		if c.OctetAlign {
			s += " octet-aligned"
		}
	}
	if passthrough {
		return s + ", passed through"
	}
	return s + ", transcoded"
}

func (l Local) offers(c Codec, ims IMSMedia) bool {
	switch c {
	case CodecEVS:
		return ims.Codec == CodecEVS
	case CodecOpus:
		return l.Opus
	}
	return true
}

// Offer is our SDP offer, for an incoming VoLTE call rung to SIP.
func Offer(l Local, ims IMSMedia) []byte {
	var fmts []string
	var attrs []string
	clocks := map[int]bool{}
	var modeSet []int
	if ims.Known && ims.Codec == CodecAMRWB {
		modeSet = ims.ModeSet
	}
	for _, c := range Order(l.Order) {
		if !l.offers(c, ims) {
			continue
		}
		clocks[rtpClock(c)] = true
		switch c {
		case CodecAMRWB:
			fmts = append(fmts, strconv.Itoa(PTAMRWB), strconv.Itoa(PTAMRWBOctet))
			attrs = append(attrs,
				fmt.Sprintf("rtpmap:%d AMR-WB/16000", PTAMRWB), fmt.Sprintf("fmtp:%d %s", PTAMRWB, AMRFmtp(false, modeSet)),
				fmt.Sprintf("rtpmap:%d AMR-WB/16000", PTAMRWBOctet), fmt.Sprintf("fmtp:%d %s", PTAMRWBOctet, AMRFmtp(true, modeSet)))
		case CodecEVS:
			fmts = append(fmts, strconv.Itoa(PTEVS))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d EVS/16000", PTEVS))
		case CodecOpus:
			fmts = append(fmts, strconv.Itoa(PTOpus))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d opus/48000/2", PTOpus), fmt.Sprintf("fmtp:%d %s", PTOpus, OpusFmtp))
		case CodecG722:
			fmts = append(fmts, strconv.Itoa(PTG722))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d G722/8000", PTG722))
		case CodecPCMA:
			fmts = append(fmts, strconv.Itoa(PTPCMA))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d PCMA/8000", PTPCMA))
		case CodecPCMU:
			fmts = append(fmts, strconv.Itoa(PTPCMU))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d PCMU/8000", PTPCMU))
		}
	}
	for _, clock := range []int{16000, 8000, 48000} {
		if clocks[clock] {
			pt := eventPT(clock)
			fmts = append(fmts, strconv.Itoa(pt))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d telephone-event/%d", pt, clock), fmt.Sprintf("fmtp:%d 0-15", pt))
		}
	}
	if clocks[8000] {
		fmts = append(fmts, strconv.Itoa(PTCN))
		attrs = append(attrs, fmt.Sprintf("rtpmap:%d CN/8000", PTCN))
	}
	attrs = append(attrs, "ptime:20", "maxptime:40", "rtcp-mux", "sendrecv")
	return marshal(l, "RTP/AVP", fmts, attrs)
}

func marshal(l Local, proto string, fmts []string, attrs []string) []byte {
	return []byte(sessionHead(l) + mediaSection(l.Port, proto, fmts, attrs))
}

func sessionHead(l Local) string {
	family := "IP4"
	if strings.Contains(l.Addr, ":") {
		family = "IP6"
	}
	var b strings.Builder
	b.WriteString("v=0\r\n")
	fmt.Fprintf(&b, "o=- %d %d IN %s %s\r\n", l.SessionID, l.Version, family, l.Addr)
	b.WriteString("s=-\r\n")
	fmt.Fprintf(&b, "c=IN %s %s\r\n", family, l.Addr)
	b.WriteString("t=0 0\r\n")
	return b.String()
}

func mediaSection(port int, proto string, fmts []string, attrs []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "m=audio %d %s %s\r\n", port, proto, strings.Join(fmts, " "))
	for _, a := range attrs {
		b.WriteString("a=" + a + "\r\n")
	}
	return b.String()
}

// audio finds the first audio m= line we can use; its index.
func (s *SDP) audio() (int, error) {
	for i, m := range s.Media {
		if m.Type != "audio" || m.Port == 0 {
			continue
		}
		if m.Proto == "RTP/AVP" || m.Proto == "RTP/AVPF" {
			return i, nil
		}
	}
	return -1, ErrNoAudio
}

// Answer answers a peer's offer: the first codec of our order that the peer offers,
// and only that one (plus its telephone-event, and CN at 8 kHz).
func Answer(offer []byte, l Local, ims IMSMedia) ([]byte, Choice, error) {
	s, err := ParseSDP(offer)
	if err != nil {
		return nil, Choice{}, err
	}
	index, err := s.audio()
	if err != nil {
		return nil, Choice{}, err
	}
	m := s.Media[index]
	formats := m.formats()
	var choice *Choice
	var chosen format
	for _, c := range Order(l.Order) {
		if !l.offers(c, ims) {
			continue
		}
		for _, f := range formats {
			if codecOf(f) != c {
				continue
			}
			ch := Choice{Codec: c, PT: f.pt, Clock: rtpClock(c), CNPT: -1}
			if c == CodecAMRWB {
				p := ParseAMRParams(f.fmtp, f.channels)
				if p.Unsupported {
					continue
				}
				ch.OctetAlign, ch.ModeSet = p.OctetAlign, p.ModeSet
			}
			choice, chosen = &ch, f
			break
		}
		if choice != nil {
			break
		}
	}
	if choice == nil {
		return nil, Choice{}, ErrNoCodec
	}
	fmts := []string{strconv.Itoa(chosen.pt)}
	name := map[Codec]string{CodecAMRWB: "AMR-WB/16000", CodecEVS: "EVS/16000", CodecOpus: "opus/48000/2",
		CodecG722: "G722/8000", CodecPCMA: "PCMA/8000", CodecPCMU: "PCMU/8000"}[choice.Codec]
	attrs := []string{fmt.Sprintf("rtpmap:%d %s", chosen.pt, name)}
	switch choice.Codec {
	case CodecAMRWB:
		attrs = append(attrs, fmt.Sprintf("fmtp:%d %s", chosen.pt, AMRFmtp(choice.OctetAlign, choice.ModeSet)))
	case CodecOpus:
		attrs = append(attrs, fmt.Sprintf("fmtp:%d %s", chosen.pt, OpusFmtp))
	case CodecEVS:
		if chosen.fmtp != "" {
			attrs = append(attrs, fmt.Sprintf("fmtp:%d %s", chosen.pt, chosen.fmtp))
		}
	}
	for _, f := range formats {
		if strings.EqualFold(f.name, "telephone-event") && f.clock == choice.Clock && choice.EventPT == 0 {
			choice.EventPT, choice.EventClock = f.pt, f.clock
			fmts = append(fmts, strconv.Itoa(f.pt))
			attrs = append(attrs, fmt.Sprintf("rtpmap:%d telephone-event/%d", f.pt, f.clock), fmt.Sprintf("fmtp:%d 0-15", f.pt))
		}
	}
	if choice.Clock == 8000 {
		for _, f := range formats {
			if strings.EqualFold(f.name, "CN") && f.clock == 8000 {
				choice.CNPT = f.pt
				fmts = append(fmts, strconv.Itoa(f.pt))
				attrs = append(attrs, fmt.Sprintf("rtpmap:%d CN/8000", f.pt))
				break
			}
		}
	}
	choice.RemoteAddr, choice.RemotePort = s.ConnFor(m), m.Port
	choice.Direction = mirror(direction(m))
	_, choice.RTCPMux = m.Attr("rtcp-mux")
	attrs = append(attrs, "ptime:20")
	if choice.RTCPMux {
		attrs = append(attrs, "rtcp-mux")
	}
	attrs = append(attrs, choice.Direction)
	// Every m= line is answered, in the offer's order; the ones we don't take with port 0.
	var b strings.Builder
	b.WriteString(sessionHead(l))
	for i, other := range s.Media {
		if i == index {
			b.WriteString(mediaSection(l.Port, m.Proto, fmts, attrs))
			continue
		}
		formats := strings.Join(other.Formats, " ")
		if formats == "" {
			formats = "0"
		}
		fmt.Fprintf(&b, "m=%s 0 %s %s\r\n", other.Type, other.Proto, formats)
	}
	return []byte(b.String()), *choice, nil
}

func direction(m Media) string {
	for _, a := range m.Attrs {
		switch a.Key {
		case "sendrecv", "sendonly", "recvonly", "inactive":
			return a.Key
		}
	}
	return "sendrecv"
}

func mirror(d string) string {
	switch d {
	case "sendonly":
		return "recvonly"
	case "recvonly":
		return "sendonly"
	}
	return d
}

// ReadAnswer reads a peer's answer to our offer: the first codec it kept is what we
// send; the others it kept stay in Alternates.
func ReadAnswer(answer []byte, l Local, ims IMSMedia) (Choice, error) {
	s, err := ParseSDP(answer)
	if err != nil {
		return Choice{}, err
	}
	index, err := s.audio()
	if err != nil {
		return Choice{}, err
	}
	m := s.Media[index]
	var picked []Choice
	eventPTs := map[int]int{}
	cn := -1
	for _, f := range m.formats() {
		if strings.EqualFold(f.name, "telephone-event") {
			eventPTs[f.clock] = f.pt
			continue
		}
		if strings.EqualFold(f.name, "CN") && f.clock == 8000 {
			cn = f.pt
			continue
		}
		c := codecOf(f)
		if c == CodecUnknown || !l.offers(c, ims) {
			continue
		}
		ch := Choice{Codec: c, PT: f.pt, Clock: rtpClock(c), CNPT: -1}
		if c == CodecAMRWB {
			p := ParseAMRParams(f.fmtp, f.channels)
			if p.Unsupported {
				continue
			}
			ch.OctetAlign, ch.ModeSet = p.OctetAlign, p.ModeSet
			// Our offer's PTs tell the two formats apart when fmtp was dropped.
			if f.pt == PTAMRWBOctet && f.fmtp == "" {
				ch.OctetAlign = true
			}
		}
		picked = append(picked, ch)
	}
	if len(picked) == 0 {
		return Choice{}, ErrNoCodec
	}
	for i := range picked {
		if pt, ok := eventPTs[picked[i].Clock]; ok {
			picked[i].EventPT, picked[i].EventClock = pt, picked[i].Clock
		}
		if picked[i].Clock == 8000 {
			picked[i].CNPT = cn
		}
	}
	choice := picked[0]
	choice.Alternates = picked[1:]
	choice.RemoteAddr, choice.RemotePort = s.ConnFor(m), m.Port
	choice.Direction = mirror(direction(m))
	_, choice.RTCPMux = m.Attr("rtcp-mux")
	return choice, nil
}

// HoldState reads a re-INVITE's offer direction: whether the peer stopped receiving.
func HoldState(offer []byte) (hold bool, err error) {
	s, err := ParseSDP(offer)
	if err != nil {
		return false, err
	}
	index, err := s.audio()
	if err != nil {
		return false, err
	}
	m := s.Media[index]
	d := direction(m)
	conn := s.ConnFor(m)
	return d == "sendonly" || d == "inactive" || conn == "0.0.0.0", nil
}
