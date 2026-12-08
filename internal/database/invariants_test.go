package database

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lanory/lanory/internal/model"
)

func newEvidenceStore(t *testing.T) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "evidence.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(db)
}

// TestEvidenceIsTruncated pins the storage/flash-wear rule from
// docs/architecture.md: raw collector output is capped at MaxRawDataBytes so a
// noisy command cannot grow the database on flash.
func TestEvidenceIsTruncated(t *testing.T) {
	store := newEvidenceStore(t)
	raw := strings.Repeat("x", MaxRawDataBytes*4)

	ev := &model.DiscoveryEvidence{
		Collector:    "test",
		SubjectType:  "device",
		SubjectID:    "d1",
		EvidenceType: "raw",
		RawData:      raw,
	}
	if err := store.SaveEvidence(ev); err != nil {
		t.Fatalf("save evidence: %v", err)
	}

	got, err := store.ListEvidence("device", "d1")
	if err != nil {
		t.Fatalf("list evidence: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d evidence rows, want 1", len(got))
	}
	if len(got[0].RawData) > MaxRawDataBytes+len("…[truncated]") {
		t.Fatalf("stored raw_data is %d bytes, above the %d-byte cap", len(got[0].RawData), MaxRawDataBytes)
	}
	if !strings.HasSuffix(got[0].RawData, "[truncated]") {
		t.Fatalf("truncated payload does not carry the truncation marker")
	}
}

// TestRandomisedMACHasReducedConfidence pins the identity rule from
// docs/architecture.md: a locally administered (randomised) MAC is recorded
// with reduced confidence and is never trusted as a long-lived identity.
func TestRandomisedMACHasReducedConfidence(t *testing.T) {
	for _, src := range []model.DiscoverySource{
		model.SourceDHCP, model.SourceARP, model.SourceNDP,
		model.SourceBridgeFDB, model.SourceLLDP, model.SourceMDNS, model.SourceManual,
	} {
		normal := IdentityConfidence(src, false)
		randomised := IdentityConfidence(src, true)
		want := normal * 0.6
		if diff := randomised - want; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("%s: randomised confidence %v, want %v (0.6 x %v)", src, randomised, want, normal)
		}
	}
}
