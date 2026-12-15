package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// firstMigration is the one embedded migration, read from the source tree rather
// than through the embed the production code uses.
const firstMigration = "migrations/00001_library.sql"

// secondMigration is a later migration only these proofs apply.
const secondMigration = "-- +goose Up\nCREATE TABLE extra (id INTEGER PRIMARY KEY) STRICT;\n"

var errInjected = errors.New("injected failure")

// firstMigrationSet is the embedded first migration as a standalone migration
// set. It reads the source tree and needs no *testing.T, so the re-exec'd
// migration children use it too.
func firstMigrationSet() (fstest.MapFS, error) {
	body, err := os.ReadFile(firstMigration)
	if err != nil {
		return nil, err
	}
	return fstest.MapFS{"00001_library.sql": {Data: body}}, nil
}

// oneSet is firstMigrationSet for a test.
func oneSet(t *testing.T) fstest.MapFS {
	t.Helper()
	set, err := firstMigrationSet()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// twoSet is the first migration plus secondMigration.
func twoSet(t *testing.T) fstest.MapFS {
	t.Helper()
	set := oneSet(t)
	set["00002_extra.sql"] = &fstest.MapFile{Data: []byte(secondMigration)}
	return set
}

// openSet is Open over an explicit migration set. The store is closed with the test.
func openSet(t *testing.T, path string, opts Options, src fs.FS) (*DB, error) {
	t.Helper()
	db, err := open(t.Context(), path, opts, src)
	if err == nil {
		t.Cleanup(func() { _ = db.Close() })
	}
	return db, err
}

func mustOpenSet(t *testing.T, path string, opts Options, src fs.FS) *DB {
	t.Helper()
	db, err := openSet(t, path, opts, src)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return db
}

// anyBackup is a BeforeMigrate hook that accepts and counts its calls.
func anyBackup(calls *int) func(context.Context, Pending) error {
	return func(context.Context, Pending) error {
		*calls++
		return nil
	}
}

// closeIt closes c and fails the test when it cannot.
func closeIt(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

// rawRows runs query on a plain driver connection and returns each row's columns joined by "|".
func rawRows(t *testing.T, path, query string) []string {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt(t, raw)
	raw.SetMaxOpenConns(1)
	rows, err := raw.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer closeIt(t, rows)
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprint(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// catalogOf is the file's own objects, as the adoption check reads them.
func catalogOf(t *testing.T, path string) []catalogEntry {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt(t, raw)
	got, err := readCatalog(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// tableNames lists every object name in the file.
func tableNames(t *testing.T, path string) string {
	t.Helper()
	return strings.Join(rawRows(t, path, "SELECT name FROM sqlite_schema ORDER BY name"), ",")
}

func gooseVersions(t *testing.T, path string) string {
	t.Helper()
	return strings.Join(rawRows(t, path, "SELECT version_id FROM goose_db_version WHERE is_applied = 1 ORDER BY id"), ",")
}

func storedHashes(t *testing.T, path string) []string {
	t.Helper()
	return rawRows(t, path, "SELECT version, sha256 FROM boxset_schema_hash ORDER BY version")
}

func fileSHA(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// bootstrapV1 returns the bytes of the six predecessor schema files in the order the old bootstrap applied them.
func bootstrapV1(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob("testdata/bootstrap-v1/*.sql")
	if err != nil || len(names) != 6 {
		t.Fatalf("bootstrap-v1 fixtures = %v (err %v), want six files", names, err)
	}
	slices.Sort(names)
	out := make([]string, len(names))
	for i, n := range names {
		body, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(body)
	}
	return out
}

// newPredecessor builds the file the temporary bootstrap produced: INCREMENTAL
// auto_vacuum, WAL, the six schema files in one go, user_version 1, no version record.
func newPredecessor(t *testing.T) string {
	t.Helper()
	path := newPath(t)
	stmts := append([]string{"PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=wal"}, bootstrapV1(t)...)
	rawExec(t, path, append(stmts, "PRAGMA user_version=1")...)
	return path
}

// populate writes rows through every predecessor table family the triggers touch.
func populate(t *testing.T, path string) {
	t.Helper()
	rawExec(t, path,
		"INSERT INTO title(id, metadata_id, kind, name) VALUES (1, 'tt1', 'series', 'alpha one')",
		"INSERT INTO library(id, name, default_monitored, default_naming_language, default_search_language, default_profile) VALUES (1, 'lib', 1, 'en', 'en', 'p')",
		"INSERT INTO slot(id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language) VALUES (1, 1, 'main', 'Main', 'p', 1, 'local', 1, 'en', 'en')",
		"INSERT INTO alias_generation(id, dataset, state) VALUES (1, 'd', 'active')",
		"INSERT INTO title_alias(id, title_id, generation_id, alias) VALUES (1, 1, 1, 'bravo two')",
	)
}

// migrationsThrough is the embedded migration set up to version, so a proof can
// start from a real earlier schema.
func migrationsThrough(t *testing.T, version int64) fstest.MapFS {
	t.Helper()
	src, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(src, ".")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, entry := range entries {
		digits, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseInt(digits, 10, 64)
		if err != nil || v > version {
			continue
		}
		body, err := fs.ReadFile(src, entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[entry.Name()] = &fstest.MapFile{Data: body}
	}
	return out
}

// TestMigrate applies the real 00012 tail over a populated 11 schema and keeps
// the keyed rows while adding the credential revisions and widening the key scope.
func TestMigrate(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")
	backup := 0
	old := mustOpenSet(t, path, Options{BeforeMigrate: anyBackup(&backup)}, migrationsThrough(t, 11))
	token := strings.Repeat("a", 64)
	session := strings.Repeat("b", 64)
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user (id, username, username_key, password_phc, role, disabled, revision, created_at) VALUES (7, 'kept', 'kept', 'phc', 'member', 0, 3, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session (id, token_sha256, user_id, epoch, created_at, expires_at) VALUES (11, ?, 7, 1, 1, 999999)`, session); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO api_key (id, token_sha256, user_id, name, scope, epoch, created_at, last_used_at) VALUES (13, ?, 7, 'desk', 'write', 1, 1, 0)`, token)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(&backup)})
	if err != nil {
		t.Fatalf("migrate to current: %v", err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if backup != 1 {
		t.Fatalf("pre-migration backup calls = %d, want 1", backup)
	}
	if err := next.Read(ctx, func(tx *sql.Tx) error {
		var keyScope, keyToken string
		var keyUser, keyRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT scope, token_sha256, user_id, revision FROM api_key WHERE id = 13`).Scan(&keyScope, &keyToken, &keyUser, &keyRevision); err != nil {
			return err
		}
		if keyScope != "write" || keyToken != token || keyUser != 7 || keyRevision != 1 {
			t.Fatalf("preserved api_key = %q %q %d %d", keyScope, keyToken, keyUser, keyRevision)
		}
		var sessionRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM session WHERE id = 11`).Scan(&sessionRevision); err != nil {
			return err
		}
		if sessionRevision != 1 {
			t.Fatalf("session revision = %d, want 1", sessionRevision)
		}
		var profiles int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile`).Scan(&profiles); err != nil {
			return err
		}
		var qualities int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile_quality`).Scan(&qualities); err != nil {
			return err
		}
		if profiles != 3 || qualities != 57 {
			t.Fatalf("profile rows = %d/%d, want 3 and 57", profiles, qualities)
		}
		var configs int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_current_config`).Scan(&configs); err != nil {
			return err
		}
		if configs != 0 {
			t.Fatalf("auth_current_config = %d rows before reconciliation, want 0", configs)
		}
		for _, table := range []string{"auth_execution", "client_config", "client_config_credential", "client_config_schema", "client_config_capability", "client_config_saved_policy",
			"grab_selection", "selected_work", "selected_member", "grab_intent", "grab_submission", "grab_observation", "member_admission", "member_custody", "grab_removal", "grab_correction", "grab_correction_member"} {
			var present int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&present); err != nil {
				return err
			}
			if present != 1 {
				t.Fatalf("migration 00017 did not create %s", table)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The rebuilt CHECK admits the new key kind and still refuses an unknown one.
	if err := next.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_key (id, token_sha256, user_id, name, scope, epoch, created_at, last_used_at) VALUES (21, ?, 7, 'indexers', 'indexer-admin', 1, 1, 0)`, strings.Repeat("c", 64)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_key (id, token_sha256, user_id, name, scope, epoch, created_at, last_used_at) VALUES (22, ?, 7, 'bogus', 'bogus', 1, 1, 0)`, strings.Repeat("d", 64)); err == nil {
			return errors.New("unknown key scope accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCanonicalTargetSchema proves the fresh current schema carries the complete
// 00012 tail: the exact profile rows, both credential revision columns and the
// one current-configuration table.
func TestCanonicalTargetSchema(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT name, cutoff, size_min_mib, size_max_mib FROM profile ORDER BY id`)
		if err != nil {
			return err
		}
		defer closeIt(t, rows)
		want := [][4]string{{"any", "bluray-720p", "0", ""}, {"HD-1080p", "bluray-1080p", "500", "20000"}, {"HD-720p/SD", "bluray-720p", "200", "8000"}}
		var got [][4]string
		for rows.Next() {
			var name, cutoff string
			var min int64
			var max sql.NullInt64
			if err := rows.Scan(&name, &cutoff, &min, &max); err != nil {
				return err
			}
			maxText := ""
			if max.Valid {
				maxText = strconv.FormatInt(max.Int64, 10)
			}
			got = append(got, [4]string{name, cutoff, strconv.FormatInt(min, 10), maxText})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("profiles = %v, want %v", got, want)
		}
		for _, query := range []string{
			`SELECT count(*) FROM pragma_table_info('session') WHERE name = 'revision'`,
			`SELECT count(*) FROM pragma_table_info('api_key') WHERE name = 'revision'`,
			`SELECT count(*) FROM pragma_table_info('auth_current_config') WHERE name = 'bypass_revision'`,
			`SELECT count(*) FROM pragma_table_info('auth_current_config') WHERE name = 'validated_config_digest'`,
		} {
			var n int
			if err := tx.QueryRowContext(ctx, query).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("%s missing", query)
			}
		}
		// The actual movie and title-source tail is part of this target too: the
		// canonical title carries its identity selectors, and the observation and
		// clock relations exist with their closed arms.
		for _, query := range []string{
			`SELECT count(*) FROM pragma_table_info('title') WHERE name = 'identity_state'`,
			`SELECT count(*) FROM pragma_table_info('title') WHERE name = 'identity_revision'`,
			`SELECT count(*) FROM pragma_table_info('title') WHERE name = 'metadata_observation_id'`,
			`SELECT count(*) FROM pragma_table_info('title') WHERE name = 'name_observation_id'`,
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'metadata_title_observation'`,
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'metadata_source_clock'`,
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'movie_release'`,
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'movie_history'`,
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'tag'`,
		} {
			var n int
			if err := tx.QueryRowContext(ctx, query).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("%s missing", query)
			}
		}
		// The 00016 indexer/release tail is part of the fresh target too: every
		// source, query, attempt, release and budget relation exists with the
		// columns and unique keys its owner depends on.
		for _, table := range []string{
			"indexer_config", "indexer_settings", "indexer_capability", "indexer_status",
			"indexer_search", "indexer_campaign", "indexer_query", "indexer_physical_attempt",
			"release_artifact", "release_cache", "release_search_result", "outbound_budget",
		} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("00016 table %s missing", table)
			}
		}
		for _, column := range []struct{ table, name string }{
			{"indexer_config", "capability_revision"},
			{"indexer_config", "api_limit"},
			{"indexer_config", "grab_window_s"},
			{"indexer_status", "last_test_at"},
			{"indexer_query", "reason"},
			{"indexer_physical_attempt", "response_digest"},
			{"release_cache", "artifact_id"},
			{"outbound_budget", "hold_until_ms"},
		} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, column.table, column.name).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("00016 column %s.%s missing", column.table, column.name)
			}
		}
		for _, index := range []string{"indexer_config_enabled", "indexer_campaign_kind", "release_cache_search", "indexer_query_search"} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'index' AND name = ?`, index).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("00016 index %s missing", index)
			}
		}
		var profiles, qualities int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile`).Scan(&profiles); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile_quality`).Scan(&qualities); err != nil {
			return err
		}
		if profiles != 3 || qualities != 57 {
			t.Fatalf("profile rows = %d/%d", profiles, qualities)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestConnectionsMigrations proves the connections schema is part of the
// fresh target: its four tables exist, the connections migration is the
// last applied version, and its closed kind and status arms refuse junk.
func TestConnectionsMigrations(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"connection", "connection_target", "connection_secret", "connection_attempt"} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("connections table %s missing", table)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO connection (id, kind, name, url, created_at, updated_at) VALUES (1, 'bogus', 'x', 'https://hooks.example.com/', 1, 1)`); err == nil {
			return errors.New("unknown connection kind accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO connection_attempt (id, connection_id, kind, status, created_at) VALUES (1, 99, 'test', 'bogus', 1)`); err == nil {
			return errors.New("unknown attempt status accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationHashes(t *testing.T) {
	path := newPath(t)
	db := openStore(t, path, Options{})
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migration files = %v (err %v)", files, err)
	}
	slices.Sort(files)
	var wantRows []string
	wantVersions := []string{"0"}
	for _, f := range files {
		version, err := strconv.Atoi(filepath.Base(f)[:5])
		if err != nil {
			t.Fatalf("migration file %q: %v", f, err)
		}
		wantRows = append(wantRows, fmt.Sprintf("%d|%s", version, fileSHA(t, f)))
		wantVersions = append(wantVersions, fmt.Sprint(version))
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := storedHashes(t, path); !slices.Equal(got, wantRows) {
		t.Errorf("stored hashes = %v, want the SHA-256 of each embedded file %v", got, wantRows)
	}
	if got := gooseVersions(t, path); got != strings.Join(wantVersions, ",") {
		t.Errorf("applied versions = %q, want %q", got, strings.Join(wantVersions, ","))
	}
	if got := rawRows(t, path, "PRAGMA user_version"); !slices.Equal(got, []string{fmt.Sprint(SchemaVersion)}) {
		t.Errorf("user_version = %v, want the managed format [%d]", got, SchemaVersion)
	}
	// An untouched file reopens with nothing pending, so it needs no backup hook.
	mustOpenSet(t, path, Options{}, mustSub(t))
}

func mustSub(t *testing.T) fs.FS {
	t.Helper()
	src, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// The first migration carries the six predecessor files byte for byte; only
// goose annotation lines, the hash table before them and the user_version stamp after are new.
func TestMigrationCarriesBootstrapBytes(t *testing.T) {
	body, err := os.ReadFile(firstMigration)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, line := range strings.SplitAfter(string(body), "\n") {
		if !strings.HasPrefix(line, "-- +goose ") {
			kept = append(kept, line)
		}
	}
	want := strings.Join(bootstrapV1(t), "\n")
	if !strings.Contains(strings.Join(kept, ""), want) {
		t.Fatal("the first migration, without goose annotations, does not contain the six bootstrap-v1 files byte for byte, in order")
	}
}

func TestMigrationHashMismatchRefused(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(t *testing.T, path string) fs.FS // returns the set to reopen with
	}{
		{"stored hash edited", func(t *testing.T, path string) fs.FS {
			rawExec(t, path, "UPDATE boxset_schema_hash SET sha256 = '"+strings.Repeat("0", 64)+"' WHERE version = 1")
			return oneSet(t)
		}},
		{"stored hash deleted", func(t *testing.T, path string) fs.FS {
			rawExec(t, path, "DELETE FROM boxset_schema_hash")
			return oneSet(t)
		}},
		{"embedded file edited", func(t *testing.T, path string) fs.FS {
			set := oneSet(t)
			set["00001_library.sql"].Data = append(set["00001_library.sql"].Data, "\n-- edited after merge\n"...)
			return set
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := newPath(t)
			closeIt(t, mustOpenSet(t, path, Options{}, oneSet(t)))
			src := tc.tamper(t, path)
			beforeNames, beforeRows := tableNames(t, path), storedHashes(t, path)
			calls := 0
			db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, src)
			if db != nil || !errors.Is(err, ErrSchemaHash) {
				t.Fatalf("open = %v, %v; want no DB and ErrSchemaHash", db, err)
			}
			if calls != 0 {
				t.Errorf("BeforeMigrate ran %d times before the hash refusal, want 0", calls)
			}
			if got := tableNames(t, path); got != beforeNames {
				t.Errorf("refusal changed the objects: %q, was %q", got, beforeNames)
			}
			if got := storedHashes(t, path); !slices.Equal(got, beforeRows) {
				t.Errorf("refusal changed the stored hashes: %v, was %v", got, beforeRows)
			}
		})
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, twoSet(t)))
	before := tableNames(t, path)
	calls := 0
	db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, oneSet(t))
	if db != nil || !errors.Is(err, ErrSchemaNewer) {
		t.Fatalf("open with the older binary = %v, %v; want no DB and ErrSchemaNewer", db, err)
	}
	if calls != 0 {
		t.Errorf("BeforeMigrate ran %d times before the newer-schema refusal, want 0", calls)
	}
	if got := tableNames(t, path); got != before {
		t.Errorf("refusal changed the objects: %q, was %q", got, before)
	}
	if got := gooseVersions(t, path); got != "0,1,2" {
		t.Errorf("applied versions after the refusal = %q, want 0,1,2", got)
	}
}

// Pending migrations of a file that has no goose_db_version are found by
// read-only SQL: at the hook, and after a refused hook, the file has no version table.
func TestPendingReadDoesNotCreateVersionTable(t *testing.T) {
	path := newPredecessor(t)
	populate(t, path)
	before := tableNames(t, path)
	var atHook string
	var pending Pending
	hook := func(_ context.Context, p Pending) error {
		pending = p
		atHook = tableNames(t, path)
		return errInjected
	}
	db, err := openSet(t, path, Options{BeforeMigrate: hook}, oneSet(t))
	if db != nil || !errors.Is(err, errInjected) {
		t.Fatalf("open with a refusing hook = %v, %v; want no DB and the hook's error", db, err)
	}
	if pending.From != 0 || pending.To != 1 || pending.SnapshotInto == nil {
		t.Errorf("Pending = {From %d To %d SnapshotInto nil:%v}, want From 0, To 1 and a snapshot function", pending.From, pending.To, pending.SnapshotInto == nil)
	}
	if atHook != before {
		t.Errorf("objects at the hook = %q, want the untouched %q", atHook, before)
	}
	if after := tableNames(t, path); after != before {
		t.Errorf("objects after the refused hook = %q, want %q: no version or hash table may exist", after, before)
	}
	for _, name := range []string{"goose_db_version", "boxset_schema_hash"} {
		if strings.Contains(tableNames(t, path), name) {
			t.Errorf("%s exists on a file whose pending migrations were only read", name)
		}
	}
}

func TestPendingWithoutHookRefused(t *testing.T) {
	t.Run("predecessor file", func(t *testing.T) {
		path := newPredecessor(t)
		before := tableNames(t, path)
		db, err := openSet(t, path, Options{}, oneSet(t))
		if db != nil || !errors.Is(err, ErrBackupRequired) {
			t.Fatalf("open without a hook = %v, %v; want no DB and ErrBackupRequired", db, err)
		}
		if got := tableNames(t, path); got != before {
			t.Errorf("refusal changed the objects: %q, was %q", got, before)
		}
	})
	t.Run("migrated file with a newer embedded migration", func(t *testing.T) {
		path := newPath(t)
		closeIt(t, mustOpenSet(t, path, Options{}, oneSet(t)))
		before := tableNames(t, path)
		db, err := openSet(t, path, Options{}, twoSet(t))
		if db != nil || !errors.Is(err, ErrBackupRequired) {
			t.Fatalf("open without a hook = %v, %v; want no DB and ErrBackupRequired", db, err)
		}
		if got := tableNames(t, path); got != before {
			t.Errorf("refusal changed the objects: %q, was %q", got, before)
		}
	})
	t.Run("empty file needs no hook", func(t *testing.T) {
		mustOpenSet(t, newPath(t), Options{}, twoSet(t))
	})
}

// A failure injected after the migration body, version row and hash row were
// written rolls all three back: no table, version or hash row of the failed migration remains.
func TestMigrationAtomicCrash(t *testing.T) {
	failAt := func(version int64) func(int64) error {
		return func(v int64) error {
			if v == version {
				return errInjected
			}
			return nil
		}
	}

	t.Run("later migration", func(t *testing.T) {
		path := newPath(t)
		closeIt(t, mustOpenSet(t, path, Options{}, oneSet(t)))
		beforeNames, beforeRows, beforeVersions := tableNames(t, path), storedHashes(t, path), gooseVersions(t, path)
		calls := 0
		db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls), failAfterRecord: failAt(2)}, twoSet(t))
		if db != nil || !errors.Is(err, errInjected) {
			t.Fatalf("open = %v, %v; want no DB and the injected failure", db, err)
		}
		if calls != 1 {
			t.Errorf("BeforeMigrate ran %d times, want 1", calls)
		}
		if got := tableNames(t, path); got != beforeNames {
			t.Errorf("objects after the failed migration = %q, want %q (no table from the body)", got, beforeNames)
		}
		if got := storedHashes(t, path); !slices.Equal(got, beforeRows) {
			t.Errorf("hash rows = %v, want %v", got, beforeRows)
		}
		if got := gooseVersions(t, path); got != beforeVersions {
			t.Errorf("applied versions = %q, want %q", got, beforeVersions)
		}
		// The same file migrates once the failure is gone.
		mustOpenSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, twoSet(t))
		if got := gooseVersions(t, path); got != "0,1,2" {
			t.Errorf("applied versions after the retry = %q, want 0,1,2", got)
		}
		if got := rawRows(t, path, "SELECT count(*) FROM sqlite_schema WHERE name = 'extra'"); got[0] != "1" {
			t.Errorf("table extra after the retry: count %v, want 1", got)
		}
	})

	t.Run("first migration of an empty file", func(t *testing.T) {
		path := newPath(t)
		db, err := openSet(t, path, Options{failAfterRecord: failAt(1)}, oneSet(t))
		if db != nil || !errors.Is(err, errInjected) {
			t.Fatalf("open = %v, %v; want no DB and the injected failure", db, err)
		}
		// goose commits its own version table before the first migration; nothing of the migration remains.
		if got := tableNames(t, path); got != "goose_db_version,sqlite_sequence" {
			t.Errorf("objects after the failed first migration = %q, want only goose's version table", got)
		}
		if got := gooseVersions(t, path); got != "0" {
			t.Errorf("applied versions = %q, want only goose's zero row", got)
		}
		if got := rawRows(t, path, "PRAGMA user_version"); got[0] != "0" {
			t.Errorf("user_version = %v, want 0: the stamp is part of the rolled-back body", got)
		}
		// Not bricked: the next Open completes the first migration.
		mustOpenSet(t, path, Options{}, oneSet(t))
		if got := gooseVersions(t, path); got != "0,1" {
			t.Errorf("applied versions after the retry = %q, want 0,1", got)
		}
		if got := storedHashes(t, path); len(got) != 1 {
			t.Errorf("hash rows after the retry = %v, want one", got)
		}
	})

	t.Run("adoption of a predecessor file", func(t *testing.T) {
		path := newPredecessor(t)
		populate(t, path)
		before := tableNames(t, path)
		calls := 0
		db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls), failAfterRecord: failAt(1)}, oneSet(t))
		if db != nil || !errors.Is(err, errInjected) {
			t.Fatalf("open = %v, %v; want no DB and the injected failure", db, err)
		}
		if got := tableNames(t, path); got != before {
			t.Errorf("objects after the failed adoption = %q, want the untouched %q", got, before)
		}
		if got := rawRows(t, path, "PRAGMA user_version"); got[0] != "1" {
			t.Errorf("user_version after the failed adoption = %v, want the legacy 1: the stamp commits with the history", got)
		}
		mustOpenSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, oneSet(t))
		if got := gooseVersions(t, path); got != "0,1" {
			t.Errorf("applied versions after the retry = %q, want 0,1", got)
		}
		if got := rawRows(t, path, "PRAGMA user_version"); got[0] != fmt.Sprint(SchemaVersion) {
			t.Errorf("user_version after the adoption = %v, want the managed %d", got, SchemaVersion)
		}
	})
}

