package proof

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/server"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// TestJourney emits and re-validates the closed-9 host journey through the
// sole codec: every component boundary is independently set, then each
// required field is removed in the codec mutant table (contract_test.go).
// proofCurrent is the inert CurrentAuthority for composition-only use: the
// cookie credential path rechecks against stored rows, never this bypass.
type proofCurrent struct{}

func (proofCurrent) CurrentBypass() (auth.BypassConfig, bool) {
	return auth.BypassConfig{Revision: 1, ValidatedConfigDigest: strings.Repeat("0", 64)}, true
}

func (proofCurrent) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return auth.ErrAutomationUnavailable
}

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
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "proof.db"), store.Options{})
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
	// Combined leg: the same store behind the real server composition. A
	// monitored movie on the updated profile is decided when the due sweep
	// fires the RSS schedule against a loopback fixture feed.
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	const setupToken = "proof-fixture-token-0123456789abcdef"
	if _, err := setup.Arm(ctx, setupToken); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(ctx, auth.Verifier(setupToken), "owner", "proof-owner-password-1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).InsertCurrentAuthConfiguration(ctx, storedb.InsertCurrentAuthConfigurationParams{
			ValidatedConfigDigest:  strings.Repeat("0", 64),
			PermissionConfigDigest: strings.Repeat("0", 64),
			IdentityConfigDigest:   strings.Repeat("0", 64),
			BypassConfigDigest:     strings.Repeat("0", 64),
		})
	}); err != nil {
		t.Fatal(err)
	}
	sess, _, _, err := setup.Sessions().Login(ctx, "owner", "proof-owner-password-1")
	if err != nil {
		t.Fatal(err)
	}
	actorCtx := auth.WithActor(ctx, auth.ActorOf(sess))
	effects, err := server.NewEffects(db, setup, server.ServeConfig{DataDir: dir, Version: "test", After: func(d time.Duration) <-chan time.Time {
		if d > 20*time.Millisecond {
			d = 20 * time.Millisecond
		}
		return time.After(d)
	}}, slog.New(slog.DiscardHandler), proofCurrent{})
	if err != nil {
		t.Fatal(err)
	}
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="size" value="2000000000"/><newznab:attr name="tmdbid" value="603"/></item>
</channel></rss>`
	var served atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		_, _ = fmt.Fprint(w, feed)
	}))
	defer peer.Close()
	saved, err := effects.Indexer.Save(actorCtx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	in := indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	if saved, err = effects.Indexer.Save(actorCtx, in); err != nil {
		t.Fatal(err)
	}
	var titleID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','Good Movie')`)
		if err != nil {
			return err
		}
		if titleID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', ?, 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID, updated.Name)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// AC-028 profile leg: the same release is decided under the updated
	// profile (600MiB floor) and the seeded profile (500MiB floor); the
	// size trace must differ. A 550MiB release sits between the floors.
	// Poll coalescing is not exercised here: this harness has no RSS poll
	// driver, so only the profile boundary is asserted.
	{
		parser, err := parse.NewParser(parse.Options{})
		if err != nil {
			t.Fatal(err)
		}
		engine := decision.NewEngine(parser, nil)
		release := decision.Release{
			Ref: "ac028-leg", Title: "Good.Movie.2024.1080p", Protocol: "usenet",
			SizeBytes: 550 * 1024 * 1024,
		}
		sizeOutcome := func(result decision.Result) decision.Outcome {
			for _, trace := range result.Traces {
				if trace.SpecType == decision.SpecSize {
					return trace.Outcome
				}
			}
			return ""
		}
		var updatedOutcome, seededOutcome decision.Outcome
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			result, err := engine.Decide(ctx, tx, decision.DecideRequest{TitleID: titleID, Releases: []decision.Release{release}})
			if err != nil {
				return err
			}
			updatedOutcome = sizeOutcome(result)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		var seeded profile.Profile
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			seeded, err = profile.Update(ctx, tx, "HD-1080p", profile.Patch{
				ExpectedRevision: updated.Revision, Cutoff: prof.Cutoff,
				SizeMinMiB: prof.SizeMinMiB, SizeMaxMiB: prof.SizeMaxMiB, Items: prof.Items,
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			result, err := engine.Decide(ctx, tx, decision.DecideRequest{TitleID: titleID, Releases: []decision.Release{release}})
			if err != nil {
				return err
			}
			seededOutcome = sizeOutcome(result)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := profile.Update(ctx, tx, "HD-1080p", profile.Patch{
				ExpectedRevision: seeded.Revision, Cutoff: updated.Cutoff,
				SizeMinMiB: updated.SizeMinMiB, SizeMaxMiB: updated.SizeMaxMiB, Items: updated.Items,
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if updatedOutcome != decision.TraceReject || seededOutcome != decision.TraceAccept {
			t.Fatalf("AC-028 size trace updated=%q seeded=%q, want reject/accept", updatedOutcome, seededOutcome)
		}
	}
	// The due sweep fires this schedule row; SeedRSSSchedule only runs at
	// composition for pre-existing sources, so the row is written here.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO schedule (name, kind, rule, interval_s, next_due_at) VALUES (?, ?, 'interval', 1800, ?) ON CONFLICT(name) DO UPDATE SET next_due_at = excluded.next_due_at`,
			server.KindIndexerRSS, server.KindIndexerRSS, time.Now().Add(-time.Minute).Unix())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if err := effects.Jobs.Start(runCtx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		_ = effects.Jobs.Stop(stopCtx)
	}()
	effects.Jobs.Wake()
	deadline := time.Now().Add(30 * time.Second)
	// The AC-028 leg already committed decision passes for this title;
	// the sweep must add one more.
	var baseline int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass WHERE title_id = ?`, titleID).Scan(&baseline)
	}); err != nil {
		t.Fatal(err)
	}
	var passes int
	for {
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass WHERE title_id = ?`, titleID).Scan(&passes)
		}); err != nil {
			t.Fatal(err)
		}
		if passes > baseline {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("due RSS sweep made no decision pass (peer hits=%d)", served.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if served.Load() == 0 {
		t.Fatal("due RSS sweep never reached the fixture feed")
	}
	var releases int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM release_cache WHERE source_id = ?`, int64(saved.ID)).Scan(&releases)
	}); err != nil {
		t.Fatal(err)
	}
	if releases != 1 {
		t.Fatalf("retained releases = %d, want the one fixture release", releases)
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
