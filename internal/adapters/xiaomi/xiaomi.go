// Package xiaomi implements the phase 2 Xiaomi router adapter.
//
// Behaviour, in the order it happens:
//
//  1. If no credential is configured, the adapter makes ZERO HTTP requests. It
//     reports that the management API needs a credential Lanory does not have,
//     and returns an empty result set with a nil error. It never tries a default
//     or common password, never tries an anonymous login, and never retries with
//     a different username. Tests assert the request counter stays at zero.
//
//  2. If a credential is configured, the adapter probes a small set of known
//     management endpoints, one request each, and inspects the *shape* of the
//     response to decide which capabilities the device actually offers. Two
//     routers of the same vendor do not expose the same API, so nothing is
//     assumed: a missing endpoint simply removes a capability.
//
//  3. When no endpoint answers, the adapter returns empty results and reports
//     the fallback path (OpenWrt FDB + DHCP + ARP/NDP). This is not an error:
//     most Xiaomi routers either run stock firmware with no public API or run
//     OpenWrt where the passive collectors are strictly better.
//
// Security rules (from the product spec, non negotiable):
//
//   - The credential is held in memory only, is never logged and never sent
//     anywhere except the configured target address.
//   - Lanory never attempts to bypass authentication or exploit the device. The
//     adapter only calls endpoints that a documented management API exposes and
//     stops at the first 401/403.
//   - Plain HTTP is refused when a secret is configured and the target is not
//     loopback, because that would put the secret on the wire in clear text.
package xiaomi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

// Name is the stable adapter name.
const Name = "xiaomi"

// Manufacturer is the vendor this adapter targets.
const Manufacturer = "Xiaomi"

// maxBodyBytes caps how much of a response the adapter reads. A router has
// little memory and no response needs to be larger than this.
const maxBodyBytes = 1 << 20 // 1 MiB

// Endpoints are the management paths probed, in order. They are the documented
// paths of the Xiaomi / MiWiFi web API; a device that does not expose them
// simply yields no capability.
//
// The adapter never refers to these as "the Xiaomi API": they are the paths this
// adapter knows how to read, tried one at a time, and a 404 is a normal answer.
var Endpoints = []struct {
	// Path is the request path.
	Path string
	// Capability is what a successful, well shaped response proves.
	Capability adapters.Capability
}{
	{"/cgi-bin/luci/api/xqsystem/status", adapters.CapOperatingMode},
	{"/cgi-bin/luci/api/xqnetwork/wan_info", adapters.CapUplink},
	{"/cgi-bin/luci/api/xqnetwork/wifi_detail_all", adapters.CapSSID},
	{"/cgi-bin/luci/api/xqnetwork/wifi_connect_devices", adapters.CapWirelessClients},
	{"/cgi-bin/luci/api/misystem/devicelist", adapters.CapConnectionType},
	{"/cgi-bin/luci/api/misystem/sys_info", adapters.CapModel},
}

// Adapter is the Xiaomi router adapter.
type Adapter struct {
	cfg    adapters.Config
	client *http.Client
	dialer func(ctx context.Context, network, addr string) (net.Conn, error)

	probeMu  sync.Mutex
	mu       sync.Mutex
	status   adapters.Status
	requests int
}

