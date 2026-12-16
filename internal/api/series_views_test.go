package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func seriesRequest2(t *testing.T, svc Service, method, path string, rights []string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	r := httptest.NewRequest(method, path, nil)
	if rights != nil {
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

type seriesDetailFake struct {
	fakeService
	gotDetail   library.SeriesDetailQuery
	gotEpisodes library.SeriesDetailQuery
}

func (s *seriesDetailFake) SeriesDetail(_ context.Context, q library.SeriesDetailQuery) (library.SeriesDetail, error) {
	s.gotDetail = q
	return library.SeriesDetail{
		TitleID: q.TitleID, Name: "Wanted Show", MetadataID: "tmdb:101",
		SlotID: 10, SlotLabel: "HD", Primary: true,
		Provider: "tmdb", ProviderID: "101", SourceState: "current",
		Seasons: []library.SeriesSeason{{Season: 1, Total: 2, Monitored: 2, Remaining: 2}},
		Cast:    []library.SeriesCastMember{},
	}, nil
}

func (s *seriesDetailFake) SeriesEpisodes(_ context.Context, q library.SeriesDetailQuery) (library.EpisodePage, error) {
	s.gotEpisodes = q
	name := "Pilot"
	return library.EpisodePage{
		Items: []library.SeriesEpisodeRow{{
			EpisodeID: 1, Season: 1, Number: 1, Name: &name,
			Air: library.Air{Precision: "unknown"}, Desired: true, Remaining: true, State: "unknown_air",
		}},
		Total: 1, SlotID: 10,
	}, nil
}

func TestSeriesSurfaceSchema(t *testing.T) {
	read := []string{auth.RightLibraryRead}
	svc := &seriesDetailFake{}
	w := seriesRequest2(t, svc, http.MethodGet, "/api/v1/series/7?slotId=10", read)
	if w.Code != http.StatusOK {
		t.Fatalf("detail status = %d; body %s", w.Code, w.Body.String())
	}
	var detail SeriesDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.TitleID != 7 || detail.ProviderID != "101" || len(detail.Seasons) != 1 || detail.CastKnown {
		t.Fatalf("detail = %+v", detail)
	}
	if svc.gotDetail.TitleID != 7 || svc.gotDetail.SlotID != 10 {
		t.Fatalf("query = %+v", svc.gotDetail)
	}
	w = seriesRequest2(t, svc, http.MethodGet, "/api/v1/series/7/episodes?slotId=10&season=1&limit=1", read)
	if w.Code != http.StatusOK {
		t.Fatalf("episodes status = %d; body %s", w.Code, w.Body.String())
	}
	var page SeriesEpisodePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Name == nil || *page.Items[0].Name != "Pilot" {
		t.Fatalf("page = %+v", page)
	}
	if svc.gotEpisodes.Season == nil || *svc.gotEpisodes.Season != 1 {
		t.Fatalf("episodes query season = %+v", svc.gotEpisodes)
	}
	// A principal without library:read is refused before the read.
	w = seriesRequest2(t, svc, http.MethodGet, "/api/v1/series/7", []string{auth.RightStatusRead})
	if w.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want 403; body %s", w.Code, w.Body.String())
	}
	// A service without the detail capability answers recovering, never a
	// fabricated detail.
	w = seriesRequest2(t, &seriesFakeService{}, http.MethodGet, "/api/v1/series/7", read)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unsupported status = %d, want 503; body %s", w.Code, w.Body.String())
	}
}
