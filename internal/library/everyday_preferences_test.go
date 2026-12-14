package library

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func everydaySubject(userID int64) auth.PersistentSubject {
	return auth.PersistentSubject{
		Key:  auth.PersistentSubjectKey(strings.Repeat("a", 64)),
		Kind: auth.SubjectUser, UserID: userID,
	}
}

// TestEverydayZonePreference proves subject-isolated zone persistence:
// absent reads stay absent, the first patch creates revision 1, the same
// request id with the same payload replays the original result after a
// later edit, a changed payload conflicts, a stale expected revision
// conflicts, and another subject sees nothing.
func TestEverydayZonePreference(t *testing.T) {
	_, db := testLibrary(t)
	ctx := t.Context()
	subject := everydaySubject(7)
	for _, id := range []int64{7, 8} {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO user (id, username, username_key, password_phc, role, disabled, revision, created_at) VALUES (?, ?, ?, 'phc', 'member', 0, 1, 1)`,
				id, "user"+strings.Repeat("x", int(id)), "user"+strings.Repeat("x", int(id)))
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	other := everydaySubject(8)
	other.Key = auth.PersistentSubjectKey(strings.Repeat("b", 64))

	patch := func(s auth.PersistentSubject, zone string, expected *int64, req string, now int64) (EverydayPreference, bool, error) {
		var out EverydayPreference
		var replayed bool
		err := db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			out, replayed, err = PatchEverydayZone(ctx, tx, s, zone, expected, req, now)
			return err
		})
		return out, replayed, err
	}
	read := func(s auth.PersistentSubject) (EverydayPreference, bool) {
		var out EverydayPreference
		var ok bool
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			out, ok, err = ReadEverydayPreference(ctx, tx, s)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out, ok
	}
	if _, ok := read(subject); ok {
		t.Fatal("absent preference read as configured")
	}
	created, replayed, err := patch(subject, "America/New_York", nil, "req-1", 100)
	if err != nil || replayed || created.Revision != 1 || created.CalendarZone == nil || *created.CalendarZone != "America/New_York" {
		t.Fatalf("create = %+v replayed=%v err=%v", created, replayed, err)
	}
	// Later edit moves the zone to revision 2.
	one := int64(1)
	edited, _, err := patch(subject, "Europe/Berlin", &one, "req-2", 200)
	if err != nil || edited.Revision != 2 || *edited.CalendarZone != "Europe/Berlin" {
		t.Fatalf("edit = %+v err=%v", edited, err)
	}
	// Replay of req-1 returns the original result, current read stays Berlin.
	replay, replayed, err := patch(subject, "America/New_York", nil, "req-1", 300)
	if err != nil || !replayed || replay.Revision != 1 || *replay.CalendarZone != "America/New_York" {
		t.Fatalf("replay = %+v replayed=%v err=%v", replay, replayed, err)
	}
	if cur, ok := read(subject); !ok || cur.Revision != 2 || *cur.CalendarZone != "Europe/Berlin" {
		t.Fatalf("current after replay = %+v ok=%v, want revision 2 Berlin", cur, ok)
	}
	// Same request id, changed payload: conflict, no write.
	if _, _, err := patch(subject, "Asia/Tokyo", nil, "req-1", 400); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("changed-payload replay err = %v, want conflict", err)
	}
	// Stale expected revision: conflict.
	stale := int64(1)
	if _, _, err := patch(subject, "Asia/Tokyo", &stale, "req-3", 500); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("stale revision err = %v, want conflict", err)
	}
	// Absent-expected on a configured row: conflict.
	if _, _, err := patch(subject, "Asia/Tokyo", nil, "req-4", 600); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("absent-expected err = %v, want conflict", err)
	}
	// Bad zone and "Local" refuse before any write.
	for _, zone := range []string{"Local", "", "Mars/Olympus", strings.Repeat("x", 200)} {
		if _, _, err := patch(subject, zone, nil, "req-bad", 700); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("zone %q err = %v, want invalid", zone, err)
		}
	}
	// Subject isolation.
	if _, ok := read(other); ok {
		t.Fatal("other subject read the first subject's preference")
	}
	oc, _, err := patch(other, "Asia/Tokyo", nil, "req-1", 100)
	if err != nil || oc.Revision != 1 || *oc.CalendarZone != "Asia/Tokyo" {
		t.Fatalf("other create = %+v err=%v", oc, err)
	}
	if cur, _ := read(subject); cur.Revision != 2 || *cur.CalendarZone != "Europe/Berlin" {
		t.Fatalf("first subject after other create = %+v", cur)
	}
	// Corrupt stored result refuses without mutation: break the body.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE everyday_request SET result_body = '{"state":"absent","revision":"9"}' WHERE request_id = 'req-1' AND subject_key = ?`, string(subject.Key))
		return err
	}); err != nil {
		// The migration CHECK refuses an absent-state body; either way the
		// replay below must not return a fabricated preference.
		t.Logf("corrupt-result plant refused by CHECK: %v", err)
	} else if _, _, err := patch(subject, "America/New_York", nil, "req-1", 800); err == nil {
		t.Fatal("corrupt stored result replayed successfully")
	}
}

