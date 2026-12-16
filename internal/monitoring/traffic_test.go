package monitoring

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/model"
)

func TestTrafficObservations(t *testing.T) {
	root := t.TempDir()
	writeIface(t, root, "eth1", "1", "up", "1000")
	dir := filepath.Join(root, "eth1", "statistics")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	counters := func(rx, tx string) {
		t.Helper()
		for name, value := range map[string]string{"rx_bytes": rx, "tx_bytes": tx} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := testStore(t)
	e := NewEngine(s, nil, nil, nil, engineCfg())
	e.link.observer = newLinkObserverWithRoot(root, s, nil)
	counters("1024", "2048")
	e.observeLinks()
	initial := e.link.traffic["eth1"]
	if initial.start.rx != 1024 || initial.start.tx != 2048 {
		t.Fatalf("live counters = %+v", initial)
	}
	// Move the baseline back without sleeping. Repeated status reads should
	// return the current counters but never consume this interval.
	initial.start.at = initial.start.at.Add(-time.Minute)
	e.link.traffic["eth1"] = initial
	counters("7024", "5048")
	for range 2 {
		status, err := e.LinkStatus()
		if err != nil || len(status) != 1 || status[0].Interface.RXBytes != 7024 || status[0].Interface.TXBytes != 5048 {
			t.Fatalf("status = %+v, %v", status, err)
		}
	}
	if e.link.traffic["eth1"] != initial {
		t.Fatal("status API advanced scheduled baseline")
	}
	e.observeLinks()
	e.observeLinks()
	history, err := s.TrafficHistory(t.Context(), "eth1", initial.start.at, time.Now())
	if err != nil || len(history) != 1 || history[0].RXBPS <= 0 || history[0].RXBPS > 800 || history[0].TXBPS != history[0].RXBPS/2 {
		t.Fatalf("scheduled history = %+v, %v", history, err)
	}
	counters("invalid", "7000")
	e.observeLinks()
	if len(e.link.traffic) != 0 {
		t.Fatal("malformed counter retained as a valid baseline")
	}
}

func TestTrafficSamplingDiscontinuities(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	port := func(sec int, rx, tx uint64, index string) LinkStatus {
		return LinkStatus{Interface: model.NetworkInterface{
			Name: "eth1", LastSeen: start.Add(time.Duration(sec) * time.Second), RXBytes: rx, TXBytes: tx,
		}, countersOK: true, ifIndex: index}
	}
	var sampler trafficSampler
	sample := func(links ...LinkStatus) map[string]database.TrafficPoint {
		return sampler.sample(links, 30*time.Second)
	}
	for _, p := range []LinkStatus{
		port(0, 10, 10, "1"), port(30, 100, 50, "1"),
		port(60, 50, 100, "1"),  // RX reset above the start value
		port(120, 100, 0, "1"),  // TX reset
		port(180, 200, 10, "2"), // interface recreated
		port(360, 300, 10, "2"), // long pause
		port(300, 400, 10, "2"), // clock moved backwards
	} {
		if points := sample(p); len(points) != 0 {
			t.Fatalf("false interval at %+v: %+v", p, points)
		}
	}
	sample()
	if points := sample(port(360, 1000, 20, "2")); len(points) != 0 {
		t.Fatalf("missing port did not reset baseline: %+v", points)
	}
	if p := sample(port(420, 1000, 20, "2"))["eth1"]; p.IntervalMS != 60000 || p.RXBPS != 0 || p.TXBPS != 0 {
		t.Fatalf("idle interval = %+v", p)
	}
	const high uint64 = 1 << 63
	sample(port(450, high, high, "3"))
	p := sample(port(510, high+6000, high+15000, "3"))["eth1"]
	if p.RXBPS != 800 || p.TXBPS != 2000 {
		t.Fatalf("high unsigned counter lost precision: %+v", p)
	}
}

func TestPruneTrafficEventsEvidence(t *testing.T) {
	s := testStore(t)
	now := time.Now().UTC()
	cfg := engineCfg()
	cfg.Database.RetentionDays = 7
	cfg.Monitoring.Enabled = false
	for _, days := range []int{10, 2, 0} {
		at := now.AddDate(0, 0, -days)
		if err := s.SaveTraffic(map[string]database.TrafficPoint{"eth2": {Timestamp: at, IntervalMS: 60000}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveEvent(&model.NetworkEvent{EventType: model.EventLinkUp, Timestamp: at}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveEvidence(&model.DiscoveryEvidence{SubjectType: "device", SubjectID: "router", ObservedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	e := NewEngine(s, nil, nil, nil, cfg)
	if err := e.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if events, err := s.RecentEvents(10); err != nil || len(events) != 2 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	if evidence, err := s.ListEvidence("device", "router"); err != nil || len(evidence) != 2 {
		t.Fatalf("evidence = %+v, %v", evidence, err)
	}
	if pts, err := s.TrafficHistory(t.Context(), "eth2", now.AddDate(0, 0, -12), now); err != nil || len(pts) != 1 || pts[0].Timestamp.UnixMilli() != now.UnixMilli() {
		t.Fatalf("traffic = %+v, %v", pts, err)
	}
}
