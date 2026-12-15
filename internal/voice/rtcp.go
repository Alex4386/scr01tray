package voice

import (
	"encoding/binary"
	"time"
)

// RTCP packet types (RFC 3550).
const (
	rtcpSR   = 200
	rtcpRR   = 201
	rtcpSDES = 202
	rtcpBYE  = 203
)

// ntpEpoch is 1900-01-01 in Unix seconds' terms.
const ntpOffset = 2208988800

// SenderReport is a compound RTCP packet: an SR with no report blocks, then an SDES
// with the CNAME (RFC 3550 section 6.1).
func SenderReport(ssrc uint32, now time.Time, rtpTS uint32, packets, octets uint32, cname string) []byte {
	sr := make([]byte, 28)
	sr[0] = 0x80
	sr[1] = rtcpSR
	binary.BigEndian.PutUint16(sr[2:], 6)
	binary.BigEndian.PutUint32(sr[4:], ssrc)
	secs := uint64(now.Unix()) + ntpOffset
	frac := uint64(now.Nanosecond()) << 32 / 1_000_000_000
	binary.BigEndian.PutUint32(sr[8:], uint32(secs))
	binary.BigEndian.PutUint32(sr[12:], uint32(frac))
	binary.BigEndian.PutUint32(sr[16:], rtpTS)
	binary.BigEndian.PutUint32(sr[20:], packets)
	binary.BigEndian.PutUint32(sr[24:], octets)
	return append(sr, sdes(ssrc, cname)...)
}

func sdes(ssrc uint32, cname string) []byte {
	if len(cname) > 255 {
		cname = cname[:255]
	}
	item := append([]byte{1, byte(len(cname))}, cname...)
	item = append(item, 0)
	for len(item)%4 != 0 {
		item = append(item, 0)
	}
	b := make([]byte, 8, 8+len(item))
	b[0] = 0x81
	b[1] = rtcpSDES
	binary.BigEndian.PutUint16(b[2:], uint16((4+len(item))/4))
	binary.BigEndian.PutUint32(b[4:], ssrc)
	return append(b, item...)
}

// RTCPBye says whether a compound RTCP packet holds a BYE; malformed packets are no BYE.
func RTCPBye(b []byte) bool {
	for len(b) >= 4 {
		if b[0]>>6 != 2 {
			return false
		}
		length := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
		if length > len(b) {
			return false
		}
		if b[1] == rtcpBYE {
			return true
		}
		b = b[length:]
	}
	return false
}