// New builds a Xiaomi adapter.
func New(cfg adapters.Config) (adapters.Adapter, error) {
	cfg, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if cfg.Vendor == "" {
		cfg.Vendor = Name
	}
	if cfg.Port == 0 {
		cfg.Port = 80
	}
	a := &Adapter{
		cfg:    cfg,
		dialer: (&net.Dialer{Timeout: cfg.Timeout}).DialContext,
	}
	a.client = &http.Client{
		Timeout: cfg.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext:            func(ctx context.Context, network, addr string) (net.Conn, error) { return a.dialer(ctx, network, addr) },
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 16384,
			ResponseHeaderTimeout:  cfg.Timeout,
			TLSHandshakeTimeout:    cfg.Timeout,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
	a.status = adapters.Status{
		AdapterID:     cfg.ID,
		Vendor:        cfg.Vendor,
		Claimed:       a.Capabilities(),
		OperatingMode: cfg.OperatingMode,
		Reason:        "not probed yet",
	}
	return a, nil
}

// Name implements adapters.Adapter.
func (a *Adapter) Name() string { return Name }

// Manufacturer implements adapters.Adapter.
func (a *Adapter) Manufacturer() string { return Manufacturer }

// Capabilities implements adapters.Adapter.
//
// This is the set the adapter can offer *when the device answers with the
// expected shape*. Probe reports what was actually detected; callers must use
// Status().Detected, never Capabilities(), to decide what is available.
func (a *Adapter) Capabilities() []adapters.Capability {
	return []adapters.Capability{
		adapters.CapWirelessClients,
		adapters.CapWiredClients,
		adapters.CapSSID,
		adapters.CapBand,
		adapters.CapSignal,
		adapters.CapConnectionType,
		adapters.CapOnlineStatus,
		adapters.CapModel,
		adapters.CapFirmware,
		adapters.CapOperatingMode,
		adapters.CapUplink,
	}
}

// Fallback implements adapters.Adapter.
func (a *Adapter) Fallback() string { return adapters.FallbackPassive }

// Status implements adapters.Adapter.
func (a *Adapter) Status() adapters.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.status
	s.Requests = a.requests
	return s
}

// Probe implements adapters.Adapter.
//
// The zero-credential path returns before any network access happens. That is
// the single most important property of this method: an unconfigured adapter
// must not touch the device at all.
func (a *Adapter) Probe(ctx context.Context) ([]discovery.Result, error) {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	start := time.Now()
	a.mu.Lock()
	a.requests = 0
	a.mu.Unlock()
	stopped := 0

	status := adapters.Status{
		AdapterID:     a.cfg.ID,
		Vendor:        a.cfg.Vendor,
		Claimed:       a.Capabilities(),
		OperatingMode: a.cfg.OperatingMode,
		CheckedAt:     start.UTC(),
	}

	// --- hard stop 1: no credential -------------------------------------
	//
	// There is no anonymous attempt and no default password attempt. If the user
	// has not configured credentials, Lanory cannot read the management API, and
	// it says so instead of guessing.
	if !a.cfg.Credential.Configured() {
		status.Reachable = false
		status.Authenticated = false
		status.Reason = "no credentials configured; not attempting authentication " +
			"(Lanory never tries default passwords). Falling back to " + adapters.FallbackPassive
		a.finish(status, start, nil)
		return nil, nil
	}

	// --- hard stop 2: secret would go over the wire in clear text --------
	host := a.cfg.TargetHost()
	if host == "" {
		err := errors.New("xiaomi adapter: empty management address")
		status.Error = err.Error()
		a.finish(status, start, err)
		return nil, err
	}
	if a.cfg.Port != 443 && !a.cfg.AllowInsecure && !isLoopback(host) {
		status.Reason = fmt.Sprintf(
			"refusing to send credentials over plain HTTP to %s:%d; set allow_insecure or use port 443",
			host, a.cfg.Port)
		a.finish(status, start, nil)
		return nil, nil
	}

	scheme := "http"
	if a.cfg.Port == 443 {
		scheme = "https"
	}

	var (
		detected    = adapters.CapabilitySet{}
		collected   []discovery.Result
		reachable   bool
		authorised  bool
		stopAtFirst = false
	)

	for _, ep := range Endpoints {
		if stopAtFirst || ctx.Err() != nil {
			break
		}
		url := fmt.Sprintf("%s://%s%s", scheme, net.JoinHostPort(host, fmt.Sprint(a.cfg.Port)), ep.Path)
		body, code, err := a.get(ctx, url)
		if err != nil {
			break
		}
		reachable = true
		switch code {
		case http.StatusOK:
			// A 200 with a shaped body proves the capability. A 200 with an HTML
			// login page does not.
			caps, rows, doc := parseResponse(a.cfg, ep.Path, ep.Capability, body)
			if len(caps) > 0 {
				authorised = true
				for _, c := range caps {
					if !detected.Has(c) {
						detected = append(detected, c)
					}
				}
				if caps.Has(adapters.CapOperatingMode) {
					status.OperatingMode = adapters.OperatingMode(stringField(doc, "mode"))
				}
				if caps.Has(adapters.CapModel) {
					status.Model = stringField(doc, "model", "hardware")
				}
				if caps.Has(adapters.CapFirmware) {
					status.Firmware = stringField(doc, "romversion", "firmware")
				}
				collected = append(collected, rows...)
			}
		case http.StatusUnauthorized, http.StatusForbidden:
			// The credential was rejected. Stop: retrying with another password
			// is credential guessing and is forbidden.
			stopped = code
			status.Rejected = true
			authorised = false
			detected = nil
			collected = nil
			status.Model, status.Firmware = "", ""
			status.OperatingMode = a.cfg.OperatingMode
			stopAtFirst = true
		default:
			// 404, 500, a redirect to a captive portal: this endpoint is not
			// available on this device. Move on to the next one.
		}
	}

	durationMS := int(time.Since(start).Milliseconds())
	status.DurationMS = durationMS
	status.Reachable = reachable
	status.Authenticated = authorised
	status.Detected = detected

	switch {
	case !reachable:
		status.Reason = "management API did not answer, falling back to " + adapters.FallbackPassive
	case stopped != 0:
		status.Reason = fmt.Sprintf("management API rejected the configured credential (HTTP %d); "+
			"Lanory did not retry. Falling back to %s", stopped, adapters.FallbackPassive)
	case len(detected) == 0:
		status.Reason = "management API answered but exposed none of the endpoints this adapter " +
			"understands; falling back to " + adapters.FallbackPassive
	default:
		status.Reason = "detected " + strings.Join(detected.Strings(), ", ")
	}

	a.finish(status, start, nil)
	return collected, nil
}

