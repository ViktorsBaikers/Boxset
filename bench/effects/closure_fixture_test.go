//go:build !race

package main

// The AC-038 fixture proof. The full seed runs without -race on purpose: it is
// a scale/feasibility witness, not a race detector subject.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	acceptedClosureSeedBudget = 480 * time.Second
	acceptedClosureSeedMemory = 2 << 30
)

var (
	closureFixtureOnce sync.Once
	closureFixtureDir  string
	closureCached      closureFixture
	closureFixtureErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if closureFixtureDir != "" {
		_ = os.RemoveAll(closureFixtureDir)
	}
	os.Exit(code)
}

// sharedClosureFixture seeds the full fixture once per test invocation, so the
// full-scale and list oracles reconcile the same verified closed snapshot.
func sharedClosureFixture(t *testing.T) closureFixture {
	t.Helper()
	closureFixtureOnce.Do(func() {
		dir, err := os.MkdirTemp("", "boxset-closure-fixture-")
		if err != nil {
			closureFixtureErr = err
			return
		}
		closureFixtureDir = dir
		closureCached, closureFixtureErr = seedClosureFixture(context.Background(), dir)
	})
	if closureFixtureErr != nil {
		t.Fatalf("seed closure fixture: %v", closureFixtureErr)
	}
	return closureCached
}

