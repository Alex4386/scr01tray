package rtprelay

import (
	"testing"
	"time"
)

func TestUDPNoPorts(t *testing.T) {
	snmp := "Ip: Forwarding DefaultTTL\nIp: 1 64\nUdp: InDatagrams NoPorts InErrors OutDatagrams\nUdp: 100 17 0 90\nUdpLite: InDatagrams NoPorts\nUdpLite: 0 0\n"
	if n := udpNoPorts(snmp); n != 17 {
		t.Errorf("v4 %d", n)
	}
	if n := udp6NoPorts("Udp6InDatagrams 5\nUdp6NoPorts                 \t42\n"); n != 42 {
		t.Errorf("v6 %d", n)
	}
	if udpNoPorts("") != -1 || udp6NoPorts("x") != -1 {
		t.Error("missing")
	}
	if delta(20, 17) != 3 || delta(-1, 3) != 0 {
		t.Error("delta")
	}
}

func TestStatsSchedule(t *testing.T) {
	var at []time.Duration
	elapsed := time.Duration(0)
	for i := 0; i < 8; i++ {
		elapsed += nextStats(elapsed)
		at = append(at, elapsed)
	}
	want := []time.Duration{1, 2, 3, 5, 10, 20, 30, 40}
	for i := range want {
		if at[i] != want[i]*time.Second {
			t.Fatalf("%v", at)
		}
	}
}

func TestStatsLine(t *testing.T) {
	line := statsLine{elapsed: 3 * time.Second, bound: 22, ifaces: []string{"ccmni1", "ccmni0"},
		rx: map[uint16]int64{1232: 150, 1230: 2}, tx: map[uint16]int64{1232: 148},
		noPorts4: 0, noPorts6: 12, interfaceRx: map[string]int64{"ccmni1": 160}}
	want := "stats t=3s bound=22 ifaces=ccmni0,ccmni1 rx{1230:2 1232:150} tx{1232:148} noports4=+0 noports6=+12 iface_rx{ccmni1:+160}"
	if got := line.String(); got != want {
		t.Errorf("%q", got)
	}
}
