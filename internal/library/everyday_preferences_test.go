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
