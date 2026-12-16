package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/config"
)

func TestAgentTransport(t *testing.T) {
	cfg := config.Default()
	cfg.Auth.Enabled = true
	key := strings.Repeat("a", 40)
	t.Setenv("LANORY_AGENT_KEYS", fmt.Sprintf(`{"lab":"%s","office":"%s"}`, key, key))
	if _, err := loadAgents(cfg); err == nil {
		t.Fatal("shared keys allowed")
	}
	t.Setenv("LANORY_AGENT_KEYS", "")
	t.Setenv("LANORY_AGENT_NAME", "lab")
	t.Setenv("LANORY_AGENT_TOKEN", key)
	t.Setenv("LANORY_AGENT_HUB", "http://hub.example")
	if _, err := loadAgents(cfg); err == nil {
		t.Fatal("plaintext accepted")
	}
	hub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" || r.URL.Path != "/api/v1/topology/agents/lab" || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			t.Error("incorrect report request")
		}
		w.WriteHeader(204)
	}))
	defer hub.Close()
	t.Setenv("LANORY_AGENT_HUB", hub.URL)
	a, err := loadAgents(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.send(t.Context(), hub.Client(), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	cfg.Demo.Enabled = true
	if a, err = loadAgents(cfg); err != nil || a.endpoint != "" {
		t.Fatal("demo enabled reporting")
	}
}
