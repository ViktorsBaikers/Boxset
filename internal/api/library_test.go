package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type libraryBrowseFake struct {
	movieFake
	page        library.BrowsePage
	err         error
	query       library.BrowseQuery
	eligibility map[int64]string
}

func (f *libraryBrowseFake) Browse(_ context.Context, q library.BrowseQuery) (library.BrowsePage, error) {
	f.query = q
	return f.page, f.err
}

func (f *libraryBrowseFake) MovieEligibility(_ context.Context, ids []int64) (map[int64]string, error) {
	if f.eligibility != nil {
		return f.eligibility, nil
	}
	out := make(map[int64]string, len(ids))
	for _, id := range ids {
		out[id] = ""
	}
	return out, nil
}

func libraryServer(t *testing.T, svc *libraryBrowseFake, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestLibraryTitlesWire(t *testing.T) {
	f := &libraryBrowseFake{page: library.BrowsePage{
		Items: []library.BrowseItem{
			{ID: 1, MetadataID: "tmdb:1", Kind: "movie", SlotID: 11, Revision: 2, Monitored: true,
				Profile: "HD-1080p", MediaState: "on_disk", SizeBytes: 100, Name: "Alpha",
				Spine: library.Spine{Marks: []library.SpineMark{{ID: "slot:11:0", State: "on_disk"}}, FullCount: 1}},
			{ID: 2, Kind: "movie", SlotID: 12, Revision: 1, Profile: "HD-1080p",
				MediaState: "missing", NameUnavailable: true, NameUnavailableReason: "rights_unavailable",
				Spine: library.Spine{FullCount: 0}},
		},
		Total: 2, CollectionRevision: 7, ProjectionVersion: 1, QueryFingerprint: strings.Repeat("c", 64),
		ResolvedLanguage: "en",
	}}
	ts := libraryServer(t, f, auth.RightLibraryRead)
	var got LibraryPage
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&limit=2&sort=title&direction=asc&q=up", &got); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if f.query.Limit != 2 || f.query.Language != "en" || f.query.Sort != "title" || f.query.Desc || f.query.Q != "up" {
		t.Fatalf("query = %+v", f.query)
	}
	if len(got.Items) != 2 || got.Items[0].Name != "Alpha" || got.Items[0].MetadataID != "tmdb:1" {
		t.Fatalf("items = %+v", got.Items)
	}
	if !got.Items[1].NameUnavailable || got.Items[1].Name != "" || got.Items[1].NameUnavailableReason != "rights_unavailable" {
		t.Fatalf("withheld row = %+v", got.Items[1])
	}
	if got.Total != 2 || got.CollectionRevision != 7 || got.ResolvedLanguage != "en" || got.NextCursor != nil {
		t.Fatalf("page = %+v", got)
	}
	if len(got.Items[0].Spine.Marks) != 1 || got.Items[0].Spine.Marks[0].State != "on_disk" {
		t.Fatalf("spine = %+v", got.Items[0].Spine)
	}
}

func TestLibraryTitlesCursorAndRefusals(t *testing.T) {
	t.Run("next cursor", func(t *testing.T) {
		f := &libraryBrowseFake{page: library.BrowsePage{
			Items: []library.BrowseItem{{ID: 1, Kind: "movie", SlotID: 1, Revision: 1, Profile: "p", MediaState: "missing", Name: "A"}},
			Total: 2, CollectionRevision: 1, ProjectionVersion: 1, QueryFingerprint: strings.Repeat("d", 64),
			ResolvedLanguage: "en", Next: library.BrowseCursorFromToken("opaque"),
		}}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		var got LibraryPage
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en", &got); code != http.StatusOK {
			t.Fatalf("status = %d", code)
		}
		if got.NextCursor == nil || *got.NextCursor != "opaque" {
			t.Fatalf("next cursor = %v", got.NextCursor)
		}
	})
	t.Run("stale cursor", func(t *testing.T) {
		f := &libraryBrowseFake{err: library.ListCursorStale{Reason: "projection_version"}}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		var problem Problem
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&cursor=stale", &problem); code != http.StatusConflict || problem.Code != "cursor_stale" {
			t.Fatalf("status = %d code = %q", code, problem.Code)
		}
	})
	t.Run("invalid cursor", func(t *testing.T) {
		f := &libraryBrowseFake{err: library.ErrCursorInvalid}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		var problem Problem
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&cursor=bad", &problem); code != http.StatusBadRequest || problem.Code != "cursor_invalid" {
			t.Fatalf("status = %d code = %q", code, problem.Code)
		}
	})
	t.Run("long and NUL search", func(t *testing.T) {
		f := &libraryBrowseFake{err: library.ErrInvalidInput}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		for _, q := range []string{strings.Repeat("x", 129), "a%00b"} {
			var problem Problem
			if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&q="+q, &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
				t.Fatalf("q=%q status = %d code = %q", q, code, problem.Code)
			}
		}
	})
	t.Run("invalid search", func(t *testing.T) {
		f := &libraryBrowseFake{err: library.ErrInvalidInput}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		var problem Problem
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&q=%01", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
			t.Fatalf("status = %d code = %q", code, problem.Code)
		}
	})
	t.Run("invalid language", func(t *testing.T) {
		f := &libraryBrowseFake{err: library.ErrInvalidInput}
		ts := libraryServer(t, f, auth.RightLibraryRead)
		var problem Problem
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=not-a-tag", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
			t.Fatalf("status = %d code = %q", code, problem.Code)
		}
	})
	t.Run("read right required", func(t *testing.T) {
		f := &libraryBrowseFake{}
		ts := libraryServer(t, f)
		if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en", nil); code != http.StatusForbidden {
			t.Fatalf("status = %d", code)
		}
	})
}

