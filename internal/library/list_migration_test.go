package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// mergedMigrationHashes is the SHA-256 of every migration the sealed chain
// recorded before 00010_media_list.sql. A merged migration is never edited:
// these bytes are what an existing installation verified when it opened.
var mergedMigrationHashes = []string{
	"87f6d1e1f4fbb99063791f6e3a3b6609adc8f99ca95d40e2aa01278529ef94b5",
	"db8869c2d090d090c07553a0453fbc97d22b4fed1f2eda08b38fbcfead28972a",
	"8339d8e0132ad8eb07f71e57a871032fd940cbf5c1cab0fb53493b5d704571aa",
	"da17542e4b5aac83a67bcac2074a08bbedc71ebf28406c1e678347f96b3d41d3",
	"e2334751588b14496b4c7fd0072ae3cad9f15f6613829d1aa340aae858395335",
	"9d5d08b12612a8578a6362cf27ac081bf73865c73115ca15a671a320e4d9e98d",
	"572a022ea60d54ad87d3ff4b7325abd21c5ca9f58d11f6f285bfcb0fb6bf13aa",
	"6c6812f2657b0343ada32a6e43961b4eaee8a2724314a214a8a2b366787ec6f4",
	"b4542352f27da04b5e114fbcfccc1194df65ef89be99330fa01b2105ec1ab8c4",
}

const mediaListMigrationHash = "5b136554a90f058f706e0b7fa7fb65c6c88ab497193ad33896d4027a1a1c8e05"

// mediaListTriggerNames is the exact set of triggers that advance the list
// revision: three on the title row a page returns and three on its membership.
// No slot trigger is among them, so a progress-only slot change moves no hint.
var mediaListTriggerNames = []string{
	"library_title_media_list_delete", "library_title_media_list_insert", "library_title_media_list_update",
	"title_media_list_delete", "title_media_list_insert", "title_media_list_update",
}

// mediaListRevision is the current media-list collection revision.
func mediaListRevision(t *testing.T, db *store.DB) int64 {
	t.Helper()
	var n int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&n)
	}); err != nil {
		t.Fatalf("media-list revision: %v", err)
	}
	return n
}

// schemaNames lists the application objects of a closed store file.
func schemaNames(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), `SELECT type || ' ' || name FROM sqlite_schema
		WHERE name NOT LIKE 'sqlite_%' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// rawStrings runs a one-column query on a closed store file.
func rawStrings(t *testing.T, path, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// migrationChainLength counts the forward migration files. Deriving the chain
// end keeps these expectations pinned to the embedded set rather than to a
// literal that a new migration leaves stale.
func migrationChainLength(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("..", "store", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			count++
		}
	}
	return count
}

// migrationChainHead is the highest embedded migration version. Versions
// are allocated per workspace and may gap (00034 after 00026), so the head
// is not the file count.
func migrationChainHead(t *testing.T) int64 {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("..", "store", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var head int64
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		v, err := strconv.ParseInt(name[:5], 10, 64)
		if err != nil {
			t.Fatalf("migration file %q: %v", name, err)
		}
		if v > head {
			head = v
		}
	}
	return head
}

// storedHashes lists "version|sha256" of every recorded migration.
func storedHashes(t *testing.T, db *store.DB) []string {
	t.Helper()
	var out []string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT version || '|' || sha256 FROM boxset_schema_hash ORDER BY version`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			out = append(out, line)
		}
		return rows.Err()
	}); err != nil {
		t.Fatalf("stored hashes: %v", err)
	}
	return out
}