func TestNoTransactionRejected(t *testing.T) {
	for _, annotation := range []string{"-- +goose NO TRANSACTION", "-- +goose no transaction", "--+goose  NO TRANSACTION "} {
		t.Run(annotation, func(t *testing.T) {
			path := newPath(t)
			src := fstest.MapFS{"00001_x.sql": {Data: []byte("-- +goose Up\n" + annotation + "\nCREATE TABLE t (x INTEGER) STRICT;\n")}}
			db, err := openSet(t, path, Options{}, src)
			if db != nil || !errors.Is(err, errNoTransaction) {
				t.Fatalf("open = %v, %v; want no DB and errNoTransaction", db, err)
			}
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused migration set still created the file: stat err %v", err)
			}
		})
	}
	// A comment that is not a goose annotation is not refused.
	ok := fstest.MapFS{"00001_x.sql": {Data: []byte("-- +goose Up\n-- NO TRANSACTION is mentioned here\nCREATE TABLE t (x INTEGER) STRICT;\n")}}
	if _, err := loadMigrations(ok); err != nil {
		t.Errorf("loadMigrations on a plain comment = %v, want nil", err)
	}
}

func TestMigrationFileNames(t *testing.T) {
	body := &fstest.MapFile{Data: []byte("-- +goose Up\nSELECT 1;\n")}
	bad := map[string]fstest.MapFS{
		"short":       {"1_a.sql": body},
		"not digits":  {"0000a_a.sql": body},
		"no name":     {"00001.sql": body},
		"duplicate":   {"00001_a.sql": body, "00001_b.sql": body},
		"empty":       {},
		"only others": {"README.md": body},
	}
	for name, src := range bad {
		if set, err := loadMigrations(src); err == nil {
			t.Errorf("%s: loadMigrations = %+v, want an error", name, set)
		}
	}
	set, err := loadMigrations(fstest.MapFS{"00001_a.sql": body, "00002_b.sql": body, "notes.txt": body})
	if err != nil || set.max() != 2 {
		t.Fatalf("loadMigrations of a clean set = %+v, %v; want two migrations", set, err)
	}
	// Allocated gaps (versions owned by workspaces not yet built in this
	// tree) load in strictly increasing order; max is the last version.
	set, err = loadMigrations(fstest.MapFS{"00001_a.sql": body, "00026_b.sql": body, "00034_c.sql": body})
	if err != nil || set.max() != 34 {
		t.Fatalf("loadMigrations of a gapped set = %+v, %v; want max 34", set, err)
	}
}

// Auto-vacuum is fixed in the bootstrap, before goose creates its version table
// or any table exists.
func TestFreshAutoVacuumBeforeVersionTable(t *testing.T) {
	path := newPath(t)
	base, err := sqlite.NewConnector(path + "?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := bootstrap(t.Context(), base)
	if err != nil || !fresh {
		t.Fatalf("bootstrap = %v, %v; want a fresh file", fresh, err)
	}
	if got := rawRows(t, path, "PRAGMA auto_vacuum"); got[0] != "2" {
		t.Errorf("auto_vacuum before any table = %v, want 2", got)
	}
	if got := rawRows(t, path, "PRAGMA journal_mode"); got[0] != "wal" {
		t.Errorf("journal_mode before any table = %v, want wal", got)
	}
	if got := tableNames(t, path); got != "" {
		t.Errorf("objects after the bootstrap = %q, want none: goose_db_version must not exist yet", got)
	}

	mustOpenSet(t, path, Options{}, oneSet(t))
	if !strings.Contains(tableNames(t, path), "goose_db_version") {
		t.Error("the migration did not create goose_db_version")
	}
	if got := rawRows(t, path, "PRAGMA auto_vacuum"); got[0] != "2" {
		t.Errorf("auto_vacuum after the migration = %v, want 2", got)
	}
}

// policyProbe is a migration that records the settings of the connection the
// migration runner gave it, so the proof reads what the provider's own
// connection carried rather than a separately constructed one.
const policyProbe = `-- +goose Up
CREATE TABLE migration_policy AS SELECT
    (SELECT journal_size_limit FROM pragma_journal_size_limit) AS journal_size_limit,
    (SELECT foreign_keys FROM pragma_foreign_keys) AS foreign_keys,
    (SELECT synchronous FROM pragma_synchronous) AS synchronous,
    (SELECT timeout FROM pragma_busy_timeout) AS busy_timeout,
    (SELECT cache_size FROM pragma_cache_size) AS cache_size,
    (SELECT query_only FROM pragma_query_only) AS query_only,
    (SELECT auto_vacuum FROM pragma_auto_vacuum) AS auto_vacuum;
`

// Every physical connection the store opens reads journal_size_limit back as
// 64 MiB: both pools under connection churn, and the connection a migration
// body itself runs on.
func TestJournalSizeLimitEveryConnection(t *testing.T) {
	const want = "67108864" // 64 MiB, independent of newPolicy
	path := newPath(t)
	db := openStore(t, path, Options{ConnMaxLifetime: time.Millisecond})
	for range 3*ReaderCount() + 3 {
		for _, writer := range []bool{false, true} {
			fn := func(tx *sql.Tx) error {
				var got string
				if err := tx.QueryRow("PRAGMA journal_size_limit").Scan(&got); err != nil {
					return err
				}
				if got != want {
					t.Errorf("writer=%v: journal_size_limit = %s, want %s", writer, got, want)
				}
				return nil
			}
			var err error
			if writer {
				err = db.Write(t.Context(), fn)
			} else {
				err = db.Read(t.Context(), fn)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(5 * time.Millisecond) // retire the pooled connections: every round dials new physical ones
	}
	if st := db.Stats(); st.WriterConnects <= 1 || st.ReaderConnects <= int64(ReaderCount()) {
		t.Errorf("connects writer %d reader %d: churn did not open new physical connections", st.WriterConnects, st.ReaderConnects)
	}

	// The migration connection, on a fresh file and on an adopted predecessor.
	for name, newFile := range map[string]func(*testing.T) string{
		"fresh file":       newPath,
		"predecessor file": newPredecessor,
	} {
		t.Run(name, func(t *testing.T) {
			path := newFile(t)
			src := oneSet(t)
			src["00002_policy.sql"] = &fstest.MapFile{Data: []byte(policyProbe)}
			calls := 0
			db := mustOpenSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, src)
			recorded := map[string]string{}
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				var jsl, fk, sync, busy, cache, qo, av string
				if err := tx.QueryRow("SELECT journal_size_limit, foreign_keys, synchronous, busy_timeout, cache_size, query_only, auto_vacuum FROM migration_policy").
					Scan(&jsl, &fk, &sync, &busy, &cache, &qo, &av); err != nil {
					return err
				}
				recorded = map[string]string{"journal_size_limit": jsl, "foreign_keys": fk, "synchronous": sync, "busy_timeout": busy, "cache_size": cache, "query_only": qo, "auto_vacuum": av}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if got := recorded["journal_size_limit"]; got != want {
				t.Errorf("migration connection journal_size_limit = %s, want %s", got, want)
			}
			// The migration connection is a writer: the rest of the writer policy, from literals.
			wantWriter := wantSettings("0")
			for name, got := range recorded {
				if w := wantWriter[name]; got != w {
					t.Errorf("migration connection %s = %s, want %s", name, got, w)
				}
			}
		})
	}
}

func TestPredecessorFileAdopted(t *testing.T) {
	path := newPredecessor(t)
	populate(t, path)
	before := catalogOf(t, path)

	var pending []Pending
	snapshot := filepath.Join(t.TempDir(), "pre-migration.db")
	hook := func(ctx context.Context, p Pending) error {
		pending = append(pending, p)
		if err := p.SnapshotInto(ctx, snapshot); err != nil {
			return err
		}
		if got := tableNames(t, snapshot); strings.Contains(got, "goose_db_version") || strings.Contains(got, "boxset_schema_hash") {
			t.Errorf("the snapshot taken at the hook already has migration tables: %q", got)
		}
		return nil
	}
	db := mustOpenSet(t, path, Options{BeforeMigrate: hook}, oneSet(t))
	if len(pending) != 1 || pending[0].From != 0 || pending[0].To != 1 {
		t.Fatalf("Pending calls = %+v, want one {From 0 To 1}", pending)
	}
	if got := rawRows(t, snapshot, "SELECT count(*) FROM title"); got[0] != "1" {
		t.Errorf("snapshot title rows = %v, want the populated 1", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Version 1 and its hash were recorded; nothing existing changed.
	if got, want := storedHashes(t, path), []string{"1|" + fileSHA(t, firstMigration)}; !slices.Equal(got, want) {
		t.Errorf("stored hashes = %v, want %v", got, want)
	}
	if got := gooseVersions(t, path); got != "0,1" {
		t.Errorf("applied versions = %q, want 0,1", got)
	}
	if got := rawRows(t, path, "PRAGMA user_version"); got[0] != fmt.Sprint(SchemaVersion) {
		t.Errorf("user_version after the adoption = %v, want the managed %d", got, SchemaVersion)
	}
	after := catalogOf(t, path)
	if !slices.Equal(before, after) {
		t.Errorf("sqlite_schema changed by the adoption:\nbefore %+v\nafter  %+v", before, after)
	}
	// Schema equivalence: a freshly migrated file has the same objects.
	freshPath := newPath(t)
	closeIt(t, mustOpenSet(t, freshPath, Options{}, oneSet(t)))
	if fresh := catalogOf(t, freshPath); !slices.Equal(fresh, after) {
		t.Errorf("adopted file's sqlite_schema differs from a freshly migrated file's")
	}
	if got, want := rawRows(t, path, "SELECT name FROM sqlite_schema WHERE name IN ('goose_db_version', 'boxset_schema_hash') ORDER BY name"), []string{"boxset_schema_hash", "goose_db_version"}; !slices.Equal(got, want) {
		t.Errorf("record tables = %v, want %v", got, want)
	}

	// Retained data, and the triggers still work on it.
	for query, want := range map[string]string{
		"SELECT count(*) FROM title":                                         "1",
		"SELECT count(*) FROM title_rollup":                                  "1",
		"SELECT count(*) FROM title_search WHERE title_search MATCH 'alp'":   "1",
		"SELECT count(*) FROM title_search WHERE title_search MATCH 'bravo'": "1",
		"SELECT alias_count FROM alias_generation WHERE id = 1":              "1",
		"SELECT count(*) FROM pragma_foreign_key_check":                      "0",
		"SELECT integrity_check FROM pragma_integrity_check":                 "ok",
		"SELECT count(*) FROM slot WHERE owner = 'local' AND is_primary = 1": "1",
	} {
		if got := rawRows(t, path, query); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v, want %s", query, got, want)
		}
	}

	// Reopening needs no hook: nothing is pending.
	reopened := mustOpenSet(t, path, Options{}, oneSet(t))
	if err := reopened.Read(t.Context(), func(tx *sql.Tx) error {
		if n := rowCount(t, tx, "title"); n != 1 {
			t.Errorf("reopened title rows = %d, want 1", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	closeIt(t, reopened)
	var upgrade []Pending
	closeIt(t, mustOpenSet(t, path, Options{BeforeMigrate: func(_ context.Context, p Pending) error {
		upgrade = append(upgrade, p)
		return nil
	}}, mustSub(t)))
	if len(upgrade) != 1 || upgrade[0].From != 1 || upgrade[0].To != 54 {
		t.Fatalf("adopted search upgrade = %+v, want one from 1 to 54", upgrade)
	}
	for query, want := range map[string]string{
		"SELECT count(*) FROM title":        "1",
		"SELECT count(*) FROM title_rollup": "1",
		"SELECT title_id FROM title_search_term WHERE term = 'alpha one' ORDER BY title_id LIMIT 10": "1",
		"SELECT title_id FROM title_search_term WHERE term = 'bravo two' ORDER BY title_id LIMIT 10": "1",
		"SELECT alias_count FROM alias_generation WHERE id = 1":                                      "1",
		"SELECT count(*) FROM pragma_foreign_key_check":                                              "0",
		"SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND instr(sql, '_old') > 0":         "0",
		"SELECT integrity_check FROM pragma_integrity_check":                                         "ok",
		"SELECT count(*) FROM slot WHERE owner = 'local' AND is_primary = 1":                         "1",
	} {
		if got := rawRows(t, path, query); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %v, want %s", query, got, want)
		}
	}

	// FK-enforced inserts into every mig41-repaired child prove the repaired
	// parent spellings resolve at head; parent rows satisfy the other FKs.
	installation := rawRows(t, path, "SELECT install_id FROM installation WHERE id = 1")[0]
	hexA, hexB, hexC, hexD := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	parents := []string{
		`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version, origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings, remove_completed_downloads, remove_failed_downloads, created_at, updated_at) VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8', 'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
		`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at) VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
		`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries, physical_reserved, physical_finished, revision) VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
		`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision) VALUES (1, 1, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
		`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at) VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
		`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at) VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + hexA + `', 7, 'key', 1, 1, 1, 1, '["library:read"]', '` + hexB + `', '` + hexC + `', 999999, 1)`,
		`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at) VALUES (1, 1, 1, 1, 'rel-1', 1, 'torrent', 'Movie 1 2021 1080p BluRay x264-GROUP', 1, '{"title":"Movie 1"}', 1)`,
		`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key, protocol, release_key, state, revision, created_at, updated_at) VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + hexA + `', 'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
		`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 1, 1, 'admitted')`,
		`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (1, 1, 1, 1, 1, 'unknown')`,
		`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1, 1, 1, 1, 'main', '{}')`,
		`INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, revision, created_at, updated_at) VALUES (1, 1, 1, 1, 'pending', 1, 1, 1)`,
	}
	children := []string{
		`INSERT INTO download_item (id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, revision, created_at, updated_at) VALUES (1, 'cinema', 1, 'item-1', 'torrent', 'Movie 1', 11, 'downloading', 1, 1, 1)`,
		`INSERT INTO download_observation (id, client_id, item_id, generation, sequence, state, observed_at) VALUES (1, 'cinema', 'item-1', 0, 0, 'downloading', 1)`,
		`INSERT INTO download_poll (client_id, generation, state, coalesced, revision) VALUES ('cinema', 0, 'idle', 0, 1)`,
		`INSERT INTO download_outcome (id, selected_work_id, slot_id, ordinal, state, revision, created_at, updated_at) VALUES (1, 1, 1, 1, 'pending', 1, 1, 1)`,
		`INSERT INTO download_removal (id, selected_work_id, slot_id, client_id, item_id, execution_id, state, revision, created_at, updated_at) VALUES (1, 1, 1, 'cinema', 'item-1', 1, 'requested', 1, 1, 1)`,
		`INSERT INTO series_member_outcome_attestation (outcome_id, selected_work_id, slot_id, title_id, episode_id, required_part_id, publication_receipt_id, evidence_sha256, attested_at) VALUES (1, 1, 1, 1, 1, 1, NULL, '` + hexD + `', 1)`,
	}
	rawExec(t, path, append([]string{"PRAGMA foreign_keys = ON"}, append(parents, children...)...)...)
}

// A predecessor file whose binary also embeds a later migration is adopted at
// version 1 and then migrated, behind one hook call.
func TestPredecessorFileAdoptedThenMigrated(t *testing.T) {
	path := newPredecessor(t)
	populate(t, path)
	var pending []Pending
	hook := func(_ context.Context, p Pending) error {
		pending = append(pending, p)
		return nil
	}
	closeIt(t, mustOpenSet(t, path, Options{BeforeMigrate: hook}, twoSet(t)))
	if len(pending) != 1 || pending[0].From != 0 || pending[0].To != 2 {
		t.Fatalf("Pending calls = %+v, want one {From 0 To 2}", pending)
	}
	if got := gooseVersions(t, path); got != "0,1,2" {
		t.Errorf("applied versions = %q, want 0,1,2", got)
	}
	want := []string{"1|" + fileSHA(t, firstMigration), "2|" + hashOf(secondMigration)}
	if got := storedHashes(t, path); !slices.Equal(got, want) {
		t.Errorf("stored hashes = %v, want %v", got, want)
	}
	if got := rawRows(t, path, "SELECT count(*) FROM title"); got[0] != "1" {
		t.Errorf("title rows = %v, want 1", got)
	}
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// A file with tables, no record tables and objects other than the first
// migration's is neither a predecessor file nor adoptable.
func TestForeignFileRefused(t *testing.T) {
	cases := map[string][]string{
		"extra table": {"PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=wal", "CREATE TABLE t (x)", "PRAGMA user_version=1"},
		"missing table": append(append([]string{"PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=wal"}, bootstrapV1(t)...),
			"DROP TABLE persona", "PRAGMA user_version=1"),
		"only one record table": {"PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=wal", "CREATE TABLE boxset_schema_hash (version INTEGER PRIMARY KEY, sha256 TEXT)", "PRAGMA user_version=1"},
	}
	for name, stmts := range cases {
		t.Run(name, func(t *testing.T) {
			path := newPath(t)
			rawExec(t, path, stmts...)
			before := tableNames(t, path)
			calls := 0
			db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, oneSet(t))
			if db != nil || !errors.Is(err, ErrSchemaMismatch) {
				t.Fatalf("open = %v, %v; want no DB and ErrSchemaMismatch", db, err)
			}
			if calls != 0 {
				t.Errorf("BeforeMigrate ran %d times for a file that is not adoptable", calls)
			}
			if got := tableNames(t, path); got != before {
				t.Errorf("refusal changed the objects: %q, was %q", got, before)
			}
		})
	}
}

// Embedding the full driver surface preserves database/sql cancellation and reuse.
type backfillProbeDriverConn interface {
	driver.Conn
	driver.ConnPrepareContext
	driver.ConnBeginTx
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
	sqlite.HookRegisterer
}

type backfillProbeConnector struct {
	driver.Connector
	hook           sqlite.PreUpdateHookFn
	opened, closed atomic.Int64
}

func (c *backfillProbeConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	full, ok := conn.(backfillProbeDriverConn)
	if !ok {
		return nil, errors.Join(fmt.Errorf("fixture: sqlite connection %T lacks migration interfaces", conn), conn.Close())
	}
	full.RegisterPreUpdateHook(c.hook)
	c.opened.Add(1)
	return &backfillProbeConn{backfillProbeDriverConn: full, closed: &c.closed}, nil
}

type backfillProbeConn struct {
	backfillProbeDriverConn
	closed *atomic.Int64
}

func (c *backfillProbeConn) Close() error {
	c.RegisterPreUpdateHook(nil)
	c.closed.Add(1)
	return c.backfillProbeDriverConn.Close()
}

func TestTitleSearchDocInterruptedBackfill(t *testing.T) {
	ctx := t.Context()
	src := mustSub(t)
	names, err := fs.Glob(src, "*.sql")
	if err != nil || len(names) < 21 {
		t.Fatalf("migration chain = %v, %v; want at least twenty-one files", names, err)
	}
	set, prior, src21 := fstest.MapFS{}, fstest.MapFS{}, fstest.MapFS{}
	for i, name := range names {
		if i < 21 {
			body, err := fs.ReadFile(src, name)
			if err != nil {
				t.Fatal(err)
			}
			src21[name] = &fstest.MapFile{Data: body}
		}
	}
	for _, name := range names[:10] {
		body, err := fs.ReadFile(src, name)
		if err != nil {
			t.Fatal(err)
		}
		set[name] = &fstest.MapFile{Data: body}
		prior[name] = set[name]
	}
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, prior))
	populate(t, path)
	rawExec(t, path,
		`INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tt2', 'movie', 'charlie two')`,
		`INSERT INTO title_alias (id, title_id, alias) VALUES (2, 1, 'manual alias')`,
		`INSERT INTO alias_generation (id, dataset, state) VALUES (2, 'd', 'staging'), (3, 'old', 'retired')`,
		`INSERT INTO title_alias (id, title_id, generation_id, alias) VALUES (3, 2, 2, 'hidden delta'), (4, 2, 3, 'retired echo')`,
		`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (1, 1, 'movies', 'Alpha/Alpha.mkv', 1234)`,
	)
	beforeCatalog := catalogOf(t, path)
	beforeTables := tableNames(t, path)
	before := map[string][]string{}
	for _, name := range rawRows(t, path, `SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite_%'`) {
		rows := rawRows(t, path, `SELECT * FROM "`+name+`"`)
		slices.Sort(rows)
		before[name] = rows
	}
	unchanged := func() {
		t.Helper()
		if got := catalogOf(t, path); !slices.Equal(got, beforeCatalog) || tableNames(t, path) != beforeTables {
			t.Fatal("interrupted backfill changed the previous catalog")
		}
		for name, want := range before {
			got := rawRows(t, path, `SELECT * FROM "`+name+`"`)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("interrupted backfill changed %s:\n got %v\nwant %v", name, got, want)
			}
		}
		if got := rawRows(t, path, "PRAGMA user_version"); !slices.Equal(got, []string{"2"}) {
			t.Fatalf("interrupted backfill stamp = %v, want [2]", got)
		}
		for term, want := range map[string]string{"alpha": "-1", "bravo": "1", "manual": "2"} {
			if got := rawRows(t, path, `SELECT rowid FROM title_search WHERE title_search MATCH '`+term+`'`); !slices.Equal(got, []string{want}) {
				t.Fatalf("previous index Search(%s) = %v, want [%s]", term, got, want)
			}
		}
		rawExec(t, path, `INSERT INTO title_search (title_search, rank) VALUES ('integrity-check', 1)`)
	}
	body, err := fs.ReadFile(src, "00011_title_search_doc.sql")
	if err != nil {
		t.Fatal(err)
	}
	at := strings.LastIndex(string(body), "\nINSERT INTO title_search_doc")
	if at < 0 {
		t.Fatal("backfill insertion not found")
	}
	const interrupt = `
-- +goose StatementBegin
CREATE TRIGGER doc_backfill_interrupt BEFORE INSERT ON title_search_doc WHEN NEW.title_id = 2
BEGIN
    SELECT CASE WHEN (SELECT count(*) FROM title_search_doc) = 1
        AND (SELECT count(*) FROM title_search_title WHERE title_search_title MATCH 'alpha') = 1
        THEN RAISE(ABORT, 'doc_backfill_partial')
        ELSE RAISE(ABORT, 'doc_backfill_probe_invalid') END;
END;
-- +goose StatementEnd
`
	set["00011_title_search_doc.sql"] = &fstest.MapFile{Data: []byte(string(body[:at]) + interrupt + string(body[at:]))}
	calls := 0
	if db, err := openSet(t, path, Options{BeforeMigrate: anyBackup(&calls)}, set); db != nil || err == nil || !strings.Contains(err.Error(), "doc_backfill_partial") {
		t.Fatalf("mid-backfill interruption = %v, %v; want partial doc and FTS insertion before abort", db, err)
	}
	if calls != 1 {
		t.Fatalf("interrupted migration called backup %d times, want 1", calls)
	}
	unchanged()
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	if db, err := open(canceled, path, Options{BeforeMigrate: func(context.Context, Pending) error {
		cancel()
		return nil
	}}, src); db != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-apply cancellation = %v, %v; want no DB and context.Canceled", db, err)
	}
	unchanged()

	const probeSQL = `
CREATE TABLE doc_backfill_probe (docs INTEGER NOT NULL, matches INTEGER NOT NULL) STRICT;
-- +goose StatementBegin
CREATE TRIGGER doc_backfill_observe BEFORE INSERT ON title_search_doc WHEN NEW.title_id = 2
BEGIN
    INSERT INTO doc_backfill_probe SELECT
        (SELECT count(*) FROM title_search_doc),
        (SELECT count(*) FROM title_search_title WHERE title_search_title MATCH 'alpha');
END;
-- +goose StatementEnd
`
	set["00011_title_search_doc.sql"] = &fstest.MapFile{Data: []byte(string(body[:at]) + probeSQL + string(body[at:]))}
	migrations, err := loadMigrations(set)
	if err != nil {
		t.Fatal(err)
	}
	base, err := sqlite.NewConnector(path + "?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	inFlight, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	cause := errors.New("observed partial document and FTS backfill")
	observations := 0
	var values [2]any
	var probeErr error
	probe := &backfillProbeConnector{Connector: base, hook: func(data sqlite.SQLitePreUpdateData) {
		if data.DatabaseName != "main" || data.TableName != "doc_backfill_probe" || data.Op != sqlite3.SQLITE_INSERT {
			return
		}
		observations++
		if data.Count() != 2 {
			probeErr = fmt.Errorf("probe has %d columns, want 2", data.Count())
			return
		}
		if probeErr = data.New(values[:]...); probeErr != nil {
			return
		}
		if values[0] != int64(1) || values[1] != int64(1) {
			probeErr = fmt.Errorf("partial work = %v, want doc=1 FTS=1", values)
			return
		}
		stop(cause)
	}}
	internal := mustOpenSet(t, path, Options{}, prior)
	calls = 0
	err = internal.migrate(inFlight, probe, migrations, false, Options{BeforeMigrate: anyBackup(&calls)})
	probe.hook = nil
	closeIt(t, internal)
	if probeErr != nil || observations != 1 || values != [2]any{int64(1), int64(1)} {
		t.Fatalf("fixture: in-flight signal observations=%d values=%v error=%v; want one doc=1 FTS=1 observation", observations, values, probeErr)
	}
	if !errors.Is(err, context.Canceled) || context.Cause(inFlight) != cause {
		t.Fatalf("in-flight migration after doc=1 FTS=1 = %v, cause %v; want context.Canceled from partial work", err, context.Cause(inFlight))
	}
	if calls != 1 || probe.opened.Load() == 0 || probe.opened.Load() != probe.closed.Load() {
		t.Fatalf("migration lifecycle: backup=%d opened=%d closed=%d", calls, probe.opened.Load(), probe.closed.Load())
	}
	unchanged()

	snapshot := filepath.Join(t.TempDir(), "pre-search-doc.db")
	db, err := open(ctx, path, Options{BeforeMigrate: func(c context.Context, p Pending) error {
		if p.From != 10 || p.To != 21 {
			t.Fatalf("retry pending = %+v, want 10 to 21", p)
		}
		return p.SnapshotInto(c, snapshot)
	}}, src21)
	if err != nil {
		t.Fatal(err)
	}
	closeIt(t, db)
	if got := catalogOf(t, snapshot); !slices.Equal(got, beforeCatalog) {
		t.Fatal("retry snapshot did not preserve the previous schema")
	}
	for name, want := range before {
		got := rawRows(t, snapshot, `SELECT * FROM "`+name+`"`)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("retry snapshot changed %s: %v, want %v", name, got, want)
		}
		if name == "boxset_schema_hash" || name == "goose_db_version" || name == "title" || name == "file" {
			continue
		}
		got = rawRows(t, path, `SELECT * FROM "`+name+`"`)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("retry changed base table %s: %v, want %v", name, got, want)
		}
	}
	if got := rawRows(t, path, `SELECT id, metadata_id, kind, name FROM title`); !slices.Equal(got, []string{"1|tt1|series|alpha one", "2|tt2|movie|charlie two"}) {
		t.Fatalf("retry changed the original title columns: %v", got)
	}
	if got := rawRows(t, path, `SELECT id, slot_id, root_key, relative_path, size_bytes FROM file ORDER BY id`); !slices.Equal(got, []string{"1|1|movies|Alpha/Alpha.mkv|1234"}) {
		t.Fatalf("retry changed the file rows: %v", got)
	}
	if got := rawRows(t, path, `SELECT title_id, term FROM title_search_doc ORDER BY title_id`); !slices.Equal(got, []string{"1|alpha one\x01bravo two\x01manual alias", "2|charlie two"}) {
		t.Fatalf("retry documents = %q, want only title names and visible aliases", got)
	}
	for term, want := range map[string][]string{"alpha": {"1"}, "bravo": {"1"}, "manual": {"1"}, "charlie": {"2"}, "hidden": nil, "retired": nil} {
		got := rawRows(t, path, `SELECT rowid FROM title_search_title WHERE title_search_title MATCH '`+term+`' ORDER BY rowid LIMIT 10`)
		if !slices.Equal(got, want) {
			t.Fatalf("retry Search(%s) = %v, want %v", term, got, want)
		}
	}
	rawExec(t, path, `INSERT INTO title_search_title (title_search_title, rank) VALUES ('integrity-check', 1)`)
	if got := storedHashes(t, path); len(got) != 21 || got[10] != "11|"+fileSHA(t, "migrations/00011_title_search_doc.sql") {
		t.Fatalf("retry migration hashes = %v", got)
	}
	if got := rawRows(t, path, "PRAGMA user_version"); !slices.Equal(got, []string{"2"}) {
		t.Fatalf("retry stamp = %v, want [2]", got)
	}
	if strings.Contains(tableNames(t, path), "doc_backfill_probe") || strings.Contains(tableNames(t, path), "doc_backfill_observe") {
		t.Fatal("retry retained test probe objects")
	}
	if older, err := openSet(t, path, Options{}, fstest.MapFS{"00001_library.sql": set["00001_library.sql"]}); older != nil || !errors.Is(err, ErrSchemaNewer) {
		t.Fatalf("older binary over the retry = %v, %v; want ErrSchemaNewer", older, err)
	}
	reopened, err := open(ctx, path, Options{}, src21)
	if err != nil {
		t.Fatal(err)
	}
	closeIt(t, reopened)
	for _, query := range []string{"SELECT count(*) FROM boxset_schema_hash WHERE version = 11", "SELECT count(*) FROM goose_db_version WHERE version_id = 11 AND is_applied = 1"} {
		if got := rawRows(t, path, query); !slices.Equal(got, []string{"1"}) {
			t.Fatalf("duplicate-free reopen %s = %v, want [1]", query, got)
		}
	}
	t.Logf("SQL abort and in-flight cancellation after doc=1 FTS=1; rollback tables=%d; migration connections=%d/%d closed; retry version=12 user_version=2", len(before), probe.opened.Load(), probe.closed.Load())
}

