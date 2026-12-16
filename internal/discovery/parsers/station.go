package parsers

import (
	"net"
	"strings"
)

// StationMAC normalises a unicast Ethernet address from a station or chassis
// record. Reject malformed input instead of stripping arbitrary characters.
func StationMAC(s string) string {
	mac, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	return mac.String()
}
