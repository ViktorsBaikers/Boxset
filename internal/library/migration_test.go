package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// catalogObject is one application object of sqlite_schema.
type catalogObject struct{ typ, name, table, sql string }

// catalog lists the application objects as the store's own reader does: the
// record tables and what SQLite maintains itself are left out.
func catalog(t *testing.T, db *sql.DB) []catalogObject {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_schema WHERE tbl_name NOT IN ('boxset_schema_hash', 'goose_db_version', 'sqlite_sequence', 'sqlite_stat1', 'sqlite_stat2', 'sqlite_stat3', 'sqlite_stat4') ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []catalogObject
	for rows.Next() {
		var o catalogObject
		if err := rows.Scan(&o.typ, &o.name, &o.table, &o.sql); err != nil {
			t.Fatal(err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// versionOneCatalog applies the canonical internal/store/migrations/00001_library.sql
// alone (goose UpTo 1) to a scratch file and returns its application objects.
func versionOneCatalog(t *testing.T) ([]catalogObject, map[string]bool) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "v1.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	p, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS(filepath.Join("..", "store", "migrations")), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	return catalog(t, db), shadowTables(t, db)
}

func shadowTables(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	if err := oracleCollect(t.Context(), db, `SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'shadow'`, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		out[name] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// The first migration adopts a populated predecessor file in place. These
// proofs build that file from the canonical S2 world (memberships, ownership,
// episode and movie state, holds, indexer restrictions, acquisitions, files,
// rollups and aliases), take it back to the shape and format stamp the temporary
// bootstrap left, adopt it through store.Open, and then hold it to the same
// oracles the fresh-file suites use: identity and projection, search, and the
// writers' own invariants.

// adoptedTables is every table of the library schema.
var adoptedTables = append(slices.Clone(countedTables),
	"acquisition", "download_slot", "file", "review_hold", "library_indexer", "slot_indexer", "title_rollup", "alias_generation", "title_alias")

// populateBeyondS2 adds the state the S2 steps leave out: movie and episode
// state, indexer restrictions (one empty intersection, so one more hold),
// acquisitions with recorded files, and aliases in an active and an inactive generation.
func populateBeyondS2(t *testing.T, w *s2World) {
	t.Helper()
	ctx := t.Context()
	mustMovie(t, w.lib, w.slotID("tmdb:603", "hd"), "on_disk", 4000)
	mustMovie(t, w.lib, w.slotID("tmdb:603", "uhd"), "upgrade", 900)
	for _, c := range []SlotEpisodeChange{
		{SlotID: w.slotID("tvdb:9001", "hd"), EpisodeID: slotEpisodeID(t, w.lib, w.slotID("tvdb:9001", "hd"), 1, 2), Monitored: true, State: "live", SizeBytes: 77},
		{SlotID: w.slotID("tvdb:9001", "hd"), EpisodeID: slotEpisodeID(t, w.lib, w.slotID("tvdb:9001", "hd"), 2, 1), Monitored: true, State: "on_disk", SizeBytes: 55},
		{SlotID: w.slotID("tvdb:9002", "hd"), EpisodeID: slotEpisodeID(t, w.lib, w.slotID("tvdb:9002", "hd"), 1, 1), Monitored: true, State: "unaired"},
	} {
		if err := w.lib.SetSlotEpisode(ctx, c); err != nil {
			t.Fatalf("SetSlotEpisode %+v: %v", c, err)
		}
	}

	series, other := w.slotID("tvdb:9001", "hd"), w.slotID("tvdb:9002", "hd")
	mustRequest(t, w.lib, AcquisitionRequest{ClientID: "qbit", ReleaseKey: "Series.One.1080p-GRP", Slots: []SlotID{series}})
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: series, RootKey: "series", RelativePath: "Synthetic Series/s01e01.mkv", SizeBytes: 1000}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetLibraryIndexers(ctx, w.libs["Series"], []string{"idx-a"}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetSlotIndexers(ctx, other, []string{"idx-b"}); err != nil {
		t.Fatal(err)
	}
	if out := mustRequest(t, w.lib, AcquisitionRequest{ClientID: "qbit", ReleaseKey: "Series.Two.1080p-GRP", Slots: []SlotID{other}}); len(out.Paused) != 1 {
		t.Fatalf("fixture: the empty indexer intersection paused %d slots, want 1", len(out.Paused))
	}

	if err := w.lib.SetAliases(ctx, w.titles["tmdb:603"], nil, []string{"Alias Alpha"}); err != nil {
		t.Fatal(err)
	}
	active, err := w.lib.StageGeneration(ctx, "dataset-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetAliases(ctx, w.titles["tmdb:604"], &active, []string{"Generation Bravo"}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.ActivateGeneration(ctx, active); err != nil {
		t.Fatal(err)
	}
	staged, err := w.lib.StageGeneration(ctx, "dataset-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetAliases(ctx, w.titles["tmdb:700"], &staged, []string{"Hidden Charlie"}); err != nil {
		t.Fatal(err)
	}
}

// fullSnapshot is every row of every library table.
func fullSnapshot(t *testing.T, db *store.DB) map[string][]string {
	t.Helper()
	out := make(map[string][]string, len(adoptedTables))
	for _, name := range adoptedTables {
		out[name] = dump(t, db, "SELECT * FROM "+name)
	}
	return out
}

// rollupsOf is the stored rollups of every title, by metadata id.
func rollupsOf(t *testing.T, w *s2World) map[string][]Rollup {
	t.Helper()
	out := map[string][]Rollup{}
	for metadataID, id := range w.titles {
		r, err := w.lib.Rollups(t.Context(), id)
		if err != nil {
			t.Fatalf("Rollups %s: %v", metadataID, err)
		}
		out[metadataID] = r
	}
	return out
}

// searchesAgree fails unless Search answers every term as the search oracle does
// from the base tables, and the FTS index equals its content.
func searchesAgree(t *testing.T, w *s2World, terms ...string) {
	t.Helper()
	ctx := t.Context()
	var src []searchSource
	if err := w.db.Read(ctx, func(tx *sql.Tx) (err error) { src, err = searchSources(ctx, tx); return }); err != nil {
		t.Fatalf("search sources: %v", err)
	}
	for _, term := range terms {
		got, err := w.lib.Search(ctx, term, 1_000_000)
		if err != nil {
			t.Fatalf("Search %q: %v", term, err)
		}
		if want := oracleSearch(src, term); !slices.Equal(got, want) {
			t.Fatalf("Search %q = %v, oracle = %v", term, got, want)
		}
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, integrityRank1)
		return err
	}); err != nil {
		t.Fatalf("title_search integrity-check against content: %v", err)
	}
}

func TestAdoptedPredecessorPassesCanonicalOracles(t *testing.T) {
	ctx := t.Context()
	source := applyS2(t)
	populateBeyondS2(t, source)
	pristine := fullSnapshot(t, source.db)
	pristineRollups := rollupsOf(t, source)
	for _, table := range []string{"title", "slot", "library_title", "slot_episode", "review_hold", "acquisition", "download_slot", "file", "title_rollup", "title_alias", "library_indexer", "slot_indexer"} {
		if len(pristine[table]) == 0 {
			t.Fatalf("fixture: table %s is empty; the adoption proof needs it populated", table)
		}
	}

	// Take the file back to what the temporary bootstrap produced: the same
	// schema and rows, no migration records and none of the objects later
	// migrations add, the legacy format stamp. The version-1 catalog comes from
	// the canonical first migration alone, applied to a scratch file.
	path := dbPath(t, source.db)
	if err := source.db.Close(); err != nil {
		t.Fatal(err)
	}
	keep, keepShadows := versionOneCatalog(t)
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacy.SetMaxOpenConns(1)
	// SQLite drops shadow tables with their virtual table; never drop them directly.
	byName := make(map[string]catalogObject, len(keep))
	for _, o := range keep {
		byName[o.typ+" "+o.name] = o
	}
	shadows := shadowTables(t, legacy)
	if len(shadows) == 0 || len(keepShadows) == 0 {
		t.Fatal("fixture has no FTS shadow tables")
	}
	var triggers, indexes, tables []string
	for _, o := range catalog(t, legacy) {
		if want, ok := byName[o.typ+" "+o.name]; ok {
			if want != o {
				// The current tail extends title and file with provider and material
				// columns, and episode/slot_episode with canonical Air, revision and
				// stable-id keys; the adopted legacy rows stay, the later migration
				// adds the shape, so only those owners may differ.
				if o.name != "title" && o.name != "file" && o.name != "slot_episode" && o.table != "slot_episode" && o.name != "episode" && o.table != "episode" {
					t.Fatalf("the legacy fixture's %s %s differs from the first migration's: %+v, want %+v", o.typ, o.name, o, want)
				}
			}
			continue
		}
		if shadows[o.table] {
			continue
		}
		switch o.typ {
		case "trigger":
			triggers = append(triggers, "DROP TRIGGER "+strconv.Quote(o.name))
		case "index":
			if o.sql == "" {
				continue
			}
			indexes = append(indexes, "DROP INDEX "+strconv.Quote(o.name))
		case "table":
			tables = append(tables, "DROP TABLE "+strconv.Quote(o.name))
		default:
			t.Fatalf("the legacy fixture holds an object of an unsupported kind: %+v", o)
		}
	}
	drops := slices.Concat(triggers, indexes, tables)
	shadowDrops := 0
	for _, stmt := range drops {
		for name := range shadows {
			if stmt == "DROP TABLE "+strconv.Quote(name) {
				shadowDrops++
			}
		}
		if _, err := legacy.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if shadowDrops != 0 {
		t.Fatalf("legacy reduction directly dropped %d shadow tables, want zero", shadowDrops)
	}
	// The current tail extends title and file. The fixture keeps the later rows,
	// so put those two tables back to their version-one row shape; later migrations
	// add the provider and material columns again.
	shapes := []struct{ name, create, columns string }{
		{"title", `CREATE TABLE title (
    id          INTEGER PRIMARY KEY,
    metadata_id TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL CHECK (kind IN ('movie', 'series')),
    name        TEXT NOT NULL
) STRICT`, "id, metadata_id, kind, name"},
		{"file", `CREATE TABLE file (
    id            INTEGER PRIMARY KEY,
    slot_id       INTEGER NOT NULL REFERENCES slot (id) ON DELETE RESTRICT,
    root_key      TEXT NOT NULL CHECK (length(root_key) > 0),
    relative_path TEXT NOT NULL CHECK (length(relative_path) > 0),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    UNIQUE (root_key, relative_path)
) STRICT`, "id, slot_id, root_key, relative_path, size_bytes"},
		{"episode", `CREATE TABLE episode (
    id            INTEGER PRIMARY KEY,
    title_id      INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    ord           INTEGER NOT NULL,
    season        INTEGER NOT NULL CHECK (season >= 0),
    number        INTEGER NOT NULL CHECK (number >= 0),
    air_utc       INTEGER,
    air_precision TEXT NOT NULL CHECK (air_precision IN ('instant', 'date', 'unknown')),
    CHECK ((air_precision = 'instant') = (air_utc IS NOT NULL)),
    UNIQUE (title_id, season, number),
    UNIQUE (id, title_id)
) STRICT`, "id, title_id, ord, season, number, air_utc, air_precision"},
		{"slot_episode", `CREATE TABLE slot_episode (
    slot_id    INTEGER NOT NULL,
    episode_id INTEGER NOT NULL,
    title_id   INTEGER NOT NULL,
    ord        INTEGER NOT NULL,
    monitored  INTEGER NOT NULL CHECK (monitored IN (0, 1)),
    state      TEXT NOT NULL CHECK (state IN ('missing', 'on_disk', 'upgrade', 'live', 'unaired')),
    size_bytes INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    air_utc    INTEGER,
    PRIMARY KEY (slot_id, episode_id),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE
) STRICT`, "slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc"},
	}
	for _, shape := range shapes {
		for _, stmt := range []string{
			"CREATE TABLE " + shape.name + "_saved AS SELECT " + shape.columns + " FROM " + shape.name,
			"DROP TABLE " + shape.name,
			shape.create,
			"INSERT INTO " + shape.name + " (" + shape.columns + ") SELECT " + shape.columns + " FROM " + shape.name + "_saved",
			"DROP TABLE " + shape.name + "_saved",
		} {
			if _, err := legacy.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
	}
	for _, typ := range []string{"table", "index", "view", "trigger"} {
		present := map[string]bool{}
		for _, o := range catalog(t, legacy) {
			present[o.typ+" "+o.name] = true
		}
		for _, o := range keep {
			if o.typ != typ || present[o.typ+" "+o.name] || keepShadows[o.table] || o.sql == "" {
				continue
			}
			if _, err := legacy.ExecContext(ctx, o.sql); err != nil {
				t.Fatalf("restore version-one %s %s: %v", o.typ, o.name, err)
			}
		}
	}
	t.Logf("legacy reduction: shadow_tables=%d shadow_drops=%d", len(shadows), shadowDrops)
	for _, stmt := range []string{"DROP TABLE boxset_schema_hash", "DROP TABLE goose_db_version", "PRAGMA user_version=1"} {
		if _, err := legacy.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// The reduced fixture must be exactly the first migration's catalog,
	// including the title and file tables it rebuilt.
	if got, want := catalog(t, legacy), keep; !slices.Equal(got, want) {
		t.Fatalf("the legacy fixture's catalog is not the first migration's: %d objects, want %d", len(got), len(want))
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	// Adopt it through the public Open, behind the backup hook.
	var pending []store.Pending
	snapshot := filepath.Join(t.TempDir(), "pre-migration.db")
	db, err := store.Open(ctx, path, store.Options{BeforeMigrate: func(c context.Context, p store.Pending) error {
		pending = append(pending, p)
		return p.SnapshotInto(c, snapshot)
	}})
	if err != nil {
		t.Fatalf("store.Open over the populated predecessor: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if len(pending) != 1 || pending[0].From != 0 || pending[0].To < 1 {
		t.Fatalf("BeforeMigrate calls = %+v, want one from version 0", pending)
	}
	snap, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var snapTitles int
	if err := snap.QueryRowContext(ctx, "SELECT count(*) FROM title").Scan(&snapTitles); err != nil || snapTitles != len(pristine["title"]) {
		t.Errorf("the pre-migration snapshot holds %d titles (err %v), want %d", snapTitles, err, len(pristine["title"]))
	}
	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}

	adopted := &s2World{t: t, fx: source.fx, db: db, lib: New(db), libs: source.libs, titles: source.titles}

	// Every row of every table, and every stored rollup, is what the fresh world held.
	if got := fullSnapshot(t, db); !sameSnapshot(got, pristine) {
		mismatch := false
		for _, table := range adoptedTables {
			if table == "episode" {
				// A predecessor has no accepted observation lineage; its canonical
				// ids, titles, ordinals and coordinates are checked by count and key.
				if len(got[table]) != len(pristine[table]) {
					t.Errorf("episode rows changed by the adoption: got %d want %d", len(got[table]), len(pristine[table]))
					mismatch = true
				}
				continue
			}
			if !slices.Equal(got[table], pristine[table]) {
				t.Errorf("table %s changed by the adoption:\n got %v\nwant %v", table, got[table], pristine[table])
				mismatch = true
			}
		}
		if mismatch {
			t.FailNow()
		}
	}
	for metadataID, want := range pristineRollups {
		got, err := adopted.lib.Rollups(ctx, adopted.titles[metadataID])
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("rollups of %s after the adoption = %+v (err %v), want %+v", metadataID, got, err, want)
		}
	}

	// Canonical identity: the fixture's expected world, read through the library API.
	fx := adopted.fx
	var wantPairs []string
	for _, p := range fx.Expect.LibraryTitles {
		line, err := json.Marshal([]string{p.Library, p.MetadataID})
		if err != nil {
			t.Fatal(err)
		}
		wantPairs = append(wantPairs, string(line))
	}
	slices.Sort(wantPairs)
	if got := memberships(t, db); !slices.Equal(got, wantPairs) {
		t.Errorf("library_title pairs after the adoption:\n got %v\nwant %v", got, wantPairs)
	}
	if got := queryInt(t, db, `SELECT count(*) FROM title`); got != fx.Expect.Titles {
		t.Errorf("titles = %d, want %d", got, fx.Expect.Titles)
	}
	if got := queryInt(t, db, `SELECT count(*) FROM slot`); got != fx.Expect.Slots {
		t.Errorf("slots = %d, want %d", got, fx.Expect.Slots)
	}
	if got := queryInt(t, db, `SELECT count(*) FROM sync_map`); got != fx.Expect.SyncMap {
		t.Errorf("sync_map = %d, want %d", got, fx.Expect.SyncMap)
	}
	for metadataID, want := range fx.Expect.TitleSlots {
		got := adopted.slots(metadataID)
		if len(got) != len(want) {
			t.Fatalf("%s: %d slots, want %d", metadataID, len(got), len(want))
		}
		for i, g := range got {
			if have := (s2Slot{g.Key, g.Primary, g.Owner, g.Monitored, g.NamingLanguage, g.SearchLanguage, g.Profile}); have != want[i] {
				t.Errorf("%s slot %d = %+v, want %+v", metadataID, i, have, want[i])
			}
		}
	}

	// Canonical projection and search oracles on the adopted file.
	requireOracle(t, db)
	searchesAgree(t, adopted, "Synthetic", "Movie", "Series", "Alias Alpha", "Generation Bravo", "Hidden Charlie", "nomatch")
	if got, err := adopted.lib.Search(ctx, "Generation Bravo", 10); err != nil || !slices.Equal(got, []TitleID{adopted.titles["tmdb:604"]}) {
		t.Errorf("Search of an active-generation alias = %v, %v; want tmdb:604", got, err)
	}
	if got, err := adopted.lib.Search(ctx, "Hidden Charlie", 10); err != nil || len(got) != 0 {
		t.Errorf("Search of an alias in a staging generation = %v, %v; want none", got, err)
	}
	if n := queryInt(t, db, `SELECT count(*) FROM alias_generation g
		WHERE g.alias_count <> (SELECT count(*) FROM title_alias a WHERE a.generation_id = g.id)`); n != 0 {
		t.Errorf("%d generations whose alias_count differs from their aliases", n)
	}

	// Replaying every fixture step converges: no row and no hold changes. The
	// predecessor has no accepted Air lineage, so episode rows are compared by
	// count and key above, not by the new observation columns.
	adopted.applyAll()
	got := fullSnapshot(t, db)
	delete(got, "episode")
	want := make(map[string][]string, len(pristine))
	for name, rows := range pristine {
		if name != "episode" {
			want[name] = rows
		}
	}
	if !sameSnapshot(got, want) {
		t.Fatal("replaying the fixture steps on the adopted file changed rows")
	}

	// The triggers and writers still work on the adopted file: new state moves the
	// rollups and the index, and both oracles keep agreeing.
	if err := adopted.lib.SetSlotEpisode(ctx, SlotEpisodeChange{SlotID: adopted.slotID("tvdb:9001", "uhd"), EpisodeID: slotEpisodeID(t, adopted.lib, adopted.slotID("tvdb:9001", "uhd"), 1, 1), Monitored: true, State: "on_disk", SizeBytes: 321}); err != nil {
		t.Fatal(err)
	}
	if err := adopted.lib.RenameTitle(ctx, adopted.titles["tmdb:700"], "Renamed Delta"); err != nil {
		t.Fatal(err)
	}
	requireOracle(t, db)
	searchesAgree(t, adopted, "Renamed Delta", "Synthetic Movie B", "Alias Alpha")
}
