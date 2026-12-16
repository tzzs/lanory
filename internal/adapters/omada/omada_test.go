package omada

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/model"
)

const testToken = "test-only-omada-token"

func testConfig() adapters.Config {
	return adapters.Config{
		Vendor: Name, Address: "192.168.20.5", Port: 443, ControllerID: "controller-1", SiteID: "site_1",
		Credential: adapters.NewCredential(adapters.CredentialToken, "", testToken),
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reader(t *testing.T, cfg adapters.Config, send roundTrip) *adapter {
	t.Helper()
	instance, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := instance.(*adapter)
	a.transport = send
	return a
}

func reply(code int, body string) *http.Response {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
	return w.Result()
}

func TestReadOneAuthorizedSite(t *testing.T) {
	// Client addresses and host names come from the sanitized DHCP fixture.
	const body = `{"errorCode":0,"result":{"totalRows":110,"currentPage":1,"data":[
		{"mac":"06-77-88-99-AA-D2","name":"iPhone","ip":"192.0.2.151","active":true,"wireless":true,
		"ssid":"Guest","radioId":0,"rssi":-65,"signalLevel":76,"apName":"Office","unused":"discard"},
		{"mac":"0211223344B7","hostName":"client-desktop","active":false,"wireless":false,"radioId":0},
		{"mac":"04:66:77:88:99:e3","ip":"invalid","name":"unsafe\ntext","radioId":1}
	]}}`
	calls := 0
	a := reader(t, testConfig(), func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.String() != "https://192.168.20.5:443/openapi/v1/controller-1/sites/site_1/clients?page=1&pageSize=100" ||
			r.Header.Get("Authorization") != "AccessToken="+testToken || r.Body != nil {
			t.Fatal("unexpected Omada request")
		}
		if until, ok := r.Context().Deadline(); !ok || time.Until(until) > adapters.DefaultTimeout {
			t.Fatal("request has no bounded deadline")
		}
		return reply(http.StatusOK, body), nil
	})
	rows, err := a.Probe(t.Context())
	status := a.Status()
	if err != nil || calls != 1 || status.Requests != 1 || !status.Reachable || !status.Authenticated || !status.Truncated || len(rows) != 3 {
		t.Fatalf("read %d rows, status %+v, error %v", len(rows), status, err)
	}
	for i, want := range []map[string]string{
		{"adapter": "omada", "mac": "06:77:88:99:aa:d2", "hostname": "iPhone", "ip": "192.0.2.151",
			"connection": "wireless", "online": "true", "ssid": "Guest", "band": "2.4 GHz", "signal_dbm": "-65", "ap": "Office"},
		{"adapter": "omada", "mac": "02:11:22:33:44:b7", "hostname": "client-desktop", "connection": "wired", "online": "false"},
		{"adapter": "omada", "mac": "04:66:77:88:99:e3"},
	} {
		if !maps.Equal(rows[i].Attributes, want) || rows[i].Source != model.SourceManual || rows[i].ObservedAt != status.CheckedAt {
			t.Errorf("row %d: %+v", i, rows[i])
		}
	}
	for _, cap := range []adapters.Capability{adapters.CapWiredClients, adapters.CapWirelessClients, adapters.CapSignal, adapters.CapOnlineStatus} {
		if !status.Detected.Has(cap) {
			t.Errorf("missing capability %s", cap)
		}
	}
}

func TestNoRequestsWithoutUsableToken(t *testing.T) {
	for _, cred := range []adapters.Credential{
		adapters.NoCredential(),
		adapters.NewCredential(adapters.CredentialBasic, "user", testToken),
		adapters.NewCredential(adapters.CredentialToken, "", "invalid\r\nheader"),
		adapters.NewCredential(adapters.CredentialToken, "", "site_1"),
	} {
		cfg := testConfig()
		cfg.Credential = cred
		a := reader(t, cfg, func(*http.Request) (*http.Response, error) {
			t.Fatal("attempted a request with an unusable token")
			return nil, nil
		})
		rows, err := a.Probe(t.Context())
		if len(rows) != 0 || a.Status().Requests != 0 || (!cred.Configured() && err != nil) {
			t.Errorf("unexpected result %+v, %v", a.Status(), err)
		}
	}
}

func TestRejectInvalidTargets(t *testing.T) {
	for _, alter := range []func(*adapters.Config){
		func(c *adapters.Config) { c.Address = "controller.test" },
		func(c *adapters.Config) { c.Address = "192.0.2.1" },
		func(c *adapters.Config) { c.Address = "127.0.0.1" },
		func(c *adapters.Config) { c.Address = "::ffff:192.168.20.5" },
		func(c *adapters.Config) { c.Address = "fd00::1%eth0" },
		func(c *adapters.Config) { c.Port = 80 },
		func(c *adapters.Config) { c.AllowInsecure = true },
		func(c *adapters.Config) { c.SiteID = "site/other" },
		func(c *adapters.Config) { c.ControllerID = "../" },
		func(c *adapters.Config) { c.SiteID = "" },
		func(c *adapters.Config) { c.ControllerID = "bad%2Fid" },
	} {
		cfg := testConfig()
		alter(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("accepted invalid configuration %+v", cfg)
		}
	}
}

func TestNoRetryAndNoErrorDisclosure(t *testing.T) {
	for _, code := range []int{0, 301, 307, 401, 403, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			calls := 0
			a := reader(t, testConfig(), func(*http.Request) (*http.Response, error) {
				calls++
				if code == 0 {
					return nil, errors.New(testToken)
				}
				resp := reply(code, testToken)
				resp.Header.Set("Location", "https://192.168.20.5/other")
				return resp, nil
			})
			rows, err := a.Probe(t.Context())
			s := a.Status()
			encoded, _ := json.Marshal(s)
			if calls != 1 || err != nil || len(rows) != 0 || s.Rejected != (code == 401 || code == 403) ||
				s.Reachable != (code != 0) || s.Authenticated || strings.Contains(string(encoded), testToken) {
				t.Error("incorrect result or error disclosure")
			}
		})
	}
}

