package snapshot

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"unicode/utf8"

	"github.com/lanory/lanory/internal/adapters"
)

// fetch runs with the adapter mutex held. Only the Lanory export convention
// is supported. Neither a path nor an alternate port comes from the request.
func (a *adapter) fetch(ctx context.Context) string {
	c := a.cfg.Credential
	if !c.Configured() {
		a.status.Reason = "no export token configured"
		return ""
	}
	ip, err := netip.ParseAddr(a.cfg.Address)
	if err != nil || ip.Zone() != "" || !ip.IsPrivate() || ip.Is4In6() || a.cfg.Port != 443 || c.Kind() != adapters.CredentialToken {
		a.status.Reason = "invalid HTTPS export configuration"
		return ""
	}
	file := a.Name() + ".csv"
	if a.Name() == "snmp" {
		file = "snmp.txt"
	}
	url := "https://" + net.JoinHostPort(ip.String(), "443") + "/lanory/exports/" + file
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret())
	req.Header.Set("Accept", "text/csv, text/tab-separated-values, text/plain")
	client := http.Client{
		Transport: a.transport, Timeout: a.cfg.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	a.status.Requests = 1
	resp, err := client.Do(req)
	if err != nil {
		a.status.Reason = "export endpoint unreachable"
		return ""
	}
	defer resp.Body.Close()
	a.status.Reachable = true
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		a.status.Rejected = true
		a.status.Reason = "export token rejected"
		return ""
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > MaxBytes {
		a.status.Reason = "unsupported export response"
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil || len(body) > MaxBytes || !utf8.Valid(body) || c.Reflected(string(body)) {
		a.status.Reason = "unsafe or oversized export response"
		return ""
	}
	return string(body)
}
