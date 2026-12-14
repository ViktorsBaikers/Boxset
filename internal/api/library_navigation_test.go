package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type libraryNavigationFake struct {
	libraryBrowseFake
	anchors     library.AnchorPage
	anchorsErr  error
	anchorsQ    library.BrowseQuery
	window      library.WindowPage
	windowErr   error
	windowQuery library.WindowQuery
}

func (f *libraryNavigationFake) Anchors(_ context.Context, q library.BrowseQuery) (library.AnchorPage, error) {
	f.anchorsQ = q
	return f.anchors, f.anchorsErr
}

func (f *libraryNavigationFake) Window(_ context.Context, q library.WindowQuery) (library.WindowPage, error) {
	f.windowQuery = q
	return f.window, f.windowErr
}

func navigationServer(t *testing.T, svc *libraryNavigationFake, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func navFake() *libraryNavigationFake {
	return &libraryNavigationFake{
		anchors: library.AnchorPage{
			Anchors: []library.Anchor{
				{Rank: 0, TitleID: 11},
				{Rank: 20, TitleID: 31, Seek: "seek-20"},
			},
			Total: 100, CollectionRevision: 7, QueryFingerprint: strings.Repeat("a", 64), ResolvedLanguage: "en",
		},
		window: library.WindowPage{
			Page: library.BrowsePage{
				Items: []library.BrowseItem{{ID: 31, Kind: "movie", SlotID: 3, Revision: 1, Profile: "p", MediaState: "on_disk", Name: "Mike"}},
				Total: 100, CollectionRevision: 7, ProjectionVersion: 1, QueryFingerprint: strings.Repeat("a", 64), ResolvedLanguage: "en",
			},
			StartRank: 59, TargetStatus: "found", TargetID: 31,
		},
	}
}

func TestLibraryNavigationWire(t *testing.T) {
	f := navFake()
	ts := navigationServer(t, f, auth.RightLibraryRead)

	var anchors LibraryAnchorPage
	if code := getJSON(t, ts.URL+"/api/v1/library/anchors?language=en&sort=title&direction=desc", &anchors); code != http.StatusOK {
		t.Fatalf("anchors status = %d", code)
	}
	if anchors.Total != 100 || anchors.CollectionRevision != 7 || anchors.ResolvedLanguage != "en" {
		t.Fatalf("anchors = %+v", anchors)
	}
	if len(anchors.Anchors) != 2 || anchors.Anchors[1].Rank != 20 || anchors.Anchors[1].TitleID != 31 || anchors.Anchors[1].Seek != "seek-20" {
		t.Fatalf("anchors list = %+v", anchors.Anchors)
	}
	if f.anchorsQ.Sort != "title" || !f.anchorsQ.Desc || f.anchorsQ.Language != "en" {
		t.Fatalf("anchors query = %+v", f.anchorsQ)
	}

	var window LibraryWindowPage
	url := ts.URL + "/api/v1/library/window?language=en&limit=5&mode=rank&rank=59&expectedCollectionRevision=7"
	if code := getJSON(t, url, &window); code != http.StatusOK {
		t.Fatalf("window status = %d", code)
	}
	if window.StartRank != 59 || window.TargetStatus != "found" || window.TargetID == nil || *window.TargetID != 31 {
		t.Fatalf("window = %+v", window)
	}
	if len(window.Page.Items) != 1 || window.Page.Items[0].Name != "Mike" || window.Page.Total != 100 {
		t.Fatalf("window page = %+v", window.Page)
	}
	if f.windowQuery.Mode != library.WindowByRank || f.windowQuery.Rank != 59 || f.windowQuery.ExpectedCollectionRevision != 7 || f.windowQuery.Query.Limit != 5 {
		t.Fatalf("window query = %+v", f.windowQuery)
	}

	// Exactly one target: two targets, or a mode without its target, is 400.
	var problem Problem
	if code := getJSON(t, ts.URL+"/api/v1/library/window?language=en&mode=rank&rank=1&titleId=3&expectedCollectionRevision=7", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
		t.Fatalf("two targets status = %d code = %q", code, problem.Code)
	}
	if code := getJSON(t, ts.URL+"/api/v1/library/window?language=en&mode=rank&expectedCollectionRevision=7", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
		t.Fatalf("missing rank status = %d code = %q", code, problem.Code)
	}
	// Letter mode forwards the letter.
	if code := getJSON(t, ts.URL+"/api/v1/library/window?language=en&mode=letter&letter=M&expectedCollectionRevision=7", &window); code != http.StatusOK {
		t.Fatalf("letter window status = %d", code)
	}
	if f.windowQuery.Mode != library.WindowByLetter || f.windowQuery.Letter != "M" {
		t.Fatalf("letter query = %+v", f.windowQuery)
	}
}

func TestLibraryNavigationRefusals(t *testing.T) {
	f := navFake()
	f.windowErr = library.ListCursorStale{Reason: "collection_revision"}
	ts := navigationServer(t, f, auth.RightLibraryRead)
	var problem Problem
	url := ts.URL + "/api/v1/library/window?language=en&mode=rank&rank=1&expectedCollectionRevision=6"
	if code := getJSON(t, url, &problem); code != http.StatusConflict || problem.Code != "cursor_stale" {
		t.Fatalf("stale status = %d code = %q", code, problem.Code)
	}

	// No library read right is forbidden before any anchor is read.
	denied := navigationServer(t, navFake())
	if code := getJSON(t, denied.URL+"/api/v1/library/anchors?language=en", &problem); code != http.StatusForbidden {
		t.Fatalf("denied status = %d", code)
	}

	// A composition without the navigation surface answers recovering.
	plain := libraryServer(t, &libraryBrowseFake{}, auth.RightLibraryRead)
	if code := getJSON(t, plain.URL+"/api/v1/library/anchors?language=en", &problem); code != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("recovering status = %d code = %q", code, problem.Code)
	}
}
