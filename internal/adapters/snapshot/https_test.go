package snapshot

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/adapters"
)

type exportTransport func(*http.Request) (*http.Response, error)

func (f exportTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestHTTPSReadOnlyExport(t *testing.T) {
	const csv = "MAC,Name\n02:11:22:33:44:b7,client-desktop"
	const oid = ".1.3.6.1.2.1.17.4.3.1.2.2.17.34.51.68.183 = INTEGER: 2"
	for _, tc := range []struct {
		vendor, file, body string
		code               int
		ok                 bool
	}{
		{"tplink", "tplink.csv", csv, 200, true},
		{"asus", "asus.csv", csv, 200, true},
		{"huawei", "huawei.csv", csv, 200, true},
		{"snmp", "snmp.txt", oid, 200, true},
		{"tplink", "tplink.csv", csv, 401, false},
		{"tplink", "tplink.csv", csv, 403, false},
		{"tplink", "tplink.csv", csv, 302, false},
		{"tplink", "tplink.csv", csv + strings.Repeat(" ", MaxBytes), 200, false},
		{"tplink", "tplink.csv", "<html>login</html>", 200, false},
		{"tplink", "tplink.csv", csv + "test-token", 200, false},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			cfg := adapters.Config{Vendor: tc.vendor, Address: "192.168.100.2", Port: 443, Credential: adapters.NewCredential(adapters.CredentialToken, "", "test-token")}
			a, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			attempts := 0
			a.(*adapter).transport = exportTransport(func(r *http.Request) (*http.Response, error) {
				attempts++
				if attempts > 1 || r.Method != "GET" || r.URL.String() != "https://192.168.100.2:443/lanory/exports/"+tc.file || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Fatal("unexpected request")
				}
				return &http.Response{StatusCode: tc.code, Header: http.Header{"Location": {"https://example.invalid/"}}, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: -1}, nil
			})
			rows, err := a.Probe(t.Context())
			if err != nil || attempts != 1 || a.Status().Requests != 1 || a.Status().Authenticated != tc.ok || (len(rows) == 1) != tc.ok || a.Status().Rejected != (tc.code == 401 || tc.code == 403) {
				t.Fatalf("unexpected outcome err=%v attempts=%d status=%v", err, attempts, a.Status())
			}
		})
	}
}
