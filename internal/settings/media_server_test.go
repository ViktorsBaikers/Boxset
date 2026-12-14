package settings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/mediaserver"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// TestSettingsMediaServer proves the onboarding media-server step's
// consumer contract against the real M10 media-server owner: saving a
// supported server seals its token (the reported server never carries
// it), a refresh acknowledgement alone is not a catalogue observation
// and never a playback fact, a lost acknowledgement reconciles by
// re-observation instead of resending, and outage/pin refusals stay
// distinct from both. The generic settings owner admits only the client
// kind and no media-server API or account binding is wired yet, so the
// A020 schema/save and account/device flow stay checkpoint-blocked —
// this test exercises the owner seam directly and fabricates nothing.
func TestSettingsMediaServer(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	fake := &mediaFake{catalogue: `{"Items":[],"TotalRecordCount":0}`}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 3)
	}
	svc := &mediaserver.Service{HTTP: fake, Sealer: mediaserver.NewAESSealer(key), Now: func() time.Time { return now }}
	ctx := context.Background()
	const token = "media-server-token-sentinel"
	const mappedPath = "/media/movies/Film - Director.mkv"

	// Unsupported kind, empty token and a malformed pin refuse before
	// anything is saved.
	for _, in := range []mediaserver.ConfigureInput{
		{Kind: "kodi", BaseURL: "https://media.example.test:8096", Token: token, LibraryID: "lib1"},
		{Kind: mediaserver.KindJellyfin, BaseURL: "https://media.example.test:8096", LibraryID: "lib1"},
		{Kind: mediaserver.KindJellyfin, BaseURL: "https://media.example.test:8096", Token: token, LibraryID: "lib1", Pin: "zz"},
	} {
		if _, err := svc.Configure(in); !errors.Is(err, mediaserver.ErrInvalid) {
			t.Fatalf("configure %+v err = %v, want invalid", in, err)
		}
	}

	srv, err := svc.Configure(mediaserver.ConfigureInput{
		Kind: mediaserver.KindJellyfin, BaseURL: "https://media.example.test:8096",
		Token: token, LibraryID: "lib1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.HasToken || !srv.Enabled || srv.Kind != mediaserver.KindJellyfin {
		t.Fatalf("saved server = %+v, want token sealed and enabled", srv)
	}
	if raw, _ := json.Marshal(srv); strings.Contains(string(raw), token) {
		t.Fatalf("saved server leaks token: %s", raw)
	}
	refresh := func(key string) mediaserver.Outcome {
		t.Helper()
		out, err := svc.Refresh(ctx, mediaserver.RefreshRequest{
			ServerID: srv.ID, CanonicalKey: key, MappedPath: mappedPath, PathVisible: true})
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		return out
	}

	// Acknowledged is not observed: an empty catalogue after a 2xx
	// refresh proves no visibility, enters no inventory.
	out := refresh("title:film")
	if out.Status != mediaserver.StatusAcknowledgedUnobserved || out.Reason != mediaserver.ReasonAckOnlyUnobserved {
		t.Fatalf("ack-only outcome = %+v, want acknowledged_unobserved", out)
	}
	if out.Observation != nil || out.AcknowledgedAt == nil {
		t.Fatalf("ack-only outcome must carry ack time and no observation: %+v", out)
	}
	if inv, _ := svc.Inventory(srv.ID); len(inv) != 0 {
		t.Fatalf("ack-only inventory = %v, want empty", inv)
	}

	// Lost acknowledgement: unknown, then reconciled by re-observation
	// with no second refresh sent.
	fake.catalogue = observedCatalogue
	fake.refreshErr = &outbound.Error{Reason: outbound.ReasonOutcomeUnknown, Unknown: true}
	out = refresh("title:film")
	if out.Status != mediaserver.StatusUnknown || out.Reason != mediaserver.ReasonLostAck {
		t.Fatalf("lost-ack outcome = %+v, want unknown/lost_ack", out)
	}
	fake.refreshErr = nil
	sent := fake.refreshCalls
	out = refresh("title:film")
	if out.Status != mediaserver.StatusObserved || out.Observation == nil {
		t.Fatalf("reconciled outcome = %+v, want observed", out)
	}
	if fake.refreshCalls != sent {
		t.Fatalf("reconciliation resent the refresh: calls %d -> %d", sent, fake.refreshCalls)
	}
	if inv, _ := svc.Inventory(srv.ID); len(inv) != 1 {
		t.Fatalf("reconciled inventory = %v, want the observed entry", inv)
	}

	// An outage reads unknown/outage (unavailable, never empty) and a
	// changed pin reads refused — neither touches the stocked inventory.
	fake.refreshErr = errors.New("connection refused")
	out = refresh("title:film")
	if out.Status != mediaserver.StatusUnknown || out.Reason != mediaserver.ReasonOutage {
		t.Fatalf("outage outcome = %+v, want unknown/outage", out)
	}
	fake.refreshErr = &outbound.Error{Reason: outbound.ReasonPinMismatch, Params: map[string]string{"pin": "deadbeef"}}
	out = refresh("title:film")
	if out.Status != mediaserver.StatusRefused || out.Reason != mediaserver.ReasonPinChanged {
		t.Fatalf("pin outcome = %+v, want refused/pin_changed", out)
	}
	fake.refreshErr = nil
	if inv, _ := svc.Inventory(srv.ID); len(inv) != 1 {
		t.Fatalf("inventory after outage/pin = %v, want retained", inv)
	}

	// Restart from the sealed snapshot: the saved server and its
	// inventory survive, and the token still works without re-saving.
	recs, err := svc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(recs); strings.Contains(string(raw), token) {
		t.Fatalf("snapshot leaks plaintext token: %s", raw)
	}
	restored, err := mediaserver.Restore(fake, mediaserver.NewAESSealer(key), func() time.Time { return now }, recs)
	if err != nil {
		t.Fatal(err)
	}
	if inv, _ := restored.Inventory(srv.ID); len(inv) != 1 {
		t.Fatalf("restored inventory = %v, want retained", inv)
	}
	out, err = restored.Refresh(ctx, mediaserver.RefreshRequest{
		ServerID: srv.ID, CanonicalKey: "title:film", MappedPath: mappedPath, PathVisible: true})
	if err != nil || out.Status != mediaserver.StatusObserved {
		t.Fatalf("post-restart refresh = %+v, %v; want observed", out, err)
	}
}

const observedCatalogue = `{"Items":[{"Id":"a1","Name":"Film (Director's Cut)","SeriesId":"g1","DateModified":"2026-01-01T12:01:00.000Z","MediaSources":[{"Path":"/media/movies/Film - Director.mkv"}]}],"TotalRecordCount":1}`

// mediaFake is a recorded-fixture double for the one Jellyfin-family
// contract this test drives: MediaUpdated refreshes and Items reads.
type mediaFake struct {
	catalogue    string
	refreshErr   error
	refreshCalls int
}

func (f *mediaFake) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	if strings.Contains(op.URL.Path, "MediaUpdated") {
		f.refreshCalls++
		if f.refreshErr != nil {
			return outbound.Response{}, f.refreshErr
		}
		return outbound.Response{Status: 200, Body: "{}"}, nil
	}
	return outbound.Response{Status: 200, Body: f.catalogue}, nil
}
