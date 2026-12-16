//go:build companion

package companion

import (
	"context"
	"encoding/json"
	"log"
	"net/netip"
	"os"
	"strconv"
	"time"
)

// sipRule is one firewall rule: its tool (iptables or ip6tables) and its spec.
type sipRule struct {
	Tool string `json:"tool"`
	Spec string `json:"spec"`
}

// sipFirewallRules are ACCEPT rules for the SIP port (UDP and TCP) and the RTP range,
// each with -d on one bound address: never interface-wide, so the IMS network's SIP
// port is untouched.
func sipFirewallRules(addrs []netip.Addr, port, rtpMin, rtpMax uint16) []sipRule {
	var rules []sipRule
	for _, a := range addrs {
		tool := "iptables"
		if a.Is6() {
			tool = "ip6tables"
		}
		d := " -d " + a.String()
		p := strconv.Itoa(int(port))
		rules = append(rules,
			sipRule{tool, "INPUT -p udp" + d + " --dport " + p + " -j ACCEPT"},
			sipRule{tool, "INPUT -p tcp" + d + " --dport " + p + " -j ACCEPT"},
			sipRule{tool, "INPUT -p udp" + d + " --dport " + strconv.Itoa(int(rtpMin)) + ":" + strconv.Itoa(int(rtpMax)) + " -j ACCEPT"})
	}
	return rules
}

// syncFirewall makes the recorded rules the wanted ones (none when addrs is empty):
// rules are recorded in sip-firewall.json before they are added, and removed on off
// and at start when off. Runs in the background; root only.
func (s *SIP) syncFirewall(addrs []netip.Addr, port, rtpMin, rtpMax uint16) {
	shell := s.cfg.Shell
	path := s.path(sipFirewallFile)
	if shell == nil || path == "" {
		return
	}
	want := sipFirewallRules(addrs, port, rtpMin, rtpMax)
	s.firewallSyncs.Add(1)
	go func() {
		defer s.firewallSyncs.Done()
		s.firewallMu.Lock()
		defer s.firewallMu.Unlock()
		var had []sipRule
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &had)
		}
		wanted := map[sipRule]bool{}
		for _, r := range want {
			wanted[r] = true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// Record the union first: a crash in between still knows every rule.
		union := append([]sipRule(nil), want...)
		for _, r := range had {
			if !wanted[r] {
				union = append(union, r)
			}
		}
		if data, err := json.Marshal(union); err == nil {
			_ = writeFileAtomic(path, data)
		}
		for _, r := range had {
			if !wanted[r] {
				_, _ = shell(ctx, "while "+r.Tool+" -w -D "+r.Spec+" 2>/dev/null; do :; done")
			}
		}
		failed := 0
		for _, r := range want {
			if _, err := shell(ctx, r.Tool+" -w -C "+r.Spec+" 2>/dev/null || "+r.Tool+" -w -I "+r.Spec); err != nil {
				failed++
			}
		}
		if len(want) == 0 {
			_ = os.Remove(path)
		} else if data, err := json.Marshal(want); err == nil {
			_ = writeFileAtomic(path, data)
		}
		if failed > 0 {
			log.Printf("sip: %d firewall rules failed", failed)
		}
	}()
}
