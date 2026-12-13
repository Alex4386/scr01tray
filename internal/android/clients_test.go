package android

import "testing"

// Made-up addresses, in the shapes AOSP's DhcpLease.toString and `ip neigh` print.
const leasesOutput = `      clientId: 01:aa:bb:cc:dd:ee:01, hwAddr: aa:bb:cc:dd:ee:01, netAddr: 192.168.1.23/24, expTime: 123456, hostname: laptop
      clientId: null, hwAddr: AA:BB:CC:DD:EE:02, netAddr: 192.168.1.42/24, expTime: 123999, hostname: null
--neighbours--
`

func TestClientsFromLeasesAlone(t *testing.T) {
	got := HotspotClients(leasesOutput)
	if got.Neighbours || len(got.Devices) != 2 {
		t.Fatalf("%v", got)
	}
	if d := got.Devices[0]; d.Name != "laptop" || d.Ipv4 != "192.168.1.23" || d.MacAddress != "aa:bb:cc:dd:ee:01" {
		t.Errorf("first %v", d)
	}
	if d := got.Devices[1]; d.Name != "" || d.MacAddress != "aa:bb:cc:dd:ee:02" {
		t.Errorf("second %v", d)
	}
}

func TestNeighboursSayWhoIsThere(t *testing.T) {
	output := leasesOutput + `192.168.1.23 dev wlan0 lladdr aa:bb:cc:dd:ee:01 REACHABLE
192.168.1.42 dev wlan0 lladdr aa:bb:cc:dd:ee:02 FAILED
192.168.42.5 dev rndis0 lladdr aa:bb:cc:dd:ee:03 STALE
10.0.0.1 dev rmnet_data0 lladdr aa:bb:cc:dd:ee:04 REACHABLE
`
	got := HotspotClients(output)
	if !got.Neighbours || len(got.Devices) != 2 {
		t.Fatalf("%v", got)
	}
	if d := got.Devices[0]; d.Name != "laptop" || d.Wired {
		t.Errorf("wifi %v", d)
	}
	if d := got.Devices[1]; d.Ipv4 != "192.168.42.5" || !d.Wired {
		t.Errorf("usb %v", d)
	}
}

func TestNoClients(t *testing.T) {
	if got := HotspotClients("--neighbours--\nCannot send dump request: Permission denied\n"); got.Neighbours || len(got.Devices) != 0 {
		t.Errorf("%v", got)
	}
}