func openMigrated(t *testing.T) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "boxset.db")
	db, err := Open(t.Context(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return db, path
}

// TestTitleSourceStorage proves the canonical title keeps a local identity while
// its external identity and name are selected observations: bounded Fact and
// routing documents, closed eligibility/origin values, the singleton clock and a
// populated reopen preserve the exact rows.
func TestTitleSourceStorage(t *testing.T) {
	db, path := openMigrated(t)
	ctx := t.Context()
	var titleID, metadataObs, nameObs int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		if titleID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO metadata_title_observation
			(id, revision, title_id, field, fact, source_context, eligibility, eligibility_revision, acquired_at, origin, admission_ref, admission_revision, access_partition_digest, configuration_revision)
			VALUES (1, 1, ?, 'metadata_id', '{"state":"known","value":"tmdb:603"}', '{"source":"tmdb","endpoint":"movie"}', 'current', 1, 100, 'source', 'admission-1', 1, ?, 1)`,
			titleID, strings.Repeat("a", 64))
		if err != nil {
			return err
		}
		metadataObs = 1
		res, err = tx.ExecContext(ctx, `INSERT INTO metadata_title_observation
			(id, revision, title_id, field, fact, source_context, eligibility, eligibility_revision, origin)
			VALUES (2, 1, ?, 'name', '{"state":"known","value":"The Matrix"}', '{"source":"independent"}', 'current', 1, 'independent')`, titleID)
		if err != nil {
			return err
		}
		if nameObs, err = res.LastInsertId(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE title SET metadata_observation_id = ?, metadata_field = 'metadata_id',
			name_observation_id = ?, name_field = 'name', identity_state = 'identified', identity_revision = 2 WHERE id = ?`,
			metadataObs, nameObs, titleID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_source_clock (id, revision, high_water_utc) VALUES (1, 1, 100)`); err != nil {
			return err
		}
		// The closed arms hold: an unclassified current observation, an invalid
		// field, a second clock row and an over-bound Fact are all refused.
		for _, q := range []string{
			`INSERT INTO metadata_title_observation (id, revision, title_id, field, fact, source_context, eligibility, eligibility_revision, origin)
			 VALUES (3, 1, ` + strconv.FormatInt(titleID, 10) + `, 'name', '{"state":"known","value":"x"}', '{"source":"x"}', 'current', 1, 'unclassified')`,
			`INSERT INTO metadata_title_observation (id, revision, title_id, field, fact, source_context, eligibility, eligibility_revision, origin)
			 VALUES (4, 1, ` + strconv.FormatInt(titleID, 10) + `, 'title', '{"state":"known","value":"x"}', '{"source":"x"}', 'current', 1, 'source')`,
			`INSERT INTO metadata_source_clock (id, revision, high_water_utc) VALUES (2, 1, 100)`,
			`INSERT INTO metadata_title_observation (id, revision, title_id, field, fact, source_context, eligibility, eligibility_revision, origin)
			 VALUES (5, 1, ` + strconv.FormatInt(titleID, 10) + `, 'name', '` + strings.Repeat("x", 65537) + `', '{"source":"x"}', 'current', 1, 'source')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err == nil {
				t.Fatalf("the schema accepted an invalid title-source row: %s", q)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path, Options{BeforeMigrate: func(context.Context, Pending) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var state, field, fact string
		var revision, metadataID, nameID int64
		if err := tx.QueryRowContext(ctx, `SELECT identity_state, identity_revision, metadata_observation_id, name_observation_id
			FROM title WHERE id = ?`, titleID).Scan(&state, &revision, &metadataID, &nameID); err != nil {
			return err
		}
		if state != "identified" || revision != 2 || metadataID != metadataObs || nameID != nameObs {
			t.Fatalf("title selectors = %q/%d/%d/%d", state, revision, metadataID, nameID)
		}
		if err := tx.QueryRowContext(ctx, `SELECT field, fact FROM metadata_title_observation WHERE id = ?`, metadataObs).Scan(&field, &fact); err != nil {
			return err
		}
		if field != "metadata_id" || !strings.Contains(fact, `"tmdb:603"`) {
			t.Fatalf("observation = %q %q", field, fact)
		}
		var high int64
		if err := tx.QueryRowContext(ctx, `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).Scan(&high); err != nil || high != 100 {
			t.Fatalf("clock = %d, %v", high, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestMovieTargetSchema proves the applied movie facts, tag and release
// shape: the columns exist with their constraints, the foreign keys close, and
// a populated reopen preserves the rows.
func TestMovieTargetSchema(t *testing.T) {
	db, path := openMigrated(t)
	ctx := t.Context()
	err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO title (metadata_id, kind, name, year, overview, poster_path, metadata_state, name_unavailable_reason)
			 VALUES ('tmdb:603','movie','The Matrix',1999,'A hacker.','/p.jpg','stale','source_unavailable')`,
			`INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			 VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'digital','known','1999-09-21',937872000)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		// An invalid state or moment is refused by the applied CHECK.
		if _, err := tx.ExecContext(ctx, `UPDATE title SET metadata_state = 'wrong' WHERE metadata_id='tmdb:603'`); err == nil {
			t.Fatal("invalid metadata_state accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'cinema','known',NULL,NULL)`); err == nil {
			t.Fatal("known moment without a date accepted")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, Options{BeforeMigrate: func(context.Context, Pending) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var name, state string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT name, metadata_state FROM title WHERE metadata_id='tmdb:603'`).Scan(&name, &state)
	}); err != nil || name != "The Matrix" || state != "stale" {
		t.Fatalf("reopen = %q %q, %v", name, state, err)
	}
	var fk int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fk)
	}); err != nil || fk != 0 {
		t.Fatalf("foreign_key_check = %d, %v", fk, err)
	}
	for _, table := range []string{"metadata_movie_observation", "metadata_movie_release_event", "movie_release", "tag", "movie_history"} {
		var n int
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n)
		}); err != nil || n != 1 {
			t.Fatalf("table %s = %d, %v", table, n, err)
		}
	}
}

// TestTagSchema proves the local tag identity and its reference guard.
func TestTagSchema(t *testing.T) {
	db, _ := openMigrated(t)
	ctx := t.Context()
	err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO tag (name, created_at) VALUES ('rewatch', 1)`)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_tag (title_id, tag_id, created_at) VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'), ?, 1)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO tag_reference (tag_id, ref_kind, ref_id, created_at) VALUES (?, 'movie', 1, 1)`, id); err != nil {
			return err
		}
		// Exact label uniqueness and the used-tag delete guard.
		if _, err := tx.ExecContext(ctx, `INSERT INTO tag (name, created_at) VALUES ('rewatch', 2)`); err == nil {
			t.Fatal("duplicate tag label accepted")
		}
		res, err = tx.ExecContext(ctx, `DELETE FROM tag WHERE id = ? AND NOT EXISTS (SELECT 1 FROM tag_reference WHERE tag_id = ?)`, id, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 0 {
			t.Fatal("a referenced tag was deleted")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestSourceCopyPublication proves the store-owned side of the source-copy
// procedure: a classified row is projected away, the live content is compacted
// into a separate final file and the final bytes carry no marker while the
// independent schema and rows still open.
func TestSourceCopyPublication(t *testing.T) {
	dir := t.TempDir()
	working := filepath.Join(dir, "working.db")
	db, err := sql.Open("sqlite", working)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "store-classified-provider-prose"
	for _, q := range []string{
		`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`CREATE TABLE independent (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
		`INSERT INTO independent (value) VALUES ('keep')`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile(working)
	if err != nil || !strings.Contains(string(seed), marker) {
		t.Fatalf("seed is not present before projection: %v", err)
	}
	final := filepath.Join(dir, "final.db")
	db, err = sql.Open("sqlite", working)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM source_row`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `VACUUM INTO ?`, final); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	body, err := os.ReadFile(final)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), marker) {
		t.Fatal("final file still holds the classified marker")
	}
	out, err := sql.Open("sqlite", final)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	var value string
	if err := out.QueryRowContext(t.Context(), `SELECT value FROM independent`).Scan(&value); err != nil || value != "keep" {
		t.Fatalf("independent = %q, %v", value, err)
	}
}

// TestMovieMetadataStateDefault proves a title that carries no provider fact is
// unavailable, never backfilled as known: the migration's own default is the
// honest state for a canonical row no provider write reached.
func TestMovieMetadataStateDefault(t *testing.T) {
	db, path := openMigrated(t)
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:604','movie','No Provider Fact')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path, Options{BeforeMigrate: func(context.Context, Pending) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var state string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT metadata_state FROM title WHERE metadata_id='tmdb:604'`).Scan(&state)
	}); err != nil || state != "unavailable" {
		t.Fatalf("metadata_state = %q, %v; want unavailable", state, err)
	}
}

// TestMovieReleaseSchema proves all three release channels store with their
// moment and date, an unknown channel carries no date, and an invalid channel or
// known-without-date row is refused. It also applies and reopens the accepted
// observation and release-event tables: the composite (id, revision, title_id)
// FK, the precision and classification CHECKs and the range indexes hold across
// the reopen, and an orphan event or observation is refused.
func TestMovieReleaseSchema(t *testing.T) {
	db, path := openMigrated(t)
	ctx := t.Context()
	var titleID, observationID int64
	err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`,
			`INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:604','movie','The Matrix Reloaded')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			 VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'cinema','known','1999-03-31',922752000)`,
			`INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			 VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'digital','known','1999-09-21',937958400)`,
			`INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			 VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'physical','unknown',NULL,NULL)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		var rows int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM movie_release`).Scan(&rows); err != nil || rows != 3 {
			t.Fatalf("release rows = %d, %v", rows, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movie_release (title_id, release_type, moment, release_date, premiere)
			VALUES ((SELECT id FROM title WHERE metadata_id='tmdb:603'),'tv','known','2000-01-01',1)`); err == nil {
			t.Fatal("an invalid release channel was accepted")
		}

		if err := tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id='tmdb:603'`).Scan(&titleID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_observation
			(revision, title_id, provider, provider_id, configuration_revision, requested_language, representation,
			 access_partition_digest, endpoint_ref, admission_ref, input_sha256, observed_at, accepted_at)
			VALUES (1, ?, 'tmdb', '603', 1, 'en', 'tmdb.movie.v1', ?, 'movie', 'admission-1', ?, 100, 101)`,
			titleID, strings.Repeat("a", 64), strings.Repeat("b", 64))
		if err != nil {
			return err
		}
		if observationID, err = res.LastInsertId(); err != nil {
			return err
		}
		// An instant and a date row: both satisfy the precision scalar CHECK.
		for _, q := range []struct {
			statement string
			args      []any
		}{
			{`INSERT INTO metadata_movie_release_event
				(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
				 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
				VALUES (?, 'cinema', 1, 'instant', 922752000, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"known","value":true}')`,
				[]any{titleID, strings.Repeat("b", 64), observationID}},
			{`INSERT INTO metadata_movie_release_event
				(title_id, release_type, revision, precision, source_date, evidence_owner, source, source_id, input_sha256,
				 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
				VALUES (?, 'digital', 1, 'date', '1999-09-21', 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"known","value":true}')`,
				[]any{titleID, strings.Repeat("b", 64), observationID}},
		} {
			if _, err := tx.ExecContext(ctx, q.statement, q.args...); err != nil {
				return err
			}
		}
		// The precision scalar CHECK and the release classification CHECK refuse
		// mismatched rows.
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, source_date, utc_seconds, evidence_owner, source, source_id,
			 input_sha256, observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'physical', 1, 'date', '1999-10-01', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64), observationID); err == nil {
			t.Fatal("a date row carrying an instant was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'physical', 1, 'approximate', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64), observationID); err == nil {
			t.Fatal("an invalid precision literal was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'tv', 1, 'instant', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64), observationID); err == nil {
			t.Fatal("an invalid release classification was accepted")
		}
		// The composite (id, revision, title_id) FK refuses a mismatched revision
		// and an orphan observation id.
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'physical', 1, 'instant', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 2, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64), observationID); err == nil {
			t.Fatal("a mismatched observation revision was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'physical', 1, 'instant', 1, 'metadata', 'tmdb', '603', ?, 100, 999, 1, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64)); err == nil {
			t.Fatal("an orphan release event was accepted")
		}
		// The NULL exclusivity holds per column: neither a date nor an instant
		// may accompany unknown precision. The probes use fresh revisions and
		// run before the valid unknown row so their key is unoccupied; the
		// primary key cannot mask the CHECK.
		for i, statement := range []string{
			`INSERT INTO metadata_movie_release_event
				(title_id, release_type, revision, precision, source_date, evidence_owner, source, source_id, input_sha256,
				 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
				VALUES (?, 'physical', 2, 'unknown', '1999-10-01', 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			`INSERT INTO metadata_movie_release_event
				(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
				 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
				VALUES (?, 'physical', 3, 'unknown', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
		} {
			_, err := tx.ExecContext(ctx, statement, titleID, strings.Repeat("b", 64), observationID)
			if err == nil {
				t.Fatalf("unknown-precision probe %d carrying a date or instant was accepted", i)
			}
			if !strings.Contains(err.Error(), "CHECK constraint failed") {
				t.Fatalf("unknown-precision probe %d error = %v, want CHECK constraint failed", i, err)
			}
		}
		// An unknown-precision row carries neither a date nor an instant.
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'physical', 1, 'unknown', 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			titleID, strings.Repeat("b", 64), observationID); err != nil {
			t.Fatalf("an unknown-precision release event was refused: %v", err)
		}
		// The same observation cannot serve another title: the composite FK's
		// title_id leg refuses it.
		var secondTitle int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id='tmdb:604'`).Scan(&secondTitle); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, utc_seconds, evidence_owner, source, source_id, input_sha256,
			 observed_at, source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'cinema', 1, 'instant', 1, 'metadata', 'tmdb', '603', ?, 100, ?, 1, 101, '{"state":"unknown"}')`,
			secondTitle, strings.Repeat("b", 64), observationID); err == nil {
			t.Fatal("an event for another title reused this title's observation")
		}
		// An observation whose title does not exist is refused by the
		// observation-to-title FK.
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_observation
			(id, revision, title_id, provider, provider_id, configuration_revision, requested_language, representation,
			 access_partition_digest, endpoint_ref, admission_ref, input_sha256, observed_at, accepted_at)
			VALUES (99, 1, 999, 'tmdb', '999', 1, 'en', 'tmdb.movie.v1', ?, 'movie', 'admission-1', ?, 100, 101)`,
			strings.Repeat("a", 64), strings.Repeat("b", 64)); err == nil {
			t.Fatal("an observation without its title was accepted")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, Options{BeforeMigrate: func(context.Context, Pending) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var events int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM metadata_movie_release_event WHERE title_id = ?`, titleID).Scan(&events); err != nil || events != 3 {
			t.Fatalf("release events after reopen = %d, %v; want 3", events, err)
		}
		for _, index := range []string{"metadata_movie_release_instant", "metadata_movie_release_date", "metadata_movie_release_unknown"} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'index' AND name = ?`, index).Scan(&n); err != nil || n != 1 {
				t.Fatalf("index %s = %d, %v", index, n, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestBlocklistSchema proves the imported record model: native rows carry no
// imported identity, imported rows keep material/result/relationship/header,
// a source identity is unique, a sealed record refuses another chunk, and a
// logical removal keeps the row readable while active lists drop it.
func TestBlocklistSchema(t *testing.T) {
	db, _ := openMigrated(t)
	ctx := t.Context()
	err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`); err != nil {
			return err
		}
		title := `(SELECT id FROM title WHERE metadata_id='tmdb:603')`
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(title_id, release_key, title, protocol, reason, created_at)
			VALUES (`+title+`, 'native-1', 'The Matrix', 'usenet', 'wrong_movie', 1)`); err != nil {
			return err
		}
		// A native row may not carry an imported identity.
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(title_id, release_key, title, protocol, reason, created_at, imported_identity)
			VALUES (`+title+`, 'native-2', 'The Matrix', 'usenet', 'wrong_movie', 1, 'source-a')`); err == nil {
			t.Fatal("a native row carried an imported identity")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(title_id, release_key, title, protocol, reason, origin, imported_identity, imported_material,
			 imported_result, imported_relationship, source_header, created_at)
			VALUES (`+title+`, 'import-1', 'The Matrix', 'torrent', 'rejected', 'imported', 'source-a',
			 'material-1', 'accepted', 'linked', 'header-1', 2)`); err != nil {
			return err
		}
		// Duplicate release key and duplicate source identity are both refused.
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(title_id, release_key, title, protocol, reason, created_at)
			VALUES (`+title+`, 'native-1', 'The Matrix', 'usenet', 'wrong_movie', 3)`); err == nil {
			t.Fatal("a duplicate release key was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(title_id, release_key, title, protocol, reason, origin, imported_identity, created_at)
			VALUES (`+title+`, 'import-2', 'The Matrix', 'torrent', 'rejected', 'imported', 'source-a', 4)`); err == nil {
			t.Fatal("a duplicate imported identity was accepted")
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM blocklist WHERE release_key='import-1'`).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload) VALUES (?, 0, x'01')`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = 9 WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload) VALUES (?, 1, x'02')`, id); err == nil {
			t.Fatal("a sealed record accepted another chunk")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE blocklist SET state='removed', removed_at=10 WHERE id=?`, id); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var imported, active int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE release_key='import-1'`).Scan(&imported); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE state='active'`).Scan(&active)
	}); err != nil || imported != 1 || active != 1 {
		t.Fatalf("removed row readable=%d active=%d, %v", imported, active, err)
	}
}

// decisionExecErr runs one statement in a writer transaction and returns its
// error, so a constraint mutant is observed without changing the file.
func decisionExecErr(t *testing.T, db *DB, stmt string, args ...any) error {
	t.Helper()
	return db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), stmt, args...)
		return err
	})
}

// TestDecisionSchema applies the decision migration over 00001..00014 with a
// populated title/slot/rollup/file graph, checks the complete table, key and
// index inventory, refuses each cross-pass/cross-slot and rank/subject mutant,
// and proves a failed pass transaction leaves every prior row unchanged across
// reopen.
func TestDecisionSchema(t *testing.T) {
	ctx := t.Context()
	path := newPath(t)
	db := openStore(t, path, Options{})
	var slot1, slot2, file1, file2 int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:1','movie','One')`)
		if err != nil {
			return err
		}
		title1, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', 0)`, title1); err != nil {
			return err
		}
		if slot1, err = res.LastInsertId(); err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'One.mkv', 10, 'bluray-1080p')`, slot1); err != nil {
			return err
		}
		if file1, err = res.LastInsertId(); err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:2','movie','Two')`); err != nil {
			return err
		}
		title2, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', 0)`, title2); err != nil {
			return err
		}
		if slot2, err = res.LastInsertId(); err != nil {
			return err
		}
		if res, err = tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'Two.mkv', 10, 'bluray-1080p')`, slot2); err != nil {
			return err
		}
		if file2, err = res.LastInsertId(); err != nil {
			return err
		}
		for _, stmt := range []string{
			`INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			 VALUES (1,'release',` + fmt.Sprint(title1) + `,` + fmt.Sprint(slot1) + `,1,'` + strings.Repeat("a", 64) + `',1,1)`,
			`INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			 VALUES (2,'release',` + fmt.Sprint(title1) + `,` + fmt.Sprint(slot1) + `,1,'` + strings.Repeat("b", 64) + `',1,2)`,
			`INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			 VALUES (3,'release',` + fmt.Sprint(title1) + `,` + fmt.Sprint(slot1) + `,1,'` + strings.Repeat("c", 64) + `',0,3)`,
			`INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			 VALUES (4,'release',` + fmt.Sprint(title2) + `,` + fmt.Sprint(slot2) + `,1,'` + strings.Repeat("d", 64) + `',0,4)`,
			`INSERT INTO decision_candidate (id,pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input)
			 VALUES (1,1,1,'accepted','allowed','accepted','ref-a','{}')`,
			`INSERT INTO decision_candidate (id,pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input)
			 VALUES (2,2,1,'accepted','allowed','accepted','ref-b','{}')`,
			`INSERT INTO decision_file_evaluation (id,pass_id,file_id,slot_id,outcome,code,evaluated_at)
			 VALUES (1,1,` + fmt.Sprint(file1) + `,` + fmt.Sprint(slot1) + `,'accept','file_quality_allowed',1)`,
			`INSERT INTO decision_file_evaluation (id,pass_id,file_id,slot_id,outcome,code,evaluated_at)
			 VALUES (2,2,` + fmt.Sprint(file1) + `,` + fmt.Sprint(slot1) + `,'accept','file_quality_allowed',1)`,
			`INSERT INTO decision_trace (pass_id,candidate_id,evaluation_id,ordinal,spec_type,outcome,code,detail,created_at)
			 VALUES (1,1,NULL,1,'allowed','accept','quality_allowed','{}',1)`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("%s: %w", stmt, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Fresh apply followed by reopen: the decision tables and the composite file
	// parent are physical, and the stored graph survives.
	closeIt(t, db)
	db = openStore(t, path, Options{})
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`SELECT count(*) FROM decision_pass`,
			`SELECT count(*) FROM decision_candidate`,
			`SELECT count(*) FROM decision_file_evaluation`,
			`SELECT count(*) FROM decision_trace`,
			`SELECT count(*) FROM pragma_foreign_key_check`,
			`SELECT integrity_check FROM pragma_integrity_check`,
		} {
			var got string
			if err := tx.QueryRowContext(ctx, q).Scan(&got); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
			want := map[string]string{
				`SELECT count(*) FROM decision_pass`:                 "4",
				`SELECT count(*) FROM decision_candidate`:            "2",
				`SELECT count(*) FROM decision_file_evaluation`:      "2",
				`SELECT count(*) FROM decision_trace`:                "1",
				`SELECT count(*) FROM pragma_foreign_key_check`:      "0",
				`SELECT integrity_check FROM pragma_integrity_check`: "ok",
			}[q]
			if got != want {
				t.Fatalf("%s = %s, want %s", q, got, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Complete column inventory: a dropped, retyped or re-defaulted projection is
	// a changed schema.
	wantInfo := map[string][]string{
		"decision_pass": {
			"0|id|INTEGER|0||1",
			"1|kind|TEXT|1||0",
			"2|title_id|INTEGER|1||0",
			"3|slot_id|INTEGER|1||0",
			"4|profile_revision|INTEGER|1||0",
			"5|input_digest|TEXT|1||0",
			"6|candidate_count|INTEGER|1||0",
			"7|committed_at|INTEGER|1||0",
		},
		"decision_candidate": {
			"0|id|INTEGER|0||1",
			"1|pass_id|INTEGER|1||0",
			"2|rank|INTEGER|0||0",
			"3|outcome|TEXT|1||0",
			"4|decision_type|TEXT|1||0",
			"5|decision_code|TEXT|1||0",
			"6|release_ref|TEXT|1||0",
			"7|rank_input|TEXT|1||0",
		},
		"decision_file_evaluation": {
			"0|id|INTEGER|0||1",
			"1|pass_id|INTEGER|1||0",
			"2|file_id|INTEGER|1||0",
			"3|slot_id|INTEGER|1||0",
			"4|outcome|TEXT|1||0",
			"5|code|TEXT|1||0",
			"6|evaluated_at|INTEGER|1||0",
		},
		"decision_trace": {
			"0|id|INTEGER|0||1",
			"1|pass_id|INTEGER|1||0",
			"2|candidate_id|INTEGER|0||0",
			"3|evaluation_id|INTEGER|0||0",
			"4|ordinal|INTEGER|1||0",
			"5|spec_type|TEXT|1||0",
			"6|outcome|TEXT|1||0",
			"7|code|TEXT|1||0",
			"8|detail|TEXT|1||0",
			"9|created_at|INTEGER|1||0",
		},
	}
	for table, want := range wantInfo {
		got := rawRows(t, path, `SELECT cid, name, type, "notnull", COALESCE(dflt_value, ''), pk FROM pragma_table_info('`+table+`')`)
		if !slices.Equal(got, want) {
			t.Fatalf("%s columns = %v, want %v", table, got, want)
		}
	}
	// Exact index inventory: every named index, every unique-constraint
	// autoindex with its unique/origin/partial flags, and no extra index.
	wantIndexes := map[string][]string{
		"decision_pass": {
			"decision_pass_slot|0|c|0",
			"sqlite_autoindex_decision_pass_1|1|u|0",
		},
		"decision_candidate": {
			"decision_candidate_rank|1|c|1",
			"decision_candidate_release|0|c|0",
			"sqlite_autoindex_decision_candidate_1|1|u|0",
			"sqlite_autoindex_decision_candidate_2|1|u|0",
		},
		"decision_file_evaluation": {
			"sqlite_autoindex_decision_file_evaluation_1|1|u|0",
			"sqlite_autoindex_decision_file_evaluation_2|1|u|0",
		},
		"decision_trace": {
			"decision_trace_candidate|0|c|0",
			"decision_trace_evaluation|0|c|0",
			"sqlite_autoindex_decision_trace_1|1|u|0",
		},
	}
	for table, want := range wantIndexes {
		got := rawRows(t, path, `SELECT name, "unique", origin, partial FROM pragma_index_list('`+table+`')`)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("%s indexes = %v, want %v", table, got, want)
		}
	}
	if got := rawRows(t, path, `SELECT name, "unique" FROM pragma_index_list('file') WHERE name = 'file_slot_identity'`); !slices.Equal(got, []string{"file_slot_identity|1"}) {
		t.Fatalf("file_slot_identity = %v, want unique", got)
	}
	// Every declared foreign key, its columns and its update/delete action.
	wantForeignKeys := map[string][]string{
		"decision_pass": {
			"slot|slot_id|id|NO ACTION|CASCADE",
			"slot|slot_id|id|NO ACTION|NO ACTION",
			"slot|title_id|title_id|NO ACTION|NO ACTION",
			"title|title_id|id|NO ACTION|CASCADE",
		},
		"decision_candidate": {
			"decision_pass|pass_id|id|NO ACTION|CASCADE",
		},
		"decision_file_evaluation": {
			"decision_pass|pass_id|id|NO ACTION|CASCADE",
			"decision_pass|pass_id|id|NO ACTION|NO ACTION",
			"decision_pass|slot_id|slot_id|NO ACTION|NO ACTION",
			"file|file_id|id|NO ACTION|CASCADE",
			"file|file_id|id|NO ACTION|NO ACTION",
			"file|slot_id|slot_id|NO ACTION|NO ACTION",
			"slot|slot_id|id|NO ACTION|CASCADE",
		},
		"decision_trace": {
			"decision_candidate|candidate_id|id|NO ACTION|NO ACTION",
			"decision_candidate|pass_id|pass_id|NO ACTION|NO ACTION",
			"decision_file_evaluation|evaluation_id|id|NO ACTION|NO ACTION",
			"decision_file_evaluation|pass_id|pass_id|NO ACTION|NO ACTION",
			"decision_pass|pass_id|id|NO ACTION|CASCADE",
		},
	}
	for table, want := range wantForeignKeys {
		got := rawRows(t, path, `SELECT "table", "from", "to", on_update, on_delete FROM pragma_foreign_key_list('`+table+`')`)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s foreign keys = %v, want %v", table, got, want)
		}
	}
	// The complete CHECK inventory is present in the DDL, so no constraint can
	// be relaxed without changing this assertion.
	for table, fragments := range map[string][]string{
		"decision_pass": {
			"CHECK (id > 0)",
			"CHECK (kind IN ('release', 'file'))",
			"CHECK (profile_revision > 0)",
			"CHECK (length(input_digest) = 64 AND input_digest NOT GLOB '*[^0-9a-f]*')",
			"CHECK (candidate_count >= 0)",
		},
		"decision_candidate": {
			"CHECK (id > 0)",
			"CHECK (rank IS NULL OR rank > 0)",
			"CHECK (outcome IN ('accepted', 'rejected', 'review'))",
			"CHECK (length(decision_type) BETWEEN 1 AND 64)",
			"CHECK (length(decision_code) BETWEEN 1 AND 64)",
			"CHECK (length(release_ref) BETWEEN 1 AND 512)",
			"CHECK (json_valid(rank_input))",
			"CHECK ((outcome = 'accepted') = (rank IS NOT NULL))",
		},
		"decision_file_evaluation": {
			"CHECK (id > 0)",
			"CHECK (outcome IN ('accept', 'reject', 'review'))",
			"CHECK (length(code) BETWEEN 1 AND 64)",
		},
		"decision_trace": {
			"CHECK (id > 0)",
			"CHECK (ordinal > 0)",
			"CHECK (spec_type IN ('allowed', 'cutoff', 'size', 'already_have', 'blocklist', 'minimum_availability', 'file'))",
			"CHECK (outcome IN ('accept', 'reject', 'review'))",
			"CHECK (length(code) BETWEEN 1 AND 64)",
			"CHECK (length(CAST(detail AS BLOB)) <= 4096)",
			"CHECK ((candidate_id IS NULL) <> (evaluation_id IS NULL))",
		},
	} {
		ddl := strings.Join(rawRows(t, path, `SELECT sql FROM sqlite_schema WHERE name = '`+table+`'`), "")
		for _, fragment := range fragments {
			if !strings.Contains(ddl, fragment) {
				t.Fatalf("%s DDL lacks %q", table, fragment)
			}
		}
	}

	// Each mutant is refused by a constraint, not by application code, and the
	// exact constraint error names the rule that refused it.
	mutants := []struct {
		name string
		want string
		stmt string
	}{
		{"trace with both subjects", "CHECK constraint failed: (candidate_id IS NULL) <> (evaluation_id IS NULL) (275)", `INSERT INTO decision_trace (pass_id,candidate_id,evaluation_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,1,1,2,'allowed','accept','x','{}',1)`},
		{"trace with neither subject", "CHECK constraint failed: (candidate_id IS NULL) <> (evaluation_id IS NULL) (275)", `INSERT INTO decision_trace (pass_id,candidate_id,evaluation_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,NULL,NULL,2,'allowed','accept','x','{}',1)`},
		{"accepted candidate without rank", "CHECK constraint failed: (outcome = 'accepted') = (rank IS NOT NULL) (275)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,NULL,'accepted','allowed','x','ref-c','{}')`},
		{"ranked rejected candidate", "CHECK constraint failed: (outcome = 'accepted') = (rank IS NOT NULL) (275)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,2,'rejected','allowed','x','ref-c','{}')`},
		{"duplicate rank in one pass", "UNIQUE constraint failed: decision_candidate.pass_id, decision_candidate.rank (2067)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,1,'accepted','allowed','x','ref-c','{}')`},
		{"duplicate release_ref in one pass", "UNIQUE constraint failed: decision_candidate.pass_id, decision_candidate.release_ref (2067)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,2,'accepted','allowed','x','ref-a','{}')`},
		{"candidate FK to absent pass", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (99,1,'accepted','allowed','x','ref-c','{}')`},
		{"trace binding another pass candidate", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,2,2,'allowed','accept','x','{}',1)`},
		{"trace binding another pass evaluation", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_trace (pass_id,evaluation_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,2,2,'file','accept','x','{}',1)`},
		{"evaluation binding another slot file", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_file_evaluation (pass_id,file_id,slot_id,outcome,code,evaluated_at) VALUES (3,` + fmt.Sprint(file2) + `,` + fmt.Sprint(slot1) + `,'accept','x',1)`},
		{"evaluation slot differs from pass", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_file_evaluation (pass_id,file_id,slot_id,outcome,code,evaluated_at) VALUES (4,` + fmt.Sprint(file1) + `,` + fmt.Sprint(slot1) + `,'accept','x',1)`},
		{"evaluation FK to absent file", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_file_evaluation (pass_id,file_id,slot_id,outcome,code,evaluated_at) VALUES (3,99,` + fmt.Sprint(slot1) + `,'accept','x',1)`},
		{"invalid rank_input", "CHECK constraint failed: json_valid(rank_input) (275)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,2,'accepted','allowed','x','ref-c','not-json')`},
		{"duplicate trace ordinal", "UNIQUE constraint failed: decision_trace.pass_id, decision_trace.ordinal (2067)", `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,1,1,'allowed','accept','x','{}',1)`},
		{"second evaluation for one pass", "UNIQUE constraint failed: decision_file_evaluation.pass_id (2067)", `INSERT INTO decision_file_evaluation (pass_id,file_id,slot_id,outcome,code,evaluated_at) VALUES (1,` + fmt.Sprint(file1) + `,` + fmt.Sprint(slot1) + `,'accept','x',1)`},
		{"zero pass id", "CHECK constraint failed: id > 0 (275)", `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at) VALUES (0,'release',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),1,'` + strings.Repeat("e", 64) + `',0,1)`},
		{"invalid pass kind", "CHECK constraint failed: kind IN ('release', 'file') (275)", `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at) VALUES (20,'other',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),1,'` + strings.Repeat("e", 64) + `',0,1)`},
		{"invalid candidate outcome", "CHECK constraint failed: outcome IN ('accepted', 'rejected', 'review') (275)", `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input) VALUES (1,NULL,'maybe','allowed','x','ref-c','{}')`},
		{"invalid trace spec_type", "CHECK constraint failed: spec_type IN ('allowed', 'cutoff', 'size', 'already_have', 'blocklist', 'minimum_availability', 'file') (275)", `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,1,3,'other','accept','x','{}',1)`},
		{"short input digest", "CHECK constraint failed: length(input_digest) = 64 AND input_digest NOT GLOB '*[^0-9a-f]*' (275)", `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at) VALUES (21,'release',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),1,'` + strings.Repeat("e", 63) + `',0,1)`},
		{"oversized trace detail", "CHECK constraint failed: length(CAST(detail AS BLOB)) <= 4096 (275)", `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (1,1,4,'allowed','accept','x','` + strings.Repeat("x", 4097) + `',1)`},
		{"negative candidate count", "CHECK constraint failed: candidate_count >= 0 (275)", `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at) VALUES (22,'release',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),1,'` + strings.Repeat("e", 64) + `',-1,1)`},
		{"zero profile revision", "CHECK constraint failed: profile_revision > 0 (275)", `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at) VALUES (23,'release',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),0,'` + strings.Repeat("e", 64) + `',0,1)`},
		{"trace to absent pass", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at) VALUES (99,1,1,'allowed','accept','x','{}',1)`},
		{"evaluation to absent pass", "FOREIGN KEY constraint failed (787)", `INSERT INTO decision_file_evaluation (pass_id,file_id,slot_id,outcome,code,evaluated_at) VALUES (99,` + fmt.Sprint(file1) + `,` + fmt.Sprint(slot1) + `,'accept','x',1)`},
	}
	for _, mutant := range mutants {
		err := decisionExecErr(t, db, mutant.stmt)
		if err == nil {
			t.Fatalf("mutant %q was accepted", mutant.name)
		}
		if !strings.Contains(err.Error(), mutant.want) {
			t.Fatalf("mutant %q error = %q, want %q", mutant.name, err.Error(), mutant.want)
		}
	}

	// A failed pass transaction writes nothing and preserves the prior rows,
	// candidate ranks and trace ordinals across reopen.
	beforePasses := func() int {
		var n int
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}()
	beforeTraces := rawRows(t, path, `SELECT pass_id || '|' || ordinal FROM decision_trace ORDER BY pass_id, ordinal`)
	if len(beforeTraces) == 0 {
		t.Fatal("the seeded run holds no trace")
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			VALUES (10,'release',(SELECT title_id FROM decision_pass WHERE id=1),(SELECT slot_id FROM decision_pass WHERE id=1),1,'`+strings.Repeat("c", 64)+`',1,10)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at)
			VALUES (1,1,2,'allowed','accept','temporary','{}',1)`); err != nil {
			return err
		}
		return errInjected
	}); !errors.Is(err, errInjected) {
		t.Fatalf("failed pass transaction = %v, want the injected error", err)
	}
	closeIt(t, db)
	db = openStore(t, path, Options{})
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if got := rowCount(t, tx, "decision_pass"); got != beforePasses {
			t.Fatalf("failed pass left %d passes, want %d", got, beforePasses)
		}
		if got := rowCount(t, tx, "decision_candidate"); got != 2 {
			t.Fatalf("failed pass changed candidates: %d", got)
		}
		if got := rowCount(t, tx, "decision_trace"); got != len(beforeTraces) {
			t.Fatalf("failed pass changed traces: %d, want %d", got, len(beforeTraces))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if after := rawRows(t, path, `SELECT pass_id || '|' || ordinal FROM decision_trace ORDER BY pass_id, ordinal`); !slices.Equal(after, beforeTraces) {
		t.Fatalf("failed pass changed trace ordinals: %v, want %v", after, beforeTraces)
	}
}

func openThrough(t *testing.T, version int64) (*DB, string) {
	t.Helper()
	path := newPath(t)
	db, err := openSet(t, path, Options{}, migrationsThrough(t, version))
	if err != nil {
		t.Fatal(err)
	}
	return db, path
}

// TestExecutionSchema proves the complete 00017 auth_execution shape: the
// user_execution variant and the exclusive client_policy variant, their
// constraints and inventory, plus the rows surviving a reopen.
func TestExecutionSchema(t *testing.T) {
	ctx := t.Context()
	db, path := openThrough(t, 17)
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 64)
	digest := strings.Repeat("b", 64)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
			(id, installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id,
			 subject_kind, subject_key, subject_user_id, subject_bypass_digest, credential_kind, credential_revision,
			 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256,
			 expires_at, created_at, client_policy_client_id, client_policy_config_revision, client_policy_revision, client_policy_branch)
			VALUES (1, ?, 'user_execution', NULL, 'client_remove', 1, 'client_item', 1, 'user', ?, 7, NULL, 'key', 1, 2, 3, 1,
			 '["providers:manage"]', ?, ?, 99, 1, NULL, NULL, NULL, NULL)`, installation, key, digest, key); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
			(id, installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id,
			 subject_kind, subject_key, subject_user_id, subject_bypass_digest, credential_kind, credential_revision,
			 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256,
			 expires_at, created_at, client_policy_client_id, client_policy_config_revision, client_policy_revision, client_policy_branch)
			VALUES (2, ?, 'client_policy', NULL, 'client_remove', 2, 'client_item', 2, 'client_policy', ?, NULL, NULL, NULL, NULL,
			 NULL, NULL, 1, '[]', ?, ?, 99, 1, 'cinema', 4, 5, 'completed')`, installation, key, digest, key)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	invalid := func(name, query string) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query)
			return err
		}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	invalid("a user origin carrying policy fields", `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 subject_user_id, credential_kind, credential_revision, permission_revision, identity_config_revision, restore_epoch,
		 accepted_rights, payload_sha256, binding_sha256, expires_at, created_at, client_policy_client_id, client_policy_config_revision,
		 client_policy_revision, client_policy_branch)
		VALUES (3, '`+installation+`', 'user_execution', 'client_remove', 1, 'client_item', 1, 'user', '`+key+`', 7, 'key', 1, 1, 1, 1,
		 '["providers:manage"]', '`+digest+`', '`+key+`', 99, 1, 'cinema', 1, 1, 'completed')`)
	invalid("a policy origin with a parent", `INSERT INTO auth_execution
		(id, installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at, client_policy_client_id, client_policy_config_revision,
		 client_policy_revision, client_policy_branch)
		VALUES (4, '`+installation+`', 'client_policy', 1, 'client_remove', 1, 'client_item', 1, 'client_policy', '`+key+`', 1, '[]',
		 '`+digest+`', '`+key+`', 99, 1, 'cinema', 1, 1, 'completed')`)
	invalid("a user subject without an id", `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 credential_kind, credential_revision, permission_revision, identity_config_revision, restore_epoch, accepted_rights,
		 payload_sha256, binding_sha256, expires_at, created_at)
		VALUES (5, '`+installation+`', 'user_execution', 'client_remove', 1, 'client_item', 1, 'user', '`+key+`', 'key', 1, 1, 1, 1,
		 '["providers:manage"]', '`+digest+`', '`+key+`', 99, 1)`)
	invalid("an absent execution parent", `INSERT INTO auth_execution
		(id, installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 subject_user_id, credential_kind, credential_revision, permission_revision, identity_config_revision, restore_epoch, accepted_rights,
		 payload_sha256, binding_sha256, expires_at, created_at)
		VALUES (6, '`+installation+`', 'user_execution', 99, 'client_remove', 1, 'client_item', 1, 'user', '`+key+`', 7, 'key', 1, 1, 1, 1,
		 '["providers:manage"]', '`+digest+`', '`+key+`', 99, 1)`)
	invalid("a policy origin without a saved policy", `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
		VALUES (7, '`+installation+`', 'client_policy', 'client_remove', 1, 'client_item', 1, 'client_policy', '`+key+`', 1, '[]',
		 '`+digest+`', '`+key+`', 99, 1)`)
	invalid("a user subject with a malformed key", `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 subject_user_id, credential_kind, credential_revision, permission_revision, identity_config_revision, restore_epoch,
		 accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
		VALUES (9, '`+installation+`', 'user_execution', 'client_remove', 1, 'client_item', 1, 'user', '`+strings.Repeat("a", 63)+`',
		 7, 'key', 1, 1, 1, 1, '["providers:manage"]', '`+digest+`', '`+key+`', 99, 1)`)
	invalid("a policy origin with a user right set", `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id, subject_kind, subject_key,
		 restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at, client_policy_client_id,
		 client_policy_config_revision, client_policy_revision, client_policy_branch)
		VALUES (8, '`+installation+`', 'client_policy', 'client_remove', 1, 'client_item', 1, 'client_policy', '`+key+`', 1,
		 '["providers:manage"]', '`+digest+`', '`+key+`', 99, 1, 'cinema', 1, 1, 'completed')`)

	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var tableSQL string
		if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = 'auth_execution'`).Scan(&tableSQL); err != nil {
			return err
		}
		for _, want := range []string{"origin IN ('user_execution', 'client_policy')", "client_policy_client_id", "parent_execution_id", "subject_kind", "accepted_rights"} {
			if !strings.Contains(tableSQL, want) {
				t.Fatalf("auth_execution schema lacks %q", want)
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'auth_execution' ORDER BY name`)
		if err != nil {
			return err
		}
		defer closeIt(t, rows)
		var indexes []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			indexes = append(indexes, name)
		}
		if !slices.Contains(indexes, "auth_execution_parent") || !slices.Contains(indexes, "auth_execution_resource") || !slices.Contains(indexes, "auth_execution_policy") {
			t.Fatalf("auth_execution indexes = %v", indexes)
		}
		if got := len(rawRows(t, path, `SELECT id FROM auth_execution ORDER BY id`)); got != 2 {
			t.Fatalf("auth_execution rows = %d, want 2", got)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openSet(t, path, Options{}, migrationsThrough(t, 17))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var rows int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_execution`).Scan(&rows); err != nil {
			return err
		}
		if rows != 2 {
			t.Fatalf("reopened auth_execution rows = %d, want 2", rows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestClientConfigRequestIndex proves the all-state client.config request index
// and receipt lookup: one acceptance per full scope in every job state, the
// required class only, and the exact stored config.1 record readable by id.
func TestClientConfigRequestIndex(t *testing.T) {
	ctx := t.Context()
	db, path := openThrough(t, 17)
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	scope := storedb.ClientConfigRequestScope{
		InstallationID:           installation,
		SubjectKey:               strings.Repeat("a", 64),
		SubjectKind:              "local_bypass",
		SubjectBypassScopeDigest: sql.NullString{String: strings.Repeat("b", 64), Valid: true},
		Mode:                     "create",
		ClientID:                 "cinema",
		RequestID:                strings.Repeat("c", 32),
	}
	scopeDigest, dedupe, err := storedb.ClientConfigRequestDigests(scope)
	if err != nil {
		t.Fatal(err)
	}
	params, err := storedb.EncodeClientConfigReceiptParams(storedb.ClientConfigReceiptParams{
		Scope: scope, ConfigRevision: 1, SchemaID: "qbittorrent.qbittorrent", SchemaRevision: 1,
		SchemaDigest: strings.Repeat("d", 64), RequestScopeDigest: scopeDigest,
		PayloadDigest: strings.Repeat("e", 64), DigestKeyID: strings.Repeat("f", 64),
		ConfigDigest: strings.Repeat("1", 64), SecretBindingsDigest: strings.Repeat("2", 64), CommittedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		id, _, err = EnqueueJob(ctx, tx, JobIntent{
			Kind: storedb.ClientConfigKind, Class: JobRequired, Lane: JobBackground,
			DedupeKey: dedupe, ConcurrencyKey: "client.config:" + strings.Repeat("3", 64),
			Params: params, MaxAttempts: 1, DueAt: 1,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{JobSucceeded, JobFailed, JobExpired} {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE job SET state = ? WHERE id = ?`, state, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, _, err := EnqueueJob(ctx, tx, JobIntent{
				Kind: storedb.ClientConfigKind, Class: JobRequired, Lane: JobBackground,
				DedupeKey: dedupe, ConcurrencyKey: "client.config:" + strings.Repeat("4", 64),
				Params: params, MaxAttempts: 1, DueAt: 1,
			})
			return err
		}); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
			t.Fatalf("a terminal %s acceptance was inserted twice: %v", state, err)
		}
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, _, err := EnqueueJob(ctx, tx, JobIntent{
			Kind: storedb.ClientConfigKind, Class: JobOptional, Lane: JobBackground,
			DedupeKey: dedupe, ConcurrencyKey: "client.config:" + strings.Repeat("5", 64),
			Params: params, MaxAttempts: 1, DueAt: 1,
		})
		return err
	}); err != nil {
		t.Fatalf("an optional job with the same key was refused: %v", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, _, err := EnqueueJob(ctx, tx, JobIntent{
			Kind: "other.kind", Class: JobRequired, Lane: JobBackground,
			DedupeKey: dedupe, ConcurrencyKey: "other:" + strings.Repeat("6", 64),
			Params: map[string]string{}, MaxAttempts: 1, DueAt: 1,
		})
		return err
	}); err != nil {
		t.Fatalf("another kind with the same dedupe key was refused: %v", err)
	}

	if err := db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).FindClientConfigRequest(ctx, dedupe)
		if err != nil {
			return err
		}
		if row.ID != id || row.State != JobExpired {
			t.Fatalf("find request = %+v, want id=%d terminal", row, id)
		}
		decoded, err := storedb.DecodeClientConfigReceiptParams(row.Params)
		if err != nil || decoded.RequestScopeDigest != scopeDigest {
			t.Fatalf("decoded receipt = %+v, %v", decoded, err)
		}
		byID, err := storedb.New(tx).GetClientConfigReceiptByID(ctx, id)
		if err != nil || byID.ID != id {
			t.Fatalf("receipt by id = %+v, %v", byID, err)
		}
		if _, err := storedb.New(tx).FindClientConfigRequest(ctx, strings.Repeat("9", 64)); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("unknown request = %v, want sql.ErrNoRows", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := storedb.DecodeClientConfigReceiptParams(`{"version":"config.1"}`); !errors.Is(err, storedb.ErrClientConfigReceipt) {
		t.Fatalf("short receipt = %v, want ErrClientConfigReceipt", err)
	}
	if _, err := storedb.DecodeClientConfigReceiptParams(strings.Repeat("x", 4097)); !errors.Is(err, storedb.ErrClientConfigReceipt) {
		t.Fatalf("oversized receipt = %v, want ErrClientConfigReceipt", err)
	}

	// The canonical configuration, schema, capability and saved-policy groups
	// hold their complete rows and reject an unproven saved-policy subject.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, category, scope_revision, settings, created_at, updated_at)
			VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0.0', '2',
			 'https', '127.0.0.1', 8080, 'movies', 1, '{"startPaused":"true"}', 1, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config_schema
			(client_id, revision, digest, implementation, version, api_version, fields)
			VALUES ('cinema', 1, ?, 'qbittorrent', '5.0.0', '2', '[]')`, strings.Repeat("a", 64)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config_capability
			(client_id, revision, digest, payload, tested_at) VALUES ('cinema', 1, ?, '{"version":"5.0.0"}', 1)`, strings.Repeat("b", 64)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config_saved_policy
			(client_id, branch, revision, config_revision, subject_kind, subject_id, installation_id, restore_epoch,
			 scope_revision, scope_digest, source_contract_sha256, capability_digest, effect, provenance_digest)
			VALUES ('cinema', 'completed', 1, 1, 'user', 7, ?, 1, 1, ?, ?, ?, 'record_and_payload', ?)`,
			installation, strings.Repeat("c", 64), strings.Repeat("d", 64), strings.Repeat("e", 64), strings.Repeat("f", 64)); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invalidConfig := func(name, query string) {
		t.Helper()
		err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query)
			return err
		})
		if err == nil {
			t.Fatalf("client_config %s was accepted", name)
		}
		if !strings.Contains(err.Error(), "constraint failed") {
			t.Fatalf("client_config %s failed for the wrong reason: %v", name, err)
		}
	}
	invalidConfig("duplicate name", `INSERT INTO client_config
		(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
		 origin_scheme, origin_host, origin_port, category, scope_revision, settings, created_at, updated_at)
		VALUES ('cinema_dup', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0.0', '2',
		 'https', '127.0.0.1', 8080, 'movies', 1, '{}', 1, 1)`)
	invalidConfig("priority 0", `INSERT INTO client_config
		(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
		 origin_scheme, origin_host, origin_port, category, scope_revision, settings, created_at, updated_at)
		VALUES ('cinema_zero', 1, 'qbittorrent', 'Zero', 1, 'torrent', 0, 'qbittorrent', '5.0.0', '2',
		 'https', '127.0.0.1', 8080, 'movies', 1, '{}', 1, 1)`)
	invalidConfig("bad tls pin", `INSERT INTO client_config
		(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
		 origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings, created_at, updated_at)
		VALUES ('cinema_pin', 1, 'qbittorrent', 'Pin', 1, 'torrent', 5, 'qbittorrent', '5.0.0', '2',
		 'https', '127.0.0.1', 8080, 'not-a-pin', 'movies', 1, '{}', 1, 1)`)
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name IN
			('client_config', 'client_config_credential', 'client_config_schema', 'client_config_capability', 'client_config_saved_policy')
			ORDER BY name`)
		if err != nil {
			return err
		}
		defer closeIt(t, rows)
		var got []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			got = append(got, name)
		}
		want := []string{
			"client_config_enabled",
			"client_config_protocol_priority",
			"sqlite_autoindex_client_config_1",
			"sqlite_autoindex_client_config_2",
			"sqlite_autoindex_client_config_capability_1",
			"sqlite_autoindex_client_config_credential_1",
			"sqlite_autoindex_client_config_saved_policy_1",
			"sqlite_autoindex_client_config_schema_1",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("client_config indexes = %v, want %v", got, want)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	invalidPolicy := func(subjectKind string, subjectID any) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO client_config_saved_policy
				(client_id, branch, revision, config_revision, subject_kind, subject_id, installation_id, restore_epoch,
				 scope_revision, scope_digest, source_contract_sha256, capability_digest, effect, provenance_digest)
				VALUES ('cinema', 'failed', 1, 1, ?, ?, ?, 1, 1, ?, ?, ?, 'record_only', ?)`,
				subjectKind, subjectID, installation, strings.Repeat("c", 64), strings.Repeat("d", 64), strings.Repeat("e", 64), strings.Repeat("f", 64))
			return err
		}); err == nil {
			t.Fatalf("saved policy subject %s/%v was accepted", subjectKind, subjectID)
		}
	}
	invalidPolicy("user", nil)
	invalidPolicy("local_bypass", 7)
	if got := len(rawRows(t, path, `SELECT client_id FROM client_config_saved_policy`)); got != 1 {
		t.Fatalf("saved policy rows = %d, want 1", got)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
			VALUES ('cinema', 'password', 99, 1, 'purpose')`)
		return err
	}); err == nil {
		t.Fatal("a credential binding to an absent secret key was accepted")
	}
}

