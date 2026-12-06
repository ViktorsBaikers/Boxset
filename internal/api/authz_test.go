package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// movieAuthzRoutes is every new movie, library and provider operation with the
// one right its route declares. A missing principal is 401 and a principal
// without that exact right is 403; the owning handler is never reached.
var movieAuthzRoutes = []struct {
	method, target, body, right string
}{
	{http.MethodGet, "/libraries", "", auth.RightLibraryRead},
	{http.MethodGet, "/movies", "", auth.RightLibraryRead},
	{http.MethodGet, "/movies/1", "", auth.RightLibraryRead},
	{http.MethodGet, "/metadata/search?q=matrix", "", auth.RightLibraryRead},
	{http.MethodPost, "/movies", `{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true}`, auth.RightLibraryManage},
	{http.MethodPost, "/movies/1/tags", `{"name":"rewatch"}`, auth.RightLibraryManage},
	{http.MethodDelete, "/movies/1/tags/rewatch", "", auth.RightLibraryManage},
	{http.MethodDelete, "/settings/tags/rewatch", "", auth.RightLibraryManage},
	{http.MethodGet, "/settings/metadata", "", auth.RightProvidersManage},
	{http.MethodPatch, "/settings/metadata", `{"key":"0123456789abcdef"}`, auth.RightProvidersManage},
}

func TestMovieRoutesRequireTheirOwnRight(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, &movieFake{detail: library.MovieDetail{MovieSummary: library.MovieSummary{ID: 1, Name: "The Matrix"}}})
	for _, route := range movieAuthzRoutes {
		request := func(rights []string, principal bool) *httptest.ResponseRecorder {
			r := httptest.NewRequest(route.method, Prefix+route.target, strings.NewReader(route.body))
			r.Header.Set("Content-Type", "application/json")
			if principal {
				r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			return w
		}
		if got := request(nil, false).Code; got != http.StatusUnauthorized {
			t.Errorf("%s %s without a principal = %d, want 401", route.method, route.target, got)
		}
		if got := request([]string{auth.RightStatusRead}, true).Code; got != http.StatusForbidden {
			t.Errorf("%s %s with an unrelated right = %d, want 403", route.method, route.target, got)
		}
		switch got := request([]string{route.right}, true).Code; got {
		case http.StatusUnauthorized, http.StatusForbidden:
			t.Errorf("%s %s with %q = %d, want the owning handler", route.method, route.target, route.right, got)
		}
	}
}
