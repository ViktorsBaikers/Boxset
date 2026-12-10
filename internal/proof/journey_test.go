package proof

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestJourney emits and re-validates the closed-9 host journey through the
// sole codec: every component boundary is independently set, then each
// required field is removed in the codec mutant table (contract_test.go).
func TestJourney(t *testing.T) {
	j := movieproof.FixtureJourney()
	if err := movieproof.ValidateJourney(j); err != nil {
		t.Fatal(err)
	}
	raw, err := movieproof.Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	back, err := movieproof.DecodeJourney(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := movieproof.Acceptance(back); err != nil {
		t.Fatal(err)
	}
	// Perfect aggregate with one missing assistance must fail acceptance.
	back.Components[6].Assistance = ""
	if err := movieproof.Acceptance(back); err == nil {
		t.Fatal("missing assistance accepted with perfect total")
	}
}

// TestMovieProfileScheduleIntegration exercises the fresh-install profile
// seam the journey's profile component stands on: a real store seeds the
// canonical profiles, a CAS edit advances revision/config, stale CAS refuses.
// The full add/RSS/poll schedule runs under MP-CHILD at MP-RUN admission.
func TestMovieProfileScheduleIntegration(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "proof.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }() // test cleanup
	if err := db.Write(ctx, func(tx *sql.Tx) error { return profile.Seed(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	var prof profile.Profile
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		prof, err = profile.Read(ctx, tx, "HD-1080p")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if prof.Name != "HD-1080p" || len(prof.Items) == 0 {
		t.Fatalf("seeded profile = %+v", prof)
	}
	max := int64(12000)
	var updated profile.Profile
	patch := profile.Patch{ExpectedRevision: prof.Revision, Cutoff: prof.Cutoff, SizeMinMiB: 600, SizeMaxMiB: &max, Items: prof.Items}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = profile.Update(ctx, tx, "HD-1080p", patch)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != prof.Revision+1 {
		t.Fatalf("revision %d -> %d", prof.Revision, updated.Revision)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := profile.Update(ctx, tx, "HD-1080p", patch)
		return err
	}); err == nil {
		t.Fatal("stale profile CAS accepted")
	}
}

func TestQbitImagePinBindsFixtureOrigin(t *testing.T) {
	b, err := os.ReadFile("qbit.image")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != movieproof.FixtureOrigin().ImageRef {
		t.Fatalf("qbit.image %q != FixtureOrigin().ImageRef %q", got, movieproof.FixtureOrigin().ImageRef)
	}
}