func TestClosureFixtureFullScale(t *testing.T) {
	f := sharedClosureFixture(t)
	if f.Elapsed > acceptedClosureSeedBudget {
		t.Fatalf("seed took %s, over the %s budget", f.Elapsed, acceptedClosureSeedBudget)
	}
	if f.PeakBytes > acceptedClosureSeedMemory {
		t.Fatalf("seed peak was %d bytes, over the %d byte ceiling", f.PeakBytes, acceptedClosureSeedMemory)
	}
	t.Logf("CLOSURE-FIXTURE titles=%d movies=%d series=%d episodes=%d slot_episodes=%d aliases=%d memberships=%d history=%d releases=%d replays=%d digest=%s seed_elapsed_ns=%d peak_rss_bytes=%d snapshot_bytes=%d",
		len(f.Titles), closureMovies, closureSeries, closureEpisodes, closureSlotEpisodes,
		closureAliases, closureMemberships, closureHistory, closureReleases, f.Replays,
		f.Digest, f.Elapsed.Nanoseconds(), f.PeakBytes, f.Bytes)
	if f.Replays != closureMemberships/closureReplayEvery {
		t.Fatalf("replayed %d memberships, want %d", f.Replays, closureMemberships/closureReplayEvery)
	}
	assertClosureManifestRecipe(t, f.Dir, f)

	t.Run("digest changes with each domain table", func(t *testing.T) {
		mutations := map[string]func(context.Context, *sql.Tx) error{
			"boxset_schema_hash": func(ctx context.Context, tx *sql.Tx) error {
				var version int64
				var original string
				if err := tx.QueryRowContext(ctx, `SELECT version, sha256 FROM boxset_schema_hash ORDER BY version LIMIT 1`).Scan(&version, &original); err != nil {
					return err
				}
				queries := []string{
					`PRAGMA user_version`,
					`SELECT group_concat(version, ',') FROM (SELECT version FROM boxset_schema_hash ORDER BY version)`,
					`SELECT group_concat(version_id || ':' || is_applied, ',') FROM (SELECT version_id, is_applied FROM goose_db_version ORDER BY version_id, is_applied)`,
					`SELECT group_concat(name || ':' || revision, ',') FROM (SELECT name, revision FROM collection_revision ORDER BY name)`,
				}
				before := make([]string, len(queries))
				for i, query := range queries {
					if err := tx.QueryRowContext(ctx, query).Scan(&before[i]); err != nil {
						return err
					}
				}
				replacement := strings.Repeat("a", 64)
				if replacement == original {
					replacement = strings.Repeat("b", 64)
				}
				res, err := tx.ExecContext(ctx, `UPDATE boxset_schema_hash SET sha256 = ? WHERE version = ?`, replacement, version)
				if err != nil {
					return err
				}
				if n, err := res.RowsAffected(); err != nil || n != 1 {
					return fmt.Errorf("schema mutation affected %d rows, want 1: %v", n, err)
				}
				var changed string
				if err := tx.QueryRowContext(ctx, `SELECT sha256 FROM boxset_schema_hash WHERE version = ?`, version).Scan(&changed); err != nil {
					return err
				}
				if changed != replacement || changed == original {
					return fmt.Errorf("schema hash = %q, want changed value %q", changed, replacement)
				}
				for i, query := range queries {
					var after string
					if err := tx.QueryRowContext(ctx, query).Scan(&after); err != nil {
						return err
					}
					if after != before[i] {
						return fmt.Errorf("schema-only mutation changed %s: %q, want %q", query, after, before[i])
					}
				}
				return nil
			},
			"collection_revision": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list'`)
				return err
			},
			"title": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE title SET metadata_id = 'tvdb:digest-mutated' WHERE id = 1`)
				return err
			},
			"library": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE library SET name = 'digest-mutated' WHERE id = 1`)
				return err
			},
			"library_template": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE library_template SET is_primary = 0 WHERE library_id = 1 AND slot_key = 'hd'`)
				return err
			},
			"library_title": func(ctx context.Context, tx *sql.Tx) error {
				var revision int64
				if err := tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM library_title WHERE library_id = 1 AND title_id = 1`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE collection_revision SET revision = ? WHERE name = 'media-list'`, revision)
				return err
			},
			"slot": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE slot SET label = 'mutated' WHERE id = 1`)
				return err
			},
			"episode": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE episode SET number = 2 WHERE id = 1`)
				return err
			},
			"slot_episode": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE slot_episode SET state = 'on_disk' WHERE slot_id = 1 AND episode_id = 1`)
				return err
			},
			"alias_generation": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE alias_generation SET dataset = 'digest-mutated' WHERE id = 1`)
				return err
			},
			"title_alias": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE title_alias SET alias = 'digest alias mutated' WHERE id = 1`)
				return err
			},
			"title_rollup": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE title_rollup SET revision = revision + 1 WHERE title_id = 1 AND slot_id = 1`)
				return err
			},
			"bench_history": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE bench_history SET bytes = 1024 WHERE id = 1`)
				return err
			},
			"bench_release": func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE bench_release SET size_bytes = 2048 WHERE id = 1`)
				return err
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				small, err := store.Open(context.Background(), filepath.Join(dir, "sensitive.db"), store.Options{})
				if err != nil {
					t.Fatalf("open small store: %v", err)
				}
				defer func() { _ = small.Close() }()
				if err := (&closureSeeder{db: small}).createBenchTables(context.Background()); err != nil {
					t.Fatalf("bench tables: %v", err)
				}
				seedClosureDigestBase(t, small)
				base, err := closureFixtureDigest(context.Background(), small)
				if err != nil {
					t.Fatalf("base digest: %v", err)
				}
				if err := small.Write(context.Background(), func(tx *sql.Tx) error {
					return mutate(context.Background(), tx)
				}); err != nil {
					t.Fatalf("mutate %s: %v", name, err)
				}
				after, err := closureFixtureDigest(context.Background(), small)
				if err != nil {
					t.Fatalf("digest after %s: %v", name, err)
				}
				if after == base {
					t.Fatalf("a %s mutation did not move the digest", name)
				}
			})
		}
	})

	db := openClosureSnapshot(t, f)
	lib := library.New(db)
	count := func(query string) int64 {
		t.Helper()
		var n int64
		if err := db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(), query).Scan(&n)
		}); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}

	exact := map[string]int64{
		`SELECT count(*) FROM title`:                       closureTitles,
		`SELECT count(*) FROM library`:                     2,
		`SELECT count(*) FROM title WHERE kind = 'movie'`:  closureMovies,
		`SELECT count(*) FROM title WHERE kind = 'series'`: closureSeries,
		`SELECT count(*) FROM episode`:                     closureEpisodes,
		`SELECT count(*) FROM slot`:                        closureTitles * closureSlotPerTitle,
		`SELECT count(*) FROM slot_episode`:                closureSlotEpisodes,
		`SELECT count(*) FROM library_title`:               closureMemberships,
		`SELECT count(*) FROM bench_history`:               closureHistory,
		`SELECT count(*) FROM bench_release`:               closureReleases,
		`SELECT count(*) FROM title_alias a
			LEFT JOIN alias_generation g ON g.id = a.generation_id
			WHERE a.generation_id IS NULL OR g.state = 'active'`: closureAliases,
	}
	for query, want := range exact {
		if got := count(query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	literalTitles := []struct {
		metadata, kind, name string
	}{
		{"tvdb:closure-movie-00000", "movie", "Closure title 0000"},
		{"tvdb:closure-series-04999", "series", "Closure title 7499"},
	}
	for _, want := range literalTitles {
		var kind, name string
		if err := db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(), `SELECT kind, name FROM title WHERE metadata_id = ?`, want.metadata).Scan(&kind, &name)
		}); err != nil {
			t.Fatalf("literal title %s: %v", want.metadata, err)
		}
		if kind != want.kind || name != want.name {
			t.Errorf("literal title %s = %s/%q, want %s/%q", want.metadata, kind, name, want.kind, want.name)
		}
	}
	if got, want := count(`SELECT count(*) FROM library_title WHERE library_id = `+fmt.Sprint(int64(f.AllLibrary))), int64(closureTitles); got != want {
		t.Errorf("all-library memberships = %d, want %d", got, want)
	}
	if got, want := count(`SELECT count(*) FROM library_title WHERE library_id = `+fmt.Sprint(int64(f.EvenLibrary))), int64(closureTitles/2); got != want {
		t.Errorf("even-library memberships = %d, want %d", got, want)
	}
	if got, want := count(`SELECT count(DISTINCT name) FROM title`), int64(7_500); got != want {
		t.Errorf("distinct names = %d, want %d", got, want)
	}
	if got, want := count(`SELECT max(n) FROM (SELECT count(*) n FROM title GROUP BY name)`), int64(2); got != want {
		t.Errorf("largest duplicate name group = %d, want %d", got, want)
	}
	if got, want := count(`SELECT count(*) FROM (SELECT title_id FROM slot GROUP BY title_id HAVING count(*) <> 2)`), int64(0); got != want {
		t.Errorf("titles without two slots = %d, want %d", got, want)
	}
	if got, want := count(`SELECT count(*) FROM title_rollup`), int64(closureTitles*closureSlotPerTitle); got != want {
		t.Errorf("rollup rows = %d, want %d", got, want)
	}
	if got, want := count(`SELECT sum(episodes) FROM title_rollup`), int64(closureSlotEpisodes+2*closureMovies); got != want {
		t.Errorf("rollup episodes = %d, want %d", got, want)
	}
	if got, want := count(`SELECT sum(monitored) FROM title_rollup`), int64(closureSlotEpisodes+2*closureMovies); got != want {
		t.Errorf("rollup monitored = %d, want %d", got, want)
	}
	if got, want := count(`SELECT sum(missing) FROM title_rollup`), int64(closureSlotEpisodes+2*closureMovies); got != want {
		t.Errorf("rollup missing = %d, want %d", got, want)
	}
	if got, want := count(`SELECT sum(on_disk) FROM title_rollup`), int64(0); got != want {
		t.Errorf("rollup on_disk = %d, want %d", got, want)
	}

	assertClosureSkew(t, db, f)
	if err := reconcileClosureFixture(context.Background(), db, f); err != nil {
		t.Fatalf("reconcile reopened snapshot: %v", err)
	}

	// A replay through the surviving public owner converges: no new title,
	// slot or membership, and the logical digest does not move.
	first := f.Titles[0]
	res, err := lib.AddMembership(context.Background(), library.MembershipRequest{
		LibraryID: f.AllLibrary, MetadataID: first.MetadataID, Kind: first.Kind, Name: first.Name,
	})
	if err != nil {
		t.Fatalf("replay after reopen: %v", err)
	}
	if res.Created || res.TitleID != first.ID || !slices.Equal(res.SlotIDs, first.Slots) {
		t.Fatalf("replay diverged: %+v", res)
	}
	if got := count(`SELECT count(*) FROM library_title`); got != closureMemberships {
		t.Fatalf("replay changed memberships to %d, want %d", got, closureMemberships)
	}
	digest, err := closureFixtureDigest(context.Background(), db)
	if err != nil {
		t.Fatalf("digest after replay: %v", err)
	}
	if digest != f.Digest {
		t.Fatalf("replay moved the digest to %s, want %s", digest, f.Digest)
	}

	t.Run("digest excludes credentials and timestamps", func(t *testing.T) {
		dir := t.TempDir()
		small, err := store.Open(context.Background(), filepath.Join(dir, "small.db"), store.Options{})
		if err != nil {
			t.Fatalf("open small store: %v", err)
		}
		defer func() { _ = small.Close() }()
		if err := (&closureSeeder{db: small}).createBenchTables(context.Background()); err != nil {
			t.Fatalf("bench tables: %v", err)
		}
		before, err := closureFixtureDigest(context.Background(), small)
		if err != nil {
			t.Fatalf("digest before credentials: %v", err)
		}
		var usersRevision int64
		if err := small.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(), `SELECT revision FROM collection_revision WHERE name = 'users'`).Scan(&usersRevision)
		}); err != nil {
			t.Fatalf("read users revision: %v", err)
		}
		err = small.Write(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(context.Background(), `UPDATE installation SET install_id = 'ffffffffffff', created_at = created_at + 1000 WHERE id = 1`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(context.Background(), `INSERT INTO user (username, username_key, password_phc, role, created_at) VALUES ('closure', 'closure', 'x', 'admin', 1)`); err != nil {
				return err
			}
			// collection_revision is a hashed domain of its own; restore its
			// counter so only the excluded user values and timestamps differ.
			if _, err := tx.ExecContext(context.Background(), `UPDATE collection_revision SET revision = ? WHERE name = 'users'`, usersRevision); err != nil {
				return err
			}
			_, err := tx.ExecContext(context.Background(), `INSERT INTO secret (id, version, purpose, key_id, nonce, ciphertext, is_current, updated_at)
				VALUES (1, 1, 'closure', ?, x'000000000000000000000000', x'00000000000000000000000000000000', 1, 42)`,
				strings.Repeat("f", 64))
			return err
		})
		if err != nil {
			t.Fatalf("write credentials: %v", err)
		}
		after, err := closureFixtureDigest(context.Background(), small)
		if err != nil {
			t.Fatalf("digest after credentials: %v", err)
		}
		if before != after {
			t.Fatalf("digest moved from %s to %s on credentials/timestamps", before, after)
		}
	})
}

func TestClosureListOracle(t *testing.T) {
	f := sharedClosureFixture(t)
	db := openClosureSnapshot(t, f)
	lib := library.New(db)
	ctx := context.Background()

	combos := 0
	for _, libraryID := range []library.LibraryID{0, f.AllLibrary, f.EvenLibrary, 9_999} {
		for _, kind := range []string{"", "movie", "series"} {
			for _, sort := range []string{"", "id", "kind"} {
				for _, desc := range []bool{false, true} {
					for _, limit := range []int{0, 1, 50, 500} {
						want := closureOrdered(f, libraryID, kind, sort, desc)
						page, err := lib.List(ctx, library.ListQuery{
							Limit: limit, LibraryID: libraryID, Kind: kind, Sort: sort, Desc: desc,
						})
						if err != nil {
							t.Fatalf("List(%d,%q,%q,%t,%d): %v", libraryID, kind, sort, desc, limit, err)
						}
						wantLimit := limit
						if wantLimit == 0 {
							wantLimit = 50
						}
						assertClosurePage(t, page, want, wantLimit)
						combos++
					}
				}
			}
		}
	}

	walks := []struct {
		name      string
		libraryID library.LibraryID
		kind      string
		sort      string
		desc      bool
		limit     int
	}{
		{"all-id-asc", 0, "", "id", false, 500},
		{"all-id-desc", 0, "", "id", true, 500},
		{"all-kind-asc", 0, "", "kind", false, 500},
		{"all-kind-desc", 0, "", "kind", true, 500},
		{"even-series-kind-asc", f.EvenLibrary, "series", "kind", false, 97},
		{"movies-id-desc", 0, "movie", "id", true, 50},
	}
	pages := 0
	for _, walk := range walks {
		want := closureOrdered(f, walk.libraryID, walk.kind, walk.sort, walk.desc)
		var after *library.ListCursor
		offset := 0
		walkPages := 0
		for {
			page, err := lib.List(ctx, library.ListQuery{
				Limit: walk.limit, LibraryID: walk.libraryID, Kind: walk.kind,
				Sort: walk.sort, Desc: walk.desc, After: after,
			})
			if err != nil {
				t.Fatalf("%s page %d: %v", walk.name, walkPages, err)
			}
			if page.Total != int64(len(want)) {
				t.Fatalf("%s total = %d, want %d", walk.name, page.Total, len(want))
			}
			end := min(offset+walk.limit, len(want))
			if len(page.Items) != end-offset {
				t.Fatalf("%s page %d has %d items, want %d", walk.name, walkPages, len(page.Items), end-offset)
			}
			for i, item := range page.Items {
				expected := want[offset+i]
				if item.ID != expected.ID || item.MetadataID != expected.MetadataID || item.Kind != expected.Kind || item.Name != expected.Name {
					t.Fatalf("%s page %d item %d = %+v, want %+v", walk.name, walkPages, i, item, expected)
				}
			}
			if page.Changed {
				t.Fatalf("%s page %d reports a change without a mutation", walk.name, walkPages)
			}
			offset = end
			pages++
			walkPages++
			if page.Next == nil {
				break
			}
			if offset == len(want) {
				t.Fatalf("%s continues after the final expected row", walk.name)
			}
			if walkPages > len(want)/walk.limit+2 {
				t.Fatalf("%s paged past the expected bound", walk.name)
			}
			after = page.Next
		}
		if offset != len(want) {
			t.Fatalf("%s stopped at %d of %d", walk.name, offset, len(want))
		}
	}

	searches := 0
	literal, err := lib.List(ctx, library.ListQuery{Limit: 3, Sort: "id"})
	if err != nil {
		t.Fatalf("literal List: %v", err)
	}
	if literal.Total != closureTitles || len(literal.Items) != 3 {
		t.Fatalf("literal List total/items = %d/%d, want %d/3", literal.Total, len(literal.Items), closureTitles)
	}
	for i, item := range literal.Items {
		wantMetadata := fmt.Sprintf("tvdb:closure-movie-%05d", i)
		wantName := fmt.Sprintf("Closure title %04d", i)
		if item.MetadataID != wantMetadata || item.Kind != "movie" || item.Name != wantName {
			t.Fatalf("literal List item %d = %+v, want %s/movie/%q", i, item, wantMetadata, wantName)
		}
	}
	var literalID library.TitleID
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id = 'tvdb:closure-movie-00002'`).Scan(&literalID)
	}); err != nil {
		t.Fatalf("literal title id: %v", err)
	}
	if literal.Items[2].ID != literalID {
		t.Fatalf("literal third id = %d, want %d", literal.Items[2].ID, literalID)
	}
	literalSearch, err := lib.Search(ctx, "closure unique alias 00002", 10)
	if err != nil {
		t.Fatalf("literal Search: %v", err)
	}
	if !slices.Equal(literalSearch, []library.TitleID{literalID}) {
		t.Fatalf("literal Search = %v, want [%d]", literalSearch, literalID)
	}
	searches++

	ids := make([]library.TitleID, len(f.Titles))
	for i, title := range f.Titles {
		ids[i] = title.ID
	}
	assertSearch := func(term string, limit int, want []library.TitleID) {
		t.Helper()
		got, err := lib.Search(ctx, term, limit)
		if err != nil {
			t.Fatalf("Search(%q,%d): %v", term, limit, err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Search(%q,%d) = %v, want %v", term, limit, got, want)
		}
		searches++
	}
	assertSearch(closureSharedAlias, len(f.Titles)+1, ids)
	assertSearch(strings.ToUpper(closureSharedAlias), 25, ids[:25])
	assertSearch(closureUniqueAlias(1_234), 10, []library.TitleID{f.Titles[1_234].ID})
	assertSearch(closureUniqueAlias(14_999), 10, []library.TitleID{f.Titles[14_999].ID})
	assertSearch("closure absent alias", 10, nil)

	// The two libraries overlap on every even title; List still returns each
	// canonical title once.
	all, err := lib.List(ctx, library.ListQuery{Limit: 1})
	if err != nil {
		t.Fatalf("List all: %v", err)
	}
	if all.Total != closureTitles {
		t.Fatalf("overlapping memberships total = %d, want %d", all.Total, closureTitles)
	}
	t.Logf("CLOSURE-LIST combos=%d pages=%d searches=%d", combos, pages, searches)
}

