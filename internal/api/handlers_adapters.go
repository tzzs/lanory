package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/adapters"
)

// AdapterProvider reads one explicitly selected router or export at a time.
type AdapterProvider interface {
	Vendors() []string
	Read(context.Context, adapters.Config) (AdapterReport, error)
	Reports() []AdapterReport
	Forget(vendor string) error
}

// ErrAdapterBusy prevents concurrent reads and clears from racing on a router.
var ErrAdapterBusy = errors.New("adapter read in progress")

// AdapterReport is the display-safe projection of the last manual read.
type AdapterReport struct {
	Vendor       string          `json:"vendor"`
	Address      string          `json:"address,omitempty"`
	Outcome      string          `json:"outcome"`
	CheckedAt    time.Time       `json:"checked_at"`
	Requests     int             `json:"requests"`
	Capabilities []string        `json:"capabilities"`
	Clients      []AdapterClient `json:"clients"`
	Model        string          `json:"model,omitempty"`
	Firmware     string          `json:"firmware,omitempty"`
	Mode         string          `json:"mode,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
}

// AdapterClient carries only normalized, allow-listed fields. A match links to
// an existing inventory entry without modifying the device or the live graph.
type AdapterClient struct {
	MAC        string `json:"mac"`
	IP         string `json:"ip,omitempty"`
	Name       string `json:"name,omitempty"`
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Connection string `json:"connection,omitempty"`
	SSID       string `json:"ssid,omitempty"`
	Band       string `json:"band,omitempty"`
	Signal     string `json:"signal_dbm,omitempty"`
	AP         string `json:"ap,omitempty"`
	Port       string `json:"bridge_port,omitempty"`
	Online     string `json:"online,omitempty"`
}

// SetAdapters installs the manual reader before the server starts.
func (a *App) SetAdapters(p AdapterProvider) { a.adapters = p }

func (a *App) registerAdapterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/adapters", a.handleAdapters)
	mux.HandleFunc("POST /api/v1/adapters/read", a.handleAdapters)
	mux.HandleFunc("DELETE /api/v1/adapters/{vendor}", a.handleAdapters)
}

func (a *App) handleAdapters(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// A LAN exemption is insufficient for management credentials and exports.
	if !a.AuthEnabled() || !bearerOK(r, a.AuthToken()) || a.demoMode() {
		forbidden(w, "router adapters require a Lanory bearer token and live mode")
		return
	}
	if a.adapters == nil {
		fail(w, http.StatusNotImplemented, "router adapters unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		writeJSON(w, http.StatusOK, map[string]any{"vendors": a.adapters.Vendors(), "reports": a.adapters.Reports()})
	case http.MethodDelete:
		vendor := r.PathValue("vendor")
		if !slices.Contains(a.adapters.Vendors(), vendor) {
			badRequest(w, "unsupported adapter")
			return
		}
		if err := a.adapters.Forget(vendor); err != nil {
			conflict(w, "adapter read in progress")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		a.readAdapter(w, r)
	}
}

func (a *App) readAdapter(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Vendor        string `json:"vendor"`
		Address       string `json:"address"`
		Username      string `json:"username"`
		Secret        string `json:"secret"`
		PrivacySecret string `json:"privacy_secret"`
		ControllerID  string `json:"controller_id"`
		SiteID        string `json:"site_id"`
		Snapshot      string `json:"snapshot"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(&input)
	if err == nil {
		if tail := dec.Decode(new(json.RawMessage)); tail != io.EOF {
			err = errors.New("invalid trailing data")
			if isBodyTooLarge(tail) {
				err = errBodyTooLarge
			}
		}
	}
	if isBodyTooLarge(err) {
		badRequestFrom(w, errBodyTooLarge)
		return
	}
	// Never echo decoder messages, which can include arbitrary request data.
	if err != nil || !slices.Contains(a.adapters.Vendors(), input.Vendor) {
		badRequest(w, "invalid adapter request")
		return
	}
	cfg := adapters.Config{Vendor: input.Vendor, ID: input.Vendor}
	if (input.Vendor != "snmpv3" && input.PrivacySecret != "") ||
		(input.Vendor != "omada" && (input.ControllerID != "" || input.SiteID != "")) {
		badRequest(w, "invalid adapter fields")
		return
	}
	if adapters.SupportsExport(input.Vendor) && input.Address == "" {
		if input.Username != "" || input.Secret != "" || strings.TrimSpace(input.Snapshot) == "" {
			badRequest(w, "only a client export is accepted")
			return
		}
		cfg.Snapshot = input.Snapshot
	} else {
		// No URL, hostname, custom port, plaintext transport or redirect target.
		addr, err := netip.ParseAddr(input.Address)
		if err != nil || !addr.IsPrivate() || addr.Is4In6() || addr.Zone() != "" || a.ssrf.checkAddress(addr) != nil {
			badRequest(w, "an authorized private IP address is required")
			return
		}
		if input.Snapshot != "" {
			badRequest(w, "unexpected adapter export")
			return
		}
		cfg.Address = addr.String()
		cfg.Port = 443
		if input.Vendor == "omada" {
			if !adapters.ValidOmadaIDs(input.ControllerID, input.SiteID) {
				badRequest(w, "invalid controller or site ID")
				return
			}
			cfg.ControllerID, cfg.SiteID = input.ControllerID, input.SiteID
		}
		switch input.Vendor {
		case "snmpv3":
			cfg.Port = 161
			cfg.Credential = adapters.NewUSMCredential(input.Username, input.Secret, input.PrivacySecret)
		case "generic":
			if len(input.Username) <= 128 && strings.TrimSpace(input.Username) != "" && !strings.ContainsAny(input.Username, ":\x00\r\n") {
				cfg.Credential = adapters.NewCredential(adapters.CredentialBasic, input.Username, input.Secret)
			}
		default:
			if input.Username == "" {
				cfg.Credential = adapters.NewCredential(adapters.CredentialToken, "", input.Secret)
			}
		}
		if !cfg.Credential.Configured() || len(input.Secret) > 4096 || strings.ContainsAny(input.Secret, "\x00\r\n") {
			badRequest(w, "invalid adapter credentials")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), adapters.DefaultTimeout)
	defer cancel()
	report, err := a.adapters.Read(ctx, cfg)
	switch {
	case errors.Is(err, ErrAdapterBusy):
		conflict(w, "adapter read in progress")
	case err != nil && cfg.Snapshot != "":
		badRequest(w, "unsupported, malformed or oversized client export")
	case err != nil:
		unavailable(w, "adapter read failed")
	default:
		writeJSON(w, http.StatusOK, report)
	}
}
