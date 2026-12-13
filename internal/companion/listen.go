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

// lanAddresses are the SCR01's own addresses on its Wi‑Fi and USB side: private IPv4
// on an interface that is not the modem. The companion never listens on the mobile
// network, where the SCR01 may have a public address.
func lanAddresses() []string {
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
	// Android 11 refuses an app net.Interfaces' netlink request: ask with an ioctl.
	if len(byName) == 0 {
		byName, _ = ifconfAddresses()
	}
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

// The modem's interfaces on Qualcomm (rmnet), MediaTek (ccmni) and the rest.
func modemInterface(name string) bool {
	for _, prefix := range []string{"rmnet", "ccmni", "r_rmnet", "v4-rmnet", "dummy", "ip6tnl", "tun"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// AddressesChanged reports whether the Wi‑Fi side's addresses are no longer the ones
// a server listens on, e.g. after the hotspot restarted.
func AddressesChanged(server *Server) bool {
	if len(server.config.Addresses) > 0 {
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
