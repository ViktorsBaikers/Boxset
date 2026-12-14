package onboarding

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
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type householdAuthority struct{}

func (householdAuthority) CurrentBypass() (auth.BypassConfig, bool) {
	return auth.BypassConfig{Revision: 1, ValidatedConfigDigest: strings.Repeat("0", 64)}, true
}

func (householdAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return nil
}

// TestM14Household proves the reachable first-household-need chain
// behind the onboarding step: a member creates an exact private
// demand (season/episode/edition/audio/subtitle preserved), another
// member's mismatched join is refused as a conflict while an exact
// join attaches their own separate need to the same open request,
// whole-season and whole-title demands stay distinct from exact
// episode demand, and a waiting demand grants no acquisition
// authority — approval fails closed while no limit policy exists
// and succeeds only once an explicit policy is configured, while a
// denial shows the member the private reason. Foreign members and
// viewers learn only not-found/refusal: no private status, reason
// or count oracle leaks before joining.
func TestM14Household(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-household-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-household-setup"), "owner", "correct horse battery"); err != nil {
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
		t.Helper()
		s, _, _, err := sessions.Login(t.Context(), name, password)
		if err != nil {
			t.Fatal(err)
		}
		return auth.ActorOf(s)
	}
	for _, u := range []struct {
		name, password, role string
	}{
		{"alice", "alice-password-1", auth.RoleMember},
		{"bob", "bob-password-11", auth.RoleMember},
		{"vera", "vera-password-11", auth.RoleViewer},
	} {
		if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), u.name, u.password, u.role); err != nil {
			t.Fatal(err)
		}
	}
	svc := requests.New(db, householdAuthority{})
	ctx := t.Context()
	admin := login("owner", "correct horse battery")
	alice := login("alice", "alice-password-1")
	bob := login("bob", "bob-password-11")
	viewer := login("vera", "vera-password-11")

	series := library.RequestSelection{MetadataID: "tmdb:1399", Kind: "series", Name: "Example Series", SlotKey: "default"}
	season, episode := 2, 5
	exact := requests.Scope{Season: &season, Episode: &episode, Edition: "directors-cut", AudioLanguage: "en", SubtitleLanguage: "de"}

	// Bob's list is empty before anything exists for him: no count
	// oracle for other people's needs.
	if mine, err := svc.List(ctx, bob, 50); err != nil || len(mine) != 0 {
		t.Fatalf("bob pre-join list = %v, %v, want empty", mine, err)
	}

	createdIn := requests.CreateInput{RequestID: "alice-household-1", Selection: series, Scope: exact}
	created, err := svc.Create(ctx, alice, createdIn)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != requests.StatusRequested || created.Reason != requests.ReasonAwaitingAdmin ||
		created.Linked != requests.LinkedCreated || created.NeedID == 0 {
		t.Fatalf("created = %+v, want waiting private demand linked as creator", created)
	}
	got := created.Scope
	if got.Season == nil || *got.Season != 2 || got.Episode == nil || *got.Episode != 5 ||
		got.Edition != "directors-cut" || got.AudioLanguage != "en" || got.SubtitleLanguage != "de" {
		t.Fatalf("created scope = %+v, want exact season/episode/edition/languages", got)
	}
	if created.Standing.Demand != requests.DemandExactEpisode ||
		created.Standing.Wait != requests.WaitAwaitingApproval || created.Standing.MemberAction {
		t.Fatalf("standing = %+v, want exact episode awaiting approval, no member action", created.Standing)
	}

	// Replay converges on the same acceptance; a changed payload
	// under the same client key conflicts instead of minting.
	replay, err := svc.Create(ctx, alice, createdIn)
	if err != nil || replay.ID != created.ID || replay.NeedID != created.NeedID {
		t.Fatalf("replay = %+v, %v, want %+v", replay, err, created)
	}
	changed := requests.CreateInput{RequestID: "alice-household-1", Selection: series, Scope: exact}
	changed.Scope.Edition = "theatrical"
	if _, err := svc.Create(ctx, alice, changed); !errors.Is(err, requests.ErrRequestConflict) {
		t.Fatalf("changed payload = %v, want ErrRequestConflict", err)
	}

	// Foreign reads learn only not-found: Bob before joining and
	// the Viewer role both get the same refusal, never status or
	// reason, and a viewer cannot create demand at all.
	if _, err := svc.Get(ctx, bob, created.ID); !errors.Is(err, requests.ErrRequestNotFound) {
		t.Fatalf("bob pre-join get = %v, want ErrRequestNotFound", err)
	}
	if _, err := svc.Get(ctx, viewer, created.ID); err == nil {
		t.Fatal("viewer get succeeded, want refusal")
	}
	if _, err := svc.Create(ctx, viewer, requests.CreateInput{
		RequestID: "viewer-household-1", Selection: series, Scope: exact,
	}); err == nil || errors.Is(err, requests.ErrScopeInvalid) {
		t.Fatalf("viewer create = %v, want rights refusal", err)
	}

	// Incompatible join (different episode) conflicts and mints
	// nothing; the exact join attaches Bob's own separate need to
	// the same open request.
	other := exact
	otherEpisode := 6
	other.Episode = &otherEpisode
	if _, err := svc.Join(ctx, bob, requests.CreateInput{
		RequestID: "bob-household-bad", Selection: series, Scope: other,
	}); !errors.Is(err, requests.ErrScopeConflict) {
		t.Fatalf("bob mismatched join = %v, want ErrScopeConflict", err)
	}
	joined, err := svc.Join(ctx, bob, requests.CreateInput{
		RequestID: "bob-household-1", Selection: series, Scope: exact,
	})
	if err != nil {
		t.Fatal(err)
	}
	if joined.ID != created.ID || joined.NeedID == created.NeedID || joined.Linked != requests.LinkedJoined ||
		joined.Scope.Edition != "directors-cut" {
		t.Fatalf("join = %+v (created %+v), want same request, own need", joined, created)
	}

	// Waiting grants no acquisition authority: approval fails
	// closed while no limit policy exists (unknown is not
	// unlimited), and the request stays waiting.
	if _, err := svc.DecideRequest(ctx, admin, requests.DecideInput{
		ID: created.ID, ExpectedRevision: created.Revision, Decision: requests.DecisionApproved,
		ClientRequestID: "admin-approve-early",
	}); !errors.Is(err, requests.ErrLimitPolicyMissing) {
		t.Fatalf("approve without policy = %v, want ErrLimitPolicyMissing", err)
	}
	if still, err := svc.Get(ctx, alice, created.ID); err != nil || still.Status != requests.StatusRequested {
		t.Fatalf("after refused approval = %+v, %v, want still requested", still, err)
	}
	// Explicitly disabled policy: manual approval is the only path
	// and is allowed, uncounted.
	if _, err := svc.ConfigurePolicy(ctx, admin, requests.ConfigurePolicyInput{
		ExpectedRevision: 0, Enabled: false, MaxAdmissions: 0, WindowSeconds: 3600,
	}); err != nil {
		t.Fatalf("configure disabled policy: %v", err)
	}
	approved, err := svc.DecideRequest(ctx, admin, requests.DecideInput{
		ID: created.ID, ExpectedRevision: created.Revision, Decision: requests.DecisionApproved,
		ClientRequestID: "admin-approve-1",
	})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if approved.Status != requests.StatusApproved || approved.Decision != requests.DecisionApproved {
		t.Fatalf("approved = %+v, want approved decision", approved)
	}
	// Both linked members now read the same approved status and
	// the exact scope; each keeps their own need id.
	for _, member := range []auth.Actor{alice, bob} {
		read, err := svc.Get(ctx, member, created.ID)
		if err != nil || read.Status != requests.StatusApproved || read.Scope.Episode == nil || *read.Scope.Episode != 5 {
			t.Fatalf("member read = %+v, %v, want approved exact episode", read, err)
		}
	}

	seasonNum := 3
	seasonOnly := requests.Scope{Season: &seasonNum}
	seasonDemand, err := svc.Create(ctx, bob, requests.CreateInput{
		RequestID: "bob-season-1",
		Selection: library.RequestSelection{MetadataID: "tmdb:1400", Kind: "series", Name: "Another Series", SlotKey: "default"},
		Scope:     seasonOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if seasonDemand.Standing.Demand != requests.DemandSelectedSeason || seasonDemand.Scope.Episode != nil {
		t.Fatalf("season demand = %+v, want selected season with no episode claimed", seasonDemand)
	}
	var pinnedSeason, spent int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`SELECT pinned_season, spent_calls FROM request_expansion_cursor WHERE request_id = ?`, seasonDemand.ID).
			Scan(&pinnedSeason, &spent)
	}); err != nil {
		t.Fatal(err)
	}
	if pinnedSeason != 3 || spent != 0 {
		t.Fatalf("expansion cursor = season %d spent %d, want pinned 3 spent 0 (future not claimed)", pinnedSeason, spent)
	}

	movie, err := svc.Create(ctx, alice, requests.CreateInput{
		RequestID: "alice-movie-1",
		Selection: library.RequestSelection{MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix", SlotKey: "default"},
		ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	if movie.Standing.Demand != requests.DemandTitle || movie.ID == created.ID {
		t.Fatalf("movie demand = %+v, want whole-title distinct request", movie)
	}

	// Denial records a mandatory private reason the member reads;
	// a denial without one is refused.
	if _, err := svc.DecideRequest(ctx, admin, requests.DecideInput{
		ID: movie.ID, ExpectedRevision: movie.Revision, Decision: requests.DecisionDenied,
		ClientRequestID: "admin-deny-noreason",
	}); !errors.Is(err, requests.ErrDecisionInvalid) {
		t.Fatalf("deny without reason = %v, want ErrDecisionInvalid", err)
	}
	denied, err := svc.DecideRequest(ctx, admin, requests.DecideInput{
		ID: movie.ID, ExpectedRevision: movie.Revision, Decision: requests.DecisionDenied,
		Note: "Not this month", ClientRequestID: "admin-deny-1",
	})
	if err != nil {
		t.Fatalf("deny: %v", err)
	}
	if denied.Decision != requests.DecisionDenied || denied.DecisionNote != "Not this month" {
		t.Fatalf("denied = %+v, want denied with private reason", denied)
	}
	readDenied, err := svc.Get(ctx, alice, movie.ID)
	if err != nil || readDenied.Decision != requests.DecisionDenied || readDenied.DecisionNote != "Not this month" {
		t.Fatalf("denied read = %+v, %v, want denied with private reason", readDenied, err)
	}
	// Bob never joined the movie request, so its reason stays
	// private from him.
	if _, err := svc.Get(ctx, bob, movie.ID); !errors.Is(err, requests.ErrRequestNotFound) {
		t.Fatalf("bob denied-movie get = %v, want ErrRequestNotFound", err)
	}

	// Each member's list holds only their own requests, with
	// their own need ids: Alice created exact+movie, Bob joined
	// exact and created the season demand.
	aliceList, err := svc.List(ctx, alice, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliceList) != 2 {
		t.Fatalf("alice list = %d requests, want her 2", len(aliceList))
	}
	bobList, err := svc.List(ctx, bob, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobList) != 2 {
		t.Fatalf("bob list = %d requests, want his 2", len(bobList))
	}
	for _, d := range bobList {
		if d.ID == movie.ID {
			t.Fatal("bob list leaks alice's private movie request")
		}
	}
}
