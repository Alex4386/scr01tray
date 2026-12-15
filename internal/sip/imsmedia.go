package sip

import (
	"strconv"
	"strings"
)

// IMSMediaCommand (root) prints the SDP lines Samsung's IMS logged for the latest
// call: only m=audio, rtpmap, fmtp and ptime lines, and SIP status codes. Request lines
// (their Request-URI holds the number), c= and o= lines are never output. The file
// is not known to exist on every build; nothing printed is fine.
const IMSMediaCommand = `f=/data/log/imscr/imscr.log.0; [ -r "$f" ] && tail -c 262144 "$f" 2>/dev/null | ` +
	`grep -aoE 'm=audio [0-9]+ [A-Z/]+( [0-9]+)*|a=rtpmap:[0-9]+ [A-Za-z0-9./-]+|a=fmtp:[0-9]+ [a-z0-9=;,. -]{0,120}|a=ptime:[0-9]+|SIP/2\.0 [0-9]{3}' | tail -n 60`

// ParseIMSMedia reads IMSMediaCommand's output: the last m=audio section's first
// codec. Known is false when nothing usable was found; every field then keeps its
// safe default (AMR-WB, no mode-set, no telephone-event).
func ParseIMSMedia(output string) IMSMedia {
	ims := IMSMedia{Codec: CodecAMRWB}
	lines := strings.Split(output, "\n")
	last := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "m=audio ") {
			last = i
		}
	}
	if last < 0 {
		return ims
	}
	fields := strings.Fields(strings.TrimSpace(lines[last]))
	if len(fields) < 4 {
		return ims
	}
	first := fields[3]
	rtpmap := map[string]string{}
	fmtp := map[string]string{}
	for _, line := range lines[last+1:] {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") {
			break
		}
		if rest, ok := strings.CutPrefix(line, "a=rtpmap:"); ok {
			pt, name, _ := strings.Cut(rest, " ")
			rtpmap[pt] = name
		}
		if rest, ok := strings.CutPrefix(line, "a=fmtp:"); ok {
			pt, params, _ := strings.Cut(rest, " ")
			fmtp[pt] = params
		}
	}
	name := strings.ToUpper(rtpmap[first])
	switch {
	case strings.HasPrefix(name, "AMR-WB/"):
		ims.Codec, ims.Known = CodecAMRWB, true
		p := ParseAMRParams(fmtp[first], 1)
		ims.OctetAlign, ims.ModeSet = p.OctetAlign, p.ModeSet
	case strings.HasPrefix(name, "EVS/"):
		ims.Codec, ims.Known = CodecEVS, true
	default:
		return ims
	}
	for pt, name := range rtpmap {
		if rest, ok := strings.CutPrefix(strings.ToLower(name), "telephone-event/"); ok {
			if n, err := strconv.Atoi(pt); err == nil && strings.Contains(" "+strings.Join(fields[3:], " ")+" ", " "+pt+" ") {
				ims.TelephoneEventPT = n
				ims.TelephoneEventClock, _ = strconv.Atoi(rest)
			}
		}
	}
	return ims
}
