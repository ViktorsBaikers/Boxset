package lists_test

import (
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/lists"
)

// Absence retires only under explicit opt-in, only sole-owned needs,
// and never exact keeps, accepted work, shared or external needs.
func TestListsRetireOptInOnly(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindTraktLists, true)
	other := h.configure(t, lists.KindMDBList, false)

	h.fake.bodies[lists.KindTraktLists] = body(item("a", "canon:a"), item("b", "canon:b"))
	refresh(t, h, src.ID)

	// Survivors registered against the same source and beyond its scope.
	mustRegister(t, h, lists.Need{CanonicalKey: "canon:keep", OwnerSourceIDs: []int64{src.ID},
		ExactKeep: true, FileLinks: []string{"/media/keep.mkv"}})
	mustRegister(t, h, lists.Need{CanonicalKey: "canon:accepted", OwnerSourceIDs: []int64{src.ID},
		AcceptedWork: true, FileLinks: []string{"/media/accepted.mkv"}})
	mustRegister(t, h, lists.Need{CanonicalKey: "canon:external", OwnerSourceIDs: []int64{lists.OwnerExternal},
		FileLinks: []string{"/media/external.mkv"}})
	mustRegister(t, h, lists.Need{CanonicalKey: "canon:b", FileLinks: []string{"/media/b.mkv"}})

	// Complete fetch without canon:b retires exactly that one need.
	h.fake.bodies[lists.KindTraktLists] = body(item("a", "canon:a"))
	out := refresh(t, h, src.ID)
	if out.Status != lists.StatusComplete || out.RetiredCount != 1 {
		t.Fatalf("retire outcome %+v, want 1 retirement", out)
	}
	rets, _ := h.svc.Retirements()
	if len(rets) != 1 || rets[0].CanonicalKey != "canon:b" {
		t.Fatalf("retirements %+v", rets)
	}
	if len(rets[0].FileLinks) != 1 || rets[0].FileLinks[0] != "/media/b.mkv" {
		t.Fatalf("retirement lost file links: %+v", rets[0])
	}
	for _, key := range []string{"canon:a", "canon:keep", "canon:accepted", "canon:external"} {
		if _, ok, _ := h.svc.Need(key); !ok {
			t.Fatalf("need %s wrongly retired", key)
		}
	}

	// Without opt-in, absence retires nothing.
	h.fake.bodies[lists.KindMDBList] = body(item("x", "canon:x"))
	refresh(t, h, other.ID)
	h.fake.bodies[lists.KindMDBList] = "[]"
	out = refresh(t, h, other.ID)
	if out.RetiredCount != 0 {
		t.Fatalf("non-opt-in retired: %+v", out)
	}
	if _, ok, _ := h.svc.Need("canon:x"); !ok {
		t.Fatal("canon:x retired without opt-in")
	}

	// Present in another source's active generation: survives even
	// under opt-in (the complete configured set governs).
	shared := h.configure(t, lists.KindAniList, true)
	h.fake.bodies[lists.KindAniList] = body(item("s1", "canon:inboth"))
	refresh(t, h, shared.ID)
	h.fake.bodies[lists.KindTraktLists] = body(item("s1x", "canon:inboth"))
	refresh(t, h, src.ID) // canon:inboth now also owned/present via trakt
	h.fake.bodies[lists.KindAniList] = "[]"
	out = refresh(t, h, shared.ID)
	if out.RetiredCount != 0 {
		t.Fatalf("retired despite other source presence: %+v", out)
	}
	if _, ok, _ := h.svc.Need("canon:inboth"); !ok {
		t.Fatal("canon:inboth retired while present in configured set")
	}
}

func mustRegister(t *testing.T, h *harness, n lists.Need) {
	t.Helper()
	if err := h.svc.RegisterNeed(n); err != nil {
		t.Fatal(err)
	}
}

// A changed external identity goes to review without losing file links;
// resolving it keeps the need under the resolved key.
func TestListsIdentityMergeReview(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindTMDBList, false)
	h.fake.bodies[lists.KindTMDBList] = body(item("42", "canon:old"))
	refresh(t, h, src.ID)
	mustRegister(t, h, lists.Need{CanonicalKey: "canon:old", FileLinks: []string{"/media/old.mkv"}})

	h.fake.bodies[lists.KindTMDBList] = body(item("42", "canon:merged"))
	out := refresh(t, h, src.ID)
	if out.ReviewCount != 1 || out.Reason != lists.ReasonReviewWithheld {
		t.Fatalf("merge outcome %+v, want withheld review", out)
	}
	reviews, _ := h.svc.Reviews()
	if len(reviews) != 1 || reviews[0].KnownCanonical != "canon:old" || reviews[0].SeenCanonical != "canon:merged" {
		t.Fatalf("reviews %+v", reviews)
	}
	need, ok, _ := h.svc.Need("canon:old")
	if !ok || len(need.FileLinks) != 1 || need.FileLinks[0] != "/media/old.mkv" {
		t.Fatalf("file links lost on conflict: %+v ok=%v", need, ok)
	}
	if _, ok, _ := h.svc.Need("canon:merged"); ok {
		t.Fatal("conflicting identity activated without review")
	}

	if err := h.svc.ResolveReview("42", "canon:merged"); err != nil {
		t.Fatal(err)
	}
	if reviews, _ := h.svc.Reviews(); len(reviews) != 0 {
		t.Fatalf("reviews remain after resolve: %+v", reviews)
	}
	refresh(t, h, src.ID)
	if _, ok, _ := h.svc.Need("canon:merged"); !ok {
		t.Fatal("resolved identity did not activate on next complete fetch")
	}
}

// Retired scope reappearing in a later snapshot is an echo: truthful in
// the generation, but it reacquires no need.
func TestListsEchoNoReacquire(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindTraktPopular, true)
	h.fake.bodies[lists.KindTraktPopular] = body(item("a", "canon:a"), item("b", "canon:b"))
	refresh(t, h, src.ID)
	h.fake.bodies[lists.KindTraktPopular] = body(item("a", "canon:a"))
	refresh(t, h, src.ID)
	if _, ok, _ := h.svc.Need("canon:b"); ok {
		t.Fatal("canon:b not retired")
	}

	h.fake.bodies[lists.KindTraktPopular] = body(item("a", "canon:a"), item("b", "canon:b"))
	out := refresh(t, h, src.ID)
	if out.EchoCount != 1 {
		t.Fatalf("echo outcome %+v, want 1 suppressed echo", out)
	}
	if _, ok, _ := h.svc.Need("canon:b"); ok {
		t.Fatal("retired scope reacquired by echo")
	}
	gen, _ := h.svc.ActiveGeneration(src.ID)
	if len(gen.Members) != 2 {
		t.Fatalf("echo snapshot untruthful: %+v", gen.Members)
	}
}
