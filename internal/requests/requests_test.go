package requests

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type authority struct{}

func (authority) CurrentBypass() (auth.BypassConfig, bool) {
	return auth.BypassConfig{Revision: 1, ValidatedConfigDigest: strings.Repeat("0", 64)}, true
}
func (authority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return nil
}

type fixture struct {
	db     *store.DB
	svc    *Service
	admin  auth.Actor
	alice  auth.Actor
	bob    auth.Actor
	viewer auth.Actor
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-requests-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-requests-setup"), "owner", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := auth.ReconcileCurrentConfiguration(t.Context(), tx, auth.BypassConfig{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sessions := setup.Sessions()
	login := func(name, password string) auth.Actor {
		s, _, _, err := sessions.Login(t.Context(), name, password)
		if err != nil {
			t.Fatal(err)
		}
		return auth.ActorOf(s)
	}
	if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "alice", "alice-password-1", auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "bob", "bob-password-11", auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "vera", "vera-password-11", auth.RoleViewer); err != nil {
		t.Fatal(err)
	}
	return fixture{
		db: db, svc: New(db, authority{}),
		admin:  login("owner", "correct horse battery"),
		alice:  login("alice", "alice-password-1"),
		bob:    login("bob", "bob-password-11"),
		viewer: login("vera", "vera-password-11"),
	}
}

func selection() library.RequestSelection {
	return library.RequestSelection{MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix", SlotKey: "default"}
}

func TestHouseholdFirstRequest(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-req-1", Selection: selection(), ScopeText: "movie"}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != StatusRequested || created.Reason != ReasonAwaitingAdmin || created.NeedID == 0 || created.Linked != LinkedCreated {
		t.Fatalf("create = %+v", created)
	}
	// Replay: same RequestId returns the original acceptance.
	replay, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if replay.ID != created.ID || replay.NeedID != created.NeedID {
		t.Fatalf("replay = %+v, want %+v", replay, created)
	}
	// Bob cannot read Alice's private request before joining.
	if _, err := f.svc.Get(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob pre-join get = %v, want ErrRequestNotFound", err)
	}
	// Bob joins from the same public selection: same request, his own need.
	joinIn := CreateInput{RequestID: "bob-req-1", Selection: selection(), ScopeText: "movie"}
	joined, err := f.svc.Join(ctx, f.bob, joinIn)
	if err != nil {
		t.Fatal(err)
	}
	if joined.ID != created.ID || joined.NeedID == created.NeedID || joined.Linked != LinkedJoined {
		t.Fatalf("join = %+v (created %+v)", joined, created)
	}
	// Exactly one delivery intent for the shared request.
	var intents int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM delivery_intent WHERE request_id = ?`, created.ID).Scan(&intents)
	}); err != nil {
		t.Fatal(err)
	}
	if intents != 1 {
		t.Fatalf("delivery intents = %d, want 1", intents)
	}
	// Own reads work for both members; lists are own-only.
	if got, err := f.svc.Get(ctx, f.alice, created.ID); err != nil || got.NeedID != created.NeedID {
		t.Fatalf("alice get = %+v, %v", got, err)
	}
	if got, err := f.svc.Get(ctx, f.bob, created.ID); err != nil || got.NeedID != joined.NeedID {
		t.Fatalf("bob get = %+v, %v", got, err)
	}
	list, err := f.svc.List(ctx, f.bob, 50)
	if err != nil || len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("bob list = %+v, %v", list, err)
	}
	// Join without any candidate fails closed.
	other := CreateInput{RequestID: "bob-req-2", ScopeText: "movie", Selection: library.RequestSelection{
		MetadataID: "tmdb:999", Kind: "movie", Name: "Unknown", SlotKey: "default"}}
	if _, err := f.svc.Join(ctx, f.bob, other); !errors.Is(err, ErrNoCandidate) {
		t.Fatalf("join no candidate = %v, want ErrNoCandidate", err)
	}
	// Admin can read the request (no linked need of their own).
	if got, err := f.svc.Get(ctx, f.admin, created.ID); err != nil || got.ID != created.ID {
		t.Fatalf("admin get = %+v, %v", got, err)
	}
}