func TestClosureSeedRecovery(t *testing.T) {
	t.Run("interrupted seed is preserved, reopenable and ineligible", func(t *testing.T) {
		dir := t.TempDir()
		stop := errors.New("interrupted")
		_, err := seedClosureFixtureWith(context.Background(), dir, closureSeedOptions{
			afterTitle: func(index int) error {
				if index == 0 {
					return stop
				}
				return nil
			},
		})
		if !errors.Is(err, stop) {
			t.Fatalf("interrupted seed = %v, want %v", err, stop)
		}
		if closureFixtureReady(dir) {
			t.Fatal("an interrupted seed is eligible")
		}
		if _, err := os.Stat(filepath.Join(dir, closureManifest)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("interrupted seed wrote a manifest: %v", err)
		}
		seedPath := filepath.Join(dir, closureSeedDB)
		if _, err := os.Stat(seedPath); err != nil {
			t.Fatalf("interrupted seed was not preserved: %v", err)
		}
		partial, err := store.Open(context.Background(), seedPath, store.Options{})
		if err != nil {
			t.Fatalf("reopen interrupted seed: %v", err)
		}
		var titles int64
		if err := partial.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(), `SELECT count(*) FROM title`).Scan(&titles)
		}); err != nil {
			t.Fatalf("count interrupted titles: %v", err)
		}
		if titles < 1 || titles >= closureTitles {
			t.Fatalf("interrupted seed has %d titles, want a partial 1..%d", titles, closureTitles-1)
		}
		if err := partial.Close(); err != nil {
			t.Fatalf("close interrupted seed: %v", err)
		}
		// A repeated seed in the failed directory refuses instead of mutating
		// the preserved partial state.
		if _, err := seedClosureFixture(context.Background(), dir); !errors.Is(err, errClosureFixtureNotEmpty) {
			t.Fatalf("repeated seed over interrupted work = %v, want %v", err, errClosureFixtureNotEmpty)
		}
	})

	t.Run("conflicting seed refuses without touching owner state", func(t *testing.T) {
		dir := t.TempDir()
		canary := filepath.Join(dir, "owner-canary")
		const state = "owner state that a seed may never mutate\n"
		if err := os.WriteFile(canary, []byte(state), 0o600); err != nil {
			t.Fatalf("write canary: %v", err)
		}
		if _, err := seedClosureFixture(context.Background(), dir); !errors.Is(err, errClosureFixtureNotEmpty) {
			t.Fatalf("conflicting seed = %v, want %v", err, errClosureFixtureNotEmpty)
		}
		got, err := os.ReadFile(canary)
		if err != nil {
			t.Fatalf("read canary: %v", err)
		}
		if string(got) != state {
			t.Fatalf("canary changed to %q", got)
		}
		if closureFixtureReady(dir) {
			t.Fatal("a refused seed is eligible")
		}
	})

	t.Run("seed refuses the memory ceiling before readiness", func(t *testing.T) {
		dir := t.TempDir()
		_, err := seedClosureFixtureWith(context.Background(), dir, closureSeedOptions{memoryBytes: 1})
		if err == nil || !strings.Contains(err.Error(), "ceiling") {
			t.Fatalf("one-byte ceiling = %v, want a ceiling refusal", err)
		}
		assertClosureFixtureNotReady(t, dir)
	})

	t.Run("expired budget after open is refused by the bounds guard", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		_, err := seedClosureFixtureWith(ctx, dir, closureSeedOptions{
			afterTitle: func(index int) error {
				if index == 0 {
					cancel()
				}
				return nil
			},
		})
		if !errors.Is(err, errClosureSeedExpired) || !errors.Is(err, context.Canceled) {
			t.Fatalf("expired budget = %v, want the bounds sentinel and cancellation", err)
		}
		assertClosureFixtureNotReady(t, dir)
	})

	t.Run("closed-store refusals are distinct", func(t *testing.T) {
		dir := t.TempDir()
		empty := filepath.Join(dir, "empty.db")
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatalf("write empty store: %v", err)
		}
		err := closureRequireClosedStore(empty)
		if err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Fatalf("empty store = %v, want the empty refusal", err)
		}
		full := filepath.Join(dir, "full.db")
		if err := os.WriteFile(full, []byte("db"), 0o600); err != nil {
			t.Fatalf("write closed store: %v", err)
		}
		if err := closureRequireClosedStore(full); err != nil {
			t.Fatalf("closed store without a WAL = %v, want nil", err)
		}
		if err := os.WriteFile(full+"-wal", []byte("wal"), 0o600); err != nil {
			t.Fatalf("write WAL: %v", err)
		}
		err = closureRequireClosedStore(full)
		if err == nil || !strings.Contains(err.Error(), "retains a 3 byte WAL") || strings.Contains(err.Error(), "is empty") {
			t.Fatalf("store with a WAL = %v, want the distinct WAL refusal", err)
		}
	})

	t.Run("readiness compares every recorded recipe field", func(t *testing.T) {
		f := sharedClosureFixture(t)
		data, err := os.ReadFile(filepath.Join(f.Dir, closureManifest))
		if err != nil {
			t.Fatalf("read manifest: %v", err)
		}
		var base closureFixtureManifest
		if err := json.Unmarshal(data, &base); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		if !closureFixtureReady(f.Dir) {
			t.Fatal("the verified fixture is not ready")
		}
		cases := []struct {
			name   string
			mutate func(*closureFixtureManifest)
		}{
			{"schema", func(m *closureFixtureManifest) { m.Schema++ }},
			{"seed", func(m *closureFixtureManifest) { m.Seed++ }},
			{"movies", func(m *closureFixtureManifest) { m.Movies++ }},
			{"series", func(m *closureFixtureManifest) { m.Series++ }},
			{"episodes", func(m *closureFixtureManifest) { m.Episodes++ }},
			{"slot_episodes", func(m *closureFixtureManifest) { m.SlotEpisodes++ }},
			{"aliases", func(m *closureFixtureManifest) { m.Aliases++ }},
			{"memberships", func(m *closureFixtureManifest) { m.Memberships++ }},
			{"history", func(m *closureFixtureManifest) { m.History++ }},
			{"releases", func(m *closureFixtureManifest) { m.Releases++ }},
			{"database", func(m *closureFixtureManifest) { m.Database = "other.db" }},
			{"digest", func(m *closureFixtureManifest) { m.Digest = "not-a-digest" }},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, closureSnapshotDB), []byte("snapshot"), 0o600); err != nil {
					t.Fatalf("write snapshot: %v", err)
				}
				mutated := base
				c.mutate(&mutated)
				writeClosureManifestForTest(t, dir, mutated)
				if closureFixtureReady(dir) {
					t.Fatalf("a wrong %s is ready", c.name)
				}
			})
		}

		t.Run("well-formed zero digest is not ready", func(t *testing.T) {
			dir := t.TempDir()
			writeClosureReadinessSnapshot(t, dir, false)
			zero := base
			zero.Digest = strings.Repeat("0", 64)
			writeClosureManifestForTest(t, dir, zero)
			if closureFixtureReady(dir) {
				t.Fatal("a well-formed zero digest over a non-empty snapshot is ready")
			}
		})

		t.Run("tampered snapshot digest is not ready", func(t *testing.T) {
			dir := t.TempDir()
			writeClosureReadinessSnapshot(t, dir, true)
			tampered := base
			writeClosureManifestForTest(t, dir, tampered)
			if closureFixtureReady(dir) {
				t.Fatal("a snapshot whose digest differs from the manifest is ready")
			}
		})
	})

	t.Run("migrated snapshot is not ready", func(t *testing.T) {
		f := sharedClosureFixture(t)
		copyFixture := func() string {
			t.Helper()
			dir := t.TempDir()
			if err := copyClosureFile(filepath.Join(f.Dir, closureSnapshotDB), filepath.Join(dir, closureSnapshotDB)); err != nil {
				t.Fatalf("copy verified snapshot: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(f.Dir, closureManifest))
			if err != nil {
				t.Fatalf("read verified manifest: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, closureManifest), data, 0o600); err != nil {
				t.Fatalf("write copied manifest: %v", err)
			}
			return dir
		}

		control := copyFixture()
		if !closureFixtureReady(control) {
			t.Fatal("an unmodified copied fixture is not ready")
		}
		revision := copyFixture()
		db, err := store.Open(context.Background(), filepath.Join(revision, closureSnapshotDB), store.Options{})
		if err != nil {
			t.Fatalf("open copied snapshot: %v", err)
		}
		if err := db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list'`)
			return err
		}); err != nil {
			t.Fatalf("bump collection revision: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close copied snapshot: %v", err)
		}
		if closureFixtureReady(revision) {
			t.Fatal("a copied fixture with a moved collection revision is ready")
		}

		migrated := copyFixture()
		db, err = store.Open(context.Background(), filepath.Join(migrated, closureSnapshotDB), store.Options{})
		if err != nil {
			t.Fatalf("open second copied snapshot: %v", err)
		}
		if err := db.Write(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(context.Background(), `UPDATE collection_revision SET revision = revision + 1 WHERE name = 'media-list'`); err != nil {
				return err
			}
			_, err := tx.ExecContext(context.Background(), `INSERT INTO boxset_schema_hash (version, sha256)
				VALUES ((SELECT max(version) + 1 FROM boxset_schema_hash), ?)`, strings.Repeat("a", 64))
			return err
		}); err != nil {
			t.Fatalf("record a future migration: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close migrated snapshot: %v", err)
		}
		if closureFixtureReady(migrated) {
			t.Fatal("a copied fixture with a future migration row is ready")
		}
	})

	t.Run("repeated seed leaves the verified snapshot unchanged", func(t *testing.T) {
		f := sharedClosureFixture(t)
		manifestPath := filepath.Join(f.Dir, closureManifest)
		before, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatalf("read manifest: %v", err)
		}
		if !closureFixtureReady(f.Dir) {
			t.Fatal("the verified fixture is not ready")
		}
		assertClosureManifestRecipe(t, f.Dir, f)
		if _, err := seedClosureFixture(context.Background(), f.Dir); !errors.Is(err, errClosureFixtureNotEmpty) {
			t.Fatalf("second seed = %v, want %v", err, errClosureFixtureNotEmpty)
		}
		after, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatalf("re-read manifest: %v", err)
		}
		if !slices.Equal(before, after) {
			t.Fatal("a refused second seed changed the manifest")
		}
		if !closureFixtureReady(f.Dir) {
			t.Fatal("a refused second seed invalidated the verified fixture")
		}
	})
}

