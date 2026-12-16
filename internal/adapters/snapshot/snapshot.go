// Package snapshot reads client tables from an upload or an authorized HTTPS export.
package snapshot

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/discovery"
)

// MaxBytes caps a single snapshot, including all unrecognized columns.
const MaxBytes = 256 << 10

// MaxClients bounds memory use on small routers.
const MaxClients = 512

var errSnapshot = errors.New("invalid or oversized client export")

type profile struct {
	name    string
	aliases map[string]string
}

// CSV labels are matched after removing spaces, hyphens and underscores.
// These are import profiles. Firmware-specific names can be mapped to the
// common labels in a spreadsheet before copying the table into Lanory.
var profiles = map[string]profile{
	"tplink": {"TP-Link", map[string]string{
		"clientname": "hostname", "clientmac": "mac", "clientip": "ip", "radioband": "band", "connectedto": "ap", "客户端名称": "hostname",
	}},
	"asus": {"ASUS", map[string]string{
		"clientname": "hostname", "devicename": "hostname", "interface": "connection", "连接界面": "connection",
	}},
	"huawei": {"Huawei", map[string]string{
		"devicename": "hostname", "hostmacaddress": "mac", "hostipaddress": "ip", "interfacetype": "connection", "接入方式": "connection", "终端名称": "hostname",
	}},
	"snmp": {"SNMP", nil},
}

var common = map[string]string{
	"mac": "mac", "macaddress": "mac", "mac地址": "mac",
	"name": "hostname", "hostname": "hostname", "名称": "hostname", "设备名称": "hostname", "主机名": "hostname",
	"ip": "ip", "ipaddress": "ip", "ip地址": "ip",
	"connection": "connection", "connectiontype": "connection", "连接类型": "connection", "连接方式": "connection",
	"ssid": "ssid", "band": "band", "频段": "band", "rssi": "signal_dbm", "rssi(dbm)": "signal_dbm",
}

type adapter struct {
	cfg       adapters.Config
	transport http.RoundTripper
	mu        sync.Mutex
	status    adapters.Status
}

// New constructs a client export reader. It does not perform any I/O.
func New(cfg adapters.Config) (adapters.Adapter, error) {
	if _, ok := profiles[cfg.Vendor]; !ok || len(cfg.Snapshot) > MaxBytes || (cfg.Snapshot != "" && (cfg.Credential.Configured() || cfg.Address != "")) {
		return nil, errSnapshot
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = adapters.DefaultTimeout
	}
	a := &adapter{cfg: cfg, transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384}}
	a.status = adapters.Status{AdapterID: cfg.ID, Vendor: cfg.Vendor, Claimed: a.Capabilities(), OperatingMode: adapters.ModeUnknown}
	return a, nil
}

// Name returns the stable import profile ID.
func (a *adapter) Name() string { return a.cfg.Vendor }

// Manufacturer identifies the source of a client table.
func (a *adapter) Manufacturer() string { return profiles[a.Name()].name }

// Capabilities lists facts this profile can parse.
func (a *adapter) Capabilities() []adapters.Capability {
	if a.Name() == "snmp" {
		return []adapters.Capability{adapters.CapClients}
	}
	return []adapters.Capability{adapters.CapClients, adapters.CapWirelessClients, adapters.CapWiredClients, adapters.CapSSID, adapters.CapBand, adapters.CapSignal, adapters.CapConnectionType}
}

// Status returns the last read status.
func (a *adapter) Status() adapters.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// Fallback describes the passive data path.
func (a *adapter) Fallback() string { return adapters.FallbackPassive }

// Probe reads a single export and validates every row before publishing results.
func (a *adapter) Probe(ctx context.Context) ([]discovery.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = adapters.Status{CheckedAt: time.Now().UTC(), AdapterID: a.cfg.ID, Vendor: a.Name(), Claimed: a.Capabilities(), OperatingMode: adapters.ModeUnknown}
	defer func() { a.status.DurationMS = int(time.Since(a.status.CheckedAt).Milliseconds()) }()
	body := a.cfg.Snapshot
	if body == "" {
		body = a.fetch(ctx)
		if body == "" {
			return nil, nil
		}
	}
	body = strings.Trim(strings.TrimPrefix(body, "\ufeff"), "\r\n")
	var rows []discovery.Result
	var err error
	if a.Name() == "snmp" {
		rows, err = a.bridgePorts(ctx, body)
	} else {
		rows, err = a.clients(ctx, body)
	}
	if err != nil {
		a.status.Error = errSnapshot.Error()
		if a.status.Reachable {
			return nil, nil
		}
		return nil, err
	}
	a.status.Authenticated = a.status.Reachable
	a.status.Detected = adapters.ClientCapabilities(rows)
	return rows, nil
}