func TestLibraryTitlesWithholdExpired(t *testing.T) {
	f := &libraryBrowseFake{
		page: library.BrowsePage{
			Items: []library.BrowseItem{{
				ID: 1, MetadataID: "tmdb:1", Kind: "movie", SlotID: 1, Revision: 1, Profile: "HD-1080p",
				MediaState: "on_disk", Name: "Alpha", Spine: library.Spine{FullCount: 1},
			}},
			Total: 1, CollectionRevision: 1, ProjectionVersion: 1,
			QueryFingerprint: strings.Repeat("e", 64), ResolvedLanguage: "en",
		},
		eligibility: map[int64]string{1: "rights_unavailable"},
	}
	ts := libraryServer(t, f, auth.RightLibraryRead)
	var got LibraryPage
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en", &got); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	row := got.Items[0]
	if !row.NameUnavailable || row.Name != "" || row.NameUnavailableReason != "rights_unavailable" {
		t.Fatalf("withheld name = %+v", row)
	}
	if !row.MetadataUnavailable || row.MetadataID != "" {
		t.Fatalf("withheld identity = %+v", row)
	}
	if row.MediaState != "on_disk" || row.Revision != 1 || itoa(row.SlotID) != "1" {
		t.Fatalf("independent local state was withheld: %+v", row)
	}
}

func TestLibraryTitlesSeriesDeferred(t *testing.T) {
	f := &libraryBrowseFake{}
	ts := libraryServer(t, f, auth.RightLibraryRead)
	var problem Problem
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&kind=series", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
		t.Fatalf("status = %d code = %q", code, problem.Code)
	}
	if f.query.Kind != "" {
		t.Fatalf("series reached the page service: %+v", f.query)
	}
}

func TestLibraryTitlesHardRowBound(t *testing.T) {
	f := &libraryBrowseFake{page: library.BrowsePage{
		Items: []library.BrowseItem{{
			ID: 1, Kind: "movie", SlotID: 1, Revision: 1, Profile: "p", MediaState: "missing",
			Name: strings.Repeat("x", 1<<20),
		}},
		Total: 1, CollectionRevision: 1, ProjectionVersion: 1,
		QueryFingerprint: strings.Repeat("f", 64), ResolvedLanguage: "en",
	}}
	ts := libraryServer(t, f, auth.RightLibraryRead)
	var problem Problem
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en", &problem); code != http.StatusUnprocessableEntity || problem.Code != "page_too_large" {
		t.Fatalf("status = %d code = %q", code, problem.Code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestLibraryTitlesOpenAPI(t *testing.T) {
	file := committed(t)
	var doc struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name     string `json:"name"`
					Required bool   `json:"required"`
				} `json:"parameters"`
			} `json:"get"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(file, &doc); err != nil {
		t.Fatal(err)
	}
	path, ok := doc.Paths["/api/v1/library/titles"]
	if !ok {
		t.Fatal("the committed document lacks the Library titles operation")
	}
	required := map[string]bool{}
	for _, p := range path.Get.Parameters {
		required[p.Name] = p.Required
	}
	if !required["language"] || required["limit"] || required["cursor"] {
		t.Fatalf("required parameters = %+v", required)
	}
	for _, name := range []string{"LibraryPage", "LibraryTitle", "LibrarySpine", "LibrarySpineMark"} {
		if len(doc.Components.Schemas[name]) == 0 {
			t.Fatalf("the committed document lacks %s", name)
		}
	}
}

func TestLibraryControls(t *testing.T) {
	f := &libraryBrowseFake{page: library.BrowsePage{
		Items: []library.BrowseItem{{ID: 1, Kind: "movie", SlotID: 1, Revision: 1, Profile: "p", MediaState: "missing", Name: "A"}},
		Total: 1, CollectionRevision: 1, ProjectionVersion: 1, QueryFingerprint: strings.Repeat("e", 64),
		ResolvedLanguage: "en",
	}}
	ts := libraryServer(t, f, auth.RightLibraryRead)
	filter := `{"predicates":[{"property":"year","operator":"gte","value":2000}]}`
	reqURL := ts.URL + "/api/v1/library/titles?language=en&sort=quality-profile&direction=desc&filter=" + url.QueryEscape(filter)
	var got LibraryPage
	if code := getJSON(t, reqURL, &got); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if f.query.Sort != "quality-profile" || !f.query.Desc || f.query.Filter != filter {
		t.Fatalf("query = %+v", f.query)
	}
	// A sort outside the closed 26 is refused by the operation schema.
	var problem Problem
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&sort=bogus", &problem); code != http.StatusUnprocessableEntity {
		t.Fatalf("bogus sort status = %d", code)
	}
	// Invalid filter documents map to the stable query code.
	f.err = library.ErrInvalidInput
	if code := getJSON(t, ts.URL+"/api/v1/library/titles?language=en&filter=%7B%7D", &problem); code != http.StatusBadRequest || problem.Code != "query_invalid" {
		t.Fatalf("status = %d code = %q", code, problem.Code)
	}
}
