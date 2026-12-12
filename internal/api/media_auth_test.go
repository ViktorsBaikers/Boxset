package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

// TestMediaAuth proves the media, poster and library read surface requires a
// principal holding library:read: anonymous is 401, an unrelated right is
// 403, and the exact right reaches the owning handler.
func TestMediaAuth(t *testing.T) {
	fake := &artworkFake{
		descriptor: media.Descriptor{TitleID: 7, Kind: media.KindPoster, Revision: 1,
			ClearEpoch: 1, State: media.StatePending, Variants: []media.DescriptorVariant{}},
	}
	fake.detail = library.MovieDetail{MovieSummary: library.MovieSummary{ID: 1, Name: "The Matrix"}}
	mux := http.NewServeMux()
	New(mux, fake)

	routes := []struct {
		target string
		right  string
	}{
		{"/libraries", auth.RightLibraryRead},
		{"/movies", auth.RightLibraryRead},
		{"/movies/1", auth.RightLibraryRead},
		{"/movies/wanted?libraryId=1&kind=missing", auth.RightLibraryRead},
		{"/artwork/7/poster", auth.RightLibraryRead},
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
		switch got := request(true, []string{route.right}).Code; got {
		case http.StatusUnauthorized, http.StatusForbidden:
			t.Errorf("%s with %q = %d, want the owning handler", route.target, route.right, got)
		}
	}
	if fake.calls == 0 {
		t.Error("artwork descriptor with library:read never reached the service")
	}
}
