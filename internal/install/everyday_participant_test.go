package install

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	everydaySubjectKey  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	everydayTokenHash   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	everydayScopeRev    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	everydayPayloadDig  = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	everydayResultDig   = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	everydayFeedLabel   = "Mine"
	everydayFeedRequest = `{"id":"7","revision":"1"}`
)

// insertEverydayTag adds the catalogue tag the feed child references.
func insertEverydayTag(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO tag (id, name, created_at) VALUES (3, 'noir', 1)`); err != nil {
		t.Fatal(err)
	}
}

// insertEverydayRows writes one preference, shortcut, feed (with tag and
// release-type children) and one accepted replay request into the database
// at path. The caller owns a user with id 1 and a tag with id 3.
func insertEverydayRows(t *testing.T, path, label, tokenHash string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	stmts := []string{
		`INSERT INTO everyday_preference
			(subject_key, subject_kind, user_id, bypass_scope_digest, revision,
			 display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at)
			VALUES ('` + everydaySubjectKey + `', 'user', 1, NULL, 2, 'en', 'Europe/London', 1, 1, 'week', 10)`,
		`INSERT INTO everyday_shortcut (subject_key, command, ordinal, key, modifier_mask, enabled)
			VALUES ('` + everydaySubjectKey + `', 'today', 0, 't', 0, 1)`,
		`INSERT INTO calendar_feed
			(id, subject_key, revision, label, token_sha256, library_id, slot_id, language,
			 scope_revision, revoked, include_unmonitored, all_day, season_premieres_only,
			 include_specials, past_days, future_days, zone, kind, created_at, updated_at)
			VALUES (7, '` + everydaySubjectKey + `', 1, '` + label + `', '` + tokenHash + `', NULL, NULL, 'en',
			 '` + everydayScopeRev + `', 0, 0, 0, 0, 1, 30, 366, 'Europe/London', 'all', 10, 10)`,
		`INSERT INTO calendar_feed_tag (feed_id, tag_id, ordinal) VALUES (7, 3, 0)`,
		`INSERT INTO calendar_feed_release_type (feed_id, release_type) VALUES (7, 'cinema'), (7, 'digital')`,
		`INSERT INTO everyday_request
			(subject_key, operation, resource_kind, resource_key, request_id, payload_digest,
			 state, result_namespace, result_id, result_revision, result_digest, result_kind,
			 result_schema, result_status, result_body, created_at)
			VALUES ('` + everydaySubjectKey + `', 'feed_create', 'calendar_feed', '7', 'req-1',
			 '` + everydayPayloadDig + `', 'accepted', 'everyday.calendar_feed', 7, 1,
			 '` + everydayResultDig + `', 'feed_meta', 1, 201, '` + everydayFeedRequest + `', 10)`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("insert everyday row: %v\n%s", err, stmt)
		}
	}
}

// assertEverydayRows proves the restored everyday set is byte-identical in
// identity: preference, shortcut, feed (token hash included), children and
// the replay request with its payload digest and result body.
func assertEverydayRows(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := t.Context()
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var zone, header string
		var weekday, single int64
		if err := tx.QueryRowContext(ctx, `SELECT calendar_zone, week_header_key, first_weekday,
			single_key_enabled FROM everyday_preference WHERE subject_key = ?`, everydaySubjectKey).
			Scan(&zone, &header, &weekday, &single); err != nil {
			return err
		}
		if zone != "Europe/London" || header != "week" || weekday != 1 || single != 1 {
			t.Fatalf("preference = %q %q %d %d", zone, header, weekday, single)
		}
		var key string
		var ordinal int64
		if err := tx.QueryRowContext(ctx, `SELECT key, ordinal FROM everyday_shortcut
			WHERE subject_key = ? AND command = 'today'`, everydaySubjectKey).Scan(&key, &ordinal); err != nil {
			return err
		}
		if key != "t" || ordinal != 0 {
			t.Fatalf("shortcut = %q %d", key, ordinal)
		}
		var label, token, scope string
		var past, future int64
		if err := tx.QueryRowContext(ctx, `SELECT label, token_sha256, scope_revision, past_days, future_days
			FROM calendar_feed WHERE id = 7`).Scan(&label, &token, &scope, &past, &future); err != nil {
			return err
		}
		if label != everydayFeedLabel || token != everydayTokenHash || scope != everydayScopeRev ||
			past != 30 || future != 366 {
			t.Fatalf("feed = %q %q %q %d %d", label, token, scope, past, future)
		}
		var tags, types int
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM calendar_feed_tag WHERE feed_id = 7 AND tag_id = 3 AND ordinal = 0),
			(SELECT COUNT(*) FROM calendar_feed_release_type WHERE feed_id = 7)`).Scan(&tags, &types); err != nil {
			return err
		}
		if tags != 1 || types != 2 {
			t.Fatalf("feed children = tags %d release-types %d, want 1/2", tags, types)
		}
		var payload, body string
		var status int64
		if err := tx.QueryRowContext(ctx, `SELECT payload_digest, result_body, result_status
			FROM everyday_request WHERE subject_key = ? AND operation = 'feed_create' AND request_id = 'req-1'`,
			everydaySubjectKey).Scan(&payload, &body, &status); err != nil {
			return err
		}
		if payload != everydayPayloadDig || body != everydayFeedRequest || status != 201 {
			t.Fatalf("replay request = %q %q %d", payload, body, status)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func everydayOptions(rec *recorder, seam restoreFS) RestoreOptions {
	opts := rec.options()
	opts.Everyday = EverydayRecoveryParticipant{}
	opts.fs = seam
	return opts
}

// TestEverydayParticipantRoundTrip captures the everyday set from one real
// store, wipes it from the destination, reconciles it back (twice: the
// second pass must be a no-op), and refuses a tampered manifest.
func TestEverydayParticipantRoundTrip(t *testing.T) {
	ctx := t.Context()
	srcLayout := installFixture(t)
	insertEverydayTag(t, srcLayout.DB())
	insertEverydayRows(t, srcLayout.DB(), everydayFeedLabel, everydayTokenHash)

	src, err := sql.Open("sqlite", srcLayout.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	participant := EverydayRecoveryParticipant{}
	rec := Recovery{Epoch: 3}
	manifest, err := participant.Capture(ctx, src, rec)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Preferences != 1 || manifest.Shortcuts != 1 || manifest.Feeds != 1 ||
		manifest.FeedTags != 1 || manifest.FeedReleaseTypes != 2 || manifest.Requests != 1 {
		t.Fatalf("manifest counts = %+v", manifest)
	}
	if err := participant.Verify(ctx, src, rec, manifest); err != nil {
		t.Fatalf("verify good manifest: %v", err)
	}
	tampered := manifest
	tampered.SHA256 = strings.Repeat("f", 64)
	if err := participant.Verify(ctx, src, rec, tampered); !errors.Is(err, ErrEverydayCaptureInvalid) {
		t.Fatalf("verify tampered manifest = %v, want ErrEverydayCaptureInvalid", err)
	}

	destPath := filepath.Join(t.TempDir(), "dest.db")
	dest, err := store.Open(ctx, destPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dest.Close() })
	addUser(t, dest, "admin-a", "admin")
	if err := dest.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tag (id, name, created_at) VALUES (3, 'noir', 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	progress := EverydayProgress{ManifestSHA256: manifest.SHA256, Epoch: manifest.Epoch}
	for pass := range 2 {
		next, done, err := participant.Reconcile(ctx, src, dest, rec, manifest, progress)
		if err != nil {
			t.Fatalf("reconcile pass %d: %v", pass, err)
		}
		if !done {
			t.Fatalf("reconcile pass %d not done", pass)
		}
		progress = next
		assertEverydayRows(t, dest)
		if pass == 0 {
			// Wipe every everyday row; the next reconcile must restore the
			// captured set from the pinned source alone.
			if err := dest.Write(ctx, func(tx *sql.Tx) error {
				for _, stmt := range []string{
					`DELETE FROM everyday_request`,
					`DELETE FROM calendar_feed_tag`,
					`DELETE FROM calendar_feed_release_type`,
					`DELETE FROM calendar_feed`,
					`DELETE FROM everyday_shortcut`,
					`DELETE FROM everyday_preference`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestRestoreEveryday proves a loaded restore merges the pinned current
// everyday set (preferences, feeds, children, replay requests) into the
// older snapshot, which held none of it.
func TestRestoreEveryday(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	insertEverydayTag(t, l.DB())
	snapshot := snapshotOf(t, l)
	insertEverydayRows(t, l.DB(), everydayFeedLabel, everydayTokenHash)

	if _, err := Restore(ctx, l, snapshot, everydayOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	assertEverydayRows(t, restored)
}

// TestRestoreEverydayNeedsParticipant proves everyday rows in the pinned
// current copy without a composed participant refuse the restore before
// replacement.
func TestRestoreEverydayNeedsParticipant(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	insertEverydayTag(t, l.DB())
	snapshot := snapshotOf(t, l)
	insertEverydayRows(t, l.DB(), everydayFeedLabel, everydayTokenHash)

	if _, err := Restore(ctx, l, snapshot, (&recorder{}).options()); !errors.Is(err, ErrEverydayCaptureMissing) {
		t.Fatalf("restore without participant = %v, want ErrEverydayCaptureMissing", err)
	}
	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var feeds int
	if err := raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed`).Scan(&feeds); err != nil {
		t.Fatal(err)
	}
	if feeds != 1 {
		t.Fatalf("a refused restore changed the current feeds to %d", feeds)
	}
}

// TestRestoreEverydayRefusesIdentityConflict proves a snapshot feed under
// the same id with different evidence is refused as its own conflict, never
// overwritten, and the journal stays as the fence.
func TestRestoreEverydayRefusesIdentityConflict(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	insertEverydayTag(t, l.DB())
	snapshot := snapshotOf(t, l)
	insertEverydayRows(t, snapshot, "Snapshot label", strings.Repeat("9", 64))
	insertEverydayRows(t, l.DB(), everydayFeedLabel, everydayTokenHash)

	if _, err := Restore(ctx, l, snapshot, everydayOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrEverydayIdentityConflict) {
		t.Fatalf("conflicting feed = %v, want ErrEverydayIdentityConflict", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("a refused conflict removed its journal: %v", err)
	}
}

// TestRecoveryEverydayResume kills the restore after the replacement and
// before reconciliation, then resumes from the journaled everyday manifest.
func TestRecoveryEverydayResume(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	insertEverydayTag(t, l.DB())
	snapshot := snapshotOf(t, l)
	insertEverydayRows(t, l.DB(), everydayFeedLabel, everydayTokenHash)

	crash := errors.New("killed after replacement")
	seam := osRestoreFS
	seam.afterReplacement = func() error { return crash }
	if _, err := Restore(ctx, l, snapshot, everydayOptions(&recorder{}, seam)); !errors.Is(err, crash) {
		t.Fatalf("restore = %v, want the injected kill", err)
	}
	if _, err := Resume(ctx, l, everydayOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	restored, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	assertEverydayRows(t, restored)
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal after resume = %v", err)
	}
}
