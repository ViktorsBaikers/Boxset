package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestAnimeLoadedPublication drives one real verified anime publication
// (the common placer, receipt included) and then proves local convergence
// over the same root through complete verification passes: the first pass
// sees the published file as added, a duplicate pass over unchanged work
// (including a same-path rename) stats everything and probes nothing, and
// an in-place edit revalidates exactly that path. The consumptive G15
// numeric cohorts are separately admitted and not claimed here.
func TestAnimeLoadedPublication(t *testing.T) {
	ctx := t.Context()
	b, root, accepted, policy := animeImportFixture(t)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	b.Files = files.New(db, files.Config{})

	name := "Yozakura-san_Chi_no_Daisakusen_2nd_Season_Part_2_[01].mkv"
	good := animeWriteMember(t, root, 1, name, "cour-episode-bytes")
	ref, corr := animeRefFor("anidb_cour", "part2", "1", 101)
	heldMember := animeWriteMember(t, root, 2, "absolute-episode.mkv", "absolute-bytes")
	heldRef, _ := animeRefFor("absolute", "part2", "14", 102)

	results, err := ImportAnimeMembers(ctx, b, policy, accepted, []AnimeImportMember{
		{Member: good, Reference: ref},
		{Member: heldMember, Reference: heldRef},
	}, []library.Correspondence{corr}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts := AnimeStageCountsOf(results)
	if counts != (AnimeStageCounts{Members: 2, Published: 1, Held: 1, Receipts: 1}) {
		t.Fatalf("stage counts = %+v, want 2 members / 1 published / 1 held / 1 receipt", counts)
	}
	dest := filepath.Join(root, filepath.FromSlash(results[0].Destination))

	first, err := VerifyAnimeRoot(ctx, b, root)
	if err != nil {
		t.Fatal(err)
	}
	if AnimeConverged(first) {
		t.Fatalf("first pass over a just-published root converged: %+v", first)
	}
	found := false
	for _, rel := range first.Added {
		if filepath.Clean(rel) == filepath.Clean(results[0].Destination) {
			found = true
		}
	}
	if !found {
		t.Fatalf("first pass added = %v, want published destination %q", first.Added, results[0].Destination)
	}

	dup, err := VerifyAnimeRoot(ctx, b, root)
	if err != nil {
		t.Fatal(err)
	}
	if !AnimeConverged(dup) || dup.ProbeSkipped != dup.Enumerated || dup.Enumerated == 0 {
		t.Fatalf("duplicate pass = %+v, want converged with every entry probe-skipped", dup)
	}

	// Same-path rename: the path bytes do not change, so the work settles.
	if err := os.Rename(dest, dest); err != nil {
		t.Fatal(err)
	}
	same, err := VerifyAnimeRoot(ctx, b, root)
	if err != nil {
		t.Fatal(err)
	}
	if !AnimeConverged(same) {
		t.Fatalf("same-path rename pass = %+v, want converged", same)
	}

	// In-place edit: the edited paths revalidate on the next pass.
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("-edited"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	changed, err := VerifyAnimeRoot(ctx, b, root)
	if err != nil {
		t.Fatal(err)
	}
	// The placer hardlinks source and destination on one filesystem, so
	// the in-place edit stats as changed at both paths; the published
	// destination must be among them and each change must be probed.
	edited := false
	for _, rel := range changed.Changed {
		if filepath.Clean(rel) == filepath.Clean(results[0].Destination) {
			edited = true
		}
	}
	if AnimeConverged(changed) || !edited {
		t.Fatalf("in-place edit pass = %+v, want published destination %q changed", changed, results[0].Destination)
	}
	if changed.Probed != int64(len(changed.Changed)) {
		t.Fatalf("in-place edit probed = %d, want %d (one per changed path)", changed.Probed, len(changed.Changed))
	}

	// The revalidated state settles again on the next duplicate pass.
	settled, err := VerifyAnimeRoot(ctx, b, root)
	if err != nil {
		t.Fatal(err)
	}
	if !AnimeConverged(settled) {
		t.Fatalf("post-edit duplicate pass = %+v, want converged", settled)
	}
}
