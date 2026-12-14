package mediaserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/mediaserver"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

var testNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

const (
	testToken  = "server-token-sentinel"
	director   = "/media/movies/Film - Director.mkv"
	theatrical = "/media/movies/Film.mkv"
)

// fakeHTTP is a recorded-fixture double: no live provider is ever
// called. catalogue selects the fixture body; refreshErr/observeErr
// script the failure phase.
type fakeHTTP struct {
	fixtures     map[string]map[string]string
	catalogue    string
	refreshCalls int
	observeCalls int
	lastRefresh  string // path query value the refresh targeted
	refreshErr   error
	observeErr   error
	lastMethod   string
	lastHost     string
}

func (f *fakeHTTP) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.lastMethod, f.lastHost = op.Method, op.URL.Host
	p := op.URL.Path
	isRefresh := strings.Contains(p, "refresh") && !strings.Contains(p, "/all") || strings.Contains(p, "MediaUpdated")
	if isRefresh {
		f.refreshCalls++
		f.lastRefresh = op.URL.Query().Get("path")
		if f.refreshErr != nil {
			return outbound.Response{}, f.refreshErr
		}
		return outbound.Response{Status: 200, Body: "{}"}, nil
	}
	f.observeCalls++
	if f.observeErr != nil {
		return outbound.Response{}, f.observeErr
	}
	kind := "jellyfin"
	if strings.Contains(f.lastHost, "plex") {
		kind = "plex"
	} else if strings.Contains(f.lastHost, "emby") {
		kind = "emby"
	}
	return outbound.Response{Status: 200, Body: f.fixtures[kind][f.catalogue]}, nil
}

func loadFixtures(t *testing.T) map[string]map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/servers.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]map[string]string
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

type harness struct {
	svc  *mediaserver.Service
	fake *fakeHTTP
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{fake: &fakeHTTP{fixtures: loadFixtures(t), catalogue: "observed"}, now: testNow}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 3)
	}
	h.svc = &mediaserver.Service{HTTP: h.fake, Sealer: mediaserver.NewAESSealer(key), Now: func() time.Time { return h.now }}
	return h
}

func (h *harness) configure(t *testing.T, kind string) mediaserver.Server {
	t.Helper()
	base := map[string]string{
		mediaserver.KindPlex:     "https://plex.example.test:32400",
		mediaserver.KindJellyfin: "https://jellyfin.example.test:8096",
		mediaserver.KindEmby:     "https://emby.example.test:8096",
	}[kind]
	lib := "1"
	if kind != mediaserver.KindPlex {
		lib = "lib1"
	}
	srv, err := h.svc.Configure(mediaserver.ConfigureInput{Kind: kind, BaseURL: base, Token: testToken, LibraryID: lib})
	if err != nil {
		t.Fatalf("configure %s: %v", kind, err)
	}
	return srv
}

func refresh(t *testing.T, h *harness, srv mediaserver.Server, key, path string) mediaserver.Outcome {
	t.Helper()
	out, err := h.svc.Refresh(context.Background(), mediaserver.RefreshRequest{
		ServerID: srv.ID, CanonicalKey: key, MappedPath: path, PathVisible: true})
	if err != nil {
		t.Fatalf("refresh %s %s: %v", srv.Kind, key, err)
	}
	return out
}

func wantItemID(kind string) string {
	switch kind {
	case mediaserver.KindPlex:
		return "101"
	case mediaserver.KindEmby:
		return "e1"
	default:
		return "a1"
	}
}

