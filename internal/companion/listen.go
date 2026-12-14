//go:build companion

package companion

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

// Port is the companion's TCP port.
const Port = 50551

// Where a remote server listens: every interface, IPv6 and IPv4, else IPv4 only.
var (
	remoteAddress  = net.JoinHostPort("::", strconv.Itoa(Port))
	remoteAddress4 = net.JoinHostPort("0.0.0.0", strconv.Itoa(Port))
)

// interfaceAddresses are the up, non-loopback interfaces' addresses, by name.
func interfaceAddresses() map[string][]net.IP {
	byName := map[string][]net.IP{}
	if interfaces, err := net.Interfaces(); err == nil {
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				if ipNet, ok := addr.(*net.IPNet); ok {
					byName[iface.Name] = append(byName[iface.Name], ipNet.IP)
				}
			}
		}
	}
	// Android 11 refuses an app net.Interfaces' netlink request: ask with an ioctl
	// (IPv4 only).
	if len(byName) == 0 {
		byName, _ = ifconfAddresses()
	}
	return byName
}

// ShownAddresses are the addresses for the companion's screen: where it listens, or
// with remote connections every interface's address (the modem and VPNs included).
func ShownAddresses(server *Server) []string {
	if !server.Remote() {
		return server.Addresses()
	}
	_, port, err := net.SplitHostPort(server.Addresses()[0])
	if err != nil {
		port = strconv.Itoa(Port)
	}
	seen := map[string]bool{}
	var addresses []string
	for _, ips := range interfaceAddresses() {
		for _, ip := range ips {
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			address := net.JoinHostPort(ip.String(), port)
			if !seen[address] {
				seen[address] = true
				addresses = append(addresses, address)
			}
		}
	}
	sort.Strings(addresses)
	return addresses
}

// FirewallCommands are the shell commands (root) that let clients through the
// SCR01's firewall to the companion's port, each idempotent. Not remote: an ACCEPT
// per listen address, and any wildcard rule a remote run left is removed. Remote: one
// ACCEPT for the port on every interface, IPv4 and IPv6.
func FirewallCommands(addresses []string, remote bool) []string {
	port := strconv.Itoa(Port)
	wildcard := "INPUT -p tcp --dport " + port + " -j ACCEPT"
	if remote {
		var commands []string
		for _, tool := range []string{"iptables", "ip6tables"} {
			commands = append(commands, tool+" -w -C "+wildcard+" 2>/dev/null || "+tool+" -w -I "+wildcard)
		}
		return commands
	}
	var commands []string
	for _, address := range addresses {
		host, port, err := net.SplitHostPort(address)
		if err != nil || net.ParseIP(host).To4() == nil {
			continue
		}
		rule := "INPUT -p tcp -d " + host + " --dport " + port + " -j ACCEPT"
		commands = append(commands, "iptables -w -C "+rule+" 2>/dev/null || iptables -w -I "+rule)
	}
	for _, tool := range []string{"iptables", "ip6tables"} {
		commands = append(commands, "while "+tool+" -w -D "+wildcard+" 2>/dev/null; do :; done")
	}
	return commands
}

// lanAddresses are the SCR01's own addresses on its Wi‑Fi and USB side: private IPv4
// on an interface that is not the modem. The companion never listens on the mobile
// network, where the SCR01 may have a public address.
func lanAddresses() []string {
	byName := interfaceAddresses()
	var addresses []string
	for name, ips := range byName {
		if modemInterface(name) {
			continue
		}
		for _, ip := range ips {
			if ip := ip.To4(); ip != nil && ip.IsPrivate() {
				addresses = append(addresses, net.JoinHostPort(ip.String(), strconv.Itoa(Port)))
			}
		}
	}
	sort.Strings(addresses)
	return addresses
}