func (a *adapter) row(mac string, attrs map[string]string) discovery.Result {
	attrs["adapter"] = a.Name()
	attrs["mac"] = mac
	// Historical exports do not establish a current association or link.
	return discovery.Result{Kind: discovery.ResultGeneric, Source: adapters.ResultSource(a.Name()), ObservedAt: a.status.CheckedAt, Attributes: attrs}
}

func (a *adapter) clients(ctx context.Context, body string) ([]discovery.Result, error) {
	reader := csv.NewReader(strings.NewReader(body))
	if head, _, _ := strings.Cut(body, "\n"); strings.Contains(head, "\t") {
		reader.Comma = '\t'
	}
	header, err := reader.Read()
	if err != nil || len(header) > 128 {
		return nil, errSnapshot
	}
	indices := make(map[string]int)
	simplify := strings.NewReplacer(" ", "", "-", "", "_", "")
	for i, name := range header {
		key := simplify.Replace(strings.ToLower(strings.TrimSpace(name)))
		field := profiles[a.Name()].aliases[key]
		if field == "" {
			field = common[key]
		}
		if field == "" {
			continue
		}
		if _, exists := indices[field]; exists {
			return nil, errSnapshot
		}
		indices[field] = i
	}
	if _, ok := indices["mac"]; !ok {
		return nil, errSnapshot
	}
	var rows []discovery.Result
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(rows) >= MaxClients {
			return nil, errSnapshot
		}
		mac := adapters.ClientMAC(record[indices["mac"]])
		if mac == "" {
			return nil, errSnapshot
		}
		attrs := map[string]string{}
		for field, i := range indices {
			value := strings.TrimSpace(record[i])
			if value == "" || value == "-" || field == "mac" {
				continue
			}
			if len(value) > 128 || strings.ContainsAny(value, "\r\n\x00") {
				return nil, errSnapshot
			}
			switch field {
			case "ip":
				ip, err := netip.ParseAddr(value)
				if err != nil || ip.IsUnspecified() || ip.IsMulticast() || ip.Zone() != "" {
					return nil, errSnapshot
				}
				value = ip.String()
			case "connection":
				switch simplify.Replace(strings.ToLower(value)) {
				case "wireless", "wifi", "wlan", "无线":
					value = "wireless"
				case "wired", "ethernet", "lan", "有线":
					value = "wired"
				case "2.4ghz", "5ghz", "6ghz":
					if _, ok := indices["band"]; !ok {
						attrs["band"] = strings.Clone(value)
					}
					value = "wireless"
				default:
					continue
				}
			case "signal_dbm":
				n, err := strconv.Atoi(value)
				if err != nil || n < -127 || n >= 0 {
					return nil, errSnapshot
				}
			}
			// Avoid keeping CSV backing strings with discarded columns.
			attrs[field] = strings.Clone(value)
		}
		rows = append(rows, a.row(mac, attrs))
	}
	if len(rows) == 0 {
		return nil, errSnapshot
	}
	return rows, nil
}

// Read numeric BRIDGE-MIB dot1dTpFdbPort rows. The six decimal index
// components are the MAC. Zero means no port is known (RFC 4188).
func (a *adapter) bridgePorts(ctx context.Context, body string) ([]discovery.Result, error) {
	var rows []discovery.Result
	for line := range strings.SplitSeq(body, "\n") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		left, right, ok := strings.Cut(line, "=")
		suffix, match := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(left), "."), "1.3.6.1.2.1.17.4.3.1.2.")
		if !ok || !match {
			return nil, errSnapshot
		}
		octets := strings.Split(suffix, ".")
		if len(octets) != 6 {
			return nil, errSnapshot
		}
		hw := make(net.HardwareAddr, 6)
		for i, v := range octets {
			n, err := strconv.ParseUint(v, 10, 8)
			if err != nil {
				return nil, errSnapshot
			}
			hw[i] = byte(n)
		}
		mac := adapters.ClientMAC(hw.String())
		port, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(right), "INTEGER:")), 10, 16)
		if err != nil || mac == "" {
			return nil, errSnapshot
		}
		if port == 0 {
			continue
		}
		if len(rows) >= MaxClients {
			return nil, errSnapshot
		}
		rows = append(rows, a.row(mac, map[string]string{"bridge_port": strconv.Itoa(int(port))}))
	}
	if len(rows) == 0 {
		return nil, errSnapshot
	}
	return rows, nil
}
