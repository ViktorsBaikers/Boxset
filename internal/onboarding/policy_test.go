package onboarding

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestOnboardingPolicy proves the recipe the onboarding quality step saves
// is the ordinary canonical profile, unchanged across a store reopen: the
// edit is applied under its expected revision through profile.Update, and
// after closing and reopening the same data file (plus a Seed no-op) the
// reloaded profile carries the edited order, cutoff, size bound and newer
// revision. A save carrying the pre-edit revision still refuses as stale.
func TestOnboardingPolicy(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")

	db, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var edited profile.Profile
	var wantOrder []string
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := profile.Seed(ctx, tx); err != nil {
			return err
		}
		p, err := profile.Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		// Move the last quality to the front and make it the cutoff.
		items := append([]profile.Item{p.Items[len(p.Items)-1]}, p.Items[:len(p.Items)-1]...)
		for i := range items {
			items[i].Position = int64(i + 1)
		}
		max := int64(12000)
		updated, err := profile.Update(ctx, tx, "HD-1080p", profile.Patch{
			ExpectedRevision: p.Revision,
			Cutoff:           items[0].Quality,
			SizeMinMiB:       600,
			SizeMaxMiB:       &max,
			Items:            items,
		})
		if err != nil {
			return err
		}
		edited = updated
		for _, item := range items {
			wantOrder = append(wantOrder, item.Quality)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.Write(ctx, func(tx *sql.Tx) error {
		// Seeding over an edited profile is a no-op: defaults never
		// overwrite the saved recipe.
		if err := profile.Seed(ctx, tx); err != nil {
			return err
		}
		p, err := profile.Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		if p.Revision != edited.Revision || p.Cutoff != edited.Cutoff || p.SizeMinMiB != 600 ||
			p.SizeMaxMiB == nil || *p.SizeMaxMiB != 12000 {
			t.Fatalf("reloaded profile = %+v, want edited revision/cutoff/sizes", p)
		}
		if len(p.Items) != len(wantOrder) {
			t.Fatalf("reloaded items = %d, want %d", len(p.Items), len(wantOrder))
		}
		for i, item := range p.Items {
			if item.Quality != wantOrder[i] {
				t.Fatalf("reloaded order[%d] = %q, want %q (all %+v)", i, item.Quality, wantOrder[i], p.Items)
			}
		}
		// The pre-edit revision is stale now and must refuse.
		_, err = profile.Update(ctx, tx, "HD-1080p", profile.Patch{
			ExpectedRevision: edited.Revision - 1,
			Cutoff:           p.Cutoff,
			SizeMinMiB:       p.SizeMinMiB,
			SizeMaxMiB:       p.SizeMaxMiB,
			Items:            p.Items,
		})
		if !errors.As(err, new(*profile.RevisionConflict)) {
			t.Fatalf("stale save err = %v, want RevisionConflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	marker(t, "M14-Q1-PASS")
}

// TestOnboardingComparison proves the reachable part of the comparison:
// the identical captured candidate slice, in the same order, ranked under
// the current and a proposed profile by the pure Engine.Rank seam changes
// its winner, leaves the captured slice untouched, and persists nothing —
// no decision pass row and no profile revision move. Rank is the only
// pure dual-pass seam today: decision.Compare, the shared comparison
// admission lease and the generated comparison operation do not exist yet
// (checkpoint), so spec-level re-evaluation under both policies stays
// blocked on that producer and is not claimed here.
func TestOnboardingComparison(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	var current profile.Profile
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := profile.Seed(ctx, tx); err != nil {
			return err
		}
		p, err := profile.Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		current = p
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Proposed recipe differs only in size bounds: its midpoint is
	// 600MiB where the current 500..20000MiB midpoint is 10250MiB.
	proposedMax := int64(1100)
	proposed := current
	proposed.SizeMinMiB = 100
	proposed.SizeMaxMiB = &proposedMax

	release := func(ref string, sizeMiB int64) decision.Release {
		return decision.Release{
			Ref: ref, Protocol: "usenet", IndexerPriority: 1,
			Seeders: 10, AgeDays: 5, SizeBytes: sizeMiB * 1024 * 1024,
		}
	}
	// One capture, fixed order: identical facts feed both passes. Every
	// earlier tie-break is equal, so only size closeness to each
	// profile midpoint separates the two accepted candidates.
	captured := []decision.Candidate{
		{Release: release("small", 500), Outcome: decision.OutcomeAccepted, QualityIndex: 3},
		{Release: release("large", 19000), Outcome: decision.OutcomeAccepted, QualityIndex: 3},
		{Release: release("undecided", 800), Outcome: decision.OutcomeReview, QualityIndex: 3},
	}
	wantCapture := append([]decision.Candidate(nil), captured...)

	engine := decision.NewEngine(nil, nil)
	winner := func(ranked []decision.Candidate) string {
		for _, c := range ranked {
			if c.Rank != nil && *c.Rank == 1 {
				return c.Release.Ref
			}
		}
		return ""
	}
	// Current midpoint 10250MiB: large (8750 away) beats small (9750).
	if got := winner(engine.Rank(captured, current)); got != "large" {
		t.Fatalf("current winner = %q, want large", got)
	}
	// Proposed midpoint 600MiB: small (100 away) beats large.
	if got := winner(engine.Rank(captured, proposed)); got != "small" {
		t.Fatalf("proposed winner = %q, want small", got)
	}
	// The capture itself is immutable input: both passes ranked copies.
	for i := range captured {
		got, want := captured[i], wantCapture[i]
		if got.Release != want.Release || got.Outcome != want.Outcome || got.Rank != nil {
			t.Fatalf("capture[%d] mutated = %+v, want %+v", i, got, want)
		}
	}
	// Zero effects: no pass persisted, saved profile untouched.
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var passes int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass`).Scan(&passes); err != nil {
			return err
		}
		if passes != 0 {
			t.Fatalf("decision_pass rows = %d, want 0 after comparison", passes)
		}
		p, err := profile.Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		if p.Revision != current.Revision {
			t.Fatalf("profile revision = %d, want unchanged %d", p.Revision, current.Revision)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	marker(t, "M14-Q2-PASS")
}
