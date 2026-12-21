package database

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/model"
)

func TestActiveAddressesByDeviceMatchesSingleQueries(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()
	ids := make([]string, 401)
	for i := range ids {
		ids[i] = fmt.Sprintf("device-%03d", i)
	}
	// Exercise the first and last batches, and ensure another device's
	// address cannot leak into either batch.
	for i, id := range []string{ids[0], ids[400], "not-requested"} {
		if err := s.UpsertDevice(&model.Device{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
		for j, offset := range []time.Duration{-2 * time.Hour, -48 * time.Hour, -48 * time.Hour, -96 * time.Hour} {
			a := &model.DeviceAddress{DeviceID: id, Address: fmt.Sprintf("192.0.2.%d", 10*i+j+1),
				Family: model.AddressFamilyIPv4, Source: model.SourceARP, LastSeen: now.Add(offset), IsPrimary: j == 2}
			if j == 3 {
				a.Source = model.SourceManual
			}
			if err := s.UpsertAddress(a); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := s.ActiveAddressesByDevice(ids, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected two matching devices, got %v", got)
	}
	for _, id := range []string{ids[0], ids[400]} {
		want, err := s.ListActiveAddresses(id, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) != 3 || !reflect.DeepEqual(got[id], want) {
			t.Fatalf("%s: want %v, got %v", id, want, got[id])
		}
	}
}

func BenchmarkTopologyActiveAddresses(b *testing.B) {
	for _, count := range []int{19, 400} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			db, err := Open(filepath.Join(b.TempDir(), "bench.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = db.Close() })
			s := NewStore(db)
			now := time.Now().UTC()
			ids := make([]string, count)
			for i := range ids {
				id := fmt.Sprintf("device-%d", i)
				ids[i] = id
				if err := s.UpsertDevice(&model.Device{ID: id, Name: id}); err != nil {
					b.Fatal(err)
				}
				address := fmt.Sprintf("192.0.%d.%d", 2+i/250, 1+i%250)
				if err := s.UpsertAddress(&model.DeviceAddress{DeviceID: id, Family: model.AddressFamilyIPv4, Address: address, Source: model.SourceARP, LastSeen: now}); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("one-per-device", func(b *testing.B) {
				for b.Loop() {
					byDevice := make(map[string][]model.DeviceAddress, len(ids))
					for _, id := range ids {
						rows, err := s.ListActiveAddresses(id, now)
						if err != nil {
							b.Fatal(err)
						}
						byDevice[id] = rows
					}
					if len(byDevice) != count {
						b.Fatal("missing devices")
					}
				}
			})
			b.Run("batch", func(b *testing.B) {
				for b.Loop() {
					got, err := s.ActiveAddressesByDevice(ids, now)
					if err != nil {
						b.Fatal(err)
					}
					if len(got) != count {
						b.Fatal("missing devices")
					}
				}
			})
		})
	}
}