func TestMediaListMigrationState(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	// The additive migration changes no format stamp.
	if got := queryInt(t, db, "PRAGMA user_version"); got != store.SchemaVersion {
		t.Errorf("user_version = %d, want the managed %d", got, store.SchemaVersion)
	}
	chain := migrationChainLength(t)
	if got, want := queryInt(t, db, "SELECT max(version_id) FROM goose_db_version"), int(migrationChainHead(t)); got != want {
		t.Errorf("the applied chain ends at %d, want %d", got, want)
	}
	// The sealed chain's bytes are unchanged; the new migration is recorded too.
	hashes := storedHashes(t, db)
	if len(hashes) != chain {
		t.Fatalf("stored hashes = %v, want the merged chain and every tail migration", hashes)
	}
	for i, hash := range mergedMigrationHashes {
		if want := hash; !strings.HasSuffix(hashes[i], "|"+want) {
			t.Errorf("migration %d hash = %s, want %s", i+1, hashes[i], want)
		}
	}
	if want := "10|" + mediaListMigrationHash; hashes[9] != want {
		t.Errorf("merged migration 10 = %s, want %s", hashes[9], want)
	}
	body, err := os.ReadFile(filepath.Join("..", "store", "migrations", "00011_title_search_doc.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if want := "11|" + hex.EncodeToString(sum[:]); hashes[10] != want {
		t.Errorf("migration 11 = %s, want %s", hashes[10], want)
	}
	// The chain head is pinned by its ordinal and its body hash together:
	// the household module state migration (00052) is the last recorded row.
	headBody, err := os.ReadFile(filepath.Join("..", "store", "migrations", "00052_household_module_state.sql"))
	if err != nil {
		t.Fatal(err)
	}
	headSum := sha256.Sum256(headBody)
	if last := hashes[len(hashes)-1]; last != "52|"+hex.EncodeToString(headSum[:]) {
		t.Errorf("chain head = %s, want 52|%s (ordinal and hash together)", last, hex.EncodeToString(headSum[:]))
	}
	if got, want := migrationChainHead(t), int64(52); got != want {
		t.Errorf("chain head ordinal = %d, want %d", got, want)
	}

	var ddl string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT sql FROM sqlite_schema WHERE type = 'index' AND name = 'title_kind_page'`).Scan(&ddl)
	}); err != nil {
		t.Fatalf("the list index: %v", err)
	}
	if want := "CREATE INDEX title_kind_page ON title (kind, id)"; ddl != want {
		t.Errorf("the list index is %q, want %q", ddl, want)
	}
	if got := mediaListRevision(t, db); got != 1 {
		t.Errorf("the media-list revision starts at %d, want 1", got)
	}
	var triggers []string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT name FROM sqlite_schema WHERE type = 'trigger' AND sql LIKE '%media-list%' ORDER BY name`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			triggers = append(triggers, name)
		}
		return rows.Err()
	}); err != nil {
		t.Fatalf("the list triggers: %v", err)
	}
	if !slices.Equal(triggers, mediaListTriggerNames) {
		t.Errorf("the media-list triggers are %v, want %v", triggers, mediaListTriggerNames)
	}
}

