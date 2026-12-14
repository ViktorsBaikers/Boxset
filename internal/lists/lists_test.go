package lists_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/lists"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

var testNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// fakeHTTP is a recorded-fixture double: no live source is ever called.
// bodies is keyed by kind (the fake host is "<kind>.example.test");
// pages overrides one page body, failPages fails one page with a 500.
type fakeHTTP struct {
	bodies    map[string]string
	pages     map[string]map[int]string
	failPages map[string]int
	status    int
	err       error
	calls     int
}

func (f *fakeHTTP) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.calls++
	kind := strings.Split(op.URL.Host, ".")[0]
	page, _ := strconv.Atoi(op.URL.Query().Get("page"))
	if page == 0 {
		page = 1
	}
	if f.failPages != nil && f.failPages[kind] == page {
		return outbound.Response{Status: 500, Body: "boom"}, nil
	}
	if f.err != nil {
		return outbound.Response{}, f.err
	}
	if f.status != 0 {
		return outbound.Response{Status: f.status, Body: "no"}, nil
	}
	if byPage, ok := f.pages[kind]; ok {
		if body, ok := byPage[page]; ok {
			return outbound.Response{Status: 200, Body: body}, nil
		}
	}
	body, ok := f.bodies[kind]
	if !ok {
		return outbound.Response{Status: 404, Body: "no fixture"}, nil
	}
	return outbound.Response{Status: 200, Body: body}, nil
}

func loadFixtures(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/lists.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]string
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

type harness struct {
	svc  *lists.Service
	fake *fakeHTTP
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{fake: &fakeHTTP{bodies: loadFixtures(t)}, now: testNow}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	h.svc = &lists.Service{HTTP: h.fake, Sealer: lists.NewAESSealer(key), Now: func() time.Time { return h.now }}
	return h
}

func (h *harness) configure(t *testing.T, kind string, optIn bool) lists.Source {
	t.Helper()
	src, err := h.svc.Configure(lists.ConfigureInput{
		Kind: kind, BaseURL: "https://" + kind + ".example.test:8443",
		Ref: "r1", Token: "tok-" + kind, RetireOptIn: optIn,
	})
	if err != nil {
		t.Fatalf("configure %s: %v", kind, err)
	}
	return src
}

func refresh(t *testing.T, h *harness, id int64) lists.Outcome {
	t.Helper()
	out, err := h.svc.Refresh(context.Background(), id)
	if err != nil {
		t.Fatalf("refresh %d: %v", id, err)
	}
	return out
}

func body(items ...string) string {
	return "[" + strings.Join(items, ",") + "]"
}

func item(ext, canon string) string {
	return `{"id":"` + ext + `","canonical_key":"` + canon + `"}`
}

// Every named wave-one kind produces a complete snapshot that activates.
func TestListsSourceSnapshots(t *testing.T) {
	h := newHarness(t)
	kinds := lists.Kinds()
	if len(kinds) == 0 {
		t.Fatal("no kinds")
	}
	seen := map[string]bool{}
	for _, k := range kinds {
		if seen[k.Kind] {
			t.Fatalf("duplicate kind %s", k.Kind)
		}
		seen[k.Kind] = true
		src := h.configure(t, k.Kind, false)
		out := refresh(t, h, src.ID)
		if out.Status != lists.StatusComplete || out.Generation != 1 || out.MemberCount != 3 {
			t.Fatalf("%s: outcome %+v, want complete gen1 with 3 members", k.Kind, out)
		}
		gen, err := h.svc.ActiveGeneration(src.ID)
		if err != nil || len(gen.Members) != 3 {
			t.Fatalf("%s: active gen %v %+v", k.Kind, err, gen)
		}
	}
	// Census: every kind named in REQ-008 is present, none is deferred.
	for _, want := range []string{"tmdb_list", "tmdb_collection", "tmdb_people", "tmdb_companies",
		"tmdb_keywords", "tmdb_popular", "trakt_lists", "trakt_watchlist", "trakt_popular",
		"plex_watchlist", "anilist_list", "mal_list", "mdblist_list", "custom_json", "rss_feed", "remote_instance"} {
		if !seen[want] {
			t.Fatalf("kind %s missing from wave-one census", want)
		}
	}
}

func TestListsSnapshotRestorePinsGeneration(t *testing.T) {
	h := newHarness(t)
	src := h.configure(t, lists.KindTMDBPopular, false)
	refresh(t, h, src.ID)
	pin, err := h.svc.Pin(src.ID)
	if err != nil || pin != 1 {
		t.Fatalf("pin %d %v", pin, err)
	}
	recs, err := h.svc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := lists.Restore(h.fake, lists.NewAESSealer(keyOf(h)), func() time.Time { return h.now }, recs)
	if err != nil {
		t.Fatal(err)
	}
	gen, err := restored.Generation(src.ID, pin)
	if err != nil || len(gen.Members) != 3 {
		t.Fatalf("restored pinned gen: %v %+v", err, gen)
	}
}

func keyOf(h *harness) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	return key
}

var errOutage = errors.New("outage")
