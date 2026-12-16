package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSnapshotRoundTrip(t *testing.T) {
	a := newTestApp(t)
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil || len(s.Nodes) == 0 || len(s.Edges) == 0 || strings.Contains(string(data), "primary_mac") {
		t.Fatalf("export did not contain a minimal graph: %v", err)
	}
	path := "/api/v1/topology/import"
	assertStatus(t, do(t, a, "POST", path, string(data)), 200)
	for _, bad := range []string{string(data) + "{}", strings.Replace(string(data), snapshotFormat, "bad", 1), strings.Replace(string(data), `"nodes":`, `"secret":"x","nodes":`, 1)} {
		assertStatus(t, do(t, a, "POST", path, bad), 400)
	}
	s.Edges[0].Source = "missing"
	broken, _ := json.Marshal(s)
	assertStatus(t, do(t, a, "POST", path, string(broken)), 400)
	s.Nodes = append(s.Nodes, s.Nodes[0])
	if s.valid() {
		t.Fatal("duplicate nodes accepted")
	}
	reports, err := a.store.AgentReports(t.Context())
	if err != nil || len(reports) > 0 {
		t.Fatal("preview persisted")
	}
}

func TestAgentKeyIsolation(t *testing.T) {
	cfg := testConfig(t)
	cfg.Auth.Token = "admin"
	cfg.Auth.Enabled = true
	cfg.Auth.AllowLAN = false
	a := newTestAppWithOptions(t, Options{Config: cfg, AgentKeys: map[string]string{"lab": "scoped", "office": "other"}})
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	const agents = "/api/v1/topology/agents"
	call := func(method, path, key, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set(csrfHeader, csrfValue)
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		assertStatus(t, rec, want)
		return rec.Body.String()
	}
	call("PUT", agents+"/lab", "admin", string(data), 401)
	call("PUT", agents+"/office", "scoped", string(data), 401)
	call("GET", agents, "scoped", "", 401)
	call("GET", "/api/v1/devices", "scoped", "", 401)
	call("PUT", agents+"/lab", "scoped", string(data), 204)
	call("PUT", agents+"/lab", "scoped", strings.Replace(string(data), `"demo":false`, `"demo":true`, 1), 400)
	call("PUT", agents+"/office", "other", string(data), 204)
	if got := call("GET", agents, "admin", "", 200); !strings.Contains(got, "office") || !strings.Contains(got, "lab") {
		t.Fatal("missing sites")
	}
	if got := call("GET", agents+"/lab", "admin", "", 200); strings.TrimSpace(got) != string(data) {
		t.Fatal("changed payload")
	}
	call("DELETE", agents+"/lab", "scoped", "", 401)
	call("DELETE", agents+"/lab", "admin", "", 204)
	call("GET", agents+"/lab", "admin", "", 404)
	call("GET", agents+"/office", "admin", "", 200)
	if got, err := a.ExportSnapshot(); err != nil || len(got) > len(data)+10 {
		t.Fatal("remote graph leaked to local export")
	}
	req := httptest.NewRequest(http.MethodPut, agents+"/lab", strings.NewReader(string(data)))
	req.Header.Set("Authorization", "Bearer scoped")
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	assertStatus(t, rec, 403)
	cfg.Demo.Enabled = true
	if got := call("GET", agents, "admin", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal("demo leaked reports")
	}
	call("GET", agents+"/office", "admin", "", 403)
	call("DELETE", agents+"/office", "admin", "", 403)

}

func TestSnapshotUnderPrefix(t *testing.T) {
	cfg := testConfig(t)
	cfg.Server.BasePath = "/lanory"
	a := newTestAppWithConfig(t, cfg)
	assertStatus(t, do(t, a, "GET", "/lanory/api/v1/topology/export", ""), 200)
}
