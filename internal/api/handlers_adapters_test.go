package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/adapters"
)

type adapterStub struct {
	calls int
	cfg   adapters.Config
	err   error
}

func (s *adapterStub) Vendors() []string        { return []string{"tplink", "xiaomi", "generic", "snmp"} }
func (s *adapterStub) Reports() []AdapterReport { return []AdapterReport{} }
func (s *adapterStub) Forget(string) error      { return s.err }
func (s *adapterStub) Read(_ context.Context, cfg adapters.Config) (AdapterReport, error) {
	s.calls++
	s.cfg = cfg
	return AdapterReport{Vendor: cfg.Vendor}, s.err
}

func TestAdapterBoundary(t *testing.T) {
	cfg := testConfig(t)
	cfg.Auth.AllowLAN = true
	a := newTestAppWithConfig(t, cfg)
	stub := new(adapterStub)
	a.SetAdapters(stub)
	const token = "test-admin"
	const adaptersPath = "/api/v1/adapters"
	const read = adaptersPath + "/read"
	const data = `{"vendor":"xiaomi","address":"192.168.100.2","secret":"simulated-token"}`
	call := func(method, path, body, auth string, csrf bool, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "192.168.100.10:1234"
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if csrf {
			req.Header.Set(csrfHeader, csrfValue)
		}
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		assertStatus(t, rec, want)
		if strings.Contains(rec.Body.String(), "simulated-token") {
			t.Fatal("credential leaked")
		}
		if rec.Code == http.StatusOK && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable response")
		}
	}
	call("GET", adaptersPath, "", token, false, 403)
	a.SetAuthToken(token)
	call("GET", adaptersPath, "", "", false, 403)
	call("POST", read, data, "invalid", true, 403)
	call("POST", read, data, token, false, 403)
	call("DELETE", adaptersPath+"/xiaomi", "", "", true, 403)
	call("GET", adaptersPath, "", token, false, 200)
	for _, ip := range []string{"127.0.0.1", "::1", "169.254.169.254", "10.9.0.15", "192.0.2.116", "::ffff:192.168.100.2", "example.test", "https://192.168.100.2", "192.168.100.2:443"} {
		call("POST", read, strings.Replace(data, "192.168.100.2", ip, 1), token, true, 400)
	}
	for _, body := range []string{
		data + "{}", `{"vendor":"generic","address":"192.168.100.2","secret":"simulated-token"}`,
		`{"vendor":"xiaomi","address":"192.168.100.2"}`,
		`{"vendor":"snmp","secret":"simulated-token","snapshot":"abc"}`,
		`{"vendor":"tplink","address":"192.168.100.2","snapshot":"abc"}`,
		`{"vendor":"xiaomi","simulated-token":"bad"}`,
		strings.Replace(data, "}", `,"allow_insecure":true}`, 1),
	} {
		call("POST", read, body, token, true, 400)
	}
	if stub.calls != 0 {
		t.Fatalf("blocked requests reached provider %d times", stub.calls)
	}
	call("POST", read, data, token, true, 200)
	if stub.calls != 1 || stub.cfg.Credential.Kind() != adapters.CredentialToken || stub.cfg.Port != 443 || stub.cfg.AllowInsecure {
		t.Fatal("incorrect request configuration")
	}
	call("POST", read, `{"vendor":"generic","address":"192.168.100.2","username":"reader","secret":"simulated-token"}`, token, true, 200)
	if stub.cfg.Credential.Kind() != adapters.CredentialBasic {
		t.Fatal("wrong credential type")
	}
	call("POST", read, `{"vendor":"tplink","snapshot":"MAC\\n02:11:22:33:44:b7"}`, token, true, 200)
	if stub.cfg.Credential.Configured() || stub.cfg.Address != "" {
		t.Fatal("unexpected credentials or target on export")
	}
	stub.err = errors.New("simulated-token")
	call("POST", read, data, token, true, 503)
	stub.err = ErrAdapterBusy
	call("POST", read, data, token, true, 409)
	call("DELETE", adaptersPath+"/tplink", "", token, true, 409)
	stub.err = nil
	call("DELETE", adaptersPath+"/tplink", "", token, true, 204)
	cfg.Demo.Enabled = true
	call("GET", adaptersPath, "", token, false, 403)
	call("POST", read, data, token, true, 403)
}
