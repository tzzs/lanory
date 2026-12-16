package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/database"
)

func TestMonitoringTraffic(t *testing.T) {
	const path = "/api/v1/monitoring/traffic"
	app := newTestApp(t)
	for _, q := range []string{"", "?interface=../eth1", "?interface=eth1&range=90d", "?interface=eth1&range=-1h"} {
		assertError(t, do(t, app, http.MethodGet, path+q, ""), http.StatusBadRequest)
	}
	var got trafficHistory
	assertStatus(t, getJSON(t, app, path+"?interface=eth1", &got), http.StatusOK)
	if got.Points == nil || len(got.Points) > 0 || got.Range != "1h" || !got.Enabled {
		t.Fatalf("empty history = %+v", got)
	}
	now := time.Now().UTC()
	for _, ago := range []time.Duration{time.Minute, 2 * time.Hour, 10 * time.Hour, 25 * time.Hour, -time.Hour} {
		p := database.TrafficPoint{Timestamp: now.Add(-ago), IntervalMS: 60000, RXBPS: 2000, TXBPS: 800}
		if err := app.store.SaveTraffic(map[string]database.TrafficPoint{"eth1": p, "eth2": p}); err != nil {
			t.Fatal(err)
		}
	}
	for window, n := range map[string]int{"1h": 1, "6h": 2, "24h": 3} {
		assertStatus(t, getJSON(t, app, path+"?interface=eth1&range="+window, &got), http.StatusOK)
		if got.Interface != "eth1" || got.Range != window || len(got.Points) != n || got.Points[n-1].TXBPS != 800 {
			t.Fatalf("history for %s = %+v", window, got)
		}
	}
	app.cfg.Monitoring.Enabled = false
	assertStatus(t, getJSON(t, app, path+"?interface=eth1", &got), http.StatusOK)
	if got.Enabled || len(got.Points) != 1 {
		t.Fatalf("disabled monitoring should preserve existing points: %+v", got)
	}
	app.cfg.Monitoring.Enabled = true
	app.cfg.Demo.Enabled = true
	assertStatus(t, getJSON(t, app, path+"?interface=eth1", &got), http.StatusOK)
	if got.Enabled || !got.DemoMode || got.Points == nil || len(got.Points) != 0 {
		t.Fatalf("demo exposed traffic: %+v", got)
	}
}
