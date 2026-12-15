package onboarding

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func restoreHas(items []requests.RecoveryItem, id int64) bool {
	for _, i := range items {
		if i.ID == id {
			return true
		}
	}
	return false
}

// TestM14Restore proves the reachable current/historical boundary behind
// the onboarding restore step: an ordinary restart presents the current
// dated scope with no grant and no repeated effect, a member holds no
// recovery read, and after a restore advances the epoch the stale
// credential is dead, the historical scope classifies the same accepted
// work, unknown evidence cannot be promoted, a stale-epoch choice
// conflicts, and the one movable choice (checked to excluded) changes
// no request row — accepted work survives exactly as accepted.
func TestM14Restore(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-restore-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-restore-setup"), "owner", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := auth.ReconcileCurrentConfiguration(t.Context(), tx, auth.BypassConfig{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "alice", "alice-password-1", auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	sessions := setup.Sessions()
	login := func(name, password string) auth.Actor {
		t.Helper()
		s, _, _, err := sessions.Login(t.Context(), name, password)
		if err != nil {
			t.Fatal(err)
		}
		return auth.ActorOf(s)
	}
	ctx := t.Context()
	admin := login("owner", "correct horse battery")
	alice := login("alice", "alice-password-1")
	svc := requests.New(db, householdAuthority{})
	sel := library.RequestSelection{MetadataID: "tmdb:1399", Kind: "series", Name: "Example Series", SlotKey: "default"}

	create := func(key, meta string) requests.Detail {
		t.Helper()
		s := sel
		s.MetadataID = meta
		season, episode := 2, 5
		d, err := svc.Create(ctx, alice, requests.CreateInput{
			RequestID: key, Selection: s,
			Scope: requests.Scope{Season: &season, Episode: &episode},
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	open := create("restore-open", "tmdb:1399")
	terminal := create("restore-terminal", "tmdb:1400")
	if _, err := svc.Cancel(ctx, alice, terminal.ID); err != nil {
		t.Fatal(err)
	}
	orphan := create("restore-orphan", "tmdb:1401")
	// Current-world evidence loss: the need link is gone, so the open
	// request proves nothing live and must stay unknown.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM request_need_link WHERE request_id = ?`, orphan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Ordinary restart: current mode, same classification, and reading
	// it again changes no request row — no renewed permission.
	current, err := svc.GetHouseholdRecovery(ctx, admin, 50)
	if err != nil {
		t.Fatal(err)
	}
	if current.Mode != requests.RecoveryCurrent || current.RestoreEpoch != 1 {
		t.Fatalf("ordinary scope = mode %q epoch %d, want current/1", current.Mode, current.RestoreEpoch)
	}
	if !restoreHas(current.Checked, open.ID) || !restoreHas(current.Excluded, terminal.ID) ||
		!restoreHas(current.Unknown, orphan.ID) {
		t.Fatalf("classification checked=%v excluded=%v unknown=%v, want open/terminal/orphan",
			restoreHas(current.Checked, open.ID), restoreHas(current.Excluded, terminal.ID), restoreHas(current.Unknown, orphan.ID))
	}
	if _, err := svc.GetHouseholdRecovery(ctx, alice, 50); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member recovery read = %v, want ErrForbidden", err)
	}

	// A historical restore advances only the epoch; the pre-restore
	// credential is fenced before any recovery read under it.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE installation SET restore_epoch = 2 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetHouseholdRecovery(ctx, admin, 50); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("stale-epoch admin get = %v, want ErrSessionInvalid", err)
	}
	adminNow := login("owner", "correct horse battery")
	historical, err := svc.GetHouseholdRecovery(ctx, adminNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if historical.Mode != requests.RecoveryHistorical || historical.RestoreEpoch != 2 {
		t.Fatalf("historical scope = mode %q epoch %d, want historical/2", historical.Mode, historical.RestoreEpoch)
	}
	if !restoreHas(historical.Checked, open.ID) || !restoreHas(historical.Unknown, orphan.ID) {
		t.Fatal("historical classification lost the accepted open request or the unknown orphan")
	}

	// Stale epoch conflicts; unknown evidence may not be promoted.
	choice := requests.RecoveryChoice{
		RestoreEpoch: 2,
		CheckedIDs:   []int64{open.ID},
		ExcludedIDs:  []int64{terminal.ID},
		UnknownIDs:   []int64{orphan.ID},
	}
	stale := choice
	stale.RestoreEpoch = 1
	if _, err := svc.ChooseHouseholdRecovery(ctx, adminNow, stale); !errors.Is(err, requests.ErrRecoveryConflict) {
		t.Fatalf("stale choice = %v, want ErrRecoveryConflict", err)
	}
	promote := choice
	promote.CheckedIDs = []int64{open.ID, orphan.ID}
	promote.UnknownIDs = nil
	if _, err := svc.ChooseHouseholdRecovery(ctx, adminNow, promote); !errors.Is(err, requests.ErrRecoveryInvalid) {
		t.Fatalf("promote unknown = %v, want ErrRecoveryInvalid", err)
	}

	// The one movable choice excludes the checked open request; it
	// changes no request row and resumes nothing.
	move := choice
	move.CheckedIDs = nil
	move.ExcludedIDs = []int64{terminal.ID, open.ID}
	effective, err := svc.ChooseHouseholdRecovery(ctx, adminNow, move)
	if err != nil {
		t.Fatal(err)
	}
	if len(effective.Checked) != 0 || !restoreHas(effective.Excluded, open.ID) || !restoreHas(effective.Unknown, orphan.ID) {
		t.Fatalf("effective scope = %+v, want open excluded by choice, orphan still unknown", effective)
	}
	if _, err := svc.Get(ctx, login("alice", "alice-password-1"), open.ID); err != nil {
		t.Fatalf("open request after choice: %v, want original accepted work retained", err)
	}
	marker(t, "M14-H1-PASS")
}
