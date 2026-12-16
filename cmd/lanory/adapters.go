package main

import (
	"context"
	"errors"
	"sync"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/adapters/registry"
	"github.com/lanory/lanory/internal/adapters/snapshot"
	"github.com/lanory/lanory/internal/api"
	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/model"
)

func wireAdapters(app *api.App) {
	if !app.Config().Demo.Enabled {
		app.SetAdapters(&adapterReader{store: app.Store(), latest: make(map[string]api.AdapterReport)})
	}
}

type adapterReader struct {
	store   *database.Store
	reading sync.Mutex
	mu      sync.RWMutex
	latest  map[string]api.AdapterReport
}

func (p *adapterReader) Vendors() []string { return registry.Vendors() }

func (p *adapterReader) Reports() []api.AdapterReport {
	p.mu.RLock()
	defer p.mu.RUnlock()
	reports := make([]api.AdapterReport, 0, len(p.latest))
	for _, v := range p.Vendors() {
		if report, ok := p.latest[v]; ok {
			reports = append(reports, report)
		}
	}
	return reports
}

func (p *adapterReader) Forget(vendor string) error {
	if !p.reading.TryLock() {
		return api.ErrAdapterBusy
	}
	defer p.reading.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.latest, vendor)
	return nil
}

func (p *adapterReader) Read(ctx context.Context, cfg adapters.Config) (api.AdapterReport, error) {
	if !p.reading.TryLock() {
		return api.AdapterReport{}, api.ErrAdapterBusy
	}
	defer p.reading.Unlock()
	// A fresh registry keeps both the raw export and the credential scoped
	// to this request. Only display-safe results outlive the read.
	a, err := registry.New().Build(cfg)
	if err != nil {
		return api.AdapterReport{}, err
	}
	rows, err := a.Probe(ctx)
	if err != nil {
		return api.AdapterReport{}, err
	}
	s := a.Status()
	report := api.AdapterReport{
		Truncated: s.Truncated,
		Vendor:    cfg.Vendor, Address: cfg.Address, CheckedAt: s.CheckedAt, Requests: s.Requests,
		Capabilities: s.Capabilities(), Clients: []api.AdapterClient{}, Model: s.Model, Firmware: s.Firmware,
	}
	if s.Detected.Has(adapters.CapOperatingMode) {
		report.Mode = string(s.OperatingMode)
	}
	switch {
	case cfg.Snapshot != "":
		report.Outcome = "snapshot"
	case s.Rejected:
		report.Outcome = "rejected"
	case !s.Reachable:
		report.Outcome = "unreachable"
	case adapters.SupportsExport(cfg.Vendor) && len(s.Detected) > 0:
		report.Outcome = "snapshot"
	case cfg.Vendor == "generic":
		report.Outcome = "reachable"
	case len(s.Detected) == 0:
		report.Outcome = "unsupported"
	default:
		report.Outcome = "read"
	}
	seen := make(map[string]bool)
	for _, row := range rows {
		v := row.Attributes
		mac := v["mac"]
		if mac == "" || seen[mac] {
			continue
		}
		if len(report.Clients) >= snapshot.MaxClients {
			report.Truncated = true
			break
		}
		if err := ctx.Err(); err != nil {
			return api.AdapterReport{}, err
		}
		seen[mac] = true
		client := api.AdapterClient{MAC: mac, IP: v["ip"], Name: v["hostname"], Connection: v["connection"],
			SSID: v["ssid"], Band: v["band"], Signal: v["signal_dbm"], Port: v["bridge_port"], AP: v["ap"], Online: v["online"]}
		// One unambiguous MAC match only. IP addresses and names are not
		// stable identities. Raw input must never update inventory or edges.
		matches, err := p.store.FindDevicesByIdentity(model.IdentityMAC, database.CanonicalizeMAC(mac))
		if err != nil {
			return api.AdapterReport{}, err
		}
		if len(matches) == 1 {
			client.DeviceID = matches[0].ID
			client.DeviceName = matches[0].Name
		}
		report.Clients = append(report.Clients, client)
	}
	if cfg.Credential.Configured() {
		// A compromised peer could echo the supplied token in a model,
		// hostname or SSID. Reject reflected values before storing a report.
		if containsAdapterSecret(report, cfg.Credential) {
			return api.AdapterReport{}, errors.New("unsafe adapter response")
		}
	}
	p.mu.Lock()
	p.latest[cfg.Vendor] = report
	p.mu.Unlock()
	return report, nil
}

func containsAdapterSecret(r api.AdapterReport, cred adapters.Credential) bool {
	if cred.Reflected(r.Model) || cred.Reflected(r.Firmware) {
		return true
	}
	for _, c := range r.Clients {
		for _, v := range []string{c.Name, c.IP, c.MAC, c.Band, c.SSID, c.Signal, c.Port, c.AP} {
			if cred.Reflected(v) {
				return true
			}
		}
	}
	return false
}
