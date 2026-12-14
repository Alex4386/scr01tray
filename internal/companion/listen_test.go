//go:build companion

package companion

import (
	"reflect"
	"strings"
	"testing"
)

func TestFirewallCommands(t *testing.T) {
	local := FirewallCommands([]string{"192.168.1.1:50551", "[fd00::1]:50551"}, false)
	want := []string{
		"iptables -w -C INPUT -p tcp -d 192.168.1.1 --dport 50551 -j ACCEPT 2>/dev/null || iptables -w -I INPUT -p tcp -d 192.168.1.1 --dport 50551 -j ACCEPT",
		"while iptables -w -D INPUT -p tcp --dport 50551 -j ACCEPT 2>/dev/null; do :; done",
		"while ip6tables -w -D INPUT -p tcp --dport 50551 -j ACCEPT 2>/dev/null; do :; done",
	}
	if !reflect.DeepEqual(local, want) {
		t.Fatalf("local:\n%s", strings.Join(local, "\n"))
	}
	remote := FirewallCommands(nil, true)
	want = []string{
		"iptables -w -C INPUT -p tcp --dport 50551 -j ACCEPT 2>/dev/null || iptables -w -I INPUT -p tcp --dport 50551 -j ACCEPT",
		"ip6tables -w -C INPUT -p tcp --dport 50551 -j ACCEPT 2>/dev/null || ip6tables -w -I INPUT -p tcp --dport 50551 -j ACCEPT",
	}
	if !reflect.DeepEqual(remote, want) {
		t.Fatalf("remote:\n%s", strings.Join(remote, "\n"))
	}
}

func TestPageBasesNeverLeaveTheWiFi(t *testing.T) {
	for host, want := range map[string][]string{
		"192.168.1.1":     {"https://127.0.0.1:8443", "https://192.168.1.1:8443", "https://192.168.1.1"},
		"100.101.102.103": {"https://127.0.0.1:8443"},
		"fd7a:115c::1":    {"https://127.0.0.1:8443"},
		"2001:db8::1":     {"https://127.0.0.1:8443"},
		"::ffff:10.0.0.1": {"https://127.0.0.1:8443", "https://10.0.0.1:8443", "https://10.0.0.1"},
	} {
		if got := pageBases(host); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v", host, got)
		}
	}
}

func TestRemoteServerListensEverywhere(t *testing.T) {
	server, err := Start(Config{Source: fakeSource{}, DataDir: t.TempDir(), Remote: true, VerifyPassword: (&fakePage{}).verify})
	if err != nil {
		t.Skipf("can't listen on the wildcard here: %v", err)
	}
	defer server.Stop()
	if !server.Remote() || AddressesChanged(server) {
		t.Fatal("remote server")
	}
	if len(server.Addresses()) != 1 {
		t.Fatalf("addresses: %v", server.Addresses())
	}
	for _, address := range ShownAddresses(server) {
		if strings.HasPrefix(address, "127.") || strings.HasPrefix(address, "[::1]") {
			t.Errorf("loopback shown: %s", address)
		}
	}
}