// TestGrabSelectionSchema proves the complete 00017 grab/selection half: the
// table, key, foreign-key, unique, check and index inventory, valid lineage rows
// surviving a reopen, and the wrong-key and absent-parent mutants each refused.
func TestGrabSelectionSchema(t *testing.T) {
	ctx := t.Context()
	db, path := openThrough(t, 17)
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	key := strings.Repeat("b", 64)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'nzb', NULL, NULL, NULL, NULL, NULL, 'unknown', 'https://indexer.test/get/1', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'usenet', 'Dune 2021 1080p', 1, '{}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + key + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + digest + `', '` + key + `', 999999, 1)`,
			`INSERT INTO grab_selection (search_id, release_id, release_revision, config_revision, expires_at, revision, created_at)
			 VALUES (1, 1, 1, 1, 999999, 1, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + key + `', 'usenet', 'rel-1', 'accepted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 1, 1, 'pending')`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'cinema', 1, 1, 1, 1, 1, 1, 'usenet', 'nzb', 'Dune 2021 1080p', '` + digest + `', '` + digest + `',
				'pending', 1, 1, 1)`,
			`INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
			 VALUES (1, 1, 1, 'pending', '', '', 1, 1, 1)`,
			`INSERT INTO grab_observation (id, submission_id, ordinal, item_id, name, size_bytes, state, observed_at)
			 VALUES (1, 1, 0, 'nzo-1', 'Dune 2021 1080p', 1000, 'observed', 1)`,
			`INSERT INTO member_admission (selected_work_id, slot_id, observation_id, decision, reason, evidence_sha256, admitted_at)
			 VALUES (1, 1, 1, 'admitted', '', '` + digest + `', 1)`,
			`INSERT INTO member_custody (selected_work_id, slot_id, root_key, relative_path, state, revision, updated_at)
			 VALUES (1, 1, 'movies', 'Dune/file.mkv', 'held', 1, 1)`,
			`INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
			 VALUES (1, 1, 1, 1, 'record_only', 'requested', '', 1, 1, 1)`,
			`INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key, member_denominator,
				payload_sha256, binding_sha256, state, created_at)
			 VALUES (1, 'grab', 1, 1, '` + key + `', 1, '` + digest + `', '` + digest + `', 'accepted', 1)`,
			`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (1, 1, 1, 'succeeded', '')`,
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return fmt.Errorf("%s: %w", query, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	invalid := func(name, query string) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query)
			return err
		}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	invalid("an intent with an absent selected work", `INSERT INTO grab_intent (id, selected_work_id, client_id, release_id,
		release_revision, search_id, query_id, artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256,
		state, revision, created_at, updated_at)
		VALUES (99, 99, 'cinema', 1, 1, 1, 1, 1, 1, 'usenet', 'nzb', 'Dune', '`+digest+`', '`+digest+`', 'pending', 1, 1, 1)`)
	invalid("a member with an absent selected work", `INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state)
		VALUES (99, 1, 2, 'pending')`)
	invalid("a submission with an absent intent", `INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
		VALUES (99, 99, 1, 'pending', '', '', 1, 1, 1)`)
	invalid("a second intent for one work", `INSERT INTO grab_intent (id, selected_work_id, client_id, release_id,
		release_revision, search_id, query_id, artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256,
		state, revision, created_at, updated_at)
		VALUES (100, 1, 'cinema', 1, 1, 1, 1, 1, 1, 'usenet', 'nzb', 'Dune', '`+digest+`', '`+digest+`', 'pending', 1, 1, 1)`)
	invalid("an admission for a non-member slot", `INSERT INTO member_admission (selected_work_id, slot_id, observation_id, decision, reason, evidence_sha256, admitted_at)
		VALUES (1, 2, 1, 'admitted', '', '`+digest+`', 1)`)
	invalid("an invalid work protocol", `UPDATE selected_work SET protocol = 'ftp' WHERE id = 1`)
	invalid("a duplicate correction key", `INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key,
		member_denominator, payload_sha256, binding_sha256, state, created_at)
		VALUES (99, 'grab', 1, 1, '`+key+`', 1, '`+digest+`', '`+digest+`', 'accepted', 1)`)

	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{
			"grab_selection", "selected_work", "selected_member", "grab_intent", "grab_submission",
			"grab_observation", "member_admission", "member_custody", "grab_removal", "grab_correction", "grab_correction_member",
		} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("grab table %s missing", table)
			}
		}
		for _, index := range []string{
			"grab_selection_expiry", "selected_work_state", "selected_member_slot",
			"grab_intent_state", "grab_submission_state", "grab_removal_state", "grab_correction_state",
		} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'index' AND name = ?`, index).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("grab index %s missing", index)
			}
		}
		for table, want := range map[string]int{
			"grab_selection": 2, "selected_work": 3, "selected_member": 2, "grab_intent": 7,
			"grab_submission": 1, "grab_observation": 1, "member_admission": 3, "member_custody": 2,
			"grab_removal": 3, "grab_correction": 1, "grab_correction_member": 2,
		} {
			rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_list(`+table+`)`)
			if err != nil {
				return err
			}
			n := 0
			for rows.Next() {
				n++
			}
			_ = rows.Close()
			if n != want {
				t.Fatalf("%s foreign keys = %d, want %d", table, n, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openSet(t, path, Options{}, migrationsThrough(t, 17))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var intents, members, corrections int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM grab_intent`).Scan(&intents); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM selected_member`).Scan(&members); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM grab_correction`).Scan(&corrections); err != nil {
			return err
		}
		if intents != 1 || members != 1 || corrections != 1 {
			t.Fatalf("reopened rows = %d/%d/%d, want 1/1/1", intents, members, corrections)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// seedGrabBase inserts the minimal valid lineage a correction or removal row
// needs: one client, one source/search/query, one release, one title/slot and one
// user execution.
func seedGrabBase(t *testing.T) (*DB, string, string) {
	t.Helper()
	db, _ := openThrough(t, 17)
	var installation string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	key := strings.Repeat("b", 64)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'nzb', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'usenet', 'Dune 2021 1080p', 1, '{}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + key + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + digest + `', '` + key + `', 999999, 1)`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return db, digest, key
}

// TestCorrectionSchema proves the correction record and its members: the unique
// namespace/operation/payload key, the member denominator, the observed outcome
// vocabulary, the execution parent and the immutable replay rows.
func TestCorrectionSchema(t *testing.T) {
	db, digest, key := seedGrabBase(t)
	invalid := func(name, query string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), query)
			return err
		}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key, member_denominator,
				payload_sha256, binding_sha256, state, created_at)
			 VALUES (1, 'removal', 5, 1, '` + key + `', 2, '` + digest + `', '` + digest + `', 'accepted', 1)`,
			`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (1, 1, 1, 'succeeded', 'evidence')`,
			`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (1, 2, 1, 'remaining_fault', '')`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Reopen through the rekey migration: the correction and its members
	// survive the parent rebuild, and a payload-distinct correction for the
	// same operation is admitted beside the first.
	path := dbPathOf(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backups := 0
	db = mustOpenSet(t, path, Options{BeforeMigrate: anyBackup(&backups)}, migrationsThrough(t, 54))
	other := strings.Repeat("c", 64)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key, member_denominator,
				payload_sha256, binding_sha256, state, created_at)
			 VALUES (2, 'removal', 5, 1, '` + key + `', 1, '` + other + `', '` + other + `', 'accepted', 2)`,
			`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (2, 1, 1, 'failed', '')`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("payload-distinct correction after rekey: %v", err)
	}
	invalid("a duplicate namespace/operation/payload", `INSERT INTO grab_correction (id, namespace, operation_id, execution_id,
		subject_key, member_denominator, payload_sha256, binding_sha256, state, created_at)
		VALUES (6, 'removal', 5, 1, '`+key+`', 1, '`+digest+`', '`+other+`', 'accepted', 1)`)
	invalid("an absent execution parent", `INSERT INTO grab_correction (id, namespace, operation_id, execution_id,
		subject_key, member_denominator, payload_sha256, binding_sha256, state, created_at)
		VALUES (3, 'grab', 6, 99, '`+key+`', 1, '`+digest+`', '`+digest+`', 'accepted', 1)`)
	invalid("a zero member denominator", `INSERT INTO grab_correction (id, namespace, operation_id, execution_id,
		subject_key, member_denominator, payload_sha256, binding_sha256, state, created_at)
		VALUES (4, 'grab', 7, 1, '`+key+`', 0, '`+digest+`', '`+digest+`', 'accepted', 1)`)
	invalid("an unknown correction namespace", `INSERT INTO grab_correction (id, namespace, operation_id, execution_id,
		subject_key, member_denominator, payload_sha256, binding_sha256, state, created_at)
		VALUES (5, 'import', 8, 1, '`+key+`', 1, '`+digest+`', '`+digest+`', 'accepted', 1)`)
	invalid("an unknown member outcome", `INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
		VALUES (1, 3, 1, 'skipped', '')`)
	invalid("a member of an absent correction", `INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
		VALUES (99, 1, 1, 'succeeded', '')`)
	if n := rawRows(t, dbPathOf(t, db), `SELECT namespace || '|' || operation_id FROM grab_correction ORDER BY id`); len(n) != 2 || n[0] != "removal|5" || n[1] != "removal|5" {
		t.Fatalf("corrections = %v", n)
	}
}

// TestRemovalCorrectionSchema proves the removal record: one removal per selected
// member and execution, the closed effect vocabulary, the member and execution
// parents, and the replay row surviving a reopen.
func TestRemovalCorrectionSchema(t *testing.T) {
	db, digest, key := seedGrabBase(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, (SELECT install_id FROM installation WHERE id = 1), 'user', '` + key + `',
				'usenet', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 1, 1, 'admitted')`,
			`INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
			 VALUES (1, 1, 1, 1, 'record_and_payload', 'requested', '', 1, 1, 1)`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invalid := func(name, query string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), query)
			return err
		}); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	invalid("a duplicate removal", `INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
		VALUES (2, 1, 1, 1, 'record_only', 'requested', '', 1, 1, 1)`)
	invalid("an absent member", `INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
		VALUES (3, 1, 2, 1, 'record_only', 'requested', '', 1, 1, 1)`)
	invalid("an absent execution", `INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
		VALUES (4, 1, 1, 99, 'record_only', 'requested', '', 1, 1, 1)`)
	invalid("an unknown effect", `INSERT INTO grab_removal (id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at)
		VALUES (5, 1, 1, 1, 'delete_media', 'requested', '', 1, 1, 1)`)
	if n := rawRows(t, dbPathOf(t, db), `SELECT effect || '|' || state FROM grab_removal`); len(n) != 1 || n[0] != "record_and_payload|requested" {
		t.Fatalf("removals = %v", n)
	}
	_ = digest
}