func TestMediaServerRefreshEach(t *testing.T) {
	for _, kind := range []string{mediaserver.KindPlex, mediaserver.KindJellyfin, mediaserver.KindEmby} {
		t.Run(kind, func(t *testing.T) {
			h := newHarness(t)
			srv := h.configure(t, kind)
			out := refresh(t, h, srv, "title:film-director", director)
			if out.Status != mediaserver.StatusObserved || out.Reason != mediaserver.ReasonCatalogueObserved {
				t.Fatalf("outcome = %+v, want observed/catalogue_observed", out)
			}
			if out.Observation == nil {
				t.Fatal("observed outcome carries no observation")
			}
			obs := out.Observation
			if obs.ProviderItemID != wantItemID(kind) || obs.FilePath != director ||
				obs.Label != "Film (Director's Cut)" || obs.GroupKey == "" {
				t.Fatalf("observation = %+v", obs)
			}
			if !obs.ProviderUpdatedAt.After(testNow) || !out.RequestedAt.Equal(testNow) || out.AcknowledgedAt == nil {
				t.Fatalf("timestamps requested=%v ack=%v provider=%v", out.RequestedAt, out.AcknowledgedAt, obs.ProviderUpdatedAt)
			}
			if h.fake.refreshCalls != 1 || h.fake.lastRefresh != director {
				t.Fatalf("refresh targeted path=%q calls=%d, want exactly the mapped path once", h.fake.lastRefresh, h.fake.refreshCalls)
			}
			// Second edition of the same group: both observations survive.
			out2 := refresh(t, h, srv, "title:film-theatrical", theatrical)
			if out2.Status != mediaserver.StatusObserved || out2.Observation == nil ||
				out2.Observation.GroupKey != obs.GroupKey {
				t.Fatalf("edition outcome = %+v, want observed in group %q", out2, obs.GroupKey)
			}
			inv, err := h.svc.Inventory(srv.ID)
			if err != nil || len(inv) != 2 {
				t.Fatalf("inventory = %v, %v; want both editions", inv, err)
			}
			// No token, no playback fact anywhere a caller can see.
			for name, v := range map[string]any{"server": srv, "outcome": out, "inventory": inv} {
				raw, _ := json.Marshal(v)
				for _, leak := range []string{testToken, "Played", "viewCount", "Playback", "lastViewedAt"} {
					if strings.Contains(string(raw), leak) {
						t.Fatalf("%s leaks %q: %s", name, leak, raw)
					}
				}
			}
		})
	}
}

// Acknowledgement is not observation, and a filename is not a file
// association: both mutants must fail to prove anything.
func TestMediaServerAckedNotObserved(t *testing.T) {
	for _, catalogue := range []string{"empty", "basename_only"} {
		h := newHarness(t)
		h.fake.catalogue = catalogue
		srv := h.configure(t, mediaserver.KindPlex)
		out := refresh(t, h, srv, "title:film-director", director)
		if out.Status != mediaserver.StatusAcknowledgedUnobserved || out.Reason != mediaserver.ReasonAckOnlyUnobserved {
			t.Fatalf("%s: outcome = %+v, want acknowledged_unobserved", catalogue, out)
		}
		if out.Observation != nil || out.AcknowledgedAt == nil {
			t.Fatalf("%s: ack-only outcome must carry ack time and no observation: %+v", catalogue, out)
		}
		if inv, _ := h.svc.Inventory(srv.ID); len(inv) != 0 {
			t.Fatalf("%s: inventory = %v, want empty", catalogue, inv)
		}
	}
	// A catalogue with no provider timestamp cannot prove recency.
	h := newHarness(t)
	h.fake.catalogue = "no_timestamp"
	srv := h.configure(t, mediaserver.KindJellyfin)
	out := refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusUnsupported || out.Reason != mediaserver.ReasonObservationUnsupport {
		t.Fatalf("no_timestamp: outcome = %+v, want unsupported", out)
	}
	if inv, _ := h.svc.Inventory(srv.ID); len(inv) != 0 {
		t.Fatalf("no_timestamp: inventory = %v, want empty", inv)
	}
}

func TestMediaServerDelayedCatalogue(t *testing.T) {
	h := newHarness(t)
	h.fake.catalogue = "stale"
	srv := h.configure(t, mediaserver.KindPlex)
	out := refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusDelayed || out.Reason != mediaserver.ReasonCatalogueDelayed {
		t.Fatalf("stale outcome = %+v, want delayed", out)
	}
	if inv, _ := h.svc.Inventory(srv.ID); len(inv) != 0 {
		t.Fatalf("delayed catalogue must not enter inventory: %v", inv)
	}
	// The catalogue catches up; re-observation proves it without any
	// second refresh being sent.
	h.fake.catalogue = "observed"
	got, err := h.svc.Reobserve(context.Background(), srv.ID, "title:film-director")
	if err != nil {
		t.Fatalf("reobserve: %v", err)
	}
	if got.Status != mediaserver.StatusObserved || got.Observation == nil {
		t.Fatalf("reobserved = %+v, want observed", got)
	}
	if h.fake.refreshCalls != 1 {
		t.Fatalf("refreshCalls = %d, want 1 (reobserve sends no refresh)", h.fake.refreshCalls)
	}
	if inv, _ := h.svc.Inventory(srv.ID); len(inv) != 1 {
		t.Fatalf("inventory after reobserve = %v, want 1", inv)
	}
}

