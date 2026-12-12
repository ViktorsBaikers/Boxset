package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

type artworkFake struct {
	movieFake
	descriptor media.Descriptor
	err        error
	titleID    int64
	kind       media.Kind
	calls      int
}

func (f *artworkFake) ArtworkDescriptor(_ context.Context, titleID int64, kind media.Kind) (media.Descriptor, error) {
	f.calls++
	f.titleID, f.kind = titleID, kind
	return f.descriptor, f.err
}

func TestArtworkDescriptor(t *testing.T) {
	digest := strings.Repeat("a", 64)
	f := &artworkFake{descriptor: media.Descriptor{
		TitleID: 7, Kind: media.KindPoster, Revision: 3, ClearEpoch: 2, State: media.StateFinal,
		ThumbHash: "FfYC9Kh4eWePh4h3iIiPiPiIeA==", Fill: [3]uint8{200, 40, 90}, Ink: [3]uint8{236, 230, 218},
		Source: &media.DescriptorSource{Provider: "tmdb", ProviderID: "tmdb:603", SourceRevision: "rev-1",
			AttributionText: "The Movie Database (TMDB)", AttributionLinkID: "tmdb"},
		Variants: []media.DescriptorVariant{
			{Width: 200, Height: 300, Codec: media.CodecAVIF, RecipeVersion: 1, ContentSHA256: digest,
				URL: "/api/v1/artwork/7/poster/1-200.avif"},
			{Width: 400, Height: 600, Codec: media.CodecAVIF, RecipeVersion: 1, ContentSHA256: digest,
				URL: "/api/v1/artwork/7/poster/1-400.avif"},
		},
	}}
	mux := http.NewServeMux()
	New(mux, f)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})))
	}))
	t.Cleanup(ts.Close)
	var got ArtworkDescriptor
	if code := getJSON(t, ts.URL+"/api/v1/artwork/7/poster", &got); code != http.StatusOK {
		t.Fatalf("descriptor status = %d", code)
	}
	if f.titleID != 7 || f.kind != media.KindPoster {
		t.Fatalf("service saw title=%d kind=%v", f.titleID, f.kind)
	}
	if got.TitleID != "7" || got.Kind != "poster" || got.Revision != "3" || got.ClearEpoch != "2" ||
		got.State != "final" {
		t.Fatalf("descriptor = %+v", got)
	}
	if got.Source == nil || got.Source.Provider != "tmdb" || got.Source.ProviderID != "tmdb:603" ||
		got.Source.SourceRevision != "rev-1" || got.Source.AttributionText == "" {
		t.Fatalf("source = %+v", got.Source)
	}
	if len(got.Variants) != 2 || got.Variants[0].URL != "/api/v1/artwork/7/poster/1-200.avif" ||
		got.Variants[1].Width != 400 || got.Variants[0].Codec != "avif" || got.Variants[0].ContentSHA256 != digest {
		t.Fatalf("variants = %+v", got.Variants)
	}
	if got.Thumbhash != "FfYC9Kh4eWePh4h3iIiPiPiIeA==" || len(got.Fill) != 3 || got.Fill[0] != 200 || got.Fill[2] != 90 || len(got.Ink) != 3 || got.Ink[0] != 236 {
		t.Fatalf("evidence = thumbhash %q fill %v ink %v", got.Thumbhash, got.Fill, got.Ink)
	}
}

func TestArtworkAuthorization(t *testing.T) {
	f := &artworkFake{descriptor: media.Descriptor{TitleID: 7, Kind: media.KindPoster, Revision: 1,
		ClearEpoch: 1, State: media.StatePending, Variants: []media.DescriptorVariant{}}}
	mux := http.NewServeMux()
	New(mux, f)
	request := func(principal bool, rights []string, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if principal {
			r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if got := request(false, nil, Prefix+"/artwork/7/poster").Code; got != http.StatusUnauthorized {
		t.Errorf("anonymous descriptor = %d, want 401", got)
	}
	if got := request(true, []string{auth.RightStatusRead}, Prefix+"/artwork/7/poster").Code; got != http.StatusForbidden {
		t.Errorf("descriptor with an unrelated right = %d, want 403", got)
	}
	if f.calls != 0 {
		t.Fatalf("an unauthorized descriptor reached the service %d times", f.calls)
	}
	if got := request(true, []string{auth.RightLibraryRead}, Prefix+"/artwork/7/poster").Code; got != http.StatusOK {
		t.Errorf("descriptor with library:read = %d, want 200", got)
	}
	if got := request(true, []string{auth.RightLibraryRead}, Prefix+"/artwork/not-a-number/poster").Code; got != http.StatusUnprocessableEntity {
		t.Errorf("malformed descriptor identity = %d, want 422", got)
	}

	f.err = &media.ArtworkError{Reason: media.ReasonArtworkRights, Params: map[string]string{"reason": "rights_unavailable"}}
	w := request(true, []string{auth.RightLibraryRead}, Prefix+"/artwork/7/poster")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "rights_unavailable") {
		t.Fatalf("expired descriptor = %d %s", w.Code, w.Body.String())
	}
	f.err = &media.ArtworkError{Reason: media.ReasonArtworkStale}
	if got := request(true, []string{auth.RightLibraryRead}, Prefix+"/artwork/7/poster").Code; got != http.StatusConflict {
		t.Errorf("stale descriptor = %d, want 409", got)
	}
}