func dbPathOf(t *testing.T, db *DB) string {
	t.Helper()
	var path string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `PRAGMA database_list`).Scan(new(int), new(string), &path)
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestMoviePolicySchema proves the complete 00018 management objects, the
// singleton naming seed and the constraints that keep them truthful.
func TestMoviePolicySchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := Open(t.Context(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(statement string) error {
		return db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), statement)
			return err
		})
	}
	if got := rawRows(t, path, `SELECT movie_rename || '|' || movie_file || '|' || movie_folder || '|' || revision FROM file_naming_config`); len(got) != 1 ||
		got[0] != `0|{Movie Title} ({Release Year}) {Quality Full}|{Movie Title} ({Release Year})|1` {
		t.Fatalf("naming seed = %v", got)
	}
	if err := exec(`INSERT INTO file_naming_config (id, revision, movie_rename, movie_file, movie_folder) VALUES (1, 2, 0, 'a', 'b')`); err == nil {
		t.Fatal("duplicate naming singleton accepted")
	}
	if err := exec(`UPDATE file_naming_config SET movie_file = ''`); err == nil {
		t.Fatal("empty naming template accepted")
	}
	if err := exec(`UPDATE file_naming_config SET movie_rename = 2`); err == nil {
		t.Fatal("invalid rename boolean accepted")
	}
	if err := exec(`INSERT INTO title (id, kind, name) VALUES (1, 'movie', 'One'), (2, 'movie', 'Two')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
		VALUES (1, 'HD-1080p', 1, 'released', 1, 100)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
		VALUES (2, 'HD-1080p', 2, 'released', 1, 100)`); err == nil {
		t.Fatal("invalid monitored boolean accepted")
	}
	if err := exec(`INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
		VALUES (2, 'HD-1080p', 1, 'someday', 1, 100)`); err == nil {
		t.Fatal("invalid availability accepted")
	}
	if err := exec(`INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
		VALUES (1, 'Movies', 1, 'en', 'en', 'HD-1080p')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (1, 1, 200)`); err != nil {
		t.Fatal(err)
	}
	if got := rawRows(t, path, `SELECT added_at FROM movie_membership WHERE library_id = 1 AND title_id = 1`); len(got) != 1 || got[0] != "200" {
		t.Fatalf("AddedAt = %v", got)
	}
	if err := exec(`INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (1, 1, 300)`); err == nil {
		t.Fatal("duplicate membership accepted")
	}
	if err := exec(`INSERT INTO library_target_set (id, revision, count, encoded_bytes, sha256, state)
		VALUES (1, 1, 0, 0, '` + strings.Repeat("b", 64) + `', 'inactive')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_target_set (id, revision, count, encoded_bytes, sha256, state)
		VALUES (1, 1, 0, 0, '` + strings.Repeat("b", 64) + `', 'inactive')`); err == nil {
		t.Fatal("duplicate target set revision accepted")
	}
	if err := exec(`INSERT INTO library_fence_set (id, revision, count, encoded_bytes, sha256, state)
		VALUES (1, 1, 1, 1, '` + strings.Repeat("c", 64) + `', 'inactive')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_fence_entry (id, fence_set_id, fence_set_revision, ordinal, resource_kind, local_id, expected_revision)
		VALUES (1, 1, 1, 0, 'root', NULL, 1)`); err == nil {
		t.Fatal("root entry without token accepted")
	}
	if err := exec(`INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
		VALUES ('media', '/tmp/media', 1, 'available', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest, title_id, revision, state, created_at, updated_at)
		VALUES ('a1b2c3d4e5f6', 'user', 1, 'movie_rename', '` + strings.Repeat("d", 32) + `', '` + strings.Repeat("e", 64) + `', 1, 1, 'pending', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest, title_id, revision, state, created_at, updated_at)
		VALUES ('a1b2c3d4e5f6', 'user', 1, 'movie_rename', '` + strings.Repeat("d", 32) + `', '` + strings.Repeat("e", 64) + `', 1, 1, 'pending', 1, 1)`); err == nil {
		t.Fatal("duplicate action replay key accepted")
	}
	if err := exec(`INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest, title_id, revision, state, created_at, updated_at)
		VALUES ('a1b2c3d4e5f6', 'credential', NULL, 'movie_import', '` + strings.Repeat("f", 32) + `', '` + strings.Repeat("e", 64) + `', NULL, 1, 'pending', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_file_operation
		(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
		VALUES (1, 1, 'import', 'accepted', 0, 'media', 'incoming/a.mkv', 'media', 'A (2026)/a.mkv', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_effect_step
		(operation_id, ordinal, revision, kind, state, authority_id, source_path, destination_path, input_sha256)
		VALUES (1, 1, 1, 'stage', 'accepted', 0, 'incoming/a.mkv', 'A (2026)/a.mkv', '` + strings.Repeat("1", 64) + `')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_effect_step
		(operation_id, ordinal, revision, kind, state, authority_id, source_path, input_sha256)
		VALUES (99, 1, 1, 'stage', 'accepted', 0, 'incoming/a.mkv', '` + strings.Repeat("1", 64) + `')`); err == nil {
		t.Fatal("step with an absent parent operation accepted")
	}
	if err := exec(`INSERT INTO fileplace_bin_entry
		(revision, root_id, relative_path, original_path, size_bytes, sha256, origin, preserved_at, state)
		VALUES (1, 'media', '.boxset-recycle/old.mkv', 'A (2026)/a.mkv', 3, '` + strings.Repeat("2", 64) + `', 'preserved', 1, 'present')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_bin_receipt (bin_entry_id, operation_id, sha256, created_at)
		VALUES (1, 1, '` + strings.Repeat("2", 64) + `', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_publication_receipt
		(operation_id, work_kind, source_root, source_path, destination_root, destination_path, transfer_mode,
		 bytes_read, bytes_written, state, verified_at, committed_at)
		VALUES (1, 'import', 'media', 'incoming/a.mkv', 'media', 'A (2026)/a.mkv', 'copy', 3, 3, 'verified', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_publication_preservation (receipt_id, bin_receipt_id) VALUES (1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO fileplace_publication_preservation (receipt_id, bin_receipt_id) VALUES (1, 99)`); err == nil {
		t.Fatal("preservation with an absent bin receipt accepted")
	}
	if err := exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (1, 1, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (1, 1, 'media', 'A (2026)/a.mkv', 3)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_publication_link (receipt_id, operation_id, file_id, evidence_sha256, committed_at)
		VALUES (1, 1, 1, '` + strings.Repeat("3", 64) + `', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_fence_set (id, revision, count, encoded_bytes, sha256, state)
		VALUES (2, 1, 1, 1, '` + strings.Repeat("4", 64) + `', 'sealed')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_fence_entry (id, fence_set_id, fence_set_revision, ordinal, resource_kind, local_id, expected_revision)
		VALUES (2, 2, 1, 0, 'selection', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_effect_fence (fence_entry_id, operation_namespace, operation_id, step_id, state)
		VALUES (2, 'library', 1, 1, 'accepted')`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO library_effect_fence (fence_entry_id, operation_namespace, operation_id, step_id, state)
		VALUES (99, 'library', 1, 1, 'accepted')`); err == nil {
		t.Fatal("effect fence with an absent entry accepted")
	}
	// An interrupted apply rolls its whole transaction back: the receipt is not
	// left behind when its preservation join cannot commit.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_publication_receipt
			(operation_id, work_kind, source_root, source_path, destination_root, destination_path, transfer_mode,
			 bytes_read, bytes_written, state, verified_at, committed_at)
			VALUES (1, 'import', 'media', 'incoming/a.mkv', 'media', 'B (2026)/b.mkv', 'copy', 3, 3, 'verified', 1, 1)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_publication_preservation (receipt_id, bin_receipt_id) VALUES (2, 99)`)
		return err
	}); err == nil {
		t.Fatal("interrupted apply committed")
	}
	if got := rawRows(t, path, `SELECT COUNT(*) FROM fileplace_publication_receipt WHERE destination_path = 'B (2026)/b.mkv'`); len(got) != 1 || got[0] != "0" {
		t.Fatalf("interrupted receipt rows = %v", got)
	}
	closeIt(t, db)
	reopened, err := Open(t.Context(), path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := rawRows(t, path, `SELECT revision FROM file_naming_config WHERE id = 1`); len(got) != 1 || got[0] != "1" {
		t.Fatalf("naming revision after reopen = %v", got)
	}
}

// TestDownloadSchema proves the 00019 poll, tracked-item, outcome, history and
// removal objects apply over the current tail, keep their immutable keys and
// reopen with the same rows.
func TestDownloadSchema(t *testing.T) {
	db, path := openMigrated(t)
	ctx := t.Context()
	tables := []string{"download_item", "download_observation", "download_poll", "download_poll_config",
		"download_outcome", "download_stage", "download_history", "download_history_mapping", "download_removal"}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range tables {
			var present int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&present); err != nil {
				return err
			}
			if present != 1 {
				t.Fatalf("migration 00019 did not create %s", table)
			}
		}
		var triggers int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'trigger' AND name = 'download_outcome_immutable_keys'`).Scan(&triggers); err != nil {
			return err
		}
		if triggers != 1 {
			t.Fatalf("immutable outcome trigger = %d", triggers)
		}
		var interval int64
		if err := tx.QueryRowContext(ctx, `SELECT interval_seconds FROM download_poll_config WHERE id = 1`).Scan(&interval); err != nil {
			return err
		}
		if interval != 60 {
			t.Fatalf("default poll interval = %d, want 60", interval)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		// A real title seeds every history row below, so a refusal names the
		// intended constraint instead of the title FK.
		var titleID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tmdb:603','movie','The Matrix') RETURNING id`).Scan(&titleID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE download_poll_config SET interval_seconds = 30 WHERE id = 1`); err == nil {
			t.Fatal("a sub-minute poll interval was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_history
			(kind, title_id, event_key, event_time, observed_at, detail, created_at)
			VALUES ('imported_source', ?, 'k', 1, 1, '{}', 1)`, titleID); err == nil {
			t.Fatal("an imported history row without identity was accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_history
			(kind, title_id, imported_identity, imported_material, event_key, event_time, observed_at, detail, created_at)
			VALUES ('imported_source', ?, 'event-1', 'material-1', 'imported:event-1', 10, 10, '{}', 10)`, titleID); err != nil {
			return err
		}
		// The canonical event identity is unique; a second spelling with another
		// key but the same source identity is refused.
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_history
			(kind, title_id, imported_identity, imported_material, event_key, event_time, observed_at, detail, created_at)
			VALUES ('imported_source', ?, 'event-1', 'material-1', 'imported:event-1-again', 11, 11, '{}', 11)`, titleID); err == nil {
			t.Fatal("a duplicate imported history identity was accepted")
		}
		// An outcome names a real selected member through the composite FK.
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_outcome
			(selected_work_id, slot_id, ordinal, state, revision, created_at, updated_at)
			VALUES (1, 1, 1, 'pending', 1, 1, 1)`); err == nil {
			t.Fatal("an outcome for an absent selected member was accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, db)
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := rawRows(t, path, `SELECT COUNT(*) FROM download_poll_config`); len(got) != 1 || got[0] != "1" {
		t.Fatalf("poll config after reopen = %v", got)
	}
}

// TestLibraryBrowseSchema proves migration 21 applies over the current chain,
// stores one deterministic collation key per installed context, and keeps the
// keys in step with the title name in the same transaction. A fresh and a
// reopened file both answer the same key set.
func TestLibraryBrowseSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:1', 'movie', 'Alpha')`); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rows := rawRows(t, path, `SELECT language, length(sort_key) > 0 FROM title_collation WHERE title_id = 1 ORDER BY language`)
	if len(rows) != 11 {
		t.Fatalf("collation contexts = %v, want 11", rows)
	}
	alpha := rawRows(t, path, `SELECT hex(sort_key) FROM title_collation WHERE title_id = 1 AND language = 'en'`)
	if len(alpha) != 1 || alpha[0] == "" {
		t.Fatalf("english key = %v", alpha)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE title SET name = 'Zulu' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	renamed := rawRows(t, path, `SELECT hex(sort_key) FROM title_collation WHERE title_id = 1 AND language = 'en'`)
	if len(renamed) != 1 || renamed[0] == alpha[0] {
		t.Fatalf("a rename left the stored key unchanged: %v -> %v", alpha, renamed)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE title SET name = NULL, name_unavailable_reason = 'source_unavailable' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	missing := rawRows(t, path, `SELECT hex(sort_key) FROM title_collation WHERE title_id = 1 AND language = 'en'`)
	if len(missing) != 1 || missing[0] == renamed[0] {
		t.Fatalf("an unavailable name kept its old key: %v -> %v", renamed, missing)
	}
	closeIt(t, db)
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := rawRows(t, path, `SELECT COUNT(*) FROM title_collation WHERE title_id = 1`); len(got) != 1 || got[0] != "11" {
		t.Fatalf("collation keys after reopen = %v", got)
	}
}

// TestLibraryBrowseBackfill starts from a populated pre-00021 schema, applies
// 21, and compares every stored key byte with the independent installed
// collator. It also reopens and proves the bytes are stable.
func TestLibraryBrowseBackfill(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 20))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		for _, title := range []struct {
			id   int64
			name any
		}{
			{1, "Alpha"}, {2, "Ялта"}, {3, nil}, {4, "北京"},
		} {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO title (id, metadata_id, kind, name) VALUES (?, ?, 'movie', ?)`,
				title.id, fmt.Sprintf("tmdb:%d", title.id), title.name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	backup := 0
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(&backup)})
	if err != nil {
		t.Fatalf("apply 21 over a populated 20: %v", err)
	}
	if backup != 1 {
		t.Fatalf("backup calls = %d, want 1", backup)
	}
	closeIt(t, next)

	en := collate.New(language.English)
	for _, title := range []struct {
		id      int64
		name    string
		missing string
	}{
		{1, "Alpha", "0"}, {2, "Ялта", "0"}, {3, "", "1"}, {4, "北京", "0"},
	} {
		var buf collate.Buffer
		want := en.Key(&buf, []byte(title.name))
		got := rawRows(t, path, fmt.Sprintf(
			`SELECT hex(sort_key) FROM title_collation WHERE title_id = %d AND language = 'en'`, title.id))
		if len(got) != 1 || !strings.EqualFold(got[0], hex.EncodeToString(want)) {
			t.Fatalf("title %d sort_key = %v, want %x", title.id, got, want)
		}
		prefix := byte(1)
		if title.missing == "1" {
			prefix = 0
		}
		wantDesc := append([]byte{prefix}, want...)
		gotDesc := rawRows(t, path, fmt.Sprintf(
			`SELECT hex(desc_key), name_missing FROM title_collation WHERE title_id = %d AND language = 'en'`, title.id))
		if len(gotDesc) != 1 || !strings.EqualFold(gotDesc[0], hex.EncodeToString(wantDesc)+"|"+title.missing) {
			t.Fatalf("title %d desc_key = %v, want %x|%s", title.id, gotDesc, wantDesc, title.missing)
		}
	}
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closeIt(t, reopened)
	again := rawRows(t, path, `SELECT title_id, language, hex(sort_key), hex(desc_key), name_missing FROM title_collation ORDER BY title_id, language`)
	if len(again) != 4*11 {
		t.Fatalf("key rows after reopen = %d, want %d", len(again), 4*11)
	}
}

// TestLibrarySearchSchema proves migration 22 replaces the 00011 document
// index with one normalized term row per title name and active alias, keeps
// the canonical rows, and records a verified receipt. A reopen reads the same
// keys and the same receipt.
func TestLibrarySearchSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', '  Up  ')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title_alias (title_id, alias) VALUES (1, 'It')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tmdb:2', 'movie', 'Café')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	terms := rawRows(t, path, `SELECT title_id, term FROM title_search_term ORDER BY title_id, term`)
	if got, want := strings.Join(terms, "\n"), "1|it\n1|up\n2|café"; got != want {
		t.Fatalf("term rows:\n%s\nwant:\n%s", got, want)
	}
	short := rawRows(t, path, `SELECT prefix, title_id FROM title_search_short ORDER BY prefix, title_id`)
	if got, want := strings.Join(short, "\n"), "c|2\nca|2\ni|1\nit|1\nu|1\nup|1"; got != want {
		t.Fatalf("short rows:\n%s\nwant:\n%s", got, want)
	}
	docs := rawRows(t, path, `SELECT title_id, text FROM title_search_text ORDER BY title_id`)
	if got, want := strings.Join(docs, "\n"), "1|it\x01up\n2|café"; got != want {
		t.Fatalf("documents:\n%s\nwant:\n%s", got, want)
	}
	receipt := rawRows(t, path, `SELECT transition, recipe, verified, contracted, term_rows FROM library_search_migration`)
	if got, want := strings.Join(receipt, "\n"), "21->22|browse.search.nfc-lower-nfc.1|1|1|0"; got != want {
		t.Fatalf("receipt = %s, want %s", got, want)
	}
	for _, name := range []string{"title_search_term", "title_search_short", "title_search_text", "title_search_fts", "library_search_migration"} {
		if got := rawRows(t, path, fmt.Sprintf(`SELECT count(*) FROM sqlite_schema WHERE name = %q`, name)); len(got) != 1 || got[0] != "1" {
			t.Fatalf("%s is missing", name)
		}
	}
	for _, name := range []string{"title_search_doc", "title_search_title", "title_search_title_ai"} {
		if got := rawRows(t, path, fmt.Sprintf(`SELECT count(*) FROM sqlite_schema WHERE name = %q`, name)); len(got) != 1 || got[0] != "0" {
			t.Fatalf("retired object %s is still present", name)
		}
	}
	triggers := rawRows(t, path, `SELECT name FROM sqlite_schema WHERE type = 'trigger' AND name LIKE 'library_search_%' ORDER BY name`)
	if got, want := strings.Join(triggers, ","), "library_search_alias_ad,library_search_alias_ai,library_search_alias_au,library_search_generation_au,library_search_title_ad,library_search_title_ai,library_search_title_au"; got != want {
		t.Fatalf("triggers = %s, want %s", got, want)
	}
	closeIt(t, db)
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := rawRows(t, path, `SELECT count(*) FROM title_search_term`); len(got) != 1 || got[0] != "3" {
		t.Fatalf("terms after reopen = %v, want 3", got)
	}
}

// TestLibrarySearchReceipt: an Open reads the receipt before returning. A
// crash after the migration but before verification re-verifies; a recipe
// mismatch or a planted term/FTS defect refuses startup.
func TestLibrarySearchReceipt(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:1', 'movie', 'Up')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, db)

	t.Run("crash after up before verified", func(t *testing.T) {
		rawExec(t, path, `UPDATE library_search_migration SET verified = 0`)
		reopened, err := Open(ctx, path, Options{})
		if err != nil {
			t.Fatalf("reopen after unverified receipt: %v", err)
		}
		closeIt(t, reopened)
		if got := rawRows(t, path, `SELECT verified FROM library_search_migration`); !slices.Equal(got, []string{"1"}) {
			t.Fatalf("verified after reopen = %v, want 1", got)
		}
	})

	t.Run("recipe mismatch", func(t *testing.T) {
		rawExec(t, path, `UPDATE library_search_migration SET recipe = 'browse.other.1'`)
		if db, err := Open(ctx, path, Options{}); db != nil || err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("recipe mismatch = %v, %v; want refusal", db, err)
		}
		rawExec(t, path, `UPDATE library_search_migration SET recipe = 'browse.search.nfc-lower-nfc.1'`)
	})

	t.Run("planted extra term", func(t *testing.T) {
		rawExec(t, path, `UPDATE library_search_migration SET verified = 0`,
			`INSERT INTO title_search_term (title_id, term) VALUES (1, 'planted')`)
		if db, err := Open(ctx, path, Options{}); db != nil || err == nil {
			t.Fatalf("planted term = %v, %v; want refusal", db, err)
		}
		rawExec(t, path, `DELETE FROM title_search_term WHERE term = 'planted'`)
	})

	t.Run("substituted term", func(t *testing.T) {
		rawExec(t, path, `UPDATE library_search_migration SET verified = 0`,
			`UPDATE title_search_term SET term = 'planted' WHERE title_id = 1`)
		if db, err := Open(ctx, path, Options{}); db != nil || err == nil {
			t.Fatalf("substituted term = %v, %v; want refusal", db, err)
		}
		rawExec(t, path, `UPDATE title_search_term SET term = 'up' WHERE title_id = 1`)
	})

	t.Run("planted missing posting", func(t *testing.T) {
		rawExec(t, path, `UPDATE library_search_migration SET verified = 0`,
			`INSERT INTO title_search_fts (title_search_fts, rowid, text) SELECT 'delete', title_id, text FROM title_search_text`)
		if db, err := Open(ctx, path, Options{}); db != nil || err == nil {
			t.Fatalf("missing posting = %v, %v; want refusal", db, err)
		}
	})

	t.Run("21-only binary refuses 22", func(t *testing.T) {
		if db, err := openSet(t, path, Options{}, migrationsThrough(t, 21)); db != nil || !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("21-only binary = %v, %v; want ErrSchemaNewer", db, err)
		}
	})
}

// TestLibrarySearchBarrier starts with a populated 21 file, opens it through
// the guarded 22 contraction, and proves both the receipt and the normalized
// keys survive a crash between phases and a reopen.
func TestLibrarySearchBarrier(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 21))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Alpha One')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title_alias (title_id, alias) VALUES (1, 'Bravo Two')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tmdb:2', 'movie', 'Charlie')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("21->22: %v", err)
	}
	closeIt(t, next)
	if got := rawRows(t, path, `SELECT verified FROM library_search_migration`); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("verified = %v, want 1", got)
	}
	rawExec(t, path, `UPDATE library_search_migration SET verified = 0`)
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen after interrupted verification: %v", err)
	}
	closeIt(t, reopened)
	if got := rawRows(t, path, `SELECT title_id, term FROM title_search_term ORDER BY title_id, term`); !slices.Equal(got, []string{"1|alpha one", "1|bravo two", "2|charlie"}) {
		t.Fatalf("terms = %v", got)
	}
	if got := rawRows(t, path, `SELECT count(*) FROM title`); !slices.Equal(got, []string{"2"}) {
		t.Fatalf("canonical titles = %v, want 2", got)
	}
}

// TestSeriesLegacyAirAndHistoryMigration proves the guarded 22→23 tail turns a
// legacy date-only Air into unknown, keeps the episode identity, and gives an
// imported history mapping its canonical title key without dropping the row.
func TestSeriesLegacyAirAndHistoryMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 22))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name)
			VALUES (1, 'tvdb:9911', 'series', 'Legacy Air')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO episode (id, title_id, ord, season, number, air_precision)
			VALUES (1, 1, 1, 1, 1, 'date')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name)
			VALUES (2, 'tvdb:9912', 'series', 'Other Air')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO episode (id, title_id, ord, season, number, air_precision)
			VALUES (2, 2, 1, 1, 1, 'unknown')`); err != nil {
			return err
		}
		for _, row := range [][4]any{{1, 1, "legacy-event", "material"}, {2, 2, "cross-event", "material"}} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_history
				(id, kind, title_id, imported_identity, imported_material, event_key, event_time, observed_at, detail, created_at)
				VALUES (?, 'imported_source', ?, ?, ?, ?, 10, 10, '{}', 10)`,
				row[0], row[1], row[2], row[3], row[2]); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_history_mapping
			(history_id, ordinal, episode_id, required_part_id, file_path, evidence)
			VALUES (1, 0, NULL, NULL, 'legacy.mkv', 'source')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_history_mapping
			(history_id, ordinal, episode_id, required_part_id, file_path, evidence)
			VALUES (2, 0, 2, 9, 'cross.mkv', 'source')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("22->23: %v", err)
	}
	closeIt(t, next)
	if got := rawRows(t, path, `SELECT air_precision, IFNULL(air_utc, -1) FROM episode WHERE id = 1`); !slices.Equal(got, []string{"unknown|-1"}) {
		t.Fatalf("legacy date air = %v, want unknown with no instant", got)
	}
	if got := rawRows(t, path, `SELECT title_id, episode_id, file_path FROM download_history_mapping WHERE history_id = 1`); !slices.Equal(got, []string{"1|<nil>|legacy.mkv"}) {
		t.Fatalf("legacy history mapping = %v, want the canonical title and no invented episode", got)
	}
	if got := rawRows(t, path, `SELECT title_id, episode_id, required_part_id, file_path FROM download_history_mapping WHERE history_id = 2`); !slices.Equal(got, []string{"2|<nil>|<nil>|cross.mkv"}) {
		t.Fatalf("cross-title mapping = %v, want NULL canonical IDs", got)
	}
	if got := rawRows(t, path, `SELECT evidence FROM download_history_mapping WHERE history_id = 2 AND evidence LIKE 'legacy-ids:%'`); len(got) != 1 {
		t.Fatalf("cross-title raw ids not retained in evidence: %v", got)
	}
}

// TestSeriesAutomationMigration proves the additive 24th migration keeps every
// pre-existing auth and scope row, adds the exclusive automation relation and
// passes foreign-key and integrity checks after reopen.
func TestSeriesAutomationMigration(t *testing.T) {
	ctx := t.Context()
	old, path := openThrough(t, 23)
	var installation string
	if err := old.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 64)
	digest := strings.Repeat("b", 64)
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:606', 'series', 'Automation Show')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO series_scope_policy
			(title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
			VALUES (1, 10, 1, 'all', 1, '{"kind":"none"}', 'enabled', NULL)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
			(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
			 subject_kind, subject_key, subject_user_id, credential_kind, credential_revision,
			 permission_revision, identity_config_revision, restore_epoch, accepted_rights,
			 payload_sha256, binding_sha256, expires_at, created_at)
			VALUES (1, ?, 'user_execution', 'client_remove', 1, 'client_item', 1, 'user', ?, 7,
			 'key', 1, 2, 3, 1, '["library:manage"]', ?, ?, 99, 1)`, installation, key, digest, digest); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)

	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("23->24: %v", err)
	}
	closeIt(t, next)

	if got := rawRows(t, path, `SELECT count(*) FROM auth_execution WHERE id = 1`); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("auth_execution rows = %v, want the retained row", got)
	}
	if got := rawRows(t, path, `SELECT origin, operation_kind, payload_sha256 FROM auth_execution WHERE id = 1`); !slices.Equal(got, []string{"user_execution|client_remove|" + digest}) {
		t.Fatalf("auth_execution values = %v, want the retained origin/binding", got)
	}
	if got := rawRows(t, path, `SELECT follow FROM series_scope_policy WHERE title_id = 1 AND slot_id = 10`); !slices.Equal(got, []string{"enabled"}) {
		t.Fatalf("scope policy = %v, want the retained row", got)
	}
	if got := tableNames(t, path); !strings.Contains(got, "auth_automation_slot") ||
		!strings.Contains(got, "auth_execution") || !strings.Contains(got, "selected_work") ||
		!strings.Contains(got, "download_removal") || !strings.Contains(got, "series_follow_work") {
		t.Fatalf("tables = %q, want the additive table and every predecessor", got)
	}

	rawExec(t, path, `INSERT INTO auth_automation_slot
		(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
		VALUES (1, 1, 10, 1, 'library.series_scope_policy', 5, 1, 'active', NULL, 10, NULL)`)
	if err := rawExecRefused(t, path, `INSERT INTO auth_automation_slot
		(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
		VALUES (1, 1, 10, 1, 'library.series_scope_policy', 6, 1, 'active', NULL, 11, NULL)`); err == nil {
		t.Fatal("a second active automation owner was accepted")
	}
	if err := rawExecRefused(t, path, `INSERT INTO auth_automation_slot
		(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
		VALUES (1, 1, 99, 1, 'library.series_scope_policy', 7, 1, 'revoked', NULL, 12, 13)`); err == nil {
		t.Fatal("a foreign slot automation row was accepted")
	}
	rawExec(t, path, `INSERT INTO auth_automation_slot
		(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
		VALUES (1, 1, 10, 1, 'library.series_scope_policy', 6, 1, 'revoked', NULL, 12, 13)`)
	for name, query := range map[string]string{
		"foreign namespace": `INSERT INTO auth_automation_slot
			(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
			VALUES (1, 1, 10, 1, 'other.namespace', 7, 1, 'paused', NULL, 14, NULL)`,
		"revoked without time": `INSERT INTO auth_automation_slot
			(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
			VALUES (1, 1, 10, 1, 'library.series_scope_policy', 8, 1, 'revoked', NULL, 14, NULL)`,
		"expiry before creation": `INSERT INTO auth_automation_slot
			(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
			VALUES (1, 1, 10, 1, 'library.series_scope_policy', 9, 1, 'paused', 5, 10, NULL)`,
	} {
		if err := rawExecRefused(t, path, query); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	cascade := openStore(t, path, Options{})
	if err := cascade.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tvdb:607', 'series', 'Cascade Show')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (20, 2, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`,
			`INSERT INTO auth_automation_slot
				(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
				VALUES (1, 2, 20, 1, 'library.series_scope_policy', 10, 1, 'revoked', NULL, 12, 13)`,
			`DELETE FROM slot WHERE id = 20`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, cascade)
	if got := rawRows(t, path, `SELECT count(*) FROM auth_automation_slot WHERE title_id = 2`); !slices.Equal(got, []string{"0"}) {
		t.Fatalf("cascade rows = %v, want 0", got)
	}
	if got := rawRows(t, path, `SELECT count(*) FROM pragma_foreign_key_check`); !slices.Equal(got, []string{"0"}) {
		t.Fatalf("foreign_key_check = %v", got)
	}
	if got := rawRows(t, path, `SELECT integrity_check FROM pragma_integrity_check`); !slices.Equal(got, []string{"ok"}) {
		t.Fatalf("integrity_check = %v", got)
	}
	reopened := openStore(t, path, Options{})
	if got := rawRows(t, path, `SELECT count(*) FROM auth_automation_slot`); !slices.Equal(got, []string{"2"}) {
		t.Fatalf("automation rows after reopen = %v, want 2", got)
	}
	closeIt(t, reopened)
}

