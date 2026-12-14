package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/discover"
)

type discoverFake struct {
	fakeService
	page DiscoverPage
	err  error
	got  DiscoverQuery
}

func (f *discoverFake) Discover(_ context.Context, _ auth.Actor, q DiscoverQuery) (DiscoverPage, error) {
	f.got = q
	return f.page, f.err
}

func TestDiscoverContract(t *testing.T) {
	f := &discoverFake{page: DiscoverPage{
		Mode:  "trending",
		Total: 1,
		Items: []DiscoverItem{{Key: "trend-top", SlotID: 1, Title: "Trending Top", Kind: "movie", Requested: true}},
	}}
	mux := http.NewServeMux()
	New(mux, f)
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead}})

	req := httptest.NewRequest(http.MethodGet, Prefix+"/discover?mode=trending&hide_requested=true&limit=10", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body)
	}
	var page DiscoverPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || !page.Items[0].Requested {
		t.Fatalf("page=%+v", page)
	}
	if !f.got.HideRequested || f.got.Mode != "trending" || f.got.Limit != 10 {
		t.Fatalf("query reached service as %+v", f.got)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cache-control=%q, want no-store", cc)
	}

	for _, tc := range []struct {
		err        error
		status     int
		code       string
		pathSuffix string
	}{
		{discover.ErrForbiddenFilter, http.StatusUnprocessableEntity, "forbidden_filter", "?mode=trending&filter=actor_id%3Dmember-b"},
		{discover.ErrInvalidCursor, http.StatusUnprocessableEntity, "validation_failed", "?mode=trending&cursor=bogus"},
		{discover.ErrUnavailable, http.StatusServiceUnavailable, "recovering", "?mode=popular"},
	} {
		f.err = tc.err
		req = httptest.NewRequest(http.MethodGet, Prefix+"/discover"+tc.pathSuffix, nil).WithContext(ctx)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%v: status=%d, want %d (body %s)", tc.err, rec.Code, tc.status, rec.Body)
		}
		var prob Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err == nil && prob.Code != "" && prob.Code != tc.code {
			t.Fatalf("%v: code=%q, want %q", tc.err, prob.Code, tc.code)
		}
	}
	f.err = nil
}
