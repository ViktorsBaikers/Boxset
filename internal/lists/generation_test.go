package lists_test

import (
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/lists"
)

// A timeout on page N is not an empty tail: partial and auth-failed
// fetches never activate and never disturb the active generation.
func TestListsPartialNotActivation(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindTMDBPopular, true)

	// Two-page complete snapshot activates as generation 1.
	h.fake.pages = map[string]map[int]string{lists.KindTMDBPopular: {
		1: `{"page":1,"total_pages":2,"total_results":3,"results":[{"id":"a","canonical_key":"canon:a"},{"id":"b","canonical_key":"canon:b"}]}`,
		2: `{"page":2,"total_pages":2,"total_results":3,"results":[{"id":"c","canonical_key":"canon:c"}]}`,
	}}
	out := refresh(t, h, src.ID)
	if out.Status != lists.StatusComplete || out.MemberCount != 3 {
		t.Fatalf("gen1 outcome %+v", out)
	}
	pin1, err := h.svc.Pin(src.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Page 2 fails: partial, no activation, no retirement (opt-in set).
	h.fake.failPages = map[string]int{lists.KindTMDBPopular: 2}
	out = refresh(t, h, src.ID)
	if out.Status != lists.StatusPartial || out.Generation != 0 {
		t.Fatalf("partial outcome %+v", out)
	}
	if pin, _ := h.svc.Pin(src.ID); pin != pin1 {
		t.Fatalf("pin moved on partial: %d != %d", pin, pin1)
	}
	gen, _ := h.svc.ActiveGeneration(src.ID)
	if len(gen.Members) != 3 {
		t.Fatalf("active gen disturbed by partial: %+v", gen)
	}
	if rets, _ := h.svc.Retirements(); len(rets) != 0 {
		t.Fatalf("partial retired: %+v", rets)
	}
	if needs, _ := h.svc.Needs(); len(needs) != 3 {
		t.Fatalf("needs lost on partial: %+v", needs)
	}

	// Auth failure on page 1 classifies as auth_failed, still no activation.
	h.fake.failPages = nil
	h.fake.status = 401
	out = refresh(t, h, src.ID)
	if out.Status != lists.StatusAuthFailed || out.Generation != 0 {
		t.Fatalf("auth outcome %+v", out)
	}
	if pin, _ := h.svc.Pin(src.ID); pin != pin1 {
		t.Fatalf("pin moved on auth failure: %d", pin)
	}

	// A later complete fetch activates generation 2; the pinned reader
	// still reads generation 1 exactly (no mixing).
	h.fake.status = 0
	h.fake.bodies[lists.KindTMDBPopular] = body(item("a", "canon:a"))
	h.fake.pages = nil
	out = refresh(t, h, src.ID)
	if out.Status != lists.StatusComplete || out.Generation != 2 {
		t.Fatalf("gen2 outcome %+v", out)
	}
	old, err := h.svc.Generation(src.ID, pin1)
	if err != nil || len(old.Members) != 3 {
		t.Fatalf("pinned gen1 broken: %v %+v", err, old)
	}
}

// Complete empty is a distinct success that activates; an outage is not.
func TestListsCompleteEmptyDistinct(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindCustomJSON, false)
	h.fake.bodies[lists.KindCustomJSON] = "[]"
	out := refresh(t, h, src.ID)
	if out.Status != lists.StatusCompleteEmpty || out.Generation != 1 || out.MemberCount != 0 {
		t.Fatalf("empty outcome %+v", out)
	}
	gen, err := h.svc.ActiveGeneration(src.ID)
	if err != nil || !gen.CompleteEmpty || len(gen.Members) != 0 {
		t.Fatalf("empty gen %+v %v", gen, err)
	}

	// Transport outage: unavailable, distinct from complete empty, and
	// the empty generation stays active (nothing new activates).
	h.fake.err = errOutage
	out = refresh(t, h, src.ID)
	if out.Status != lists.StatusUnavailable || out.Generation != 0 {
		t.Fatalf("outage outcome %+v", out)
	}
	if pin, _ := h.svc.Pin(src.ID); pin != 1 {
		t.Fatalf("pin moved on outage: %d", pin)
	}
	if out.Status == lists.StatusCompleteEmpty {
		t.Fatal("outage reported as complete empty")
	}
}

// Duplicate canonical membership collapses to one member with full
// provenance; a second source contributing the same canonical key joins
// the one need instead of duplicating ownership.
func TestListsProvenanceNoDuplicate(t *testing.T) {
	h := newHarness(t)
	a := h.configure(t, lists.KindTraktWatchlist, false)
	b := h.configure(t, lists.KindTMDBPopular, false)

	h.fake.bodies[lists.KindTraktWatchlist] = body(
		item("t1", "canon:shared"), item("t2", "canon:shared"), item("t3", "canon:only-a"))
	refresh(t, h, a.ID)
	gen, _ := h.svc.ActiveGeneration(a.ID)
	if len(gen.Members) != 2 {
		t.Fatalf("deduped members %+v, want 2", gen.Members)
	}
	for _, m := range gen.Members {
		if m.CanonicalKey == "canon:shared" && len(m.ExternalIDs) != 2 {
			t.Fatalf("shared provenance %+v, want both external ids", m)
		}
	}

	h.fake.bodies[lists.KindTMDBPopular] = body(item("m1", "canon:shared"))
	refresh(t, h, b.ID)
	need, ok, err := h.svc.Need("canon:shared")
	if err != nil || !ok {
		t.Fatalf("shared need missing: %v %v", ok, err)
	}
	wantOwners := []int64{a.ID, b.ID}
	if len(need.OwnerSourceIDs) != 2 || need.OwnerSourceIDs[0] != wantOwners[0] || need.OwnerSourceIDs[1] != wantOwners[1] {
		t.Fatalf("shared need owners %+v, want %v (one need, no duplicate ownership)", need.OwnerSourceIDs, wantOwners)
	}
	if needs, _ := h.svc.Needs(); len(needs) != 2 {
		t.Fatalf("duplicate needs: %+v", needs)
	}
}
