package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type feedFake struct{ fakeService }

func (f feedFake) PreviewCalendarFeed(_ context.Context, _ auth.Actor, in library.FeedPreviewInput) (library.FeedPreview, error) {
	return library.FeedPreview{Events: []library.EverydayEvent{}, Options: in.Options, ScopeRevision: strings.Repeat("a", 64)}, nil
}

func (f feedFake) CreateCalendarFeed(_ context.Context, _ auth.Actor, in library.FeedCreate) (library.FeedMeta, bool, error) {
	return library.FeedMeta{ID: 5, Revision: 1, Label: in.Label, Query: in.Query, Options: in.Options,
		Configured: true, RelativePath: "/api/v1/calendar/feeds/5/events.ics", ScopeRevision: in.ExpectedScopeRevision}, false, nil
}

func (f feedFake) ListCalendarFeeds(_ context.Context, _ auth.Actor) ([]library.FeedMeta, error) {
	return []library.FeedMeta{{ID: 5, Revision: 1, Label: "Mine", RelativePath: "/api/v1/calendar/feeds/5/events.ics"}}, nil
}

func (f feedFake) PatchCalendarFeed(_ context.Context, _ auth.Actor, in library.FeedPatch) (library.FeedMeta, bool, error) {
	return library.FeedMeta{ID: in.ID, Revision: in.ExpectedRevision + 1, Label: "Renamed",
		RelativePath: "/api/v1/calendar/feeds/5/events.ics"}, false, nil
}

func (f feedFake) RevokeCalendarFeed(_ context.Context, _ auth.Actor, _ library.FeedRevoke) (bool, error) {
	return false, nil
}

func TestCalendarFeedAPI(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, feedFake{})
	authed := func(method, path, body string) *httptest.ResponseRecorder {
		var rdr *strings.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		} else {
			rdr = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Content-Type", "application/json")
		ctx := auth.WithActor(req.Context(), auth.Actor{})
		ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead}})
		// everydayActor needs movieReader's principal; use the same context the
		// guard attaches in production via WithPrincipal above.
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req.WithContext(ctx))
		return rec
	}
	previewBody := `{"query":{"libraryId":null,"slotId":null,"language":"en"},"options":{"includeUnmonitored":false,"allDay":false,"tagIds":[],"seasonPremieresOnly":false,"includeSpecials":true,"releaseTypes":["cinema"],"pastDays":30,"futureDays":366,"zone":"Europe/Berlin","kind":"all"},"from":"2026-06-01","to":"2026-06-08"}`
	rec := authed(http.MethodPost, "/api/v1/calendar/feed-previews", previewBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", rec.Code, rec.Body.String())
	}
	var prev library.FeedPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil || len(prev.ScopeRevision) != 64 {
		t.Fatalf("preview body = %s err=%v", rec.Body.String(), err)
	}
	createBody := `{"requestId":"r1","label":"Mine","token":"` + strings.Repeat("a", 64) +
		`","query":{"libraryId":null,"slotId":null,"language":"en"},"options":{"includeUnmonitored":false,"allDay":false,"tagIds":[],"seasonPremieresOnly":false,"includeSpecials":true,"releaseTypes":["cinema"],"pastDays":30,"futureDays":366,"zone":"Europe/Berlin","kind":"all"},"expectedScopeRevision":"` +
		strings.Repeat("b", 64) + `"}`
	rec = authed(http.MethodPost, "/api/v1/calendar/feeds", createBody)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"token":`) {
		t.Fatal("create response echoes the token")
	}
	var meta FeedMetaDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil || meta.ID != "5" || meta.Revision != "1" {
		t.Fatalf("create body = %s err=%v", rec.Body.String(), err)
	}
	rec = authed(http.MethodGet, "/api/v1/calendar/feeds", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"5"`) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rec = authed(http.MethodPatch, "/api/v1/calendar/feeds/5",
		`{"requestId":"r2","expectedRevision":"1","expectedScopeRevision":"`+strings.Repeat("a", 64)+`","label":"Renamed"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revision":"2"`) {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body.String())
	}
	rec = authed(http.MethodDelete, "/api/v1/calendar/feeds/5",
		`{"requestId":"r3","expectedRevision":"2"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", rec.Code, rec.Body.String())
	}
}
