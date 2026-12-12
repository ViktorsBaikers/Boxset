package library

import (
	"errors"
	"testing"
)

// TestLibraryAction proves the browse/bulk path shares the one explicit
// policy writer: a batch containing an ordinary unmonitor or a stale
// revision refuses as a whole before any slot changes, while a valid batch
// advances each addressed slot exactly once.
func TestLibraryAction(t *testing.T) {
	ctx := t.Context()
	w := newS2World(t)
	movies, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: versionReq(50), Settings: m05Settings("SelMovies")})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatal(err)
	}
	s1, s2 := m1.SlotIDs[0], m1.SlotIDs[1]
	orig1, err := w.lib.ReadVersion(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	orig2, err := w.lib.ReadVersion(ctx, s2)
	if err != nil {
		t.Fatal(err)
	}

	// A batch with one unmonitor refuses whole: slot1 must not change.
	_, err = w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(51), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(52), ExpectedRevision: 1, Monitored: new(false)}},
	})
	if !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("bulk unmonitor err = %v, want ErrRetirementRequired", err)
	}
	got1, _ := w.lib.ReadVersion(ctx, s1)
	got2, _ := w.lib.ReadVersion(ctx, s2)
	if got1.Policy.Revision != 1 || got1.Policy.Label != orig1.Policy.Label || got2.Policy.Revision != 1 {
		t.Fatalf("refused batch mutated: s1 %+v s2 %+v", got1.Policy, got2.Policy)
	}

	// A batch with one stale revision refuses whole.
	_, err = w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(53), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(54), ExpectedRevision: 9, Label: new("bulk two")}},
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("bulk stale err = %v, want ErrRevisionConflict", err)
	}
	got1, _ = w.lib.ReadVersion(ctx, s1)
	if got1.Policy.Revision != 1 {
		t.Fatalf("stale batch mutated slot1: %+v", got1.Policy)
	}

	// A valid batch applies each item once at its next revision.
	out, err := w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(55), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(56), ExpectedRevision: 1, Label: new("bulk two")}},
	})
	if err != nil {
		t.Fatalf("valid batch: %v", err)
	}
	if len(out) != 2 || out[0].Policy.Revision != 2 || out[1].Policy.Revision != 2 ||
		out[0].Policy.Label != "bulk one" || out[1].Policy.Label != "bulk two" {
		t.Fatalf("batch out = %+v", out)
	}
	// Keys and identity are untouched by bulk edits.
	if out[0].Policy.Key != orig1.Policy.Key || out[1].Policy.Key != orig2.Policy.Key ||
		out[0].Policy.TitleID != orig1.Policy.TitleID {
		t.Fatalf("batch identity drift: %+v / %+v", out[0].Policy, out[1].Policy)
	}
}