func rawExecRefused(t *testing.T, path, query string) error {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(query)
	return err
}

// TestIndexerKindsMigration proves the 24->25 tail widens the indexer kind
// and capability representation CHECKs to admit btn while keeping every
// populated row in the indexer configuration chain, its foreign keys and
// its indexes.
func TestIndexerKindsMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 24))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		rows := []string{
			`INSERT INTO indexer_config
				(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (1, 'news', 'News', 'newznab', 'https://peer.test', '/api', 1, 1, 5, 1, 1, 100, 3600, 10, 3600, 10, 10)`,
			`INSERT INTO indexer_capability
				(source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
				VALUES (1, 1, 1, 'torrent', 'newznab', 100, '{}', 10)`,
			`INSERT INTO indexer_status
				(source_id, state, reason, config_revision, capability_revision, last_test_at, revision)
				VALUES (1, 'ok', '', 1, 1, 10, 1)`,
			`INSERT INTO release_artifact (id, kind, created_at) VALUES (1, 'magnet', 10)`,
			`INSERT INTO indexer_search
				(id, source_id, mode, state, accepted_at, revision)
				VALUES (1, 1, 'interactive', 'complete', 10, 1)`,
			`INSERT INTO indexer_campaign
				(id, source_id, kind, state, created_at, updated_at, revision)
				VALUES (1, 1, 'rss', 'idle', 10, 10, 1)`,
			`INSERT INTO indexer_query
				(id, search_id, campaign_id, mode, query, state, physical_used, result_count, revision)
				VALUES (1, 1, 1, 't', 'q', 'complete', 1, 1, 1)`,
			`INSERT INTO indexer_physical_attempt
				(id, query_id, retry_ordinal, state, reserved_at, sent_at, finished_at)
				VALUES (1, 1, 0, 'succeeded', 10, 10, 10)`,
			`INSERT INTO release_cache
				(id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
				VALUES (1, 1, 1, 1, 'k1', 1, 'torrent', 'Release.One', 1, '{}', 10)`,
			`INSERT INTO release_search_result (search_id, release_id, position) VALUES (1, 1, 0)`,
			`INSERT INTO grab_selection (id, search_id, release_id, release_revision, config_revision, expires_at, revision, created_at) VALUES (1, 1, 1, 1, 1, 100, 1, 10)`,
		}
		for _, row := range rows {
			if _, err := tx.ExecContext(ctx, row); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (2, 'early', 'Early', 'btn', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`)
		if err == nil {
			return errors.New("btn kind accepted before the widening migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("24->25: %v", err)
	}
	defer closeIt(t, next)
	kept := map[string]string{
		`SELECT id, kind, name FROM indexer_config ORDER BY id`:                                                                                     "1|newznab|News",
		`SELECT source_id, representation, payload FROM indexer_capability`:                                                                         "1|newznab|{}",
		`SELECT source_id, state FROM indexer_status`:                                                                                               "1|ok",
		`SELECT id, source_id, state FROM indexer_search`:                                                                                           "1|1|complete",
		`SELECT id, source_id, kind FROM indexer_campaign`:                                                                                          "1|1|rss",
		`SELECT id, search_id, campaign_id, state FROM indexer_query`:                                                                               "1|1|1|complete",
		`SELECT id, query_id, state FROM indexer_physical_attempt`:                                                                                  "1|1|succeeded",
		`SELECT id, source_id, search_id, query_id, name FROM release_cache`:                                                                        "1|1|1|1|Release.One",
		`SELECT search_id, release_id, position FROM release_search_result`:                                                                         "1|1|0",
		`SELECT id, search_id, release_id FROM grab_selection`:                                                                                      "1|1|1",
		`SELECT id, kind FROM release_artifact`:                                                                                                     "1|magnet",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'indexer_config' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`:   "indexer_config_enabled",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'indexer_search' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`:   "indexer_search_state",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'indexer_campaign' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`: "indexer_campaign_kind",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'indexer_query' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`:    "indexer_query_search",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'release_cache' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`:    "release_cache_search",
	}
	for query, want := range kept {
		if got := rawRows(t, path, query); !slices.Equal(got, []string{want}) {
			t.Fatalf("%s = %v, want [%s] preserved", query, got, want)
		}
	}
	if got := rawRows(t, path, `PRAGMA foreign_key_check`); len(got) != 0 {
		t.Fatalf("foreign_key_check = %v, want no violations", got)
	}
	if err := next.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (2, 'btnsrc', 'BTN Source', 'btn', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO indexer_capability
			(source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
			VALUES (2, 1, 1, 'torrent', 'btn', 1000, '{}', 10)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (3, 'bogus', 'Bogus', 'bogus', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`)
		if err == nil {
			return errors.New("unknown kind accepted after the widening migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestIndexerKindsBreadthMigration proves the 25->26 tail widens the indexer
// kind and capability representation CHECKs to the full provider inventory
// while keeping every populated row, its foreign keys and its indexes.
func TestIndexerKindsBreadthMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 25))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		rows := []string{
			`INSERT INTO indexer_config
				(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (1, 'news', 'News', 'newznab', 'https://peer.test', '/api', 1, 1, 5, 1, 1, 100, 3600, 10, 3600, 10, 10)`,
			`INSERT INTO indexer_config
				(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (2, 'btnsrc', 'BTN Source', 'btn', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`,
			`INSERT INTO indexer_capability
				(source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
				VALUES (2, 1, 1, 'torrent', 'btn', 1000, '{}', 10)`,
			`INSERT INTO indexer_status
				(source_id, state, reason, config_revision, capability_revision, last_test_at, revision)
				VALUES (1, 'ok', '', 1, 1, 10, 1)`,
			`INSERT INTO release_artifact (id, kind, locator, created_at) VALUES (1, 'magnet', 'https://peer.test/download.php?id=1', 10)`,
			`INSERT INTO indexer_search
				(id, source_id, mode, state, accepted_at, revision)
				VALUES (1, 1, 'interactive', 'complete', 10, 1)`,
			`INSERT INTO indexer_campaign
				(id, source_id, kind, state, created_at, updated_at, revision)
				VALUES (1, 1, 'rss', 'idle', 10, 10, 1)`,
			`INSERT INTO indexer_query
				(id, search_id, campaign_id, mode, query, state, physical_used, result_count, revision)
				VALUES (1, 1, 1, 't', 'q', 'complete', 1, 1, 1)`,
			`INSERT INTO release_cache
				(id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
				VALUES (1, 1, 1, 1, 'k1', 1, 'torrent', 'Release.One', 1, '{}', 10)`,
		}
		for _, row := range rows {
			if _, err := tx.ExecContext(ctx, row); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (3, 'early', 'Early', 'filelist', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`)
		if err == nil {
			return errors.New("filelist kind accepted before the breadth migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("25->26: %v", err)
	}
	defer closeIt(t, next)
	kept := map[string]string{
		`SELECT id, kind, name FROM indexer_config ORDER BY id`:                                                                                   "1|newznab|News\n2|btn|BTN Source",
		`SELECT source_id, representation, payload FROM indexer_capability`:                                                                       "2|btn|{}",
		`SELECT source_id, state FROM indexer_status`:                                                                                             "1|ok",
		`SELECT id, source_id, state FROM indexer_search`:                                                                                         "1|1|complete",
		`SELECT id, source_id, search_id, name FROM release_cache`:                                                                                "1|1|1|Release.One",
		`SELECT id, kind, locator FROM release_artifact ORDER BY id`:                                                                              "1|magnet|https://peer.test/download.php?id=1",
		`SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'indexer_config' AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`: "indexer_config_enabled",
	}
	for query, want := range kept {
		got := strings.Join(rawRows(t, path, query), "\n")
		if got != want {
			t.Fatalf("%s = %q, want %q preserved", query, got, want)
		}
	}
	if got := rawRows(t, path, `PRAGMA foreign_key_check`); len(got) != 0 {
		t.Fatalf("foreign_key_check = %v, want no violations", got)
	}
	inventory := []string{"newznab", "torznab", "btn", "filelist", "hdbit", "ptp", "torrentpotato", "fanzub", "nyaa", "torrentleech", "iptorrents", "rss"}
	if err := next.Write(ctx, func(tx *sql.Tx) error {
		for i, kind := range inventory {
			id := int64(10 + i)
			if _, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
				(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (?, ?, ?, ?, 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`,
				id, kind+"srcx", kind+" Sourcex", kind); err != nil {
				return fmt.Errorf("kind %s refused after breadth migration: %w", kind, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO indexer_capability
				(source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
				VALUES (?, 1, 1, 'torrent', ?, 100, '{}', 10)`, id, kind); err != nil {
				return fmt.Errorf("representation %s refused after breadth migration: %w", kind, err)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (99, 'bogus', 'Bogus', 'bogus', 'https://peer.test', '/api', 1, 0, 5, 1, 0, 100, 3600, 10, 3600, 10, 10)`)
		if err == nil {
			return errors.New("unknown kind accepted after the breadth migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestM07Schema proves migration 00034 applies over a populated version-26
// store across the allocated 27-33 gap: earlier rows survive, the
// catalogue tables and their constraints land, and a plain reopen verifies
// the gapped history. A fresh store reaches the same head directly.
func TestM07Schema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 26))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO indexer_config
			(id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (1, 'news', 'News', 'newznab', 'https://peer.test', '/api', 1, 1, 5, 1, 1, 100, 3600, 10, 3600, 10, 10)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)

	backup := 0
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(&backup)})
	if err != nil {
		t.Fatalf("26->34: %v", err)
	}
	if backup != 1 {
		t.Fatalf("pre-migration backup calls = %d, want 1", backup)
	}
	if err := next.Write(ctx, func(tx *sql.Tx) error {
		var kept string
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM indexer_config WHERE id = 1`).Scan(&kept); err != nil {
			return err
		}
		if kept != "newznab" {
			return fmt.Errorf("populated row lost across 00034: kind = %q", kept)
		}
		for _, table := range []string{"file_catalogue_generation", "file_observation"} {
			var name string
			if err := tx.QueryRowContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&name); err != nil {
				return fmt.Errorf("table %s missing after 00034: %w", table, err)
			}
		}
		// FK: an observation cannot name a generation that does not exist.
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_observation
			(generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
			VALUES (99, 'x.mkv', 'x.mkv', 1, 1, 'media', 'candidate', 1)`); err == nil {
			return errors.New("observation with a dangling generation accepted")
		}
		// CHECK: negative sizes are refused.
		res, err := tx.ExecContext(ctx, `INSERT INTO file_catalogue_generation (root_path, state, created_at) VALUES ('/media', 'staging', 1)`)
		if err != nil {
			return err
		}
		genID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_observation
			(generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
			VALUES (?, 'x.mkv', 'x.mkv', -1, 1, 'media', 'candidate', 1)`, genID); err == nil {
			return errors.New("negative size accepted")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_observation
			(generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
			VALUES (?, 'x.mkv', 'x.mkv', 1, 1, 'media', 'candidate', 1)`, genID); err != nil {
			return err
		}
		// UNIQUE(generation,path): the replay identity is per generation.
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_observation
			(generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
			VALUES (?, 'x.mkv', 'x.mkv', 1, 1, 'media', 'candidate', 1)`, genID); err == nil {
			return errors.New("duplicate generation+path accepted")
		}
		// Sealed generations are immutable: seal, then insert must refuse.
		if _, err := tx.ExecContext(ctx, `UPDATE file_catalogue_generation SET state = 'complete', completed_at = 2 WHERE id = ?`, genID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_observation
			(generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
			VALUES (?, 'y.mkv', 'y.mkv', 1, 1, 'media', 'candidate', 1)`, genID); err == nil || !strings.Contains(err.Error(), "sealed") {
			return fmt.Errorf("insert into sealed generation err = %v, want trigger refusal", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}

	// Plain reopen: the gapped history (26 then 34) verifies as recorded.
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen across the allocated gap: %v", err)
	}
	closeIt(t, reopened)

	// A fresh store applies the full chain including 00034 directly.
	freshPath := filepath.Join(t.TempDir(), "fresh.db")
	fresh, err := Open(ctx, freshPath, Options{})
	if err != nil {
		t.Fatalf("fresh open: %v", err)
	}
	closeIt(t, fresh)
}

// TestM06Schema proves the complete acquisition-breadth objects apply on a
// fresh store, preserve a populated prior row, keep the full delivery key
// (two same-kind consumers), and refuse a stale checkpoint CAS.
func TestM06Schema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"feed_checkpoint", "feed_run", "feed_delivery", "pending_release",
		"client_dispatch_rotation", "acquisition_handling_config", "client_cleanup_intent",
		"client_recovery_attempt", "client_hygiene_policy", "client_hygiene_state",
		"search_schedule_occurrence"}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		for _, name := range want {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("table %s count=%d, want 1", name, n)
			}
		}
		for _, idx := range []string{"feed_run_resume", "feed_delivery_pending", "pending_release_due", "cleanup_reconcile", "recovery_due", "hygiene_state_action", "schedule_occurrence_search"} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name=?`, idx).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("index %s count=%d, want 1", idx, n)
			}
		}
		d64 := strings.Repeat("a", 64)
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_checkpoint (id,revision,provider_key,config_revision,capability_revision,credential_binding_digest,representation_digest,marker_published,state) VALUES (1,1,'news',1,1,?,?, '{}','uninitialized')`, d64, d64); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_run (id,revision,checkpoint_id,expected_checkpoint_revision,representation_digest,query_id,state,page_count,release_count,encoded_bytes) VALUES (1,1,1,1,?,1,'reading',1,0,0)`, d64); err != nil {
			return err
		}
		for _, id := range []int64{1, 2} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO feed_delivery (run_id,release_id,consumer_kind,consumer_namespace,consumer_id,consumer_revision,target_set_id,target_set_revision,target_digest,revision,state) VALUES (1,9,'movie','ns',?,1,1,1,?,1,'pending')`, id, d64); err != nil {
				return err
			}
		}
		// Same-kind sibling key must not collapse: a third with id=1/rev=1 collides.
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_delivery (run_id,release_id,consumer_kind,consumer_namespace,consumer_id,consumer_revision,target_set_id,target_set_revision,target_digest,revision,state) VALUES (1,9,'movie','ns',1,1,1,1,?,1,'pending')`, d64); err == nil {
			t.Fatal("duplicate full delivery key accepted")
		}
		// Stale CAS refuses (0 rows); current CAS promotes exactly once.
		res, err := tx.ExecContext(ctx, `UPDATE feed_checkpoint SET revision=revision+1, state='covered' WHERE id=1 AND revision=99`)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 0 {
			t.Fatalf("stale CAS rows=%d want 0", n)
		}
		res, err = tx.ExecContext(ctx, `UPDATE feed_checkpoint SET revision=revision+1, state='covered', last_run_id=1 WHERE id=1 AND revision=1`)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("current CAS rows=%d want 1", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer closeIt(t, reopened)
	err = reopened.Read(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM feed_delivery`).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			t.Fatalf("preserved deliveries=%d want 2", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportMigration proves the complete series import migration
// applies through the public store (five tables, the wait_for_title flag,
// no FK violations) and survives a reopen unchanged.
func TestSeriesImportMigration(t *testing.T) {
	ctx := t.Context()
	path := newPath(t)
	db := openStore(t, path, Options{})
	for _, table := range []string{"series_import_member", "series_member_target", "series_member_outcome_attestation", "series_skip_member", "series_selection_carry"} {
		var n int
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, table).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("missing series import table %s", table)
		}
	}
	var waitForTitle int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT wait_for_title FROM file_naming_config WHERE id=1`).Scan(&waitForTitle)
	}); err != nil {
		t.Fatal(err)
	}
	if waitForTitle != 0 {
		t.Fatalf("wait_for_title=%d want seeded 0", waitForTitle)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	mustOpenSet(t, path, Options{}, mustSub(t))
}

// TestSeriesImportSchema proves the applied series-import schema carries
// all five keyed extension tables with their exact FKs and named indexes,
// refuses a member row whose parent keys do not exist, and recovers
// old-or-new: a pre-migration store upgrades with its lower rows intact
// and a post-migration reopen is unchanged.
func TestSeriesImportSchema(t *testing.T) {
	ctx := t.Context()
	tables := []string{"series_import_member", "series_member_target", "series_member_outcome_attestation", "series_skip_member", "series_selection_carry"}
	wantIndex := map[string]string{
		"series_import_member":               "series_import_member_operation",
		"series_member_target":               "series_member_target_episode_slot",
		"series_member_outcome_attestation":  "series_member_outcome_attestation_outcome",
		"series_skip_member":                 "series_skip_member_receipt",
		"series_selection_carry":             "series_selection_carry_to_member",
	}
	wantFKs := map[string]string{
		"series_import_member":              "selected_member:selected_work_id->selected_work_id,selected_member:slot_id->slot_id,slot:slot_id->id,slot:title_id->title_id,title:title_id->id",
		"series_member_target":              "episode_required_part:episode_id->episode_id,episode_required_part:required_part_id->id,episode_required_part:title_id->title_id,series_import_member:selected_work_id->selected_work_id,series_import_member:slot_id->slot_id,slot:slot_id->id,slot:title_id->title_id",
		"series_member_outcome_attestation": "download_outcome:outcome_id->id,episode_required_part:episode_id->episode_id,episode_required_part:required_part_id->id,episode_required_part:title_id->title_id,fileplace_publication_receipt:publication_receipt_id->id,series_import_member:selected_work_id->selected_work_id,series_import_member:slot_id->slot_id",
		"series_skip_member":                "download_outcome:outcome_id->id,series_import_member:selected_work_id->selected_work_id,series_import_member:slot_id->slot_id",
		"series_selection_carry":            "download_outcome:from_outcome_id->id,episode_required_part:episode_id->episode_id,episode_required_part:required_part_id->id,episode_required_part:title_id->title_id,series_import_member:to_slot_id->slot_id,series_import_member:to_work_id->selected_work_id",
	}
	assertSchema := func(db *DB) {
		t.Helper()
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			for _, table := range tables {
				var n int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
					return err
				}
				if n != 1 {
					t.Fatalf("missing series import table %s", table)
				}
				var idx string
				if err := tx.QueryRowContext(ctx,
					`SELECT name FROM sqlite_schema WHERE type='index' AND tbl_name=? AND name NOT LIKE 'sqlite_autoindex%' ORDER BY name`, table).Scan(&idx); err != nil {
					return err
				}
				if idx != wantIndex[table] {
					t.Fatalf("table %s named index = %q, want %q", table, idx, wantIndex[table])
				}
				rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT "table", "from", "to" FROM pragma_foreign_key_list('%s')`, table))
				if err != nil {
					return err
				}
				var got []string
				for rows.Next() {
					var ref, from, to string
					if err := rows.Scan(&ref, &from, &to); err != nil {
						_ = rows.Close()
						return err
					}
					got = append(got, ref+":"+from+"->"+to)
				}
				if err := rows.Err(); err != nil {
					return err
				}
				_ = rows.Close()
				slices.Sort(got)
				if joined := strings.Join(got, ","); joined != wantFKs[table] {
					t.Fatalf("table %s FKs = %s, want %s", table, joined, wantFKs[table])
				}
			}
			var fkViolations int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fkViolations); err != nil {
				return err
			}
			if fkViolations != 0 {
				t.Fatalf("foreign_key_check = %d, want 0", fkViolations)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Fresh full apply, then a bogus-parent member insert must refuse.
	db := openStore(t, newPath(t), Options{})
	assertSchema(db)
	err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
			 VALUES (999, 999, 999, 1, 'pending', '', 1, 1, 1)`)
		return err
	})
	if err == nil {
		t.Fatal("member with nonexistent parent keys accepted, want FK refusal")
	}
	closeIt(t, db)

	// Old-or-new recovery: a store stopped before this migration upgrades
	// through the public open with its lower title row intact, and a
	// second reopen keeps the same applied schema.
	path := newPath(t)
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 37))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	upgraded, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("upgrade open: %v", err)
	}
	assertSchema(upgraded)
	var title string
	if err := upgraded.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT name FROM title WHERE id = 1`).Scan(&title)
	}); err != nil {
		t.Fatal(err)
	}
	if title != "Neutral Show" {
		t.Fatalf("lower title after upgrade = %q, want intact", title)
	}
	closeIt(t, upgraded)
	again := openStore(t, path, Options{})
	assertSchema(again)
	closeIt(t, again)
}

func TestHandoffMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	old := mustOpenSet(t, path, Options{}, migrationsThrough(t, 37))
	if err := old.Write(ctx, func(tx *sql.Tx) error {
		rows := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path,
				destination_root, destination_path, created_at, updated_at)
			 VALUES (7, 1, 'import', 'committed', 0, 'media', 'a/b.mkv', 'media', 'c/d.mkv', 1, 1)`,
		}
		for _, row := range rows {
			if _, err := tx.ExecContext(ctx, row); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
			remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			VALUES ('hole', 1, 'torrent_blackhole', 'Hole', 1, 'torrent', 5, 'torrent_blackhole', '1', '1',
			'https', 'blackhole.invalid', 443, NULL, '', 1, '{}', NULL, NULL, 1, 1)`); err == nil {
			return errors.New("torrent_blackhole kind accepted before the handoff migration")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path,
			destination_root, destination_path, created_at, updated_at)
			VALUES (8, 1, 'handoff', 'pending', 0, 'hole', 'x', 'hole', 'y.torrent', 1, 1)`); err == nil {
			return errors.New("handoff work kind accepted before the handoff migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, old)
	next, err := Open(ctx, path, Options{BeforeMigrate: anyBackup(new(int))})
	if err != nil {
		t.Fatalf("38->39: %v", err)
	}
	kept := map[string]string{
		`SELECT id, kind, name FROM client_config ORDER BY id`:                             "cinema|qbittorrent|Cinema",
		`SELECT id, work_kind, destination_path FROM fileplace_file_operation ORDER BY id`: "7|import|c/d.mkv",
	}
	for query, want := range kept {
		if got := strings.Join(rawRows(t, path, query), "\n"); got != want {
			t.Fatalf("%s = %q, want %q preserved", query, got, want)
		}
	}
	if got := rawRows(t, path, `PRAGMA foreign_key_check`); len(got) != 0 {
		t.Fatalf("foreign_key_check = %v, want no violations", got)
	}
	if err := next.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
			remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			VALUES ('hole', 1, 'torrent_blackhole', 'Hole', 1, 'torrent', 5, 'torrent_blackhole', '1', '1',
			'https', 'blackhole.invalid', 443, NULL, '', 1, '{}', NULL, NULL, 1, 1)`); err != nil {
			return fmt.Errorf("torrent_blackhole refused after handoff migration: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path,
			destination_root, destination_path, created_at, updated_at)
			VALUES (8, 1, 'handoff', 'pending', 0, 'hole', 'x', 'hole', 'y.torrent', 1, 1)`); err != nil {
			return fmt.Errorf("handoff work kind refused after handoff migration: %w", err)
		}
		for _, table := range []string{"handoff", "handoff_object", "handoff_receipt"} {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("table %s count=%d, want 1", table, n)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
			remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			VALUES ('bogus', 1, 'bogus', 'Bogus', 1, 'torrent', 5, 'bogus', '1', '1',
			'https', 'bogus.invalid', 443, NULL, '', 1, '{}', NULL, NULL, 1, 1)`); err == nil {
			return errors.New("unknown kind accepted after the handoff migration")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeIt(t, next)
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen after 39: %v", err)
	}
	closeIt(t, reopened)
}

// TestEverydayMigration proves migration 42 lands the everyday preference
// and replay objects on a fresh store, applies over a populated 41 schema
// preserving keyed rows, refuses incomplete or mismatched result arms,
// and survives a reopen unchanged.
func TestEverydayMigration(t *testing.T) {
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, mustSub(t)))
	names := tableNames(t, path)
	for _, table := range []string{"everyday_preference", "everyday_shortcut", "everyday_request"} {
		if !strings.Contains(names, table) {
			t.Fatalf("fresh store missing %s:\n%s", table, names)
		}
	}
	hexA := strings.Repeat("a", 64)
	hexB := strings.Repeat("b", 64)
	rawExec(t, path,
		`INSERT INTO user (id, username, username_key, password_phc, role, disabled, revision, created_at) VALUES (7, 'everyday', 'everyday', 'phc', 'member', 0, 1, 1)`,
		`INSERT INTO everyday_preference (subject_key, subject_kind, user_id, bypass_scope_digest, revision, calendar_zone, updated_at)
			VALUES ('`+hexA+`', 'user', 7, NULL, 1, 'America/New_York', 100)`,
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('`+hexA+`', 'preference_patch', 'preference', 'preference', 'req-1', '`+hexB+`', 'completed',
			'everyday.preference', NULL, 1, '`+hexB+`', 'user_preference', 1, 200,
			'{"state":"configured","revision":"1","calendarZone":"America/New_York"}', 100)`,
	)
	// Incomplete arms and mismatched result bodies refuse.
	for _, bad := range []string{
		// preference arm with a result id.
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('` + hexA + `', 'preference_patch', 'preference', 'preference', 'req-2', '` + hexB + `', 'completed',
			'everyday.preference', 5, 1, '` + hexB + `', 'user_preference', 1, 200,
			'{"state":"configured","revision":"1"}', 100)`,
		// preference arm whose body revision disagrees with result_revision.
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('` + hexA + `', 'preference_patch', 'preference', 'preference', 'req-3', '` + hexB + `', 'completed',
			'everyday.preference', NULL, 2, '` + hexB + `', 'user_preference', 1, 200,
			'{"state":"configured","revision":"1"}', 100)`,
		// absent state is never a stored patch result.
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('` + hexA + `', 'preference_patch', 'preference', 'preference', 'req-4', '` + hexB + `', 'completed',
			'everyday.preference', NULL, 1, '` + hexB + `', 'user_preference', 1, 200,
			'{"state":"absent","revision":"1"}', 100)`,
		// no_content arm carrying a body (NULL body is malformed JSON text here).
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('` + hexA + `', 'filter_delete', 'saved_filter', '3', 'req-5', '` + hexB + `', 'completed',
			'everyday.saved_filter', 3, NULL, '` + hexB + `', 'no_content', 1, 204,
			'{}', 100)`,
		// bypass subject carrying a user id; user subject without one.
		`INSERT INTO everyday_preference (subject_key, subject_kind, user_id, bypass_scope_digest, revision, updated_at)
			VALUES ('` + hexB + `', 'local_bypass', 7, '` + hexB + `', 1, 100)`,
		`INSERT INTO everyday_preference (subject_key, subject_kind, user_id, bypass_scope_digest, revision, updated_at)
			VALUES ('` + strings.Repeat("c", 64) + `', 'user', NULL, NULL, 1, 100)`,
		// duplicate request key.
		`INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
			result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
			VALUES ('` + hexA + `', 'preference_patch', 'preference', 'preference', 'req-1', '` + hexB + `', 'completed',
			'everyday.preference', NULL, 1, '` + hexB + `', 'user_preference', 1, 200,
			'{"state":"configured","revision":"1"}', 100)`,
	} {
		if err := rawExecRefused(t, path, bad); err == nil {
			t.Fatalf("invalid everyday row accepted: %s", bad)
		}
	}
	// Reopen preserves the exact rows.
	closeIt(t, mustOpenSet(t, path, Options{}, mustSub(t)))
	rows := rawRows(t, path, `SELECT subject_key, revision, calendar_zone FROM everyday_preference ORDER BY subject_key`)
	if len(rows) != 1 || !strings.Contains(rows[0], hexA+"|1|America/New_York") {
		t.Fatalf("reopened preference = %v", rows)
	}
	reqs := rawRows(t, path, `SELECT operation, request_id, result_revision FROM everyday_request ORDER BY request_id`)
	if len(reqs) != 1 || reqs[0] != "preference_patch|req-1|1" {
		t.Fatalf("reopened requests = %v", reqs)
	}
}

// (body hash verification happens in the reopen: Open refuses a recorded
// migration body whose hash no longer matches the embedded 00039.)
