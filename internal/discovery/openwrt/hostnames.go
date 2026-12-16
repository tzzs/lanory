package openwrt

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/parsers"
	"github.com/lanory/lanory/internal/model"
)

// WithStaticHostnames reads a sanitized UCI host dump instead of calling ubus.
func (c *Collector) WithStaticHostnames(path string) *Collector {
	c.hostnamesPath = path
	return c
}

// Read only the local DHCP host sections. A name can remain in UCI after a
// lease expires. Never interpret the reservation's configured IP as observed.
func (c *Collector) staticHostnames(ctx context.Context, at time.Time) []discovery.Result {
	if c.hostnamesPath == "" && (c.uciPath != "" || c.ipLinkPath != "" || c.ubusDevicePath != "" || c.ubusInterfacePath != "") {
		return nil // fixture runs must not consult the host's UCI database
	}
	data, _ := c.readInput(ctx, c.hostnamesPath, cmdUBUS, "call", "uci", "get", `{"config":"dhcp","type":"host"}`)
	return parseStaticHostnames(data, at)
}

func parseStaticHostnames(data []byte, at time.Time) []discovery.Result {
	var dump struct {
		Values map[string]struct {
			Name string
			MAC  json.RawMessage
		}
	}
	if json.Unmarshal(data, &dump) != nil {
		return nil
	}
	names := map[string]string{}
	for _, host := range dump.Values {
		name := strings.TrimSpace(host.Name)
		if name == "" || name == "*" || len(name) > 253 || strings.IndexFunc(name, unicode.IsControl) != -1 {
			continue
		}
		var addresses []string
		if json.Unmarshal(host.MAC, &addresses) != nil {
			var address string
			if json.Unmarshal(host.MAC, &address) != nil {
				continue
			}
			addresses = strings.Fields(address)
		}
		for _, addr := range addresses {
			if mac := parsers.StationMAC(addr); mac != "" {
				if prev, ok := names[mac]; ok && prev != name {
					names[mac] = "" // conflicting names are ambiguous, even in a different iteration order
				} else {
					names[mac] = name
				}
			}
		}
	}
	var out []discovery.Result
	for mac, name := range names {
		if name == "" {
			continue
		}
		r := discovery.NewResult(discovery.ResultGeneric, model.SourceUCI, at)
		r.Attributes = map[string]string{"kind": "static_hostname", "hostname": name, "mac": mac}
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b discovery.Result) int {
		return strings.Compare(a.Attributes["mac"], b.Attributes["mac"])
	})
	return out
}