func TestMediaServerRefreshUnknownKeepsInventory(t *testing.T) {
	ctx := context.Background()
	// Lost ack on the mutation: reconcile by observation, never resend.
	h := newHarness(t)
	srv := h.configure(t, mediaserver.KindJellyfin)
	h.fake.refreshErr = &outbound.Error{Reason: outbound.ReasonOutcomeUnknown, Unknown: true}
	out := refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusUnknown || out.Reason != mediaserver.ReasonLostAck {
		t.Fatalf("lost-ack outcome = %+v, want unknown/lost_ack", out)
	}
	h.fake.refreshErr = nil
	out = refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusObserved {
		t.Fatalf("reconciled outcome = %+v, want observed via re-observation", out)
	}
	if h.fake.refreshCalls != 1 {
		t.Fatalf("refreshCalls = %d, want 1: a lost ack is reconciled, not resent", h.fake.refreshCalls)
	}

	// Outage, invisible path and pin change against a stocked inventory:
	// every one keeps the last-known catalogue untouched.
	h.fake.refreshErr = errors.New("connection refused")
	out = refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusUnknown || out.Reason != mediaserver.ReasonOutage {
		t.Fatalf("outage outcome = %+v, want unknown/outage", out)
	}
	h.fake.refreshErr = nil
	before := h.fake.refreshCalls
	out, err := h.svc.Refresh(ctx, mediaserver.RefreshRequest{ServerID: srv.ID,
		CanonicalKey: "title:ghost", MappedPath: "/media/movies/Ghost.mkv", PathVisible: false})
	if err != nil || out.Status != mediaserver.StatusUnknown || out.Reason != mediaserver.ReasonPathInvisible {
		t.Fatalf("invisible outcome = %+v, %v; want unknown/path_invisible", out, err)
	}
	if h.fake.refreshCalls != before {
		t.Fatal("invisible path sent a refresh")
	}
	h.fake.refreshErr = &outbound.Error{Reason: outbound.ReasonPinMismatch, Params: map[string]string{"pin": "deadbeef"}}
	out = refresh(t, h, srv, "title:film-director", director)
	if out.Status != mediaserver.StatusRefused || out.Reason != mediaserver.ReasonPinChanged {
		t.Fatalf("pin outcome = %+v, want refused/pin_changed", out)
	}
	inv, err := h.svc.Inventory(srv.ID)
	if err != nil || len(inv) != 1 || inv[0].ProviderItemID != "a1" {
		t.Fatalf("inventory after outage/invisible/pin = %v, %v; want the stocked entry intact", inv, err)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), "deadbeef") || strings.Contains(string(raw), testToken) {
		t.Fatalf("pin outcome leaks: %s", raw)
	}
}

func TestMediaServerSnapshotRestoreKeepsInventory(t *testing.T) {
	h := newHarness(t)
	srv := h.configure(t, mediaserver.KindEmby)
	refresh(t, h, srv, "title:film-director", director)
	recs, err := h.svc.Snapshot()
	if err != nil || len(recs) != 1 {
		t.Fatalf("snapshot = %v, %v", recs, err)
	}
	if raw, _ := json.Marshal(recs); strings.Contains(string(raw), testToken) {
		t.Fatalf("snapshot leaks plaintext token: %s", raw)
	}
	restored, err := mediaserver.Restore(h.fake, mediaserver.NewAESSealer(keyOf(h)), func() time.Time { return h.now }, recs)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	inv, err := restored.Inventory(srv.ID)
	if err != nil || len(inv) != 1 || inv[0].FilePath != director {
		t.Fatalf("restored inventory = %v, %v", inv, err)
	}
	// The sealed token still works after restore: a refresh for the
	// second edition observes through the same fake.
	out, err := restored.Refresh(context.Background(), mediaserver.RefreshRequest{
		ServerID: srv.ID, CanonicalKey: "title:film-theatrical", MappedPath: theatrical, PathVisible: true})
	if err != nil || out.Status != mediaserver.StatusObserved {
		t.Fatalf("post-restore refresh = %+v, %v", out, err)
	}
}

func keyOf(h *harness) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 3)
	}
	return key
}
