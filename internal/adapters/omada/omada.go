// Package omada reads one site's client list through the Omada Open API.
package omada

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/discovery"
)

// Name identifies the controller API separately from the TP-Link CSV importer.
const Name = "omada"

const (
	pageSize = 100
	maxBytes = 1 << 20
)

type adapter struct {
	cfg       adapters.Config
	transport http.RoundTripper
	mu        sync.Mutex
	status    adapters.Status
}

// New accepts a single private IP previously authorized by the API's SSRF guard.
func New(cfg adapters.Config) (adapters.Adapter, error) {
	cfg, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if cfg.Vendor != Name || cfg.AllowInsecure || (cfg.Port != 0 && cfg.Port != 443) || cfg.Snapshot != "" {
		return nil, errors.New("omada: invalid controller configuration")
	}
	// A registry entry lacking a credential is inert, even without site IDs.
	if cfg.Credential.Configured() {
		addr, err := netip.ParseAddr(cfg.Address)
		if err != nil || !addr.IsPrivate() || addr.Is4In6() || addr.Zone() != "" ||
			!adapters.ValidOmadaIDs(cfg.ControllerID, cfg.SiteID) {
			return nil, errors.New("omada: invalid controller or site configuration")
		}
		cfg.Address = addr.String()
	}
	cfg.Timeout = min(cfg.Timeout, adapters.DefaultTimeout)
	a := &adapter{cfg: cfg, transport: &http.Transport{
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}}
	a.status = a.initialStatus()
	return a, nil
}

// Name implements adapters.Adapter.
func (a *adapter) Name() string { return Name }

// Manufacturer identifies the controller vendor.
func (a *adapter) Manufacturer() string { return "TP-Link" }

// Capabilities lists possible observations. Status reports the actual subset.
func (a *adapter) Capabilities() []adapters.Capability {
	return []adapters.Capability{
		adapters.CapClients, adapters.CapWirelessClients, adapters.CapWiredClients,
		adapters.CapConnectionType, adapters.CapSSID, adapters.CapBand,
		adapters.CapSignal, adapters.CapOnlineStatus,
	}
}

// Fallback describes the independent passive discovery path.
func (a *adapter) Fallback() string { return adapters.FallbackPassive }

func (a *adapter) initialStatus() adapters.Status {
	return adapters.Status{AdapterID: a.cfg.ID, Vendor: Name, Claimed: a.Capabilities(), OperatingMode: adapters.ModeUnknown}
}

// Status returns the most recent read outcome without any controller payload.
func (a *adapter) Status() adapters.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.status
	s.Claimed, s.Detected = slices.Clone(s.Claimed), slices.Clone(s.Detected)
	return s
}

