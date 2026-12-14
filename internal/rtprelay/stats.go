package rtprelay

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// statsAt are when, after media on, the helper sends its stats: then every 10 s.
var statsAt = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 5 * time.Second, 10 * time.Second}

// nextStats is the wait after the stats at elapsed.
func nextStats(elapsed time.Duration) time.Duration {
	for _, at := range statsAt {
		if at > elapsed {
			return at - elapsed
		}
	}
	return 10*time.Second - (elapsed-statsAt[len(statsAt)-1])%(10*time.Second)
}

// udpNoPorts reads `Udp: … NoPorts …` from /proc/net/snmp: the header line names
// the columns and the next line has the values. -1 when it is not there.
func udpNoPorts(snmp string) int64 {
	var header []string
	for _, line := range strings.Split(snmp, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "Udp:" {
			continue
		}
		if header == nil {
			header = fields
			continue
		}
		for i, name := range header {
			if name == "NoPorts" && i < len(fields) {
				if n, err := strconv.ParseInt(fields[i], 10, 64); err == nil {
					return n
				}
			}
		}
		return -1
	}
	return -1
}

// udp6NoPorts reads `Udp6NoPorts n` from /proc/net/snmp6; -1 when it is not there.
func udp6NoPorts(snmp6 string) int64 {
	for _, line := range strings.Split(snmp6, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "Udp6NoPorts" {
			if n, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				return n
			}
		}
	}
	return -1
}

// counts formats {key:n …} sorted by key.
func counts[K int | uint16 | string](m map[K]int64, plus bool) string {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		sign := ""
		if plus {
			sign = "+"
		}
		parts = append(parts, fmt.Sprintf("%v:%s%d", k, sign, m[k]))
	}
	return "{" + strings.Join(parts, " ") + "}"
}

// statsLine is one stats frame's text: ports, counts and interface names only.
type statsLine struct {
	elapsed     time.Duration
	bound       int
	ifaces      []string
	rx, tx      map[uint16]int64
	noPorts4    int64
	noPorts6    int64
	interfaceRx map[string]int64
}

func (l statsLine) String() string {
	ifaces := append([]string(nil), l.ifaces...)
	sort.Strings(ifaces)
	return fmt.Sprintf("stats t=%ds bound=%d ifaces=%s rx%s tx%s noports4=+%d noports6=+%d iface_rx%s",
		int(l.elapsed.Round(time.Second)/time.Second), l.bound, strings.Join(ifaces, ","),
		counts(l.rx, false), counts(l.tx, false), l.noPorts4, l.noPorts6, counts(l.interfaceRx, true))
}

// delta is now-base, or 0 when either is unknown.
func delta(now, base int64) int64 {
	if now < 0 || base < 0 {
		return 0
	}
	return now - base
}