func TestMediaListRevisionTriggers(t *testing.T) {
	w := newListWorld(t, 0)
	ctx := t.Context()
	revision := mediaListRevision(t, w.db)
	step := func(what string, want int64, act func()) {
		t.Helper()
		before := revision
		act()
		revision = mediaListRevision(t, w.db)
		if got := revision - before; got != want {
			t.Fatalf("%s moved the revision by %d, want %d", what, got, want)
		}
	}
	step("creating a library", 0, func() {
		if _, err := w.lib.AddLibrary(ctx, LibrarySpec{Name: "Third",
			Defaults: LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "p"},
			Template: []TemplateSlot{{Key: "hd", Primary: true}}}); err != nil {
			t.Fatalf("AddLibrary: %v", err)
		}
	})
	step("a new title and its membership", 2, func() { w.add("tmdb:500", kindMovie, "Foxtrot", "All") })
	step("a second membership of a known title", 1, func() {
		if _, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Even"], MetadataID: "tmdb:101", Kind: kindMovie, Name: "Alpha"}); err != nil {
			t.Fatalf("AddMembership: %v", err)
		}
	})
	step("a renamed title", 1, func() {
		if err := w.lib.RenameTitle(ctx, w.titles["tmdb:102"], "Beta Renamed"); err != nil {
			t.Fatalf("RenameTitle: %v", err)
		}
	})
	step("a title written with the same value", 1, func() {
		// The trigger fires on the column write, like the users collection's:
		// a hint may over-report a change and never misses one.
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE title SET name = name WHERE id = ?`, int64(w.titles["tmdb:102"]))
			return err
		}); err != nil {
			t.Fatalf("no-op rename: %v", err)
		}
	})
	step("a changed title kind", 1, func() {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE title SET kind = ? WHERE id = ?`, kindSeries, int64(w.titles["tmdb:103"]))
			return err
		}); err != nil {
			t.Fatalf("kind update: %v", err)
		}
	})
	step("a progress-only slot change", 0, func() {
		var slot SlotID
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT s.id FROM slot s JOIN title t ON t.id = s.title_id
				WHERE t.metadata_id = ? AND s.slot_key = 'hd'`, "tmdb:102").Scan(&slot)
		}); err != nil {
			t.Fatalf("slot of tmdb:102: %v", err)
		}
		if err := w.lib.SetMovieSlot(ctx, MovieSlotChange{SlotID: slot, State: "on_disk", SizeBytes: 4000}); err != nil {
			t.Fatalf("SetMovieSlot: %v", err)
		}
	})
	step("a moved membership", 1, func() {
		from, to := int64(w.libs["Even"]), int64(w.libs["All"])
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE library_title SET library_id = ? WHERE library_id = ? AND title_id = ?`,
				to, from, int64(w.titles["tmdb:103"]))
			return err
		}); err != nil {
			t.Fatalf("membership move: %v", err)
		}
		moved := queryInt(t, w.db, `SELECT count(*) FROM library_title WHERE library_id = ? AND title_id = ?`, to, int64(w.titles["tmdb:103"]))
		left := queryInt(t, w.db, `SELECT count(*) FROM library_title WHERE library_id = ? AND title_id = ?`, from, int64(w.titles["tmdb:103"]))
		if moved != 1 || left != 0 {
			t.Fatalf("the membership moved %d times and stayed %d times, want 1 and 0", moved, left)
		}
	})
	step("a dropped membership", 1, func() {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM library_title WHERE library_id = ? AND title_id = ?`,
				int64(w.libs["Even"]), int64(w.titles["tmdb:101"]))
			return err
		}); err != nil {
			t.Fatalf("membership delete: %v", err)
		}
	})
	step("a deleted title and its memberships", 2, func() {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM title WHERE id = ?`, int64(w.titles["tvdb:203"]))
			return err
		}); err != nil {
			t.Fatalf("title delete: %v", err)
		}
	})
}

