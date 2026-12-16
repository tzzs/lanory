package mdns

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

// avahiOutput preserves Lanory's older two-line fixture format.
const avahiOutput = `+;eth1;IPv4;iPhone;_airplay._tcp;local
+;eth1;IPv4;iPhone;_raop._tcp;local
=;eth1;IPv4;iPhone;_airplay._tcp;local
iPhone;192.0.2.151;7000
 txtver=1
=;eth1;IPv4;iPhone;_raop._tcp;local
iPhone;192.0.2.151;5000
=;eth2;IPv4;client-desktop;_smb._tcp;local
client-desktop;192.0.2.116;445
=;eth1;IPv4;smart-lamp;_esphomelib._tcp;local
smart-lamp;192.0.2.159;6053
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "avahi.txt")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return p
}

func newFixtureCollector(t *testing.T) *Collector {
	t.Helper()
	c := NewWithPath(writeTemp(t, avahiOutput))
	c.now = func() time.Time { return time.Unix(1771000000, 0).UTC() }
	return c
}

func TestCollectAnnouncements(t *testing.T) {
	c := newFixtureCollector(t)
	results, err := c.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("expected results")
	}

	var (
		generic []map[string]string
		links   int
		addrs   int
		minConf = 2.0
	)
	for i := range results {
		r := &results[i]
		switch {
		case r.Kind == "generic":
			generic = append(generic, r.Attributes)
		case r.Link != nil:
			links++
			if r.Link.Confidence < minConf {
				minConf = r.Link.Confidence
			}
		case r.Address != nil:
			addrs++
		}
	}

	// Four distinct (host, service) pairs.
	if len(generic) != 4 {
		t.Fatalf("expected 4 service announcements, got %d: %v", len(generic), generic)
	}
	if addrs != 4 {
		t.Errorf("expected 4 address observations, got %d", addrs)
	}
	if links != 4 {
		t.Errorf("expected 4 link observations, got %d", links)
	}

	// mDNS is the lowest-priority source: its confidence must stay below every
	// other evidence class.
	if minConf != discovery.ConfidenceMDNS {
		t.Errorf("link confidence = %v, want %v", minConf, discovery.ConfidenceMDNS)
	}
	if discovery.ConfidenceMDNS >= discovery.ConfidenceFDB {
		t.Error("mDNS must rank below the FDB")
	}

	// Hostnames remain available as service evidence.
	hosts := map[string]bool{}
	for _, a := range generic {
		hosts[a["hostname"]] = true
		if a["service"] == "" {
			t.Errorf("announcement without a service: %v", a)
		}
	}
	for _, want := range []string{"iPhone", "client-desktop", "smart-lamp"} {
		if !hosts[want] {
			t.Errorf("hostname %q missing from %v", want, hosts)
		}
	}
}

// The collector must not invent a MAC: mDNS has none.
func TestNoMACFromMDNS(t *testing.T) {
	c := newFixtureCollector(t)
	results, err := c.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for i := range results {
		r := &results[i]
		if r.Address != nil && r.Address.MAC != "" {
			t.Errorf("mDNS address observation invented a MAC: %q", r.Address.MAC)
		}
		if r.Link != nil && r.Link.RemoteMAC != "" {
			t.Errorf("mDNS link observation invented a MAC: %q", r.Link.RemoteMAC)
		}
	}
}

func TestUnsupportedWhenNoBrowser(t *testing.T) {
	c := New()
	if c.Supported() {
		t.Skip("an mDNS browser is installed on this host")
	}
	results, err := c.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected no results, got %d", len(results))
	}
}

func TestEmptyInput(t *testing.T) {
	c := NewWithPath(writeTemp(t, ""))
	c.now = time.Now
	results, err := c.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected no results, got %d", len(results))
	}
}

func TestParseAvahiBrowse(t *testing.T) {
	recs := ParseAvahiBrowse([]byte(avahiOutput))
	if len(recs) != 4 {
		t.Fatalf("expected 4 records, got %d: %+v", len(recs), recs)
	}
	byHost := map[string]Record{}
	for _, r := range recs {
		byHost[r.Hostname] = r
	}
	pc, ok := byHost["client-desktop"]
	if !ok {
		t.Fatal("client-desktop record missing")
	}
	if pc.Address != "192.0.2.116" {
		t.Errorf("address = %q", pc.Address)
	}
	if pc.Port != 445 {
		t.Errorf("port = %d", pc.Port)
	}
	if pc.Service != "_smb._tcp" {
		t.Errorf("service = %q", pc.Service)
	}
}

func TestNameAndCapabilities(t *testing.T) {
	c := New()
	if c.Name() != model.CollectorMDNS {
		t.Fatalf("name = %q", c.Name())
	}
	if c.Description() == "" {
		t.Fatal("expected a description")
	}
}

func TestAvahiNativeOutput(t *testing.T) {
	data, err := os.ReadFile("testdata/avahi.txt")
	if err != nil {
		t.Fatal(err)
	}
	records := ParseAvahiBrowse(data)
	if len(records) != 5 {
		t.Fatalf("expected duplicate coalescing with both IP families retained: %+v", records)
	}
	if got := records[0]; got.Interface != "eth1" || got.Hostname != "iPhone" || got.Service != "_airplay._tcp" || got.Address != "192.0.2.151" || got.Port != 7000 {
		t.Fatalf("incorrect resolved record: %+v", got)
	}
	if records[1].Address != "2001:db8:100::151" {
		t.Fatalf("missing second address: %+v", records)
	}
}

func TestUnusableAvahiRecords(t *testing.T) {
	rows := ParseAvahiBrowse([]byte(`=;eth2;IPv4;File;_smb._tcp;local;client-desktop.local;192.0.2.116;445oops;
=;eth2;IPv4;File;_smb._tcp;local;client-desktop.local;192.0.2.116;65536;
=;eth2;IPv4;File;_smb._tcp;local;client-desktop.local;224.0.0.251;445;
=;eth2;IPv6;File;_smb._tcp;local;client-desktop.local;192.0.2.116;445;
=;eth2;IPv4;File;_smb._tcp;local;client-desktop.local;invalid;445;
=;eth2;IPv4;File;_smb._tcp;local
+;eth2;IPv4;File;_smb._tcp;local
`))
	if len(rows) != 0 {
		t.Fatalf("accepted invalid resolutions: %+v", rows)
	}
}

func TestBrowserFailureIsNotAnEmptyCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "dns-sd"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := New()
	if c.Supported() {
		t.Fatal("service-type listing cannot supply addresses")
	}
	if err := os.WriteFile(filepath.Join(dir, "avahi-browse"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if rows, err := c.Collect(t.Context()); err == nil || len(rows) != 0 {
		t.Fatalf("unavailable daemon should fail collection: %v, %v", rows, err)
	}
}

func TestDistinctServiceBudget(t *testing.T) {
	var data strings.Builder
	for port := 1; port <= maxServices+1; port++ {
		for range 2 {
			fmt.Fprintf(&data, "=;eth2;IPv4;File;_smb._tcp;local;client-desktop.local;192.0.2.116;%d;\n", port)
		}
	}
	rows := ParseAvahiBrowse([]byte(data.String()))
	if len(rows) != maxServices || rows[len(rows)-1].Port != maxServices {
		t.Fatalf("duplicate or excess service used the budget: %d records", len(rows))
	}
}