// get performs one authenticated GET and returns the body and status code.
func (a *Adapter) get(ctx context.Context, url string) ([]byte, int, error) {
	a.mu.Lock()
	a.requests++
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Lanory/0.1 (+https://github.com/lanory/lanory)")
	req.Header.Set("Accept", "application/json")

	c := a.cfg.Credential
	switch c.Kind() {
	case adapters.CredentialBasic:
		req.SetBasicAuth(c.Username(), c.Secret())
	case adapters.CredentialToken:
		req.Header.Set("Authorization", "Bearer "+c.Secret())
	default:
		// A session credential is carried as a bearer token too; obtaining a
		// session cookie requires a login POST, which this adapter deliberately
		// does not perform without an explicit, user visible flow.
		req.Header.Set("Authorization", "Bearer "+c.Secret())
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if len(body) > maxBodyBytes {
		return nil, resp.StatusCode, errors.New("response too large")
	}
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// parseResponse accepts only explicit, typed facts. A login page, error
// envelope or malformed list cannot grant any capability.
func parseResponse(cfg adapters.Config, path string, want adapters.Capability, body []byte) (adapters.CapabilitySet, []discovery.Result, map[string]any) {
	var doc map[string]any
	if cfg.Credential.Reflected(string(body)) || json.Unmarshal(body, &doc) != nil || doc["error"] != nil || (doc["code"] != nil && doc["code"] != float64(0)) {
		return nil, nil, nil
	}
	var caps adapters.CapabilitySet
	switch want {
	case adapters.CapOperatingMode:
		switch adapters.OperatingMode(stringField(doc, "mode")) {
		case adapters.ModeRouter, adapters.ModeAP, adapters.ModeBridge, adapters.ModeRepeater:
			caps = append(caps, want)
		}
	case adapters.CapUplink:
		if stringField(doc, "ifname", "link") != "" {
			caps = append(caps, want)
		}
	case adapters.CapSSID:
		if stringField(doc, "ssid") != "" {
			caps = append(caps, want)
		}
	case adapters.CapModel:
		if stringField(doc, "model", "hardware") != "" {
			caps = append(caps, want)
		}
		if stringField(doc, "romversion", "firmware") != "" {
			caps = append(caps, adapters.CapFirmware)
		}
	case adapters.CapWirelessClients, adapters.CapConnectionType:
		for _, key := range []string{"list", "devices", "clients"} {
			items, ok := doc[key].([]any)
			if !ok {
				continue
			}
			if len(items) == 0 {
				return adapters.CapabilitySet{adapters.CapClients}, nil, doc
			}
			rows := clientResults(cfg, path, items)
			return adapters.ClientCapabilities(rows), rows, doc
		}
	}
	return caps, nil, doc
}

// clientResults turns well-shaped client observations into discovery results.
func clientResults(cfg adapters.Config, path string, items []any) []discovery.Result {
	now := time.Now().UTC()
	var out []discovery.Result
	for _, item := range items {
		c, ok := item.(map[string]any)
		if !ok {
			continue
		}
		mac := adapters.ClientMAC(stringField(c, "mac", "macaddr", "hwaddr"))
		if mac == "" {
			continue
		}
		wireless, known := boolFieldOK(c, "wireless")
		if !known {
			switch strings.ToLower(stringField(c, "connection", "type")) {
			case "wireless", "wifi":
				wireless, known = true, true
			case "wired", "ethernet":
				known = true
			}
		}
		attrs := map[string]string{"adapter": Name, "adapter_id": cfg.ID, "endpoint": path, "mac": mac}
		if known && !wireless {
			attrs["connection"] = "wired"
		}
		if wireless {
			attrs["connection"] = "wireless"
			if ssid := stringField(c, "ssid", "essid"); ssid != "" {
				attrs["ssid"] = ssid
			}
			if band := stringField(c, "band", "frequency"); band != "" {
				attrs["band"] = band
			}
			if v, ok := intField(c, "signal", "rssi", "signal_strength"); ok && v < 0 && v >= -127 {
				attrs["signal_dbm"] = fmt.Sprint(v)
			}
		}
		if ip, err := netip.ParseAddr(stringField(c, "ip", "ipaddr", "address")); err == nil && ip.Zone() == "" && !ip.IsMulticast() && !ip.IsUnspecified() {
			attrs["ip"] = ip.String()
		}
		if host := stringField(c, "name", "hostname", "devname"); host != "" {
			attrs["hostname"] = host
		}
		if online, ok := boolFieldOK(c, "online"); ok {
			attrs["online"] = fmt.Sprint(online)
		}

		res := discovery.Result{
			Kind:       discovery.ResultGeneric,
			Source:     model.SourceXiaomi,
			ObservedAt: now,
			Attributes: attrs,
			Link: &discovery.LinkObservation{
				RemoteMAC:  mac,
				LocalIP:    cfg.Address,
				LinkType:   model.EdgeTypeWirelessAssoc,
				Confidence: discovery.ConfidenceLLDP,
				Extra:      attrs,
			},
		}
		if !wireless {
			// A wired client observed by the vendor API is still only a port
			// observation; it does not prove which port.
			res.Link.LinkType = model.EdgeTypeLogicalNetwork
			res.Link.Confidence = discovery.ConfidenceDHCP
		}
		out = append(out, res)
	}
	return out
}

// finish stores the status and records the final duration.
func (a *Adapter) finish(s adapters.Status, start time.Time, err error) {
	if s.CheckedAt.IsZero() {
		s.CheckedAt = start.UTC()
	}
	s.DurationMS = int(time.Since(start).Milliseconds())
	if err != nil {
		s.Error = err.Error()
	}
	a.mu.Lock()
	s.Requests = a.requests
	a.status = s
	a.mu.Unlock()
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && len(s) <= 128 && !strings.ContainsAny(s, "\r\n\x00") {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func boolFieldOK(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch t := v.(type) {
			case bool:
				return t, true
			case float64:
				if t == 0 || t == 1 {
					return t == 1, true
				}
			case string:
				switch strings.ToLower(t) {
				case "1", "true", "online":
					return true, true
				case "0", "false", "offline":
					return false, true
				}
			}
		}
	}
	return false, false
}

func intField(m map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch t := v.(type) {
			case float64:
				if math.Trunc(t) == t {
					return int(t), true
				}
			case int:
				return t, true
			}
		}
	}
	return 0, false
}

// isLoopback reports whether host is a loopback address.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.IsLoopback()
}
