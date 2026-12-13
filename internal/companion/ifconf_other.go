//go:build companion && !linux

package companion

import (
	"errors"
	"net"
)

// ifconfAddresses: SIOCGIFCONF is Linux's (and Android's); elsewhere net.Interfaces works.
func ifconfAddresses() (map[string][]net.IP, error) {
	return nil, errors.New("no SIOCGIFCONF here")
}
