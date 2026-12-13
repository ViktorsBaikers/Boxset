package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

type overlayFake struct {
	libraryBrowseFake
	overlay map[int64]requests.Detail
	got     []int64
}

func (f *overlayFake) OverlayForSlots(_ context.Context, _ auth.Actor, slotIDs []int64) (map[int64]requests.Detail, error) {
	f.got = append([]int64(nil), slotIDs...)
	return f.overlay, nil
}

func projectionServer(t *testing.T, svc *overlayFake, withActor bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})
		if withActor {
			ctx = auth.WithActor(ctx, auth.Actor{})
		}
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestHouseholdProjectionPrivacy(t *testing.T) {
	page := library.BrowsePage{
		Items: []library.BrowseItem{
			{ID: 1, MetadataID: "tmdb:1", Kind: "movie", SlotID: 11, Revision: 2, Monitored: true,
				Profile: "HD-1080p", MediaState: "on_disk", SizeBytes: 100, Name: "Alpha",
				Spine: library.Spine{Marks: []library.SpineMark{{ID: "slot:11", State: "on_disk"}}, FullCount: 1}},
			{ID: 2, MetadataID: "tmdb:2", Kind: "movie", SlotID: 12, Revision: 1, Profile: "HD-1080p",
				MediaState: "missing", Name: "Beta", Spine: library.Spine{FullCount: 0}},
		},
		Total: 2, CollectionRevision: 7, ProjectionVersion: 1, QueryFingerprint: strings.Repeat("c", 64),
		ResolvedLanguage: "en", Next: library.BrowseCursorFromToken("opaque-next"),
	}
	fake := &overlayFake{
		libraryBrowseFake: libraryBrowseFake{page: page},
		overlay: map[int64]requests.Detail{
			11: {ID: 9, TitleID: 1, SlotID: 11, Status: requests.StatusRequested, Reason: requests.ReasonAwaitingAdmin, Linked: requests.LinkedCreated, NeedID: 5},
		},
	}

	// Own overlay: only the linked slot carries identity; page shape,
	// total and cursor are the shared catalogue's, unchanged.
	ts := projectionServer(t, fake, true)
	var got LibraryPage
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&limit=2", &got); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if len(got.Items) != 2 || got.Total != 2 || got.NextCursor == nil || *got.NextCursor != "opaque-next" {
		t.Fatalf("page = %+v", got)
	}
	if got.Items[0].Request == nil || got.Items[0].Request.ID != 9 || got.Items[0].Request.Status != requests.StatusRequested {
		t.Fatalf("own row request = %+v", got.Items[0].Request)
	}
	if got.Items[1].Request != nil {
		t.Fatalf("foreign row request = %+v, want nil", got.Items[1].Request)
	}
	if len(fake.got) != 2 || fake.got[0] != 11 || fake.got[1] != 12 {
		t.Fatalf("overlay slots = %v", fake.got)
	}

	// No actor identity: shared catalogue serves, overlay absent.
	fake2 := &overlayFake{
		libraryBrowseFake: libraryBrowseFake{page: page},
		overlay:           fake.overlay,
	}
	ts2 := projectionServer(t, fake2, false)
	var got2 LibraryPage
	if code := getJSON(t, ts2.URL+"/api/v1/library/titles?language=en&limit=2", &got2); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	for i, row := range got2.Items {
		if row.Request != nil {
			t.Fatalf("no-actor row %d request = %+v, want nil", i, row.Request)
		}
	}
	if got2.Total != 2 || len(got2.Items) != 2 {
		t.Fatalf("no-actor page = %+v", got2)
	}
}
