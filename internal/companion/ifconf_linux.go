//go:build companion && linux

package companion

import (
	"bytes"
	"encoding/binary"
	"net"
	"syscall"
	"unsafe"
)

// ifconfAddresses lists the IPv4 addresses of the interfaces that are up, by name,
// with SIOCGIFCONF. Android 11 refuses apps the netlink request net.Interfaces makes
// (RTM_GETLINK); this ioctl, which Android's own Java networking falls back to, works.
func ifconfAddresses() (map[string][]net.IP, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)

	// struct ifreq: a 16-byte name, then a 24-byte union holding a sockaddr_in.
	const ifreqSize = 40
	buffer := make([]byte, ifreqSize*64)
	request := struct {
		length int32
		_      int32
		buffer unsafe.Pointer
	}{length: int32(len(buffer)), buffer: unsafe.Pointer(&buffer[0])}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCGIFCONF, uintptr(unsafe.Pointer(&request))); errno != 0 {
		return nil, errno
	}

	addresses := map[string][]net.IP{}
	for offset := 0; offset+ifreqSize <= int(request.length); offset += ifreqSize {
		entry := buffer[offset : offset+ifreqSize]
		name := string(bytes.TrimRight(entry[:16], "\x00"))
		if binary.LittleEndian.Uint16(entry[16:18]) != syscall.AF_INET {
			continue
		}
		ip := net.IPv4(entry[20], entry[21], entry[22], entry[23])
		addresses[name] = append(addresses[name], ip)
	}
	return addresses, nil
}
