package onboarding

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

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
}
