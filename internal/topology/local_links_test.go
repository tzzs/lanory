package topology

import (
	"strings"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/device"
	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/lldp"
	"github.com/lanory/lanory/internal/model"
)

func reconcileLocal(t *testing.T, u *UpdateEngine, run *discovery.RunSummary) *UpdateResult {
	t.Helper()
	res, err := u.Update(t.Context(), run)
	if err != nil || len(res.Errors) > 0 {
		t.Fatalf("update %v, result %+v", err, res)
	}
	return res
}

func TestLLDPBridgeAndFDB(t *testing.T) {
	store := newTestStore(t)
	router := seedRouter(t, store)
	u := NewUpdateEngine(store, nil).WithIngestor(ingestorAdapter{device.New(store, nil)})
	results, err := lldp.NewWithPath("../discovery/lldp/testdata/neighbors.json").Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	results = append(results, fdbResult("06:77:88:99:aa:d2", "br-lan", "eth1"))
	run := summary(results...)
	run.Collectors = []discovery.RunResult{{Name: model.CollectorLLDP, Status: model.JobCompleted}, {Name: model.CollectorBridgeFDB, Status: model.JobCompleted}}
	reconcileLocal(t, u, run)
	if res := reconcileLocal(t, u, run); res.DevicesCreated != 0 || res.EdgesCreated != 0 {
		t.Fatalf("replaying snapshot duplicated relations %+v", res)
	}
	sw, err := store.FindDeviceByMAC("02:11:22:33:44:a1")
	if err != nil || sw.Name != "access-switch" || sw.Type != model.DeviceTypeSwitch || sw.TypeSource != model.SourceLLDP {
		t.Fatalf("bridge hint %+v %v", sw, err)
	}
	host, err := store.FindDeviceByMAC("02:11:22:33:44:b7")
	if err != nil || host.Type == model.DeviceTypeSwitch {
		t.Fatalf("disabled bridge %+v %v", host, err)
	}
	edge, err := store.GetEdgeByTuple(router.ID, sw.ID, "if-eth1", "", model.EdgeTypePhysicalLink)
	if err != nil || edge.DiscoverySource != model.SourceLLDP || edge.Confidence != discovery.ConfidenceLLDP || edge.Unverified {
		t.Fatalf("LLDP relation %+v %v", edge, err)
	}
	ev, err := store.ListEvidence("edge", edge.ID)
	if err != nil || len(ev) == 0 || ev[0].Collector != model.CollectorLLDP || !strings.Contains(ev[0].RawData, "Gi0/8") {
		t.Fatalf("physical evidence %+v %v", ev, err)
	}
	graph, err := NewBuilder(store).Build()
	if err != nil {
		t.Fatal(err)
	}
	client, err := store.FindDeviceByMAC("06:77:88:99:aa:d2")
	if err != nil {
		t.Fatal(err)
	}
	if n := findNode(graph, deviceNodeID(client.ID)); n == nil || n.Parent != deviceNodeID(sw.ID) {
		t.Fatalf("client placement %+v", n)
	}
	edges, err := store.ListEdges(database.EdgeFilter{DeviceID: client.ID})
	if err != nil || len(edges) != 1 || edges[0].SourceID != router.ID || edges[0].EdgeType != model.EdgeTypeObservedMACPort {
		t.Fatalf("invented downstream cable %+v %v", edges, err)
	}
}

