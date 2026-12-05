package profile

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func openProfileStore(t *testing.T) (*store.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

// exactSeed is one accepted profile's fully expected row.
type exactSeed struct {
	cutoff     string
	sizeMinMiB int64
	sizeMaxMiB *int64
	allowed    func(position int64) bool
}

var seedExpectations = map[string]exactSeed{
	"any":        {"bluray-720p", 0, nil, func(int64) bool { return true }},
	"HD-1080p":   {"bluray-1080p", 500, ptr(int64(20000)), func(position int64) bool { return position >= 10 }},
	"HD-720p/SD": {"bluray-720p", 200, ptr(int64(8000)), func(position int64) bool { return position <= 9 }},
}

func assertExactProfiles(t *testing.T, profiles []Profile) {
	t.Helper()
	if len(profiles) != len(seedExpectations) {
		t.Fatalf("profiles = %d, want %d", len(profiles), len(seedExpectations))
	}
	byName := make(map[string]Profile, len(profiles))
	for _, p := range profiles {
		byName[p.Name] = p
	}
	for name, want := range seedExpectations {
		p, ok := byName[name]
		if !ok {
			t.Fatalf("seed %q missing from %v", name, byName)
		}
		if p.Cutoff != want.cutoff || p.SizeMinMiB != want.sizeMinMiB {
			t.Fatalf("%s cutoff=%q sizeMin=%d, want %q and %d", name, p.Cutoff, p.SizeMinMiB, want.cutoff, want.sizeMinMiB)
		}
		if (p.SizeMaxMiB == nil) != (want.sizeMaxMiB == nil) || (p.SizeMaxMiB != nil && *p.SizeMaxMiB != *want.sizeMaxMiB) {
			t.Fatalf("%s sizeMax=%v, want %v", name, p.SizeMaxMiB, want.sizeMaxMiB)
		}
		if len(p.Items) != len(canonicalQualities) {
			t.Fatalf("%s items = %d, want %d", name, len(p.Items), len(canonicalQualities))
		}
		for i, item := range p.Items {
			position := int64(i + 1)
			if item.Quality != canonicalQualities[i] || item.Position != position || item.Allowed != want.allowed(position) || item.CustomFormatScore != 0 {
				t.Fatalf("%s item %d = %+v, want quality %q position %d allowed %v score 0", name, i, item, canonicalQualities[i], position, want.allowed(position))
			}
		}
	}
}

func readProfiles(t *testing.T, db *store.DB) []Profile {
	t.Helper()
	var profiles []Profile
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		profiles, err = List(t.Context(), tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return profiles
}

func TestProfileSeedReadAndEdit(t *testing.T) {
	ctx := context.Background()
	db, _ := openProfileStore(t)

	// The migration seeds the accepted profiles; Seed preserves them.
	if err := db.Write(ctx, func(tx *sql.Tx) error { return Seed(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	assertExactProfiles(t, readProfiles(t, db))

	// A second Seed over edited rows is a no-op: the edit survives.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		ref, err := ReadReference(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		if ref.ID <= 0 || ref.Revision != 1 || ref.Name != "HD-1080p" {
			t.Fatalf("reference = %+v", ref)
		}
		p, err := Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		max := int64(12000)
		updated, err := Update(ctx, tx, "HD-1080p", Patch{
			ExpectedRevision: p.Revision,
			Cutoff:           p.Items[len(p.Items)-1].Quality,
			SizeMinMiB:       600,
			SizeMaxMiB:       &max,
			Items:            p.Items,
		})
		if err != nil {
			return err
		}
		if updated.Revision != p.Revision+1 || updated.Cutoff != p.Items[len(p.Items)-1].Quality || updated.SizeMinMiB != 600 || updated.SizeMaxMiB == nil || *updated.SizeMaxMiB != 12000 {
			t.Fatalf("updated = %+v", updated)
		}
		return Seed(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		p, err := Read(ctx, tx, "HD-1080p")
		if err != nil {
			return err
		}
		if p.Revision != 2 || p.SizeMinMiB != 600 || p.SizeMaxMiB == nil || *p.SizeMaxMiB != 12000 {
			t.Fatalf("edit not preserved across Seed: %+v", p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A stale expected revision, an invalid cutoff and an unknown quality are
	// refused without a second write.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		p, err := Read(ctx, tx, "HD-720p/SD")
		if err != nil {
			return err
		}
		_, err = Update(ctx, tx, "HD-720p/SD", Patch{
			ExpectedRevision: p.Revision + 1,
			Cutoff:           p.Cutoff,
			Items:            p.Items,
		})
		if !errors.As(err, new(*RevisionConflict)) {
			return errors.New("stale revision accepted")
		}
		_, err = Update(ctx, tx, "HD-720p/SD", Patch{
			ExpectedRevision: p.Revision,
			Cutoff:           "not-a-quality",
			Items:            p.Items,
		})
		if !errors.Is(err, ErrProfileInvalid) {
			return errors.New("invalid cutoff accepted")
		}
		unknown := append([]Item(nil), p.Items...)
		unknown[0].Quality = "dvdrip"
		_, err = Update(ctx, tx, "HD-720p/SD", Patch{
			ExpectedRevision: p.Revision,
			Cutoff:           p.Cutoff,
			Items:            unknown,
		})
		if !errors.Is(err, ErrProfileInvalid) {
			return errors.New("unknown quality accepted")
		}
		return Seed(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}

	// Deleting the banded profiles and reseeding restores the exact accepted rows,
	// including both allowed bands.
	restoreDB, path := openProfileStore(t)
	if err := restoreDB.Write(ctx, func(tx *sql.Tx) error {
		for _, name := range []string{"HD-1080p", "HD-720p/SD"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM profile WHERE name = ?", name); err != nil {
				return err
			}
		}
		return Seed(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	assertExactProfiles(t, readProfiles(t, restoreDB))

	// The restored rows survive close and reopen.
	if err := restoreDB.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Write(ctx, func(tx *sql.Tx) error { return Seed(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	profiles := readProfiles(t, reopened)
	assertExactProfiles(t, profiles)
	if got := profiles[1].Name; got != "HD-1080p" {
		t.Fatalf("reopened order starts %q", got)
	}
}

func TestProfileEditRejectsUnknownQuality(t *testing.T) {
	ctx := context.Background()
	db, _ := openProfileStore(t)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		p, err := Read(ctx, tx, "any")
		if err != nil {
			return err
		}
		items := append([]Item(nil), p.Items...)
		items[0].Quality = "dvdrip"
		_, err = Update(ctx, tx, "any", Patch{ExpectedRevision: p.Revision, Cutoff: p.Cutoff, Items: items})
		return err
	}); !errors.Is(err, ErrProfileInvalid) {
		t.Fatalf("unknown quality = %v, want ErrProfileInvalid", err)
	}
}

// TestProfileEditValidationBoundaries exercises every shape validate refuses
// before the profile row changes: an empty or over-bound item list, a negative
// minimum, a maximum below the minimum and a duplicate quality.
func TestProfileEditValidationBoundaries(t *testing.T) {
	ctx := context.Background()
	db, _ := openProfileStore(t)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		p, err := Read(ctx, tx, "any")
		if err != nil {
			return err
		}
		tooMany := make([]Item, 0, 501)
		for range 501 {
			tooMany = append(tooMany, p.Items[0])
		}
		duplicate := append([]Item(nil), p.Items...)
		duplicate[1].Quality = duplicate[0].Quality
		over := int64(100)
		for _, tc := range []struct {
			name  string
			min   int64
			max   *int64
			items []Item
		}{
			{"empty items", 0, nil, nil},
			{"over 500 items", 0, nil, tooMany},
			{"negative minimum", -1, nil, p.Items},
			{"maximum below minimum", 200, &over, p.Items},
			{"duplicate quality", 0, nil, duplicate},
		} {
			_, err := Update(ctx, tx, "any", Patch{ExpectedRevision: p.Revision, Cutoff: p.Cutoff, SizeMinMiB: tc.min, SizeMaxMiB: tc.max, Items: tc.items})
			if !errors.Is(err, ErrProfileInvalid) {
				t.Fatalf("%s = %v, want ErrProfileInvalid", tc.name, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