// A real version-nine fixture keeps the old search index until both pending
// migrations commit; recovery never down-migrates a current store.
func TestMediaListMigrationRefusalAndRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL; PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, raw, os.DirFS(filepath.Join("..", "store", "migrations")), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	for i, hash := range mergedMigrationHashes {
		if _, err := raw.ExecContext(ctx, `INSERT INTO boxset_schema_hash (version, sha256) VALUES (?, ?)`, i+1, hash); err != nil {
			t.Fatal(err)
		}
	}
	libr := LibraryID(1)
	for _, stmt := range []string{
		`INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile) VALUES (1, 'Movies', 0, 'en', 'en', 'p')`,
		`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:603', 'movie', 'Kept Movie')`,
		`INSERT INTO library_title (library_id, title_id) VALUES (1, 1)`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	before := schemaNames(t, path)
	for _, name := range append([]string{"index title_kind_page"}, mediaListTriggerNames...) {
		if slices.Contains(before, name) {
			t.Fatalf("the version-nine fixture still holds %s", name)
		}
	}

	// A real failed apply: a version-nine installation that already holds an
	// object under a 00010 trigger's name makes the migration fail after its
	// DDL began. The migration is one transaction, so neither the index nor the
	// media-list row survives, and the version and hash rows were never
	// written: the file is still the version-nine installation it was.
	const collider = "title_media_list_insert"
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.ExecContext(ctx, "CREATE TRIGGER "+collider+" AFTER INSERT ON title BEGIN SELECT 1; END"); err != nil {
		t.Fatalf("create the colliding trigger: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	preOpen := schemaNames(t, path)
	hashesBefore := rawStrings(t, path, "SELECT version || '|' || sha256 FROM boxset_schema_hash ORDER BY version")
	// The backup gate accepts, so the failure is the migration itself.
	if _, err := store.Open(ctx, path, store.Options{BeforeMigrate: func(context.Context, store.Pending) error {
		return nil
	}}); err == nil || !strings.Contains(err.Error(), collider) {
		t.Fatalf("Open over the colliding trigger = %v, want the apply to fail on %s", err, collider)
	}
	after := schemaNames(t, path)
	if !slices.Equal(after, preOpen) {
		t.Errorf("the failed apply changed sqlite_schema:\n got %v\nwant %v", after, preOpen)
	}
	if slices.Contains(after, "index title_kind_page") {
		t.Error("the failed apply left the list index behind")
	}
	for _, name := range mediaListTriggerNames {
		if name != collider && slices.Contains(after, name) {
			t.Errorf("the failed apply left trigger %s behind", name)
		}
	}
	if got := rawStrings(t, path, `SELECT name FROM collection_revision WHERE name = 'media-list'`); len(got) != 0 {
		t.Errorf("the failed apply wrote the media-list row: %v", got)
	}
	if got := rawStrings(t, path, "SELECT version || '|' || sha256 FROM boxset_schema_hash ORDER BY version"); !slices.Equal(got, hashesBefore) {
		t.Errorf("the failed apply changed the schema hashes: %v, was %v", got, hashesBefore)
	}
	if got := rawStrings(t, path, "SELECT count(*) FROM goose_db_version WHERE version_id = 10"); !slices.Equal(got, []string{"0"}) {
		t.Errorf("the failed apply recorded %v 00010 versions, want 0", got)
	}
	if got := rawStrings(t, path, "SELECT max(version_id) FROM goose_db_version"); !slices.Equal(got, []string{"9"}) {
		t.Errorf("the failed apply recorded %v, want version 9", got)
	}

	// Dropping the collider restores the version-nine installation, and one
	// retry applies 00010 exactly once.
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.ExecContext(ctx, "DROP TRIGGER "+collider); err != nil {
		t.Fatalf("drop the colliding trigger: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if got := schemaNames(t, path); !slices.Equal(got, before) {
		t.Errorf("dropping the collider left:\n got %v\nwant %v", got, before)
	}

	// A refused pre-migration backup stops the apply and changes nothing.
	refused := errors.New("no backup destination")
	if _, err := store.Open(ctx, path, store.Options{BeforeMigrate: func(context.Context, store.Pending) error {
		return refused
	}}); !errors.Is(err, refused) {
		t.Fatalf("Open over a refused backup = %v, want %v", err, refused)
	}
	if got := schemaNames(t, path); !slices.Equal(got, before) {
		t.Errorf("the refused migration changed sqlite_schema:\n got %v\nwant %v", got, before)
	}
	if got := rawStrings(t, path, `SELECT name FROM collection_revision WHERE name = 'media-list'`); len(got) != 0 {
		t.Errorf("the refused migration wrote the media-list revision row: %v", got)
	}
	if got := rawStrings(t, path, "SELECT max(version_id) FROM goose_db_version"); !slices.Equal(got, []string{"9"}) {
		t.Errorf("the refused migration recorded %v, want version 9", got)
	}

	// The retried apply takes its pre-migration snapshot and then migrates.
	var pending []store.Pending
	snapshot := filepath.Join(t.TempDir(), "pre-00010.db")
	db, err := store.Open(ctx, path, store.Options{BeforeMigrate: func(c context.Context, p store.Pending) error {
		pending = append(pending, p)
		return p.SnapshotInto(c, snapshot)
	}})
	if err != nil {
		t.Fatalf("store.Open over the pending list migration: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if len(pending) != 1 || pending[0].From != int64(len(mergedMigrationHashes)) || pending[0].To != migrationChainHead(t) {
		t.Fatalf("BeforeMigrate calls = %+v, want one from %d to %d", pending, len(mergedMigrationHashes), migrationChainHead(t))
	}
	if got := schemaNames(t, snapshot); slices.Contains(got, "index title_kind_page") {
		t.Error("the pre-migration snapshot already holds the list index")
	}
	if got := rawStrings(t, snapshot, `SELECT name FROM collection_revision WHERE name = 'media-list'`); len(got) != 0 {
		t.Errorf("the pre-migration snapshot already holds the media-list revision row: %v", got)
	}
	// The snapshot is kept before 00010 ran, so it still holds the seeded title
	// row and its membership: a snapshot missing either is incomplete.
	wantTitle := "tmdb:603|" + kindMovie + "|Kept Movie"
	if got := rawStrings(t, snapshot, `SELECT metadata_id || '|' || kind || '|' || name FROM title`); !slices.Equal(got, []string{wantTitle}) {
		t.Errorf("the pre-migration snapshot titles = %v, want the retained %q", got, wantTitle)
	}
	wantMember := fmt.Sprintf("%d|tmdb:603", int64(libr))
	if got := rawStrings(t, snapshot, `SELECT lt.library_id || '|' || t.metadata_id FROM library_title lt JOIN title t ON t.id = lt.title_id`); !slices.Equal(got, []string{wantMember}) {
		t.Errorf("the pre-migration snapshot memberships = %v, want %q", got, wantMember)
	}
	if got := rawStrings(t, path, "SELECT max(version_id) FROM goose_db_version"); !slices.Equal(got, []string{fmt.Sprint(migrationChainHead(t))}) {
		t.Errorf("the recovered file records %v, want version %d", got, migrationChainHead(t))
	}
	// The retried apply records 00010 exactly once.
	if got := rawStrings(t, path, "SELECT count(*) FROM boxset_schema_hash WHERE version = 10"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the recovery recorded %v 00010 hash rows, want 1", got)
	}
	if got := rawStrings(t, path, "SELECT count(*) FROM goose_db_version WHERE version_id = 10 AND is_applied = 1"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the recovery recorded %v applied 00010 versions, want 1", got)
	}
	if got := rawStrings(t, path, "SELECT count(*) FROM boxset_schema_hash WHERE version = 11"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the recovery recorded %v 00011 hash rows, want 1", got)
	}
	if got := rawStrings(t, path, "SELECT count(*) FROM goose_db_version WHERE version_id = 11 AND is_applied = 1"); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the recovery recorded %v applied 00011 versions, want 1", got)
	}
	if got := queryInt(t, db, "PRAGMA user_version"); got != store.SchemaVersion {
		t.Errorf("user_version after the recovery = %d, want %d", got, store.SchemaVersion)
	}
	hashes := storedHashes(t, db)
	for i, hash := range mergedMigrationHashes {
		if !strings.HasSuffix(hashes[i], "|"+hash) {
			t.Errorf("the recovery rewrote migration %d: %s", i+1, hashes[i])
		}
	}
	if got := mediaListRevision(t, db); got != 1 {
		t.Errorf("the recovered media-list revision = %d, want 1", got)
	}
	// The applied migration is usable and the retained row is intact.
	page, err := New(db).List(ctx, ListQuery{})
	if err != nil {
		t.Fatalf("List after the recovery: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].MetadataID != "tmdb:603" || page.Items[0].Name != "Kept Movie" {
		t.Errorf("the recovered catalogue lists %+v, want the retained tmdb:603", page.Items)
	}
}

// TestMediaListQueryPlans holds every supported filter and sort to an index
// plan: no page query sorts in a temporary B-tree, and the kind order comes
// from the composite index.
func TestMediaListQueryPlans(t *testing.T) {
	w := newListWorld(t, 54)
	filters := []struct {
		library int64
		kind    string
	}{
		{0, ""}, {0, kindMovie}, {0, kindSeries},
		{int64(w.libs["All"]), ""}, {int64(w.libs["All"]), kindMovie},
		{int64(w.libs["Even"]), kindSeries},
	}
	limit := int64(51)
	for _, f := range filters {
		for _, c := range []struct {
			name    string
			query   string
			args    []any
			indexed bool
		}{
			{"id ascending", qListID, []any{f.library, f.kind, limit}, false},
			{"id descending", qListIDDesc, []any{f.library, f.kind, limit}, false},
			{"kind ascending", qListKind, []any{f.library, f.kind, limit}, true},
			{"kind descending", qListKindDesc, []any{f.library, f.kind, limit}, true},
		} {
			name := fmt.Sprintf("%s library=%d kind=%q", c.name, f.library, f.kind)
			lines := planLines(t, w.db, c.query, c.args...)
			t.Logf("%s:\n\t%s", name, strings.Join(lines, "\n\t"))
			named := false
			for _, line := range lines {
				if strings.Contains(line, "TEMP B-TREE") {
					t.Errorf("%s builds a temp B-tree: %q", name, line)
				}
				named = named || strings.Contains(line, "title_kind_page")
			}
			if c.indexed && !named {
				t.Errorf("%s does not use title_kind_page: %v", name, lines)
			}
		}
	}
	for _, total := range []struct {
		name  string
		query string
		args  []any
	}{
		{"all titles total", qListTotal, []any{kindMovie}},
		{"library total", qListTotalLibrary, []any{int64(w.libs["Even"]), kindSeries}},
	} {
		all := strings.Join(planLines(t, w.db, total.query, total.args...), "\n")
		t.Logf("%s:\n%s", total.name, all)
		if strings.Contains(all, "TEMP B-TREE") || strings.Contains(all, "CORRELATED") {
			t.Errorf("%s sorts or correlates:\n%s", total.name, all)
		}
		if total.name == "library total" && !strings.Contains(all, "SEARCH lt USING COVERING INDEX sqlite_autoindex_library_title_1 (library_id=?)") {
			t.Errorf("library total does not seek unique memberships:\n%s", all)
		}
	}
	// A continuation is a keyset seek, not a scan: the id sort seeks the rowid
	// and the kind sort seeks the composite index with the bound key and id.
	for _, c := range []struct {
		name  string
		query string
		args  []any
		want  string
	}{
		{"id seek", qListIDAfter, []any{int64(0), "", int64(3), limit}, "SEARCH t USING INTEGER PRIMARY KEY"},
		{"id seek descending", qListIDAfterDesc, []any{int64(0), "", int64(3), limit}, "SEARCH t USING INTEGER PRIMARY KEY"},
		{"kind seek", qListKindAfter, []any{int64(0), "", kindMovie, int64(3), limit}, "SEARCH t USING INDEX title_kind_page"},
		{"kind seek descending", qListKindAfterDesc, []any{int64(0), "", kindMovie, int64(3), limit}, "SEARCH t USING INDEX title_kind_page"},
	} {
		lines := planLines(t, w.db, c.query, c.args...)
		t.Logf("%s:\n\t%s", c.name, strings.Join(lines, "\n\t"))
		if !strings.Contains(strings.Join(lines, "\n"), c.want) {
			t.Errorf("%s does not seek (%q): %v", c.name, c.want, lines)
		}
	}
}