// Probe requests just the first page of getGridActiveClients. A RoundTripper
// makes one exchange, so even same-origin redirects cannot forward the token.
func (a *adapter) Probe(ctx context.Context) ([]discovery.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = a.initialStatus()
	a.status.CheckedAt = time.Now().UTC()
	defer func() { a.status.DurationMS = int(time.Since(a.status.CheckedAt).Milliseconds()) }()

	cred := a.cfg.Credential
	if !cred.Configured() || cred.Kind() != adapters.CredentialToken || cred.Username() != "" {
		a.status.Reason = "a read-only Omada access token is required"
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	target := "https://" + net.JoinHostPort(a.cfg.Address, "443") + "/openapi/v1/" +
		a.cfg.ControllerID + "/sites/" + a.cfg.SiteID + "/clients?page=1&pageSize=" + strconv.Itoa(pageSize)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	token := cred.Secret()
	if err != nil || cred.Reflected(target) || len(token) > 4096 ||
		strings.IndexFunc(token, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
		return nil, errors.New("omada: invalid request or token")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "AccessToken="+token)
	a.status.Requests = 1
	resp, err := a.transport.RoundTrip(req)
	if err != nil {
		a.status.Reason = "controller unreachable or TLS verification failed"
		return nil, nil
	}
	defer resp.Body.Close()
	a.status.Reachable = true
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		a.status.Rejected = true
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		a.status.Reason = "unexpected HTTP response"
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(body) > maxBytes || !utf8.Valid(body) {
		a.status.Reason = "unreadable or oversized response"
		return nil, nil
	}
	rows, more, ok := a.parsePage(ctx, body)
	if !ok {
		a.status.Reason = "controller error or invalid client list"
		return nil, nil
	}
	a.status.Authenticated = true
	a.status.Truncated = more
	a.status.Detected = adapters.ClientCapabilities(rows)
	if len(rows) == 0 {
		// A well-formed empty page proves only the list operation.
		a.status.Detected = adapters.CapabilitySet{adapters.CapClients}
	}
	return rows, nil
}

type client struct {
	MAC      string `json:"mac"`
	Name     string `json:"name"`
	HostName string `json:"hostName"`
	IP       string `json:"ip"`
	Active   *bool  `json:"active"`
	Wireless *bool  `json:"wireless"`
	SSID     string `json:"ssid"`
	APName   string `json:"apName"`
	APMAC    string `json:"apMac"`
	RadioID  *int   `json:"radioId"`
	RSSI     int    `json:"rssi"`
}

func (a *adapter) parsePage(ctx context.Context, body []byte) ([]discovery.Result, bool, bool) {
	var envelope struct {
		ErrorCode *int `json:"errorCode"`
		Result    struct {
			TotalRows   *int64          `json:"totalRows"`
			CurrentPage *int            `json:"currentPage"`
			Data        json.RawMessage `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &envelope) != nil || envelope.ErrorCode == nil || *envelope.ErrorCode != 0 {
		return nil, false, false
	}
	page := envelope.Result
	if page.TotalRows == nil || (page.CurrentPage != nil && *page.CurrentPage != 1) {
		return nil, false, false
	}
	// Decode one row at a time so a long array of tiny objects cannot force
	// an unbounded allocation of client structs before we check the count.
	dec := json.NewDecoder(bytes.NewReader(page.Data))
	if first, err := dec.Token(); err != nil || first != json.Delim('[') {
		return nil, false, false
	}
	var rows []discovery.Result
	for dec.More() {
		var c client
		if len(rows) >= pageSize || ctx.Err() != nil || dec.Decode(&c) != nil {
			return nil, false, false
		}
		attrs := c.attributes()
		if attrs["mac"] == "" {
			return nil, false, false
		}
		for _, value := range attrs {
			if a.cfg.Credential.Reflected(value) {
				return nil, false, false
			}
		}
		rows = append(rows, discovery.Result{
			Kind: discovery.ResultGeneric, Source: adapters.ResultSource(Name),
			ObservedAt: a.status.CheckedAt, Attributes: attrs,
		})
	}
	count := int64(len(rows))
	if *page.TotalRows < count || (count == 0 && *page.TotalRows != 0) {
		return nil, false, false
	}
	return rows, *page.TotalRows > count, true
}

func (c client) attributes() map[string]string {
	attrs := map[string]string{"adapter": Name, "mac": adapters.ClientMAC(c.MAC)}
	if ip, err := netip.ParseAddr(c.IP); err == nil && !ip.IsUnspecified() && !ip.IsMulticast() && ip.Zone() == "" {
		attrs["ip"] = ip.String()
	}
	if c.Active != nil {
		attrs["online"] = strconv.FormatBool(*c.Active)
	}
	addText := func(key string, values ...string) {
		for _, value := range values {
			if value != "" && len(value) <= 128 && strings.IndexFunc(value, unicode.IsControl) < 0 {
				attrs[key] = value
				return
			}
		}
	}
	addText("hostname", c.Name, c.HostName)
	if c.Wireless == nil {
		return attrs
	}
	if !*c.Wireless {
		attrs["connection"] = "wired"
		return attrs
	}
	attrs["connection"] = "wireless"
	addText("ssid", c.SSID)
	addText("ap", c.APName, adapters.ClientMAC(c.APMAC))
	bands := [...]string{"2.4 GHz", "5 GHz", "5 GHz", "6 GHz"}
	if c.RadioID != nil && *c.RadioID >= 0 && *c.RadioID < len(bands) {
		attrs["band"] = bands[*c.RadioID]
	}
	if c.RSSI >= -127 && c.RSSI < 0 {
		attrs["signal_dbm"] = strconv.Itoa(c.RSSI)
	}
	return attrs
}