// wifiPeer says whether a connection came from the SCR01's Wi‑Fi or USB side, or from
// the device itself. It goes by where the connection arrived, not only by the
// client's address, so a VPN or carrier path that uses private addresses is remote.
func wifiPeer(local, remote net.Addr) bool {
	var lan []net.IP
	for _, address := range listenAddresses() {
		if host, _, err := net.SplitHostPort(address); err == nil {
			lan = append(lan, net.ParseIP(host))
		}
	}
	return wifiPeerAt(local, remote, lan)
}

// wifiPeerAt is wifiPeer with the LAN addresses given:
//   - loopback to loopback is the device itself;
//   - IPv4: it arrived at one of lan, and the client is in the /24 of one of them
//     (the interfaces' masks are unknown on Android 11: SIOCGIFCONF has none);
//   - IPv6 link-local: the client's zone (its interface) is not the modem or a VPN.
//
// Everything else is remote.
func wifiPeerAt(local, remote net.Addr, lan []net.IP) bool {
	localIP, remoteIP := addrIP(local), addrIP(remote)
	if localIP == nil || remoteIP == nil {
		return false
	}
	if localIP.IsLoopback() && remoteIP.IsLoopback() {
		return true
	}
	if v4 := remoteIP.To4(); v4 != nil {
		at := localIP.To4()
		if at == nil || !v4.IsPrivate() {
			return false
		}
		arrived, inSubnet := false, false
		mask := net.CIDRMask(24, 32)
		for _, ip := range lan {
			if ip = ip.To4(); ip == nil {
				continue
			}
			arrived = arrived || ip.Equal(at)
			inSubnet = inSubnet || ip.Mask(mask).Equal(v4.Mask(mask))
		}
		return arrived && inSubnet
	}
	if tcp, ok := remote.(*net.TCPAddr); ok && remoteIP.IsLinkLocalUnicast() && localIP.IsLinkLocalUnicast() {
		return tcp.Zone != "" && !modemInterface(tcp.Zone)
	}
	return false
}

// scr01Address is the SCR01's own address on its Wi‑Fi, where its web page is and
// where clients look for the companion: listened on as well, whatever the interfaces
// say. Skipped when the device does not have it.
var scr01Address = net.JoinHostPort("192.168.1.1", strconv.Itoa(Port))

// listenAddresses are lanAddresses and scr01Address.
func listenAddresses() []string {
	addresses := lanAddresses()
	for _, address := range addresses {
		if address == scr01Address {
			return addresses
		}
	}
	return append(addresses, scr01Address)
}

// withoutSCR01Address leaves scr01Address out: it is listened on when it can be,
// so whether it is does not say the interfaces changed.
func withoutSCR01Address(addresses []string) []string {
	var rest []string
	for _, address := range addresses {
		if address != scr01Address {
			rest = append(rest, address)
		}
	}
	return rest
}

// modemInterface: the modem's interfaces on Qualcomm (rmnet), MediaTek (ccmni) and
// the rest, and VPNs (tun, WireGuard, ZeroTier, Tailscale, PPP, IPsec). None of them
// is the SCR01's Wi‑Fi or USB side, even with a private address.
func modemInterface(name string) bool {
	for _, prefix := range []string{"rmnet", "ccmni", "r_rmnet", "v4-rmnet", "dummy", "ip6tnl", "tun", "wg", "zt", "tailscale", "ppp", "ipsec"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// AddressesChanged reports whether the Wi‑Fi side's addresses are no longer the ones
// a server listens on, e.g. after the hotspot restarted.
func AddressesChanged(server *Server) bool {
	// The wildcard needs no restart when the hotspot or a VPN comes and goes.
	if len(server.config.Addresses) > 0 || server.Remote() {
		return false
	}
	now := withoutSCR01Address(lanAddresses())
	listening := withoutSCR01Address(server.Addresses())
	if len(now) != len(listening) {
		return true
	}
	seen := map[string]bool{}
	for _, address := range listening {
		seen[address] = true
	}
	for _, address := range now {
		if !seen[address] {
			return true
		}
	}
	return false
}
