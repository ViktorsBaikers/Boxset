package collection_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/collection"
	"github.com/ViktorsBaikers/Boxset/internal/lists"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type fakeHTTP struct {
	body   string
	status int
	calls  int
}

func (f *fakeHTTP) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.calls++
	if f.status != 0 {
		return outbound.Response{Status: f.status, Body: "boom"}, nil
	}
	return outbound.Response{Status: 200, Body: f.body}, nil
}

type fakeLists struct {
	needs   []lists.Need
	retired []lists.Retirement
	reviews []lists.ReviewItem
}

func (f *fakeLists) Needs() ([]lists.Need, error) { return f.needs, nil }
func (f *fakeLists) Retirements() ([]lists.Retirement, error) {
	return f.retired, nil
}
func (f *fakeLists) Reviews() ([]lists.ReviewItem, error) { return f.reviews, nil }

type fakeSlots struct {
	m map[string]collection.SlotView
}

func (f *fakeSlots) SlotPolicy(key string) (collection.SlotView, bool, error) {
	v, ok := f.m[key]
	return v, ok, nil
}

func loadFixture(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/collection.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m["collection"]
}

type harness struct {
	svc   *collection.Service
	fake  *fakeHTTP
	lists *fakeLists
	slots *fakeSlots
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{fake: &fakeHTTP{body: loadFixture(t)}, lists: &fakeLists{}, slots: &fakeSlots{m: map[string]collection.SlotView{}}}
	h.svc = &collection.Service{HTTP: h.fake, Lists: h.lists, Slots: h.slots}
	return h
}

func (h *harness) configure(t *testing.T) collection.Rule {
	t.Helper()
	r, err := h.svc.Configure(collection.ConfigureInput{
		CollectionRef: "278", BaseURL: "https://tmdb.example.test:8443",
		Target: "lib-movies", Scope: "whole_collection", OptIn: true,
		Exclusions: []string{"tmdb:99"},
	})
	if err != nil {
		t.Fatalf("configure: %v", err)
	}
	return r
}

func refresh(t *testing.T, h *harness, id int64) collection.Outcome {
	t.Helper()
	out, err := h.svc.Refresh(context.Background(), id)
	if err != nil {
		t.Fatalf("refresh %d: %v", id, err)
	}
	return out
}

func parts(ids ...string) string {
	var b strings.Builder
	b.WriteString(`{"id":278,"parts":[`)
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		if _, err := strconv.Atoi(id); err == nil {
			b.WriteString(`{"id":` + id + `,"canonical_key":"tmdb:` + id + `"}`)
		} else {
			b.WriteString(id)
		}
	}
	b.WriteString(`]}`)
	return b.String()
}

