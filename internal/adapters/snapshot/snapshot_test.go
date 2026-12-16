package snapshot

import (
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/adapters"
)

// Rows use the sanitized MAC, IP and name pairs from easepi-r1/dhcp-leases.txt.
func TestReadClientExports(t *testing.T) {
	for _, tc := range []struct {
		vendor, body, mac string
		want              map[string]string
		caps              adapters.CapabilitySet
	}{
		{"tplink", "\ufeffClient Name,Client MAC,Client IP,Connection Type,SSID,Radio Band,RSSI,Connected To,Other\r\niPhone,06-77-88-99-AA-D2,192.0.2.151,Wireless,home,5 GHz,-58,AP-1,ignored\r\n", "06:77:88:99:aa:d2",
			map[string]string{"hostname": "iPhone", "ip": "192.0.2.151", "band": "5 GHz", "signal_dbm": "-58", "ap": "AP-1"}, adapters.CapabilitySet{adapters.CapClients, adapters.CapWirelessClients, adapters.CapSSID, adapters.CapConnectionType, adapters.CapBand, adapters.CapSignal}},
		{"asus", "Name\tMAC Address\tIP Address\tInterface\nclient-desktop\t02:11:22:33:44:b7\t192.0.2.116\tWired", "02:11:22:33:44:b7",
			map[string]string{"hostname": "client-desktop", "connection": "wired"}, adapters.CapabilitySet{adapters.CapClients, adapters.CapWiredClients, adapters.CapConnectionType}},
		{"huawei", "HostName,HostMACAddress,HostIPAddress,InterfaceType\nWatch,0466-7788-99e3,192.0.2.197,WLAN", "04:66:77:88:99:e3",
			map[string]string{"hostname": "Watch", "connection": "wireless"}, adapters.CapabilitySet{adapters.CapClients, adapters.CapWirelessClients, adapters.CapConnectionType}},
		{"huawei", "设备名称,MAC 地址,IP 地址\nWatch,04:66:77:88:99:e3,192.0.2.197", "04:66:77:88:99:e3",
			map[string]string{"hostname": "Watch"}, adapters.CapabilitySet{adapters.CapClients}},
		{"snmp", ".1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: 2\n.1.3.6.1.2.1.17.4.3.1.2.6.119.136.153.170.210 = INTEGER: 0", "02:11:22:33:44:b7",
			map[string]string{"bridge_port": "2"}, adapters.CapabilitySet{adapters.CapClients}},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			a, err := New(adapters.Config{Vendor: tc.vendor, Snapshot: tc.body})
			if err != nil {
				t.Fatal(err)
			}
			rows, err := a.Probe(t.Context())
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows=%v, err=%v", rows, err)
			}
			row := rows[0]
			if row.Link != nil || row.Attributes["mac"] != tc.mac {
				t.Fatalf("unexpected link or address %v", row)
			}
			for k, v := range tc.want {
				if row.Attributes[k] != v {
					t.Errorf("%s got %q, expected %q", k, row.Attributes[k], v)
				}
			}
			st := a.Status()
			if st.Reachable || st.Authenticated || st.Requests != 0 {
				t.Errorf("offline read reported network activity %+v", st)
			}
			for _, c := range adapters.AllCapabilities() {
				if st.Detected.Has(c) != tc.caps.Has(c) {
					t.Errorf("capabilities %v, expected %v", st.Detected, tc.caps)
				}
			}
		})
	}
}

func TestMalformedExportsReturnNoPartialRecords(t *testing.T) {
	for _, tc := range []struct{ vendor, body string }{
		{"tplink", "IP,Name\n192.0.2.116,client-desktop"},
		{"asus", "MAC,MAC Address\n02:11:22:33:44:b7,06:77:88:99:aa:d2"},
		{"huawei", "MAC\n02:11:22:33:44:b7\ninvalid"},
		{"tplink", "MAC,IP\n02:11:22:33:44:b7,invalid"},
		{"tplink", "MAC\n01:11:22:33:44:b7"},
		{"asus", "MAC\n" + strings.Repeat("02:11:22:33:44:b7\n", MaxClients+1)},
		{"snmp", ".1.3.6.1.2.1.17.4.3.1.3.2.17.34.51.68.183 = INTEGER: 2"},
		{"snmp", ".1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.256 = INTEGER: 2"},
		{"snmp", ".1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: -1"},
	} {
		a, err := New(adapters.Config{Vendor: tc.vendor, Snapshot: tc.body})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := a.Probe(t.Context())
		if err == nil || len(rows) > 0 || len(a.Status().Detected) != 0 {
			t.Errorf("malformed %s import accepted", tc.vendor)
		}
	}
	if _, err := New(adapters.Config{Vendor: "tplink", Snapshot: strings.Repeat("a", MaxBytes+1)}); err == nil {
		t.Error("oversized export accepted")
	}
}
