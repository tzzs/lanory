package database

import (
	"testing"
	"time"
)

func TestTrafficBatchAtomicAndTimeBounds(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	good := TrafficPoint{Timestamp: now, IntervalMS: 60000, RXBPS: 21.5, TXBPS: 1}
	if err := s.SaveTraffic(map[string]TrafficPoint{"eth1": good, "eth2": {Timestamp: now, IntervalMS: -1}}); err == nil {
		t.Fatal("invalid interval accepted")
	}
	for _, minutes := range []int{0, -1, 1, -2} {
		point := good
		point.Timestamp = now.Add(time.Duration(minutes) * time.Minute)
		if err := s.SaveTraffic(map[string]TrafficPoint{"eth1": point, "br-lan": point}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.TrafficHistory(t.Context(), "eth1", now.Add(-time.Minute), now)
	if err != nil || len(got) != 2 || !got[0].Timestamp.Before(now) || got[1] != good {
		t.Fatalf("ordered bounds = %+v, %v", got, err)
	}
}
