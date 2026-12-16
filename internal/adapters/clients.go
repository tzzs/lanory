package adapters

import (
	"net"
	"strconv"
	"strings"

	"github.com/lanory/lanory/internal/discovery"
)

// BridgePortOID identifies the BRIDGE-MIB dot1dTpFdbPort column.
const BridgePortOID = ".1.3.6.1.2.1.17.4.3.1.2"

// BridgeMAC validates the six-octet index of a numeric dot1dTpFdbPort OID.
func BridgeMAC(oid string) string {
	suffix, ok := strings.CutPrefix(oid, BridgePortOID+".")
	if !ok {
		return ""
	}
	octets := strings.Split(suffix, ".")
	if len(octets) != 6 {
		return ""
	}
	hw := make(net.HardwareAddr, 6)
	for i, v := range octets {
		n, err := strconv.ParseUint(v, 10, 8)
		if err != nil {
			return ""
		}
		hw[i] = byte(n)
	}
	return ClientMAC(hw.String())
}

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
