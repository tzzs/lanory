package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/database"
)

type trafficHistory struct {
	Interface   string                  `json:"interface"`
	Range       string                  `json:"range"`
	Enabled     bool                    `json:"enabled"`
	DemoMode    bool                    `json:"demo_mode"`
	GeneratedAt time.Time               `json:"generated_at"`
	Points      []database.TrafficPoint `json:"points"`
}

// handleMonitoringTraffic reads stored intervals only. Requesting a chart
// never polls the kernel, resets a baseline or causes a measurement write.
func (a *App) handleMonitoringTraffic(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("interface"))
	if name == "" || len(name) > 15 || strings.ContainsAny(name, "/\x00\r\n") {
		badRequestField(w, "interface", "expected a Linux interface name")
		return
	}
	window := q.Get("range")
	if window == "" {
		window = "1h"
	}
	duration := map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour}[window]
	if duration == 0 {
		badRequestField(w, "range", "expected 1h, 6h or 24h")
		return
	}
	out := trafficHistory{
		Interface: name, Range: window, GeneratedAt: time.Now().UTC(),
		Enabled: a.cfg.Monitoring.Enabled && !a.demoMode(), DemoMode: a.demoMode(),
		Points: []database.TrafficPoint{},
	}
	if !out.DemoMode {
		points, err := a.store.TrafficHistory(r.Context(), name, out.GeneratedAt.Add(-duration), out.GeneratedAt)
		if err != nil {
			internalError(w, err)
			return
		}
		out.Points = points
	}
	writeJSON(w, http.StatusOK, out)
}
