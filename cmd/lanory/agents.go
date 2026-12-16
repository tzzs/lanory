package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/api"
	"github.com/lanory/lanory/internal/config"
)

// Credentials stay outside the printable configuration. A hub can also
// publish its local graph upstream, but never forwards other agents' data.
type agentConfig struct {
	keys            map[string]string
	endpoint, token string
}

var siteName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func loadAgents(cfg *config.Config) (agentConfig, error) {
	var a agentConfig
	if cfg.Demo.Enabled {
		return a, nil
	}
	validKey := func(k string) bool {
		return len(k) >= 32 && len(k) <= 256 && !strings.ContainsAny(k, " \r\n\t") && k != cfg.Auth.Token
	}
	if raw := os.Getenv("LANORY_AGENT_KEYS"); raw != "" {
		if !cfg.Auth.Enabled || json.Unmarshal([]byte(raw), &a.keys) != nil || len(a.keys) == 0 || len(a.keys) > 32 {
			return agentConfig{}, errors.New("agent hub requires authentication and a JSON object with 1–32 sites")
		}
		used := map[string]bool{}
		for name, k := range a.keys {
			if !siteName.MatchString(name) || !validKey(k) || used[k] {
				return agentConfig{}, errors.New("invalid agent name or non-unique agent key")
			}
			used[k] = true
		}
	}
	base, name, token := os.Getenv("LANORY_AGENT_HUB"), os.Getenv("LANORY_AGENT_NAME"), os.Getenv("LANORY_AGENT_TOKEN")
	if base == "" && name == "" && token == "" {
		return a, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !siteName.MatchString(name) || !validKey(token) {
		return agentConfig{}, errors.New("agent requires HTTPS hub, site name and dedicated key")
	}
	for _, k := range a.keys {
		if token == k {
			return agentConfig{}, errors.New("use a separate key for upstream publishing")
		}
	}
	a.endpoint = u.JoinPath("api/v1/topology/agents", name).String()
	a.token = token
	return a, nil
}

func (a agentConfig) send(ctx context.Context, client *http.Client, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, a.endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return errors.New("hub rejected snapshot")
	}
	return nil
}

func (a agentConfig) publish(ctx context.Context, app *api.App, logger *slog.Logger) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		data, err := app.ExportSnapshot()
		if err == nil {
			err = a.send(ctx, client, data)
		}
		if err != nil && ctx.Err() == nil {
			logger.Warn("agent report failed, will retry in one minute")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
