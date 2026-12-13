package library

import (
	"bytes"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	ical "github.com/arran4/golang-ical"
)

func feedTestSetup(t *testing.T) (*Library, auth.PersistentSubject) {
	t.Helper()
	lib, db := testLibrary(t)
	ctx := t.Context()
	subject := everydaySubject(7)
	// The subject's first-parent row is created by the feed writer itself;
	// user 7 must exist for the preference FK in the test store.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO "user" (id, username, username_key, password_phc, role, created_at, revision)
			VALUES (7, 'feedowner', 'feedowner', 'x', 'member', 1, 1)`)
		return err
	}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return lib, subject
}

func feedPreviewFP(t *testing.T, lib *Library, subject auth.PersistentSubject) string {
	t.Helper()
	ctx := t.Context()
	var fp string
	err := lib.db.Read(ctx, func(tx *sql.Tx) error {
		p, err := lib.PreviewCalendarFeed(ctx, tx, "install-test", subject.Key, FeedPreviewInput{
			Scope: FeedScope{Language: "en"}, Options: DefaultFeedOptions("Europe/Berlin"),
			From: "2026-06-01", To: "2026-06-08",
		}, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
		if err != nil {
			return err
		}
		fp = p.ScopeRevision
		if p.Included != 0 || p.Excluded != 0 || p.Unknown != 0 {
			t.Fatalf("empty-store preview counts = %+v", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !isHex64(fp) {
		t.Fatalf("fingerprint = %q, want canonical 64 lowerhex", fp)
	}
	return fp
}

func TestCalendarFeedLifecycle(t *testing.T) {
	lib, subject := feedTestSetup(t)
	ctx := t.Context()
	fp := feedPreviewFP(t, lib, subject)
	// Preview is read-only: no preference parent exists yet.
	err := lib.db.Read(ctx, func(tx *sql.Tx) error {
		if _, ok, err := ReadEverydayPreference(ctx, tx, subject); err != nil || ok {
			t.Fatalf("preview created a preference parent: ok=%v err=%v", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	token := strings.Repeat("a", 64)
	create := func(req string, tok string) (FeedMeta, bool, error) {
		var m FeedMeta
		var replayed bool
		err := lib.db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			m, replayed, err2 = CreateCalendarFeed(ctx, tx, subject, "install-test", FeedCreate{
				RequestID: req, Label: "Mine", Token: tok,
				Query: FeedScope{Language: "en"}, Options: DefaultFeedOptions("Europe/Berlin"),
				ExpectedScopeRevision: fp,
			}, 100)
			return err2
		})
		return m, replayed, err
	}
	created, replayed, err := create("req-create", token)
	if err != nil || replayed || created.Revision != 1 || !created.Configured || created.ScopeRevision != fp {
		t.Fatalf("create = %+v replayed=%v err=%v", created, replayed, err)
	}
	if strings.Contains(created.RelativePath, token) || strings.Contains(created.RelativePath, "token") {
		t.Fatalf("relative path carries credential: %q", created.RelativePath)
	}
	// First-parent structural row: revision 1, NULL overrides.
	err = lib.db.Read(ctx, func(tx *sql.Tx) error {
		p, ok, err := ReadEverydayPreference(ctx, tx, subject)
		if err != nil || !ok || p.Revision != 1 || p.CalendarZone != nil || p.DisplayLanguage != nil {
			t.Fatalf("parent = %+v ok=%v err=%v, want structural revision1 NULLs", p, ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate token under a fresh request conflicts without echo.
	if _, _, err := create("req-dup", token); !errors.Is(err, ErrFeedTokenConflict) {
		t.Fatalf("duplicate token err = %v, want token conflict", err)
	}
	// Stale fingerprint conflicts.
	stale := func() error {
		return lib.db.Write(ctx, func(tx *sql.Tx) error {
			_, _, err := CreateCalendarFeed(ctx, tx, subject, "install-test", FeedCreate{
				RequestID: "req-stale", Label: "X", Token: strings.Repeat("b", 64),
				Query: FeedScope{Language: "en"}, Options: DefaultFeedOptions("Europe/Berlin"),
				ExpectedScopeRevision: strings.Repeat("0", 64),
			}, 100)
			return err
		})
	}
	if err := stale(); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("stale fingerprint err = %v, want conflict", err)
	}

	// Patch the label under the effective fingerprint.
	patchLabel := func(req, label string) (FeedMeta, bool, error) {
		var m FeedMeta
		var replayed bool
		err := lib.db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			m, replayed, err2 = PatchCalendarFeed(ctx, tx, subject, "install-test", FeedPatch{
				ID: created.ID, RequestID: req, ExpectedRevision: 1, ExpectedScopeRevision: fp,
				Label: &label,
			}, 200)
			return err2
		})
		return m, replayed, err
	}
	patched, _, err := patchLabel("req-patch", "Renamed")
	if err != nil || patched.Revision != 2 || patched.Label != "Renamed" {
		t.Fatalf("patch = %+v err=%v", patched, err)
	}
	// Replay of the original create returns the original meta even after edit.
	replay, replayed, err := create("req-create", token)
	if err != nil || !replayed || replay.Revision != 1 || replay.Label != "Mine" {
		t.Fatalf("create replay = %+v replayed=%v err=%v, want original revision1", replay, replayed, err)
	}
	// Revoke under CAS at revision 2; a fresh repeat is a no-effect success.
	revoke := func(req string, rev int64) error {
		return lib.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := RevokeCalendarFeed(ctx, tx, subject, FeedRevoke{ID: created.ID, RequestID: req, ExpectedRevision: rev}, 300)
			return err
		})
	}
	if err := revoke("req-revoke", 2); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := revoke("req-revoke-2", 2); err != nil {
		t.Fatalf("repeat revoke: %v", err)
	}
	// Patching a revoked feed refuses.
	if _, _, err := patchLabel("req-patch-revoked", "Nope"); !errors.Is(err, ErrFeedRevoked) {
		t.Fatalf("patch revoked err = %v, want revoked", err)
	}
	// List shows the revoked feed; token lookup still resolves the row but
	// the caller must refuse revoked feeds.
	err = lib.db.Read(ctx, func(tx *sql.Tx) error {
		feeds, err := ListCalendarFeeds(ctx, tx, subject)
		if err != nil {
			return err
		}
		if len(feeds) != 1 || !feeds[0].Revoked {
			t.Fatalf("list = %+v, want one revoked feed", feeds)
		}
		meta, hash, err := FeedByToken(ctx, tx, token)
		if err != nil || meta.ID != created.ID || !TokenMatches(token, hash) {
			t.Fatalf("token lookup = %+v err=%v", meta, err)
		}
		if TokenMatches(strings.Repeat("c", 64), hash) {
			t.Fatal("wrong token matched")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSerializeCalendarFeedIndependentParser(t *testing.T) {
	meta := FeedMeta{ID: 42, Revision: 3, Label: "X",
		Query:   FeedScope{Language: "en"},
		Options: DefaultFeedOptions("Europe/Berlin")}
	opaque := int64(1750000000)
	longTitle := "Ein sehr langer Titel, mit Komma; und Semikolon \\ und einer ünïcödë Zeile " + strings.Repeat("Wiederholung ", 6)
	events := []EverydayEvent{
		{Kind: "movie", TitleID: 9, TitleName: longTitle, ReleaseType: "cinema",
			Precision: "date", SourceDate: "2026-06-01", StatusFact: "known_true", CommittedAt: opaque},
		{Kind: "movie", TitleID: 10, TitleName: "Instant Film", ReleaseType: "digital",
			Precision: "instant", UTCSeconds: &opaque, StatusFact: "known_false", CommittedAt: opaque},
		{Kind: "movie", TitleID: 11, TitleName: "Unknown Film", ReleaseType: "physical",
			Precision: "unknown", CommittedAt: opaque},
	}
	body, err := SerializeCalendarFeed(meta, events)
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	if !bytes.Contains(body, []byte("\r\n")) || bytes.Contains(bytes.ReplaceAll(body, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatal("feed is not CRLF-only")
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(body), "\r\n"), "\r\n") {
		if len(line) > FeedLineMaxOctets {
			t.Fatalf("unfolded line of %d octets: %q", len(line), line)
		}
	}
	cal, err := ical.ParseCalendar(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("independent parser: %v", err)
	}
	evs := cal.Events()
	if len(evs) != 2 {
		t.Fatalf("parsed events = %d, want 2 (unknown omitted)", len(evs))
	}
	uids := map[string]bool{}
	for _, ev := range evs {
		uid := ev.GetProperty(ical.ComponentPropertyUniqueId)
		if uid == nil || uid.Value == "" {
			t.Fatal("event without UID")
		}
		uids[uid.Value] = true
		if ev.GetProperty(ical.ComponentPropertyDtstamp) == nil {
			t.Fatal("event without DTSTAMP")
		}
	}
	if len(uids) != 2 {
		t.Fatalf("uids not distinct: %v", uids)
	}
	// UID/bytes are stable across a label-only meta change (display options
	// and labels never enter serialization identity).
	meta2 := meta
	meta2.Label = "Other"
	meta2.Revision = 9
	body2, err := SerializeCalendarFeed(meta2, events)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, body2) {
		t.Fatal("serialized bytes changed with label/revision")
	}
	// A dated event without a committed stamp refuses instead of inventing one.
	events[0].CommittedAt = 0
	if _, err := SerializeCalendarFeed(meta, events); !errors.Is(err, ErrFeedStampUnavailable) {
		t.Fatalf("unstamped serialize err = %v, want stamp unavailable", err)
	}
}
