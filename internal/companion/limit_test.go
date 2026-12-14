//go:build companion

package companion

import (
	"net"
	"testing"
	"time"

	"github.com/Alex4386/scr01tray/internal/companionclient"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func testLimiter() (*Limiter, *clock) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	l := NewLimiter()
	l.now = c.now
	return l, c
}

func tcp(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000} }

// onWiFi stands in for wifiPeer in these tests: private IPv4 is the Wi‑Fi.
func onWiFi(addr net.Addr) bool {
	ip := addrIP(addr).To4()
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback())
}

func begin(l *Limiter, addr net.Addr) (string, bool, error) {
	lan := onWiFi(addr)
	key, err := l.Begin(addr, lan)
	return key, lan, err
}

func fail(t *testing.T, l *Limiter, addr net.Addr) error {
	t.Helper()
	key, lan, err := begin(l, addr)
	if err != nil {
		return err
	}
	l.End(key, lan, OutcomeFailed)
	return nil
}

func retryAfter(err error) time.Duration {
	kind, after := companionclient.Classify(err)
	if kind != pb.ErrorKind_ERROR_KIND_SIGN_IN_LIMITED {
		return -1
	}
	return after
}

func TestFiveFreeTriesThenDoublingWaits(t *testing.T) {
	l, c := testLimiter()
	addr := tcp("192.168.1.20")
	for i := 0; i < freeTries; i++ {
		if err := fail(t, l, addr); err != nil {
			t.Fatalf("try %d held back: %v", i, err)
		}
	}
	for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		_, _, err := begin(l, addr)
		if got := retryAfter(err); got != want {
			t.Fatalf("want a wait of %v, got %v (%v)", want, got, err)
		}
		c.t = c.t.Add(want)
		if err := fail(t, l, addr); err != nil {
			t.Fatalf("after waiting %v: %v", want, err)
		}
	}
}

func TestSuccessClearsTheSource(t *testing.T) {
	l, _ := testLimiter()
	addr := tcp("192.168.1.20")
	for i := 0; i < freeTries-1; i++ {
		_ = fail(t, l, addr)
	}
	key, lan, err := begin(l, addr)
	if err != nil {
		t.Fatal(err)
	}
	l.End(key, lan, OutcomeOK)
	for i := 0; i < freeTries; i++ {
		if err := fail(t, l, addr); err != nil {
			t.Fatalf("count not cleared: %v", err)
		}
	}
}

func TestSourceForgottenAfterAnHour(t *testing.T) {
	l, c := testLimiter()
	addr := tcp("192.168.1.20")
	for i := 0; i < freeTries; i++ {
		_ = fail(t, l, addr)
	}
	c.t = c.t.Add(forgetAfter + time.Second)
	for i := 0; i < freeTries; i++ {
		if err := fail(t, l, addr); err != nil {
			t.Fatalf("not forgotten: %v", err)
		}
	}
}

func TestOtherSourcesStillGetIn(t *testing.T) {
	l, _ := testLimiter()
	for i := 0; i < freeTries; i++ {
		_ = fail(t, l, tcp("192.168.1.20"))
	}
	if _, _, err := begin(l, tcp("192.168.1.20")); err == nil {
		t.Fatal("source not held back")
	}
	if _, _, err := begin(l, tcp("192.168.1.21")); err != nil {
		t.Fatalf("another address held back: %v", err)
	}
}

func TestSourceKeys(t *testing.T) {
	for _, test := range []struct{ addr, key string }{
		{"192.168.1.20", "192.168.1.20"},
		{"::ffff:192.168.1.20", "192.168.1.20"},
		{"127.0.0.1", "127.0.0.1"},
		{"100.101.102.103", "100.101.102.103"},
		{"2001:db8:1:2:aaaa::1", "2001:db8:1:2::/64"},
		{"2001:db8:1:2:bbbb::9", "2001:db8:1:2::/64"},
		{"fe80::1", "fe80::/64"},
	} {
		if key := sourceKey(tcp(test.addr)); key != test.key {
			t.Errorf("%s: got %s", test.addr, key)
		}
	}
	if key := sourceKey(nil); key != "unknown" {
		t.Errorf("nil: %s", key)
	}
}

