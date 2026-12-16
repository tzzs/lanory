package integration_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/lldp"
	"github.com/lanory/lanory/internal/discovery/mdns"
	"github.com/lanory/lanory/internal/discovery/openwrt"
	"github.com/lanory/lanory/internal/discovery/wireless"
	"github.com/lanory/lanory/internal/model"
	"github.com/lanory/lanory/internal/topology"
)

// TestPassiveDiscoveryReplay runs production command execution, registry,
// identity and SQLite reconciliation against the sanitized router snapshot.
// No system commands are discoverable in PATH beyond these test executables.
func TestPassiveDiscoveryReplay(t *testing.T) {
	h := newHarness(t)
	h.run(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	command := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	command("lldpcli", `[ "$*" = "-f json show neighbors details" ]
exec /bin/cat ../discovery/lldp/testdata/neighbors.json`)
	command("avahi-browse", `[ "$*" = "-a -c -r -p -k" ]
exec /bin/cat ../discovery/mdns/testdata/avahi.txt`)
	if os.Getenv("LANORY_TEST_UBUS_LAB") == "1" {
		// scripts/ci/passive-openwrt.sh provides a private socket and
		// synthetic rpcd hostapd object inside a networkless container.
		command("ubus", `exec /bin/ubus -s /tmp/lanory-lab.sock "$@"`)
	} else {
		command("ubus", `case "$*" in
  "list hostapd.*") echo hostapd.phy0-ap0 ;;
  "call hostapd.phy0-ap0 get_clients") exec /bin/cat ../discovery/wireless/testdata/clients.json ;;
  *) exit 1 ;;
esac`)
	}

	h.reg.RegisterAll(lldp.New(), wireless.New(), mdns.New())
	names := []string{model.CollectorLLDP, model.CollectorWireless, model.CollectorMDNS}
	for _, name := range names {
		h.reg.SetEnabled(name, true)
	}
	for pass := range 2 {
		run := h.reg.Run(t.Context(), names...)
		for _, name := range names {
			if !run.Completed(name) {
				t.Fatalf("%s not collected: %v", name, run)
			}
		}
		// The reference router has no radio. Extend only its local
		// inventory so the simulated AP table can join to a real port ID.
		run.Results = append(run.Results, discovery.Result{
			Kind: discovery.ResultInterface, Source: model.SourceOpenWRT,
			Interface: &discovery.InterfaceObservation{Name: "phy0-ap0", Role: model.InterfaceRoleLAN, Type: model.InterfaceTypeWireless},
		})
		res, err := h.update.Update(t.Context(), run)
		if err != nil || len(res.Errors) > 0 {
			t.Fatalf("reconcile: %+v, %v", res, err)
		}
		if pass == 1 && (res.DevicesCreated != 0 || res.EdgesCreated != 0 || res.EdgesUnverified != 0) {
			t.Fatalf("replay changed the graph: %+v", res)
		}
	}

	for _, tc := range []struct {
		mac, iface, detail string
		kind               model.EdgeType
		source             model.DiscoverySource
	}{
		{"02:11:22:33:44:a1", "eth1", "Gi0/8", model.EdgeTypePhysicalLink, model.SourceLLDP},
		{"06:77:88:99:aa:d2", "phy0-ap0", "-51 dBm", model.EdgeTypeWirelessAssoc, model.SourceWireless},
	} {
		dev := h.deviceByMAC(t, tc.mac)
		if dev == nil {
			t.Fatalf("missing %s", tc.mac)
		}
		edges, err := h.store.ListEdges(database.EdgeFilter{DeviceID: dev.ID, Type: tc.kind})
		if err != nil || len(edges) != 1 || edges[0].Unverified || edges[0].DiscoverySource != tc.source {
			t.Fatalf("wrong %s edges: %+v, %v", tc.kind, edges, err)
		}
		iface, err := h.store.GetInterface(edges[0].SourceInterfaceID)
		if err != nil || iface.Name != tc.iface {
			t.Fatalf("wrong local interface: %+v, %v", iface, err)
		}
		ev, err := h.store.ListEvidence("edge", edges[0].ID)
		if err != nil || len(ev) == 0 || !strings.Contains(ev[0].RawData, tc.detail) {
			t.Fatalf("missing link evidence: %+v, %v", ev, err)
		}
	}
	if _, err := h.store.FindDeviceByAddress(model.AddressFamilyIPv4, "192.0.2.253"); !errors.Is(err, database.ErrNotFound) {
		t.Fatalf("unconfirmed mDNS target became a device: %v", err)
	}
	for mac, service := range map[string]string{"06:77:88:99:aa:d2": "_airplay._tcp", "02:11:22:33:44:b7": "_smb._tcp"} {
		dev := h.deviceByMAC(t, mac)
		if dev == nil {
			t.Fatalf("missing %s", mac)
		}
		ev, err := h.store.ListEvidence("device", dev.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range ev {
			if row.Collector != model.CollectorMDNS {
				continue
			}
			if !strings.Contains(row.RawData, service) || strings.Contains(row.RawData, "private") || strings.Contains(row.RawData, "Living") {
				t.Fatalf("unrelated WAN or private mDNS details: %q", row.RawData)
			}
			found = true
		}
		if !found {
			t.Fatalf("no %s evidence on %s", service, mac)
		}
	}

	// A second current owner makes this address ambiguous. The same
	// advertisement must not be attached to either device.
	second := h.deviceByMAC(t, "06:77:88:99:aa:d2")
	if err := h.store.UpsertAddress(&model.DeviceAddress{DeviceID: second.ID, Address: "192.0.2.116",
		Family: model.AddressFamilyIPv4, Source: model.SourceARP}); err != nil {
		t.Fatal(err)
	}
	command("avahi-browse", `echo '=;eth2;IPv4;Shared;_ambiguous._tcp;local;test.local;192.0.2.116;445;'`)
	run := h.reg.Run(t.Context(), model.CollectorMDNS)
	res, err := h.update.Update(t.Context(), run)
	if !run.Completed(model.CollectorMDNS) || len(run.Results) == 0 || err != nil || len(res.Errors) != 0 || res.EvidenceSaved != 0 {
		t.Fatalf("ambiguous mDNS owner: %+v, %v", res, err)
	}

	// An unreadable table must preserve the graph. Only a complete empty
	// read is evidence that previously observed neighbours disappeared.
	for _, tc := range []struct {
		body     string
		complete bool
		stale    int
	}{
		{`echo '{"lldp":{"interface":null}}'`, false, 0},
		{`echo '{"lldp":{"interface":{"eth1":{"chassis":null}}}}'`, false, 0},
		{`echo '{"lldp":{"interface":{"eth1":{"port":null}}}}'`, false, 0},
		{`echo '{"lldp":{}}'`, true, 2},
	} {
		command("lldpcli", tc.body)
		run := h.reg.Run(t.Context(), model.CollectorLLDP)
		if run.Completed(model.CollectorLLDP) != tc.complete {
			t.Fatalf("unexpected LLDP status: %v", run)
		}
		res, err := h.update.Update(t.Context(), run)
		if err != nil || len(res.Errors) != 0 || res.EdgesUnverified != tc.stale {
			t.Fatalf("LLDP freshness: %+v, %v", res, err)
		}
	}
}

func TestStaticNameDoesNotExplainFanout(t *testing.T) {
	h := newHarness(t)
	dir := h.baseDir
	h.reg.Register(openwrt.NewWithPaths(
		filepath.Join(dir, "uci-network.txt"), filepath.Join(dir, "ip-link.txt"),
		filepath.Join(dir, "ubus-network-device.json"), filepath.Join(dir, "ubus-network-interface.json"),
	).WithStaticHostnames(filepath.Join(dir, "ubus-uci-dhcp-hosts.json")))
	h.run(t)
	if h.deviceByMAC(t, "02:11:22:33:44:55") != nil {
		t.Fatal("an unobserved reservation became a device")
	}
	router := h.deviceByMAC(t, "04:11:22:33:44:24")
	if router == nil || router.Hostname != "MiWIFI" || router.Type != model.DeviceTypeRouter || router.TypeSource != model.SourceUCI {
		t.Fatalf("wrong router hint: %+v", router)
	}
	ids, err := h.store.ListIdentities(router.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range ids {
		if id.Type == model.IdentityHostname && id.Source == model.SourceUCI {
			found = true
		}
	}
	if !found {
		t.Fatal("missing static hostname attribution")
	}
	g, err := topology.NewBuilder(h.store).Build()
	if err != nil {
		t.Fatal(err)
	}
	var children int
	for _, n := range g.Nodes {
		if n.Device != nil && n.Port == "eth1" && n.Device.ID != router.ID {
			children++
			if !n.Unverified || n.Parent == "dev-"+router.ID {
				t.Fatalf("inferred downstream attachment from name: %+v", n)
			}
		}
	}
	if children < 2 {
		t.Fatalf("expected at least two other clients on the shared port, got %d", children)
	}
}