func TestCollectionOptInTarget(t *testing.T) {
	h := newHarness(t)
	base := collection.ConfigureInput{CollectionRef: "278", BaseURL: "https://tmdb.example.test:8443", Target: "lib-movies", Scope: "whole_collection"}
	for name, in := range map[string]collection.ConfigureInput{
		"no optin":   base,
		"no target":  {CollectionRef: "278", BaseURL: base.BaseURL, Scope: "s", OptIn: true},
		"no scope":   {CollectionRef: "278", BaseURL: base.BaseURL, Target: "lib", OptIn: true},
		"no ref":     {BaseURL: base.BaseURL, Target: "lib", Scope: "s", OptIn: true},
		"unsafe url": {CollectionRef: "278", BaseURL: "ftp://x.test", Target: "lib", Scope: "s", OptIn: true},
	} {
		if _, err := h.svc.Configure(in); !errors.Is(err, collection.ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	if needs, _ := h.svc.Needs(); len(needs) != 0 {
		t.Fatalf("absent opt-in created needs: %+v", needs)
	}

	// Overlap: lists already owns tmdb:1 with file links; tmdb:9 is retired scope.
	h.lists.needs = []lists.Need{{CanonicalKey: "tmdb:1", OwnerSourceIDs: []int64{lists.OwnerExternal}, FileLinks: []string{"keep.mkv"}}}
	h.lists.retired = []lists.Retirement{{CanonicalKey: "tmdb:9", Reason: lists.ReasonRetiredOptIn}}
	rule := h.configure(t)
	out := refresh(t, h, rule.ID)
	if out.Status != collection.StatusComplete || out.Created != 1 || out.Shared != 1 || out.RetiredSkipped != 1 || out.Excluded != 1 {
		t.Fatalf("outcome %+v", out)
	}
	needs, err := h.svc.Needs()
	if err != nil || len(needs) != 2 {
		t.Fatalf("needs=%+v err=%v, want 2 (one per canonical)", needs, err)
	}
	byKey := map[string]collection.Need{}
	for _, n := range needs {
		byKey[n.CanonicalKey] = n
	}
	if n := byKey["tmdb:1"]; !n.Shared || n.Owner != "lists:external" || len(n.FileLinks) != 1 || n.FileLinks[0] != "keep.mkv" {
		t.Fatalf("shared need %+v", n)
	}
	if n := byKey["tmdb:2"]; n.Owner != "collection:1" || n.Target != "lib-movies" || n.Scope != "whole_collection" || !n.Monitored || n.ExistingSlot {
		t.Fatalf("owned need %+v", n)
	}
	if _, ok := byKey["tmdb:9"]; ok {
		t.Fatal("retired scope reacquired")
	}
	if _, ok := byKey["tmdb:99"]; ok {
		t.Fatal("excluded member activated")
	}

	// Disabled rule fetches nothing and creates nothing new.
	if _, err := h.svc.SetEnabled(rule.ID, false); err != nil {
		t.Fatal(err)
	}
	calls := h.fake.calls
	h.fake.body = parts("3")
	out = refresh(t, h, rule.ID)
	if out.Status != collection.StatusDisabled || out.Created != 0 || h.fake.calls != calls {
		t.Fatalf("disabled outcome %+v calls %d->%d", out, calls, h.fake.calls)
	}
	if n, _ := h.svc.Needs(); len(n) != 2 {
		t.Fatalf("disabled refresh changed needs: %+v", n)
	}
}

func TestCollectionExistingSlot(t *testing.T) {
	h := newHarness(t)
	h.fake.body = parts("1", "2")
	h.slots.m["tmdb:1"] = collection.SlotView{CanonicalKey: "tmdb:1", SlotKey: "uhd", Monitored: false, Profile: "uhd", Revision: 7}
	h.lists.needs = []lists.Need{{CanonicalKey: "tmdb:1", OwnerSourceIDs: []int64{4}, FileLinks: []string{"movie.mkv"}}}
	rule := h.configure(t)
	out := refresh(t, h, rule.ID)
	if out.Status != collection.StatusComplete {
		t.Fatalf("outcome %+v", out)
	}
	n, ok, err := h.svc.Need("tmdb:1")
	if err != nil || !ok {
		t.Fatalf("need tmdb:1 ok=%v err=%v", ok, err)
	}
	if !n.ExistingSlot || n.Monitored || n.Slot.Profile != "uhd" || n.Slot.Revision != 7 || n.Slot.SlotKey != "uhd" {
		t.Fatalf("existing slot policy not preserved: %+v slot=%+v", n, n.Slot)
	}
	if got := h.slots.m["tmdb:1"]; got.Monitored || got.Profile != "uhd" || got.Revision != 7 {
		t.Fatalf("slot mutated: %+v", got)
	}

	// Member leaves the collection: need and file links retained, nothing disposed.
	h.fake.body = parts("2")
	out = refresh(t, h, rule.ID)
	if out.RemovedRetained != 1 {
		t.Fatalf("outcome %+v, want RemovedRetained=1", out)
	}
	if _, ok, _ := h.svc.Need("tmdb:1"); !ok {
		t.Fatal("need retired by collection absence")
	}

	// Auth failure on next fetch preserves everything.
	h.fake.status = 401
	out = refresh(t, h, rule.ID)
	if out.Status != collection.StatusAuthFailed || out.Created != 0 {
		t.Fatalf("auth outcome %+v", out)
	}
	if n, _ := h.svc.Needs(); len(n) != 2 {
		t.Fatalf("needs after auth failure: %+v", n)
	}
}

func TestCollectionEchoSuppression(t *testing.T) {
	h := newHarness(t)
	h.fake.body = parts("1", "2")
	rule := h.configure(t)
	out := refresh(t, h, rule.ID)
	if out.Created != 2 || out.Generation != 1 || out.Echo {
		t.Fatalf("first outcome %+v", out)
	}
	out = refresh(t, h, rule.ID)
	if !out.Echo || out.Reason != collection.ReasonEchoSuppressed || out.Created != 0 || out.Generation != 1 {
		t.Fatalf("echo outcome %+v", out)
	}
	if needs, _ := h.svc.Needs(); len(needs) != 2 {
		t.Fatalf("echo duplicated needs: %+v", needs)
	}
	// Duplicates within one payload dedupe; a real change activates once.
	h.fake.body = parts("1", "1", "2", "3")
	out = refresh(t, h, rule.ID)
	if out.Echo || out.Created != 1 || out.Generation != 2 {
		t.Fatalf("changed outcome %+v", out)
	}
	if needs, _ := h.svc.Needs(); len(needs) != 3 {
		t.Fatalf("needs %+v, want 3", needs)
	}
	// Restore round-trip keeps generation, needs and echo state.
	recs, err := h.svc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	svc2, err := collection.Restore(h.fake, h.lists, h.slots, nil, recs)
	if err != nil {
		t.Fatal(err)
	}
	out, err = svc2.Refresh(context.Background(), rule.ID)
	if err != nil || !out.Echo || out.Generation != 2 {
		t.Fatalf("restored echo %+v err=%v", out, err)
	}
}
