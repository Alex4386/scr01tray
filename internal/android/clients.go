package android

import (
	"regexp"
	"sort"
	"strings"

	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// ClientsCommand lists the hotspot's clients: the DHCP server's leases (dumpsys needs
// DUMP) and the neighbour table (ip neigh: as root, or the shell user over ADB; an app
// is refused, which leaves the leases).
const ClientsCommand = "dumpsys network_stack 2>/dev/null | grep -E 'hwAddr'; echo '" + neighMark + "'; ip neigh show 2>/dev/null"

const neighMark = "--neighbours--"

var (
	leaseMAC      = regexp.MustCompile(`hwAddr[:=]\s*([0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5})`)
	leaseIP       = regexp.MustCompile(`netAddr[:=]\s*(\d{1,3}(?:\.\d{1,3}){3})`)
	leaseHostname = regexp.MustCompile(`hostname[:=]\s*([^,}\s]+)`)
	neighLine     = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3}){3})\s+dev\s+(\S+)\s+lladdr\s+([0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5})\s+(\S+)`)
)

// HotspotClients reads ClientsCommand's output. With a neighbour table, the clients are
// the ones in it now (names from the leases); without, the leases.
func HotspotClients(output string) *pb.HotspotClients {
	leases, neigh, _ := strings.Cut(output, neighMark)

	byMAC := map[string]*pb.ConnectedDevice{}
	var order []string
	for _, line := range strings.Split(leases, "\n") {
		mac := leaseMAC.FindStringSubmatch(line)
		if mac == nil {
			continue
		}
		key := strings.ToLower(mac[1])
		device := byMAC[key]
		if device == nil {
			device = &pb.ConnectedDevice{MacAddress: key, Type: "Wi-Fi"}
			byMAC[key] = device
			order = append(order, key)
		}
		if ip := leaseIP.FindStringSubmatch(line); ip != nil {
			device.Ipv4 = ip[1]
		}
		if name := leaseHostname.FindStringSubmatch(line); name != nil && name[1] != "null" {
			device.Name = name[1]
		}
	}

	result := &pb.HotspotClients{}
	seen := map[string]bool{}
	for _, line := range strings.Split(neigh, "\n") {
		m := neighLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		result.Neighbours = true
		switch strings.ToUpper(m[4]) {
		case "FAILED", "INCOMPLETE", "NOARP":
			continue
		}
		iface, mac := m[2], strings.ToLower(m[3])
		if !downstream(iface) || seen[mac] {
			continue
		}
		seen[mac] = true
		device := &pb.ConnectedDevice{MacAddress: mac, Ipv4: m[1], Type: "Wi-Fi"}
		if lease := byMAC[mac]; lease != nil {
			device.Name = lease.Name
		}
		if wiredInterface(iface) {
			device.Type = "Ethernet"
		}
		device.Wired = model.IsWired(device.Type)
		result.Devices = append(result.Devices, device)
	}
	if !result.Neighbours {
		for _, key := range order {
			result.Devices = append(result.Devices, byMAC[key])
		}
	}
	sort.SliceStable(result.Devices, func(i, j int) bool { return result.Devices[i].Ipv4 < result.Devices[j].Ipv4 })
	return result
}

// downstream: the hotspot's side (Wi‑Fi, USB, Ethernet), not the mobile network's.
func downstream(iface string) bool {
	for _, prefix := range []string{"wlan", "swlan", "ap", "softap", "rndis", "usb", "ncm", "eth", "bt-pan"} {
		if strings.HasPrefix(iface, prefix) {
			return true
		}
	}
	return false
}

func wiredInterface(iface string) bool {
	for _, prefix := range []string{"rndis", "usb", "ncm", "eth"} {
		if strings.HasPrefix(iface, prefix) {
			return true
		}
	}
	return false
}
