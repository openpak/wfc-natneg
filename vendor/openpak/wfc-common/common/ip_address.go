package common

import (
	"net"
	"strconv"
	"strings"
)

func splitHostPortSafe(ip string) (string, uint16) {
	if ip == "" {
		return "", 0
	}
	if host, portStr, err := net.SplitHostPort(ip); err == nil {
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil {
			return host, 0
		}
		return host, uint16(port)
	}
	return strings.Trim(ip, "[]"), 0
}

func IPFormatToInt(ip string) (int32, uint16) {
	host, port := splitHostPortSafe(ip)
	parsed := net.ParseIP(host)
	if parsed == nil {
		return 0, 0
	}
	v4 := parsed.To4()
	if v4 == nil {
		// Pure IPv6 cannot be represented as an IPv4 int32; return 0 without panicking.
		return 0, port
	}
	intIP := uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3])
	return int32(intIP), port
}

func IPFormatNoPortToInt(ip string) int32 {
	intIP, _ := IPFormatToInt(ip)

	return intIP
}

func IPFormatToString(ip string) (string, string) {
	intIP, intPort := IPFormatToInt(ip)

	return strconv.FormatInt(int64(intIP), 10), strconv.FormatUint(uint64(intPort), 10)
}

func IPFormatToStringLE(ip string) (string, string) {
	intIP, intPort := IPFormatToInt(ip)

	// Convert to little endian and print as big endian int
	intIP = int32((uint32(intIP) >> 24) | ((uint32(intIP) & 0x00FF0000) >> 8) | ((uint32(intIP) & 0x0000FF00) << 8) | ((uint32(intIP) & 0x000000FF) << 24))
	return strconv.FormatInt(int64(intIP), 10), strconv.FormatUint(uint64(intPort), 10)
}

func IPFormatBytes(ip string) []byte {
	host, _ := splitHostPortSafe(ip)
	parsed := net.ParseIP(host)
	if parsed == nil {
		return []byte{0, 0, 0, 0}
	}
	v4 := parsed.To4()
	if v4 == nil {
		return []byte{0, 0, 0, 0}
	}
	return []byte{v4[0], v4[1], v4[2], v4[3]}
}

var (
	reservedIPList = []struct {
		ip   int32
		mask int32
	}{
		{IPFormatNoPortToInt("0.0.0.0"), 8},       // RFC1122 "This host on this network"
		{IPFormatNoPortToInt("10.0.0.0"), 8},      // RFC1918 Private-Use
		{IPFormatNoPortToInt("100.64.0.0"), 10},   // RFC6598 Shared Address Space
		{IPFormatNoPortToInt("127.0.0.0"), 8},     // RFC1122 Loopback
		{IPFormatNoPortToInt("169.254.0.0"), 16},  // RFC3927 Link-Local
		{IPFormatNoPortToInt("172.16.0.0"), 12},   // RFC1918 Private-Use
		{IPFormatNoPortToInt("192.0.0.0"), 24},    // RFC6890 IETF Protocol Assignments
		{IPFormatNoPortToInt("192.0.2.0"), 24},    // RFC5737 Documentation (TEST-NET-1)
		{IPFormatNoPortToInt("192.31.196.0"), 24}, // RFC7535 AS112-v4
		{IPFormatNoPortToInt("192.52.193.0"), 24}, // RFC7450 AMT
		{IPFormatNoPortToInt("192.88.99.0"), 24},  // RFC7526 6to4 Relay Anycast
		{IPFormatNoPortToInt("192.168.0.0"), 16},  // RFC1918 Private-Use
		{IPFormatNoPortToInt("192.175.48.0"), 24}, // RFC7534 Direct Delegation AS112 Service
		{IPFormatNoPortToInt("198.18.0.0"), 15},   // RFC2544 Benchmarking
		{IPFormatNoPortToInt("198.51.100.0"), 24}, // RFC5737 Documentation (TEST-NET-2)
		{IPFormatNoPortToInt("203.0.113.0"), 24},  // RFC5737 Documentation (TEST-NET-3)
		{IPFormatNoPortToInt("224.0.0.0"), 4},     // RFC1112 Multicast
		{IPFormatNoPortToInt("240.0.0.0"), 4},     // RFC1112 Reserved for Future Use + RFC919 Limited Broadcast
	}
)

// TODO: Test this
func IsReservedIP(ip int32) bool {
	for _, reserved := range reservedIPList {
		rMask := 32 - reserved.mask
		if ip>>rMask == reserved.ip>>rMask {
			return true
		}
	}

	return false
}