// TestEverydayPreferences proves the general patch: absent reads fabricate
// nothing, the first explicit patch creates revision 1, replay returns the
// original immutable result after a later edit, collision/invalid chords
// refuse with no write, a no-op retains revision, a structural NULL parent
// is configured at its real revision, and subjects stay isolated.
func TestEverydayPreferences(t *testing.T) {
	_, db := testLibrary(t)
	ctx := t.Context()
	subject := everydaySubject(21)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user (id, username, username_key, password_phc, role, disabled, revision, created_at) VALUES (21, 'prefuser21x', 'prefuser21x', 'phc', 'member', 0, 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	other := everydaySubject(21)
	other.Key = auth.PersistentSubjectKey(strings.Repeat("c", 64))
	other.UserID = 21

	patch := func(s auth.PersistentSubject, p EverydayPreferencePatch, expected *int64, req string) (EverydayPreference, bool, error) {
		var out EverydayPreference
		var replayed bool
		err := db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			out, replayed, err = PatchEverydayPreferences(ctx, tx, s, p, expected, req, 100)
			return err
		})
		return out, replayed, err
	}
	read := func(s auth.PersistentSubject) (EverydayPreference, bool) {
		var out EverydayPreference
		var ok bool
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			out, ok, err = ReadEverydayPreference(ctx, tx, s)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out, ok
	}
	lang := "de"
	shortcuts := &EverydayShortcutPatch{SingleKeyEnabled: true, Bindings: []EverydayShortcutBinding{
		{Command: "library", Key: "L", Modifiers: []string{}, Enabled: true},
		{Command: "calendar", Key: "c", Modifiers: []string{"ctrl"}, Enabled: true},
	}}
	if _, ok := read(subject); ok {
		t.Fatal("absent preference read as configured")
	}
	created, replayed, err := patch(subject, EverydayPreferencePatch{DisplayLanguage: &lang, Shortcuts: shortcuts}, nil, "a009-1")
	if err != nil || replayed || created.Revision != 1 || created.Shortcuts == nil || len(created.Shortcuts.Bindings) != 2 {
		t.Fatalf("create = %+v replayed=%v err=%v", created, replayed, err)
	}
	if created.Shortcuts.Bindings[0].Command != "calendar" || created.Shortcuts.Bindings[0].Key != "c" {
		t.Fatalf("normalized bindings = %+v, want calendar first with lowercased key", created.Shortcuts.Bindings)
	}
	// Later edit disables single-key mode at revision 2.
	one := int64(1)
	off := &EverydayShortcutPatch{SingleKeyEnabled: false, Bindings: shortcuts.Bindings}
	edited, _, err := patch(subject, EverydayPreferencePatch{Shortcuts: off}, &one, "a009-2")
	if err != nil || edited.Revision != 2 || edited.Shortcuts.SingleKeyEnabled {
		t.Fatalf("edit = %+v err=%v", edited, err)
	}
	// Replay of the first request returns revision 1; current read stays 2.
	replay, replayed, err := patch(subject, EverydayPreferencePatch{DisplayLanguage: &lang, Shortcuts: shortcuts}, nil, "a009-1")
	if err != nil || !replayed || replay.Revision != 1 || !replay.Shortcuts.SingleKeyEnabled {
		t.Fatalf("replay = %+v replayed=%v err=%v", replay, replayed, err)
	}
	if cur, _ := read(subject); cur.Revision != 2 || cur.Shortcuts.SingleKeyEnabled {
		t.Fatalf("current after replay = %+v, want revision 2 single-key off", cur)
	}
	// Changed payload on the same request id conflicts as replay.
	bad := &EverydayShortcutPatch{SingleKeyEnabled: true}
	if _, _, err := patch(subject, EverydayPreferencePatch{Shortcuts: bad}, nil, "a009-1"); !errors.Is(err, ErrEverydayReplayConflict) {
		t.Fatalf("changed payload err = %v, want replay conflict", err)
	}
	// Collision, reserved chord, unknown command: invalid, no write.
	collide := &EverydayShortcutPatch{SingleKeyEnabled: true, Bindings: []EverydayShortcutBinding{
		{Command: "library", Key: "x", Enabled: true},
		{Command: "search", Key: "X", Enabled: true},
	}}
	reserved := &EverydayShortcutPatch{SingleKeyEnabled: true, Bindings: []EverydayShortcutBinding{
		{Command: "library", Key: "k", Modifiers: []string{"ctrl"}, Enabled: true},
	}}
	unknown := &EverydayShortcutPatch{SingleKeyEnabled: true, Bindings: []EverydayShortcutBinding{
		{Command: "nope", Key: "x", Enabled: true},
	}}
	two := int64(2)
	for i, p := range []EverydayPreferencePatch{{Shortcuts: collide}, {Shortcuts: reserved}, {Shortcuts: unknown}} {
		if _, _, err := patch(subject, p, &two, "a009-bad-"+string(rune('a'+i))); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid patch %d err = %v, want invalid", i, err)
		}
	}
	if cur, _ := read(subject); cur.Revision != 2 {
		t.Fatalf("invalid patches mutated revision to %d, want 2", cur.Revision)
	}
	// No-op patch at current revision retains revision.
	sameOff := &EverydayShortcutPatch{SingleKeyEnabled: false, Bindings: shortcuts.Bindings}
	noop, _, err := patch(subject, EverydayPreferencePatch{Shortcuts: sameOff}, &two, "a009-noop")
	if err != nil || noop.Revision != 2 {
		t.Fatalf("noop = %+v err=%v, want revision 2 retained", noop, err)
	}
	// Absent-expected on a configured row and stale positive both conflict.
	if _, _, err := patch(subject, EverydayPreferencePatch{DisplayLanguage: &lang}, nil, "a009-3"); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("absent-expected err = %v, want conflict", err)
	}
	if _, _, err := patch(subject, EverydayPreferencePatch{DisplayLanguage: &lang}, &one, "a009-4"); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("stale err = %v, want conflict", err)
	}
	// Subject isolation: other subject still absent.
	if _, ok := read(other); ok {
		t.Fatal("other subject read the first subject's preference")
	}
	// Structural NULL parent (as filter/feed first-create plants): configured
	// at its real revision with null overrides and null shortcuts.
	structural := auth.PersistentSubject{
		Key: auth.PersistentSubjectKey(strings.Repeat("d", 64)), Kind: auth.SubjectLocalBypass,
		BypassScopeDigest: strings.Repeat("e", 64),
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO everyday_preference (subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at)
			VALUES (?, 'local_bypass', NULL, ?, 1, NULL, NULL, NULL, NULL, NULL, 50)`, string(structural.Key), structural.BypassScopeDigest)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, ok := read(structural)
	if !ok || got.Revision != 1 || got.Shortcuts != nil || got.DisplayLanguage != nil || got.SingleKeyEnabled != nil {
		t.Fatalf("structural parent = %+v ok=%v, want configured rev1 nulls", got, ok)
	}
	sOne := int64(1)
	patched, _, err := patch(structural, EverydayPreferencePatch{Shortcuts: shortcuts}, &sOne, "a009-struct")
	if err != nil || patched.Revision != 2 || patched.Shortcuts == nil || patched.Shortcuts.Revision != 2 {
		t.Fatalf("structural patch = %+v err=%v, want revision 2 CAS", patched, err)
	}
}
