package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

// countingFake counts each owning-handler entry so the exact-right leg proves
// the request reached its own route handler, not just some handler.
type countingFake struct {
	*artworkFake
	librariesCalls int
	moviesCalls    int
	detailCalls    int
	wantedCalls    int
}

func (f *countingFake) ListLibraries(ctx context.Context) ([]library.LibraryInfo, error) {
	f.librariesCalls++
	return f.artworkFake.ListLibraries(ctx)
}

func (f *countingFake) ListMovies(ctx context.Context, q library.MovieQuery) ([]library.MovieSummary, int64, bool, error) {
	f.moviesCalls++
	return f.artworkFake.ListMovies(ctx, q)
}

func (f *countingFake) MovieDetail(ctx context.Context, id int64) (library.MovieDetail, error) {
	f.detailCalls++
	return f.artworkFake.MovieDetail(ctx, id)
}

func (f *countingFake) ListWantedMovies(ctx context.Context, actor auth.Actor, q MovieWantedQuery) (MoviePage, error) {
	f.wantedCalls++
	return f.artworkFake.ListWantedMovies(ctx, actor, q)
}

func (f *countingFake) totalCalls() int {
	return f.librariesCalls + f.moviesCalls + f.detailCalls + f.wantedCalls + f.calls
}

// TestMediaAuth proves the media, poster and library read surface requires a
// principal holding library:read: anonymous is 401, an unrelated right is
// 403, and the exact right reaches the owning handler.
func TestMediaAuth(t *testing.T) {
	inner := &artworkFake{
		descriptor: media.Descriptor{TitleID: 7, Kind: media.KindPoster, Revision: 1,
			ClearEpoch: 1, State: media.StatePending, Variants: []media.DescriptorVariant{}},
	}
	inner.detail = library.MovieDetail{MovieSummary: library.MovieSummary{ID: 1, Name: "The Matrix"}}
	fake := &countingFake{artworkFake: inner}
	mux := http.NewServeMux()
	New(mux, fake)

	routes := []struct {
		target   string
		right    string
		status   int
		ownCalls func(*countingFake) int
	}{
		{"/libraries", auth.RightLibraryRead, http.StatusOK, func(f *countingFake) int { return f.librariesCalls }},
		{"/movies", auth.RightLibraryRead, http.StatusOK, func(f *countingFake) int { return f.moviesCalls }},
		{"/movies/1", auth.RightLibraryRead, http.StatusOK, func(f *countingFake) int { return f.detailCalls }},
		{"/movies/wanted?libraryId=1&kind=missing", auth.RightLibraryRead, http.StatusOK, func(f *countingFake) int { return f.wantedCalls }},
		{"/artwork/7/poster", auth.RightLibraryRead, http.StatusOK, func(f *countingFake) int { return f.calls }},
	}
	for _, route := range routes {
		request := func(principal bool, rights []string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodGet, Prefix+route.target, nil)
			if principal {
				r = r.WithContext(auth.WithActor(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}), auth.Actor{}))
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			return w
		}
		if got := request(false, nil).Code; got != http.StatusUnauthorized {
			t.Errorf("%s without a principal = %d, want 401", route.target, got)
		}
		if got := request(true, []string{auth.RightStatusRead}).Code; got != http.StatusForbidden {
			t.Errorf("%s with an unrelated right = %d, want 403", route.target, got)
		}
		ownBefore, totalBefore := route.ownCalls(fake), fake.totalCalls()
		if got := request(true, []string{route.right}).Code; got != route.status {
			t.Errorf("%s with %q = %d, want exact %d", route.target, route.right, got, route.status)
		}
		if delta := route.ownCalls(fake) - ownBefore; delta != 1 {
			t.Errorf("%s owning handler calls delta = %d, want exactly 1", route.target, delta)
		}
		if delta := fake.totalCalls() - totalBefore; delta != 1 {
			t.Errorf("%s total handler calls delta = %d, want exactly 1 (own handler only)", route.target, delta)
		}
	}
}
