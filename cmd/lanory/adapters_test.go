package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/api"
	"github.com/lanory/lanory/internal/config"
	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/model"
)

func TestAdapterPreviewAndClear(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := database.NewStore(db)
	now := database.Now()
	d := model.Device{ID: "dev-win", Name: "Desktop", PrimaryMAC: "02:11:22:33:44:b7", State: model.StateOffline, Type: model.DeviceTypeDesktop, FirstSeen: now, LastSeen: now, CreatedAt: now, UpdatedAt: now, LastStateChange: now}
	if err := store.UpsertDevice(&d); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertIdentity(&model.DeviceIdentity{DeviceID: d.ID, Type: model.IdentityMAC, Value: "0211223344b7", Source: model.SourceDHCP, Confidence: 0.7, FirstSeen: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Auth.Enabled = true
	cfg.Auth.Token = "test-admin"
	app, err := api.New(api.Options{Config: cfg, Store: store})
	if err != nil {
		t.Fatal(err)
	}
	wireAdapters(app)
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/adapters"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cfg.Auth.Token)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), "private-column") {
			t.Fatalf("%s returned %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	const input = `{"vendor":"tplink","snapshot":"Client Name,Client MAC,Extra\nclient-desktop,02-11-22-33-44-B7,private-column\niPhone,06:77:88:99:aa:d2,private-column"}`
	var report api.AdapterReport
	if err := json.Unmarshal([]byte(call("POST", "/read", input, 200)), &report); err != nil {
		t.Fatal(err)
	}
	if report.Requests != 0 || report.Outcome != "snapshot" || len(report.Clients) != 2 || report.Clients[0].DeviceID != d.ID || report.Clients[1].DeviceID != "" {
		t.Fatalf("unexpected preview %#v", report)
	}
	call("POST", "/read", `{"vendor":"tplink","snapshot":"not a client table"}`, 400)
	if !strings.Contains(call("GET", "", "", 200), d.ID) {
		t.Fatal("invalid export overwrote latest snapshot")
	}
	call("DELETE", "/tplink", "", 204)
	if strings.Contains(call("GET", "", "", 200), d.ID) {
		t.Fatal("cleared report remained visible")
	}
	devs, total, err := store.ListDevices(database.DeviceFilter{IncludeHidden: true})
	if err != nil || total != 1 || devs[0].State != model.StateOffline || devs[0].Name != d.Name {
		t.Fatalf("preview changed inventory %v %v", devs, err)
	}
}
