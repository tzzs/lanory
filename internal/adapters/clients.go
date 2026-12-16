package adapters

import (
	"net"
	"strings"

	"github.com/lanory/lanory/internal/discovery"
)

// ClientMAC returns the normalized address of a unicast Ethernet client.
func ClientMAC(value string) string {
	value = strings.TrimSpace(value)
	if len(value) == 14 && value[4] == '-' && value[9] == '-' {
		value = strings.ReplaceAll(value, "-", ".")
	}
	if len(value) == 12 {
		value = value[:4] + "." + value[4:8] + "." + value[8:]
	}
	hw, err := net.ParseMAC(value)
	if err != nil || len(hw) != 6 || hw[0]&1 != 0 || hw.String() == "00:00:00:00:00:00" {
		return ""
	}
	return hw.String()
}

// ClientCapabilities reports only the fields observed in valid client rows.
func ClientCapabilities(rows []discovery.Result) CapabilitySet {
	var caps CapabilitySet
	add := func(c Capability) {
		if !caps.Has(c) {
			caps = append(caps, c)
		}
	}
	for _, row := range rows {
		add(CapClients)
		a := row.Attributes
		switch a["connection"] {
		case "wireless":
			add(CapWirelessClients)
			add(CapConnectionType)
		case "wired":
			add(CapWiredClients)
			add(CapConnectionType)
		}
		if a["ssid"] != "" {
			add(CapSSID)
		}
		if a["band"] != "" {
			add(CapBand)
		}
		if a["signal_dbm"] != "" {
			add(CapSignal)
		}
		if a["online"] != "" {
			add(CapOnlineStatus)
		}
	}
	return caps
}
