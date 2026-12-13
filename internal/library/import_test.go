package library

import (
	"errors"
	"testing"
)

// otherSlotID resolves the same title's slot in the UHD library
// (the Movies template carries only the hd slot).
func otherSlotID(t *testing.T, w *s2World) SlotID {
	t.Helper()
	m, err := w.lib.AddMembership(t.Context(), MembershipRequest{LibraryID: w.libs["UHD"], MetadataID: "tmdb:603", Kind: "movie", Name: "Synthetic Movie A"})
	if err != nil {
		t.Fatal(err)
	}
	return m.SlotIDs[0]
}

func TestImportUntrackedFileRecordsNoAcquisition(t *testing.T) {
	w := newS2World(t)
	ctx := t.Context()
	m, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Movies"], MetadataID: "tmdb:603", Kind: "movie", Name: "Synthetic Movie A"})
	if err != nil {
		t.Fatal(err)
	}
	rec := FileRecord{SlotID: m.SlotIDs[0], RootKey: "movies", RelativePath: "Synthetic Movie A/a.mkv", SizeBytes: 4096}
	before := acqCounts(t, w.db)
	receipt, err := w.lib.ImportUntrackedFile(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if receipt != "movies/Synthetic Movie A/a.mkv@4096" {
		t.Fatalf("receipt = %q", receipt)
	}
	after := acqCounts(t, w.db)
	if after["file"] != before["file"]+1 {
		t.Fatalf("file rows %d -> %d, want +1", before["file"], after["file"])
	}
	if after["acquisition"] != before["acquisition"] || after["download_slot"] != before["download_slot"] {
		t.Fatalf("untracked import invented provenance: %+v -> %+v", before, after)
	}
	// Replay: same receipt, no second row.
	again, err := w.lib.ImportUntrackedFile(ctx, rec)
	if err != nil || again != receipt {
		t.Fatalf("replay = %q, %v", again, err)
	}
	if got := acqCounts(t, w.db)["file"]; got != after["file"] {
		t.Fatalf("file rows after replay = %d, want %d", got, after["file"])
	}
	// Same path held by another slot refuses and writes nothing.
	other := FileRecord{SlotID: otherSlotID(t, w), RootKey: rec.RootKey, RelativePath: rec.RelativePath, SizeBytes: rec.SizeBytes}
	if _, err := w.lib.ImportUntrackedFile(ctx, other); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("cross-slot path = %v, want identity conflict", err)
	}
}

func TestImportTrackedFileRequiresAssociation(t *testing.T) {
	w := newS2World(t)
	ctx := t.Context()
	m, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Movies"], MetadataID: "tmdb:603", Kind: "movie", Name: "Synthetic Movie A"})
	if err != nil {
		t.Fatal(err)
	}
	slot := m.SlotIDs[0]
	rec := FileRecord{SlotID: slot, RootKey: "movies", RelativePath: "Synthetic Movie A/b.mkv", SizeBytes: 10}
	// No acquisition yet: refuse before any file effect.
	if _, err := w.lib.ImportTrackedFile(ctx, "qbit", releaseA, rec); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing acquisition = %v, want not found", err)
	}
	if got := acqCounts(t, w.db)["file"]; got != 0 {
		t.Fatalf("file rows = %d after refused tracked import, want 0", got)
	}
	// Acquisition for a different slot: wrong association refuses.
	mustRequest(t, w.lib, AcquisitionRequest{ClientID: "qbit", ReleaseKey: releaseA, Slots: []SlotID{otherSlotID(t, w)}})
	if _, err := w.lib.ImportTrackedFile(ctx, "qbit", releaseA, rec); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("wrong-slot association = %v, want identity conflict", err)
	}
	if got := acqCounts(t, w.db)["file"]; got != 0 {
		t.Fatalf("file rows = %d after wrong-slot refusal, want 0", got)
	}
	// Correct association records and returns the receipt.
	mustRequest(t, w.lib, AcquisitionRequest{ClientID: "qbit", ReleaseKey: releaseA, Slots: []SlotID{slot}})
	receipt, err := w.lib.ImportTrackedFile(ctx, "qbit", releaseA, rec)
	if err != nil {
		t.Fatal(err)
	}
	if receipt != "movies/Synthetic Movie A/b.mkv@10" {
		t.Fatalf("receipt = %q", receipt)
	}
	requireFileRows(t, w.db, []string{fileRow(rec)})
}