func TestWirelessEvidenceAndStaleness(t *testing.T) {
	store := newTestStore(t)
	router := seedRouter(t, store)
	u := NewUpdateEngine(store, nil).WithIngestor(ingestorAdapter{device.New(store, nil)})
	if err := upsertInterface(store, &model.NetworkInterface{ID: "if-wlan0", Name: "wlan0", Type: model.InterfaceTypeWireless, Role: model.InterfaceRoleLAN, DeviceID: router.ID, BridgeID: "br-lan"}); err != nil {
		t.Fatal(err)
	}
	const mac = "06:77:88:99:aa:d2"
	station := discovery.Result{Source: model.SourceWireless, Kind: discovery.ResultLink, ObservedAt: time.Now().Add(-time.Minute),
		Link: &discovery.LinkObservation{RemoteMAC: mac, Interface: "wlan0", LinkType: model.EdgeTypeWirelessAssoc, Extra: map[string]string{"frequency_mhz": "5180", "signal_dbm": "-51"}},
	}
	run := summary(station, fdbResult(mac, "br-lan", "wlan0"), fdbResult("02:11:22:33:44:b7", "br-lan", "wlan0"))
	run.Collectors = []discovery.RunResult{{Name: model.CollectorWireless, Status: model.JobCompleted}, {Name: model.CollectorBridgeFDB, Status: model.JobCompleted}}
	reconcileLocal(t, u, run)
	edges, err := store.ListEdges(database.EdgeFilter{Type: model.EdgeTypeWirelessAssoc})
	if err != nil || len(edges) != 1 || edges[0].DiscoverySource != model.SourceWireless || edges[0].SourceInterfaceID != "if-wlan0" || edges[0].Confidence != discovery.ConfidenceWireless {
		t.Fatalf("wireless edges %+v %v", edges, err)
	}
	edge := edges[0]
	ev, err := store.ListEvidence("edge", edge.ID)
	if err != nil || len(ev) != 1 || ev[0].Collector != model.CollectorWireless || !strings.Contains(ev[0].RawData, "-51 dBm") {
		t.Fatalf("wireless evidence %+v %v", ev, err)
	}
	g, err := NewBuilder(store).Build()
	if err != nil {
		t.Fatal(err)
	}
	if node := findNode(g, deviceNodeID(edge.TargetID)); node == nil || node.Parent != deviceNodeID(router.ID) {
		t.Fatalf("station was reparented %+v", node)
	}
	for _, tc := range []struct {
		source string
		status model.JobStatus
		want   int
	}{
		{model.CollectorSSDP, model.JobCompleted, 0},
		{model.CollectorWireless, model.JobFailed, 0},
		{model.CollectorWireless, model.JobCompleted, 1},
	} {
		res := reconcileLocal(t, u, &discovery.RunSummary{Collectors: []discovery.RunResult{{Name: tc.source, Status: tc.status}}})
		if res.EdgesUnverified != tc.want {
			t.Fatalf("stale count for %+v: %+v", tc, res)
		}
	}
	stale, err := store.GetEdge(edge.ID)
	if err != nil || !stale.Unverified {
		t.Fatalf("disappeared station %+v %v", stale, err)
	}
	if _, err := store.UpdateEdge(edge.ID, map[string]any{"locked": true, "label": "pinned"}); err != nil {
		t.Fatal(err)
	}
	reconcileLocal(t, u, run)
	locked, err := store.GetEdge(edge.ID)
	if err != nil || !locked.Locked || locked.Label != "pinned" || locked.Status != stale.Status {
		t.Fatalf("changed locked edge %+v %v", locked, err)
	}
}

func TestSSDPEvidenceForNewAndKnownAddresses(t *testing.T) {
	store := newTestStore(t)
	seedRouter(t, store)
	u := NewUpdateEngine(store, nil).WithIngestor(ingestorAdapter{device.New(store, nil)})
	ad := func(ip string) discovery.Result {
		return discovery.Result{Source: model.SourceSSDP, Kind: discovery.ResultAddress, ObservedAt: time.Now(),
			Address:    &discovery.AddressObservation{Address: ip, Interface: "br-lan", Family: model.AddressFamilyIPv4},
			Attributes: map[string]string{"service": "urn:schemas-upnp-org:device:MediaRenderer:1"}}
	}
	run := summary(neighResult("192.0.2.116", "02:11:22:33:44:b7", "br-lan", model.NeighborStale), ad("192.0.2.116"), ad("192.0.2.151"))
	if res := reconcileLocal(t, u, run); res.DevicesCreated != 2 || res.EdgesCreated != 0 {
		t.Fatalf("unexpected SSDP reconciliation %+v", res)
	}
	for _, address := range []string{"192.0.2.116", "192.0.2.151"} {
		dev, err := store.FindDeviceByAddress(model.AddressFamilyIPv4, address)
		if err != nil || dev.State != model.StateUnknown {
			t.Fatalf("device %v %v", dev, err)
		}
		ev, err := store.ListEvidence("device", dev.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range ev {
			if row.Collector == model.CollectorSSDP && strings.Contains(row.RawData, "MediaRenderer") {
				found = true
			}
			if row.EvidenceType == "reachability" {
				t.Fatal("SSDP is not a probe result")
			}
		}
		if !found {
			t.Errorf("missing SSDP evidence for %s: %v", address, ev)
		}
	}
}