func openClosureSnapshot(t *testing.T, f closureFixture) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(f.Dir, closureSnapshotDB), store.Options{})
	if err != nil {
		t.Fatalf("open closure snapshot: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func assertClosureSkew(t *testing.T, db *store.DB, f closureFixture) {
	t.Helper()
	want := make(map[int64]int, closureSeries)
	for i, title := range f.Titles {
		if title.Kind == "series" {
			want[int64(title.ID)] = testClosureSeriesEpisodes(i - closureMovies)
		}
	}
	err := db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(), `SELECT title_id, count(*) FROM episode GROUP BY title_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var got int
			if err := rows.Scan(&id, &got); err != nil {
				return err
			}
			if got != want[id] {
				return fmt.Errorf("series %d has %d episodes, want %d", id, got, want[id])
			}
			delete(want, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(want) != 0 {
			return fmt.Errorf("%d expected series had no episodes", len(want))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// testClosureSeriesEpisodes restates the accepted skew independently of the
// fixture builder: one 10,000-episode series, 28 of 29, and 4,971 of 28.
func testClosureSeriesEpisodes(series int) int {
	switch {
	case series == 0:
		return 10_000
	case series < 29:
		return 29
	default:
		return 28
	}
}

// closureOrdered derives the expected page order from the recipe, never from
// the List statement under test.
func closureOrdered(f closureFixture, libraryID library.LibraryID, kind, sort string, desc bool) []closureTitle {
	out := make([]closureTitle, 0, len(f.Titles))
	for i, title := range f.Titles {
		switch libraryID {
		case 0:
		case f.AllLibrary:
		case f.EvenLibrary:
			if i%2 != 0 {
				continue
			}
		default:
			return nil
		}
		if kind != "" && title.Kind != kind {
			continue
		}
		out = append(out, title)
	}
	slices.SortStableFunc(out, func(a, b closureTitle) int {
		if sort == "kind" {
			if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if desc {
		slices.Reverse(out)
	}
	return out
}

func assertClosurePage(t *testing.T, page library.ListPage, want []closureTitle, limit int) {
	t.Helper()
	if page.Total != int64(len(want)) {
		t.Fatalf("total = %d, want %d", page.Total, len(want))
	}
	n := min(limit, len(want))
	if page.Items == nil {
		t.Fatal("items is nil")
	}
	if len(page.Items) != n {
		t.Fatalf("items = %d, want %d", len(page.Items), n)
	}
	for i, item := range page.Items {
		expected := want[i]
		if item.ID != expected.ID || item.MetadataID != expected.MetadataID || item.Kind != expected.Kind || item.Name != expected.Name {
			t.Fatalf("item %d = %+v, want %+v", i, item, expected)
		}
	}
	if (page.Next != nil) != (len(want) > n) {
		t.Fatalf("next present = %t with %d of %d rows", page.Next != nil, n, len(want))
	}
}

func seedClosureDigestBase(t *testing.T, db *store.DB) {
	t.Helper()
	err := db.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES (1, 'digest-base', 1, 'en', 'en', 'hd')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO library_template (library_id, slot_key, is_primary) VALUES (1, 'hd', 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:digest-base', 'series', 'Digest base')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO library_title (library_id, title_id) VALUES (1, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (1, 1, 'hd', 'hd', 'hd', 1, 'local', 1, 'en', 'en')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision)
			VALUES (1, 1, 1, 1, 1, NULL, 'unknown')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
			VALUES (1, 1, 1, 1, 1, 'missing', 0, NULL)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO alias_generation (id, dataset, state) VALUES (1, 'digest-base', 'active')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO title_alias (id, title_id, generation_id, alias) VALUES (1, 1, 1, 'digest alias')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `UPDATE title_rollup SET episodes = 1, monitored = 1, missing = 1, spine = 'M', spine_full = 1, spine_omitted = 0, revision = 1
			WHERE title_id = 1 AND slot_id = 1`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO bench_history (id, title_id, kind, at, bytes) VALUES (1, 1, 'series', 20261029, 512)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(context.Background(), `INSERT INTO bench_release (id, title_id, release_key, size_bytes) VALUES (1, 1, 'digest.release', 1024)`)
		return err
	})
	if err != nil {
		t.Fatalf("seed digest base: %v", err)
	}
}

func assertClosureManifestRecipe(t *testing.T, dir string, f closureFixture) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, closureManifest))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest closureFixtureManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Schema != closureSchema || manifest.Seed != closureSeed ||
		manifest.Movies != closureMovies || manifest.Series != closureSeries ||
		manifest.Episodes != closureEpisodes || manifest.SlotEpisodes != closureSlotEpisodes ||
		manifest.Aliases != closureAliases || manifest.Memberships != closureMemberships ||
		manifest.History != closureHistory || manifest.Releases != closureReleases ||
		manifest.Database != closureSnapshotDB {
		t.Fatalf("manifest is not the fixture recipe: %+v", manifest)
	}
	if manifest.Digest != f.Digest {
		t.Fatalf("manifest digest = %s, want %s", manifest.Digest, f.Digest)
	}
}

func writeClosureReadinessSnapshot(t *testing.T, dir string, withTitle bool) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(dir, closureSnapshotDB), store.Options{})
	if err != nil {
		t.Fatalf("open readiness snapshot: %v", err)
	}
	if err := (&closureSeeder{db: db}).createBenchTables(context.Background()); err != nil {
		_ = db.Close()
		t.Fatalf("bench tables: %v", err)
	}
	if withTitle {
		if err := db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:readiness-tamper', 'movie', 'Readiness tamper')`)
			return err
		}); err != nil {
			_ = db.Close()
			t.Fatalf("tamper snapshot: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close readiness snapshot: %v", err)
	}
}

func writeClosureManifestForTest(t *testing.T, dir string, manifest closureFixtureManifest) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, closureManifest), append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func assertClosureFixtureNotReady(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, closureManifest)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused seed wrote a manifest: %v", err)
	}
	if closureFixtureReady(dir) {
		t.Fatal("a refused seed is ready")
	}
}