func TestPageValidation(t *testing.T) {
	const empty = `{"errorCode":0,"result":{"totalRows":0,"data":[]}}`
	const valid = `{"mac":"02:11:22:33:44:b7"}`
	for name, body := range map[string]string{
		"missing code":     `{"result":{"totalRows":0,"data":[]}}`,
		"controller error": `{"errorCode":-1,"result":{"totalRows":0,"data":[]}}`,
		"missing data":     `{"errorCode":0,"result":{"totalRows":0}}`,
		"null data":        `{"errorCode":0,"result":{"totalRows":0,"data":null}}`,
		"wrong page":       `{"errorCode":0,"result":{"totalRows":0,"currentPage":2,"data":[]}}`,
		"missing rows":     `{"errorCode":0,"result":{"totalRows":1,"data":[]}}`,
		"trailing data":    empty + "{}",
		"invalid client":   `{"errorCode":0,"result":{"totalRows":2,"data":[` + valid + `,{"mac":"ff:ff:ff:ff:ff:ff"}]}}`,
		"reflected token":  `{"errorCode":0,"result":{"totalRows":1,"data":[{"mac":"02:11:22:33:44:b7","name":"` + testToken + `"}]}}`,
		"oversized":        empty + strings.Repeat(" ", maxBytes),
		"too many rows":    `{"errorCode":0,"result":{"totalRows":101,"data":[` + strings.Repeat(valid+",", 100) + valid + `]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			a := reader(t, testConfig(), func(*http.Request) (*http.Response, error) {
				return reply(http.StatusOK, body), nil
			})
			rows, err := a.Probe(t.Context())
			if err != nil || len(rows) > 0 || a.Status().Authenticated || len(a.Status().Detected) > 0 {
				t.Fatal("invalid page was accepted")
			}
		})
	}
	a := reader(t, testConfig(), func(*http.Request) (*http.Response, error) {
		return reply(http.StatusOK, empty), nil
	})
	rows, err := a.Probe(t.Context())
	if err != nil || len(rows) != 0 || !a.Status().Authenticated || !slices.Equal(a.Status().Detected, adapters.CapabilitySet{adapters.CapClients}) {
		t.Fatalf("unexpected empty page status %+v", a.Status())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.Probe(ctx); !errors.Is(err, context.Canceled) || a.Status().Requests != 0 || len(a.Status().Detected) > 0 {
		t.Error("canceled read made a request or retained prior results")
	}
}