func TestWiFiPeer(t *testing.T) {
	lan := []net.IP{net.ParseIP("192.168.86.1"), net.ParseIP("192.168.42.129"), net.ParseIP("192.168.1.1")}
	zoned := func(ip, zone string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Zone: zone, Port: 40000} }
	for _, test := range []struct {
		name          string
		local, remote net.Addr
		want          bool
	}{
		{"Wi‑Fi client", tcp("192.168.86.1"), tcp("192.168.86.23"), true},
		{"Wi‑Fi client at 1.1", tcp("192.168.1.1"), tcp("192.168.86.23"), true},
		{"v4-mapped on the dual-stack listener", tcp("::ffff:192.168.86.1"), tcp("::ffff:192.168.86.23"), true},
		{"USB", tcp("192.168.42.129"), tcp("192.168.42.10"), true},
		{"the device itself", tcp("127.0.0.1"), tcp("127.0.0.1"), true},
		{"WireGuard 10/8 at the tunnel's address", tcp("10.6.0.2"), tcp("10.6.0.5"), false},
		{"VPN client sent to a LAN address", tcp("192.168.86.1"), tcp("10.147.17.4"), false},
		{"carrier CGNAT", tcp("10.120.4.9"), tcp("10.120.0.1"), false},
		{"Tailscale", tcp("100.80.1.2"), tcp("100.64.0.7"), false},
		{"public IPv4", tcp("192.168.86.1"), tcp("203.0.113.9"), false},
		{"global IPv6", tcp("2001:db8::1"), tcp("2001:db8::2"), false},
		{"link-local on the Wi‑Fi", zoned("fe80::1", "swlan0"), zoned("fe80::2", "swlan0"), true},
		{"link-local on the modem", zoned("fe80::1", "ccmni1"), zoned("fe80::2", "ccmni1"), false},
		{"no address", nil, tcp("192.168.86.23"), false},
	} {
		if got := wifiPeerAt(test.local, test.remote, lan); got != test.want {
			t.Errorf("%s: got %v", test.name, got)
		}
	}
}

func TestLANCeilingHoldsLANNotRemote(t *testing.T) {
	l, c := testLimiter()
	for i := 0; i < lanCeiling; i++ {
		// Many hotspot addresses, none past its own free tries.
		ip := net.IPv4(192, 168, 86, byte(i+10)).String()
		if err := fail(t, l, tcp(ip)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := begin(l, tcp("192.168.86.200")); retryAfter(err) <= 0 {
		t.Fatalf("a new Wi‑Fi source got in: %v", err)
	}
	if _, _, err := begin(l, tcp("198.51.100.7")); err != nil {
		t.Fatalf("a remote source held back by the Wi‑Fi's ceiling: %v", err)
	}
	c.t = c.t.Add(lanWindow)
	if _, _, err := begin(l, tcp("192.168.86.200")); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestOneCheckInFlightPerSource(t *testing.T) {
	l, _ := testLimiter()
	key, lan, err := begin(l, tcp("100.64.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, second := begin(l, tcp("100.64.0.1"))
	if retryAfter(second) != inFlightWait {
		t.Fatalf("second sign-in in flight: %v", second)
	}
	l.End(key, lan, OutcomeNotCounted)
	if _, _, err := begin(l, tcp("100.64.0.1")); err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
}

func TestRemoteCeilingHoldsRemoteNotLAN(t *testing.T) {
	l, c := testLimiter()
	for i := 0; i < remoteCeiling; i++ {
		// Many sources, none past its own free tries.
		ip := net.IPv4(203, 0, 113, byte(i+1)).String()
		if err := fail(t, l, tcp(ip)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := begin(l, tcp("198.51.100.7")); retryAfter(err) <= 0 {
		t.Fatalf("a new remote source got in: %v", err)
	}
	if _, _, err := begin(l, tcp("192.168.1.20")); err != nil {
		t.Fatalf("the Wi‑Fi side held back: %v", err)
	}
	c.t = c.t.Add(remoteWindow)
	if _, _, err := begin(l, tcp("198.51.100.7")); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}
