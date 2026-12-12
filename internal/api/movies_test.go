package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

type movieFake struct {
	fakeService
	detail           library.MovieDetail
	libraries        []library.LibraryInfo
	list             []library.MovieSummary
	keyErr           error
	facts            metadata.MovieFacts
	added            library.AddMovieRequest
	tagged           string
	search           []metadata.SearchResult
	more             bool
	query            library.MovieQuery
	decision         decision.MovieDecision
	refreshErr       error
	refreshReq       metadata.MovieRefreshRequest
	eligibility      map[int64]string
	eligErr          error
	eligNil          bool
	addErr           error
	wantedPage       MoviePage
	wantedQuery      MovieWantedQuery
	searchCheckpoint SearchCheckpoint
	searchPage       SearchResultPage
	searchErr        error
	searchTitleID    int64
	searchReq        SearchMovieRequest
	searchCalls      int
	pageTitleID      int64
	pageSearchID     int64
	pageQuery        SearchPageQuery
}

func (f *movieFake) ListLibraries(context.Context) ([]library.LibraryInfo, error) {
	return f.libraries, nil
}

func (f *movieFake) ListMovies(_ context.Context, q library.MovieQuery) ([]library.MovieSummary, int64, bool, error) {
	f.query = q
	return f.list, int64(len(f.list)), f.more, nil
}

func (f *movieFake) ListWantedMovies(_ context.Context, _ auth.Actor, q MovieWantedQuery) (MoviePage, error) {
	f.wantedQuery = q
	return f.wantedPage, nil
}
func (f *movieFake) SearchMovieReleases(_ context.Context, _ auth.Actor, titleID int64, req SearchMovieRequest) (SearchCheckpoint, error) {
	f.searchTitleID = titleID
	f.searchReq = req
	f.searchCalls++
	return f.searchCheckpoint, f.searchErr
}

func (f *movieFake) GetMovieSearch(_ context.Context, _ auth.Actor, titleID, searchID int64, q SearchPageQuery) (SearchResultPage, error) {
	f.pageTitleID, f.pageSearchID = titleID, searchID
	f.pageQuery = q
	return f.searchPage, f.searchErr
}

func (f *movieFake) AddMovie(_ context.Context, req library.AddMovieRequest) (library.MovieDetail, error) {
	f.added = req
	if f.addErr != nil {
		return library.MovieDetail{}, f.addErr
	}
	return f.detail, nil
}

func (f *movieFake) MovieDetail(context.Context, int64) (library.MovieDetail, error) {
	return f.detail, nil
}

func (f *movieFake) MovieDecision(context.Context, int64) (decision.MovieDecision, error) {
	if f.decision.PassID == 0 {
		return decision.MovieDecision{}, decision.ErrNoDecision
	}
	return f.decision, nil
}
func (f *movieFake) TagMovie(_ context.Context, _ int64, name string) (library.MovieTag, error) {
	f.tagged = name
	return library.MovieTag{ID: 1, Name: name}, nil
}
func (f *movieFake) UntagMovie(context.Context, int64, string) error { return nil }
func (f *movieFake) DeleteUnusedTag(context.Context, string) error   { return nil }
func (f *movieFake) MetadataStatus(context.Context) (metadata.KeyStatus, error) {
	return metadata.KeyStatus{Configured: true, Masked: "••••abcd", Source: "stored"}, nil
}
func (f *movieFake) SaveMetadataKey(context.Context, string) (metadata.KeyStatus, error) {
	if f.keyErr != nil {
		return metadata.KeyStatus{}, f.keyErr
	}
	return metadata.KeyStatus{Configured: true, Masked: "••••abcd", Source: "stored"}, nil
}
func (f *movieFake) SearchMovies(context.Context, string) ([]metadata.SearchResult, error) {
	return f.search, nil
}
func (f *movieFake) MovieFacts(context.Context, int64) (metadata.MovieFacts, error) {
	if f.keyErr != nil {
		return metadata.MovieFacts{}, f.keyErr
	}
	return f.facts, nil
}

func (f *movieFake) RefreshMovie(_ context.Context, req metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error) {
	f.refreshReq = req
	if f.refreshErr != nil {
		return metadata.MovieRefreshResult{}, f.refreshErr
	}
	return metadata.MovieRefreshResult{TitleID: req.TitleID, State: "known", Revision: 2, Eligibility: "current"}, nil
}

func (f *movieFake) MovieEligibility(_ context.Context, ids []int64) (map[int64]string, error) {
	if f.eligErr != nil {
		return nil, f.eligErr
	}
	if f.eligNil {
		return nil, nil
	}
	if f.eligibility == nil {
		eligible := make(map[int64]string, len(ids))
		for _, id := range ids {
			eligible[id] = ""
		}
		return eligible, nil
	}
	eligible := make(map[int64]string, len(ids))
	for _, id := range ids {
		if reason, ok := f.eligibility[id]; ok {
			eligible[id] = reason
		}
	}
	return eligible, nil
}

func movieServer(t *testing.T, svc *movieFake, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, url string, target any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if target != nil {
		if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func summary(name string) library.MovieSummary {
	return library.MovieSummary{ID: 7, Name: name, MetadataState: "known", Revision: 1, SlotID: 9,
		Profile: "HD-1080p", Monitored: true, MediaState: "missing"}
}

func TestMovieReadProjection(t *testing.T) {
	// A healthy eligible name is served without an unavailable reason, and the
	// detail carries its independent files, quality, history, tags and why.
	absent := summary("")
	absent.NameUnavailableReason = "source_unavailable"
	absent.MetadataState = "stale"
	f := &movieFake{detail: library.MovieDetail{
		MovieSummary: absent,
		Files:        []library.MovieFile{{ID: 3, RootKey: "movies", RelativePath: "The Matrix (1999)/The Matrix.mkv", SizeBytes: 1000, Quality: "Bluray-1080p", Edition: "Extended", ReleaseGroup: "GRP"}},
		History:      []library.MovieHistoryEntry{{ID: 4, Kind: "added", Detail: "publisher=603", CreatedAt: 1}},
		Tags:         []library.MovieTag{{ID: 5, Name: "rewatch", CreatedAt: 1}},
	}}
	f.decision = decision.MovieDecision{PassID: 11, Kind: "release", TitleID: 7, SlotID: 9, CommittedAt: 2,
		Candidates: []decision.WhyCandidate{{ReleaseRef: "ref-a", Outcome: "accepted", DecisionType: "allowed", DecisionCode: "accepted"}},
		Traces:     []decision.WhyTrace{{Ordinal: 1, SpecType: "allowed", Outcome: "accept", Code: "quality_allowed", Detail: "{}"}},
	}
	ts := movieServer(t, f, auth.RightLibraryRead)
	var got MovieDetail
	if code := getJSON(t, ts.URL+"/api/v1/movies/7", &got); code != http.StatusOK {
		t.Fatalf("detail status = %d", code)
	}
	if got.NameUnavailableReason != "source_unavailable" || got.Name != "" || got.MediaState != "missing" || got.Revision != 1 {
		t.Fatalf("detail = %+v", got.Movie)
	}
	if len(got.Files) != 1 || got.Files[0].Quality != "Bluray-1080p" || got.Files[0].Edition != "Extended" || got.Files[0].ReleaseGroup != "GRP" {
		t.Fatalf("files = %+v", got.Files)
	}
	if len(got.History) != 1 || got.History[0].Detail != "publisher=603" {
		t.Fatalf("history = %+v", got.History)
	}
	if len(got.Tags) != 1 || got.Tags[0].Name != "rewatch" {
		t.Fatalf("tags = %+v", got.Tags)
	}
	if len(got.Reasons) == 0 || !slices.Contains(got.Reasons, MovieReasonSourceUnavailable) || !slices.Contains(got.Reasons, MovieReasonMetadataStale) || !slices.Contains(got.Reasons, MovieReasonMediaMissing) {
		t.Fatalf("reasons = %+v", got.Reasons)
	}
	if got.Decision == nil || got.Decision.PassID != 11 || len(got.Decision.Candidates) != 1 || got.Decision.Candidates[0].ReleaseRef != "ref-a" || len(got.Decision.Traces) != 1 || got.Decision.Traces[0].Code != "quality_allowed" {
		t.Fatalf("decision = %+v", got.Decision)
	}

	// Each absent-name cause is served as both the scalar and the Reasons entry.
	for _, cause := range []MovieReason{MovieReasonSourceUnavailable, MovieReasonRightsUnavailable, MovieReasonIdentityConflict} {
		absent := summary("")
		absent.NameUnavailableReason = string(cause)
		f := &movieFake{detail: library.MovieDetail{MovieSummary: absent}}
		ts := movieServer(t, f, auth.RightLibraryRead)
		var body MovieDetail
		if code := getJSON(t, ts.URL+"/api/v1/movies/7", &body); code != http.StatusOK {
			t.Fatalf("%s absent detail status = %d", cause, code)
		}
		if body.NameUnavailableReason != string(cause) || !slices.Contains(body.Reasons, cause) {
			t.Fatalf("%s absent detail = %+v reasons %+v", cause, body.Movie, body.Reasons)
		}
	}

	// A present eligible name is served without an unavailable reason, in the
	// scalar and in Reasons, even when a stale cause survives on the stored row.
	for _, cause := range []MovieReason{MovieReasonSourceUnavailable, MovieReasonRightsUnavailable, MovieReasonIdentityConflict} {
		healthy := summary("The Matrix")
		healthy.NameUnavailableReason = string(cause)
		h := &movieFake{detail: library.MovieDetail{MovieSummary: healthy}}
		healthyServer := movieServer(t, h, auth.RightLibraryRead)
		var healthyBody MovieDetail
		if code := getJSON(t, healthyServer.URL+"/api/v1/movies/7", &healthyBody); code != http.StatusOK {
			t.Fatalf("%s healthy detail status = %d", cause, code)
		}
		if healthyBody.Name != "The Matrix" || healthyBody.NameUnavailableReason != "" || slices.Contains(healthyBody.Reasons, cause) {
			t.Fatalf("%s healthy detail = %+v reasons %+v, want a name and no name cause", cause, healthyBody.Movie, healthyBody.Reasons)
		}
	}
}

// TestReleaseIdentityConsumer proves the movie read consumer keeps two
// same-name titles separate by ID, projects an identity-review decision without
// inventing an accepted release, and requires the read right before disclosure.
func TestReleaseIdentityConsumer(t *testing.T) {
	first := summary("The Matrix")
	first.ID = 7
	second := summary("The Matrix")
	second.ID = 8
	first.NameUnavailableReason = ""
	f := &movieFake{
		list:   []library.MovieSummary{first, second},
		detail: library.MovieDetail{MovieSummary: first},
	}
	f.decision = decision.MovieDecision{
		PassID: 21, Kind: "release", TitleID: 7, SlotID: 9, CommittedAt: 3,
		Candidates: []decision.WhyCandidate{{ReleaseRef: "tmdb-603", Outcome: "review", DecisionType: "allowed", DecisionCode: "identity_conflict"}},
		Traces:     []decision.WhyTrace{{Ordinal: 1, Subject: "tmdb-603", SpecType: "allowed", Outcome: "review", Code: "identity_conflict", Detail: `{"reason":"two ids disagree"}`}},
	}
	ts := movieServer(t, f, auth.RightLibraryRead)
	var page MoviePage
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}
	if len(page.Items) != 2 || page.Items[0].Name != page.Items[1].Name || page.Items[0].ID == page.Items[1].ID {
		t.Fatalf("same-name titles = %+v, want two distinct ids", page.Items)
	}

	var detail MovieDetail
	if code := getJSON(t, ts.URL+"/api/v1/movies/7", &detail); code != http.StatusOK {
		t.Fatalf("detail status = %d", code)
	}
	if detail.Decision == nil || len(detail.Decision.Candidates) != 1 ||
		detail.Decision.Candidates[0].Outcome != "review" ||
		detail.Decision.Candidates[0].DecisionCode != "identity_conflict" ||
		len(detail.Decision.Traces) != 1 || detail.Decision.Traces[0].Outcome != "review" {
		t.Fatalf("identity decision = %+v", detail.Decision)
	}

	denied := movieServer(t, f, auth.RightStatusRead)
	resp, err := http.Get(denied.URL + "/api/v1/movies/7")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("detail without library:read = %d, want 403", resp.StatusCode)
	}
}

// TestListLibrariesWire proves the add flow's library choice is a real body,
// not an empty placeholder.
func TestListLibrariesWire(t *testing.T) {
	f := &movieFake{libraries: []library.LibraryInfo{{ID: 7, Name: "Movies"}}}
	ts := movieServer(t, f, auth.RightLibraryRead)
	var got []Library
	if code := getJSON(t, ts.URL+"/api/v1/libraries", &got); code != http.StatusOK || len(got) != 1 || got[0].ID != 7 || got[0].Name != "Movies" {
		t.Fatalf("libraries = %d %+v", code, got)
	}
}

func TestMovieListAndAddWire(t *testing.T) {
	f := &movieFake{
		list:   []library.MovieSummary{summary("The Matrix")},
		detail: library.MovieDetail{MovieSummary: summary("The Matrix")},
		facts:  metadata.MovieFacts{TMDBID: 603, Title: "The Matrix"},
	}
	ts := movieServer(t, f, auth.RightLibraryRead, auth.RightLibraryManage)
	var page MoviePage
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK || len(page.Items) != 1 || page.Total != 1 {
		t.Fatalf("list = %d %+v", code, page)
	}
	if page.Next != nil {
		t.Fatalf("next on a complete page = %v", *page.Next)
	}
	f.more = true
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK || page.Next == nil || *page.Next != 7 {
		t.Fatalf("paged list = %d %+v, want next 7", code, page)
	}
	body := `{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true}`
	resp, err := http.Post(ts.URL+"/api/v1/movies", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add status = %d", resp.StatusCode)
	}
	if f.added.Facts.TMDBID != 603 || f.added.Profile != "HD-1080p" || !f.added.Monitored {
		t.Fatalf("add request = %+v", f.added)
	}
}

// TestWanted proves the registered Wanted operation is a typed page: exact
// lower query, full total, collection revision, opaque continuation and the
// route's own refusals. The literal route must answer before /movies/{id}.
func TestWanted(t *testing.T) {
	next := EncodeWantedCursor(1, MovieWantedMissing, 1, decision.MovieWantedTarget{TitleID: 7, SlotID: 9})
	f := &movieFake{wantedPage: MoviePage{
		Items: []Movie{{ID: 7, Name: "The Matrix", MetadataState: "known", Revision: 1, SlotID: 9,
			Profile: "HD-1080p", Monitored: true, MediaState: "missing"}},
		Total: 2, CollectionRevision: 4, Changed: true, NextCursor: &next,
	}}
	ts := movieServer(t, f, auth.RightLibraryRead)

	var page MoviePage
	if code := getJSON(t, ts.URL+"/api/v1/movies/wanted?libraryId=1&kind=missing&limit=1", &page); code != http.StatusOK {
		t.Fatalf("wanted status = %d", code)
	}
	if f.wantedQuery.LibraryID != 1 || f.wantedQuery.Kind != MovieWantedMissing || f.wantedQuery.Limit != 1 || f.wantedQuery.After != nil {
		t.Fatalf("wanted query = %+v", f.wantedQuery)
	}
	if len(page.Items) != 1 || page.Items[0].ID != 7 || page.Total != 2 || page.CollectionRevision != 4 || !page.Changed || page.NextCursor == nil {
		t.Fatalf("wanted page = %+v", page)
	}

	if code := getJSON(t, ts.URL+"/api/v1/movies/wanted?libraryId=1&kind=missing&limit=1&cursor="+*page.NextCursor, &page); code != http.StatusOK {
		t.Fatalf("continuation status = %d", code)
	}
	if f.wantedQuery.After == nil || f.wantedQuery.After.TitleID != 7 || f.wantedQuery.After.SlotID != 9 {
		t.Fatalf("continuation after = %+v", f.wantedQuery.After)
	}

	for _, target := range []string{
		"/api/v1/movies/wanted?libraryId=1&kind=missing&cursor=not-base64",
	} {
		resp, err := http.Get(ts.URL + target)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", target, resp.StatusCode)
		}
	}
	resp, err := http.Get(ts.URL + "/api/v1/movies/wanted?libraryId=1&kind=cutoff_unmet&limit=1&cursor=" + *page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("query-mismatched cursor = %d, want 409", resp.StatusCode)
	}
	for _, target := range []string{
		"/api/v1/movies/wanted?kind=missing",
		"/api/v1/movies/wanted?libraryId=1&kind=other",
	} {
		resp, err := http.Get(ts.URL + target)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s = %d, want 422", target, resp.StatusCode)
		}
	}

	denied := movieServer(t, f, auth.RightStatusRead)
	resp, err = http.Get(denied.URL + "/api/v1/movies/wanted?libraryId=1&kind=missing")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wanted without library:read = %d, want 403", resp.StatusCode)
	}
}

// TestMovieListFilters proves the four REQ-006 filters reach the service from the
// HTTP query, and an omitted filter applies none.
func TestMovieListFilters(t *testing.T) {
	f := &movieFake{list: []library.MovieSummary{summary("The Matrix")}}
	ts := movieServer(t, f, auth.RightLibraryRead)
	if code := getJSON(t, ts.URL+"/api/v1/movies?monitored=true&missing=true&onDisk=true&downloading=true", nil); code != http.StatusOK {
		t.Fatalf("filtered list status = %d", code)
	}
	if f.query.Monitored == nil || !*f.query.Monitored || !f.query.Missing || !f.query.OnDisk || !f.query.Downloading {
		t.Fatalf("query filters = %+v, want all four set", f.query)
	}
	if code := getJSON(t, ts.URL+"/api/v1/movies", nil); code != http.StatusOK {
		t.Fatalf("unfiltered list status = %d", code)
	}
	if f.query.Monitored != nil || f.query.Missing || f.query.OnDisk || f.query.Downloading {
		t.Fatalf("query without filters = %+v, want none set", f.query)
	}
}

func TestMediaDecimalWire(t *testing.T) {
	const big = int64(9007199254740993) // 2^53 + 1
	s := summary("The Matrix")
	s.ID = big
	s.SizeBytes = big
	f := &movieFake{detail: library.MovieDetail{MovieSummary: s}}
	ts := movieServer(t, f, auth.RightLibraryRead)
	resp, err := http.Get(ts.URL + "/api/v1/movies/" + strconv.FormatInt(big, 10))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	// Identity and byte counts stay exact decimal64 tokens, never rounded through
	// a float or coerced to a string with a different meaning.
	for _, key := range []string{"id", "sizeBytes"} {
		number, ok := raw[key].(json.Number)
		if !ok || number.String() != "9007199254740993" {
			t.Fatalf("%s = %#v, want exact json.Number 9007199254740993", key, raw[key])
		}
	}
}

func TestMetadataKeyRefusals(t *testing.T) {
	f := &movieFake{}
	ts := movieServer(t, f, auth.RightProvidersManage)
	body := `{"key":"0123456789abcdef0123456789abcdef"}`
	req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/settings/metadata", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid key status = %d", resp.StatusCode)
	}
	if saved["masked"] != "••••abcd" || saved["key"] != nil || strings.Contains(fmt.Sprint(saved), "0123456789abcdef") {
		t.Fatalf("saved metadata body = %v, want only the mask", saved)
	}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{metadata.ErrKeyInvalid, "metadata_key_invalid"},
		{metadata.ErrKeyMissing, "metadata_key_missing"},
		{metadata.ErrKeyUnreadable, "metadata_key_unreadable"},
	} {
		f.keyErr = tc.err
		req, _ = http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/settings/metadata", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var problem map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if problem["code"] != tc.code {
			t.Fatalf("%v body code = %v, want %s", tc.err, problem, tc.code)
		}
	}
}

func TestMovieRefreshHandlerStatuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		body   string
		status int
		code   string
	}{
		{"accepted", nil, `{"expectedRevision":3}`, http.StatusOK, ""},
		{"stale_revision", metadata.ErrStaleRefresh, `{"expectedRevision":3}`, http.StatusConflict, "refresh_stale"},
		{"rights_unavailable", metadata.ErrRightsUnavailable, `{"expectedRevision":3}`, http.StatusGone, "rights_unavailable"},
		{"missing_movie", metadata.ErrNotFound, `{"expectedRevision":3}`, http.StatusNotFound, "movie_not_found"},
		{"provider_outage", metadata.ErrProvider, `{"expectedRevision":3}`, http.StatusBadGateway, "upstream_unavailable"},
		{"missing_key", metadata.ErrKeyMissing, `{"expectedRevision":3}`, http.StatusConflict, "metadata_key_missing"},
		{"invalid_key", metadata.ErrKeyInvalid, `{"expectedRevision":3}`, http.StatusUnprocessableEntity, "metadata_key_invalid"},
		{"unreadable_key", metadata.ErrKeyUnreadable, `{"expectedRevision":3}`, http.StatusConflict, "metadata_key_unreadable"},
		{"truncated_body", nil, `{`, http.StatusBadRequest, "body_invalid"},
		{"wrong_type", nil, `{"expectedRevision":"x"}`, http.StatusUnprocessableEntity, "validation_failed"},
		{"negative_revision", nil, `{"expectedRevision":-1}`, http.StatusUnprocessableEntity, "validation_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &movieFake{refreshErr: tc.err}
			ts := movieServer(t, f, auth.RightLibraryManage)
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/movies/7/refresh", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tc.status {
				t.Fatalf("%s status = %d, want %d", tc.name, resp.StatusCode, tc.status)
			}
			if tc.code != "" {
				var problem map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
					t.Fatal(err)
				}
				if problem["code"] != tc.code {
					t.Fatalf("%s code = %v, want %s", tc.name, problem["code"], tc.code)
				}
			}
			if tc.err == nil && tc.status == http.StatusOK {
				var result MovieRefreshResult
				if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
					t.Fatal(err)
				}
				if result.TitleID != 7 || result.Revision != 2 {
					t.Fatalf("accepted refresh = %+v", result)
				}
			}
			if tc.status == http.StatusBadRequest || tc.status == http.StatusUnprocessableEntity && tc.err == nil {
				return
			}
			if f.refreshReq.TitleID != 7 || f.refreshReq.ExpectedRevision != 3 {
				t.Fatalf("refresh request = %+v", f.refreshReq)
			}
		})
	}
}

func TestMovieRefreshRejectsOversizeBody(t *testing.T) {
	f := &movieFake{}
	ts := movieServer(t, f, auth.RightLibraryManage)
	body := `{"pad":"` + strings.Repeat("x", ingest.MaxJSONBytes+2) + `"}`
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/movies/7/refresh", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize refresh = %d, want 413", resp.StatusCode)
	}
	var problem map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatal(err)
	}
	if problem["code"] != "body_too_large" {
		t.Fatalf("oversize code = %v", problem["code"])
	}
	if f.refreshReq.TitleID != 0 {
		t.Fatalf("oversize body reached the service: %+v", f.refreshReq)
	}
}

// TestAddMovieWithholdsUnavailableResponse proves the add echo uses the same
// eligibility projection as a later read and maps a closed source window to 410.
func TestAddMovieWithholdsUnavailableResponse(t *testing.T) {
	added := summary("The Matrix")
	f := &movieFake{
		detail:      library.MovieDetail{MovieSummary: added},
		facts:       metadata.MovieFacts{TMDBID: 603, Title: "The Matrix"},
		eligibility: map[int64]string{7: "rights_unavailable"},
	}
	ts := movieServer(t, f, auth.RightLibraryRead, auth.RightLibraryManage)
	body := `{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true}`
	resp, err := http.Post(ts.URL+"/api/v1/movies", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add status = %d", resp.StatusCode)
	}
	var detail MovieDetail
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != "" || detail.NameUnavailableReason != "rights_unavailable" || detail.PosterPath != "" ||
		!slices.Contains(detail.Reasons, MovieReasonRightsUnavailable) {
		t.Fatalf("add echo = %+v reasons %+v", detail.Movie, detail.Reasons)
	}

	f.addErr = metadata.ErrRightsUnavailable
	resp, err = http.Post(ts.URL+"/api/v1/movies", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("closed-window add = %d, want 410", resp.StatusCode)
	}
	var problem map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatal(err)
	}
	if problem["code"] != "rights_unavailable" {
		t.Fatalf("closed-window add code = %v", problem["code"])
	}
}

func TestMovieReadFailsClosedWithoutEligibility(t *testing.T) {
	// A non-nil page that omits the row's key cannot prove eligibility, so it
	// withholds instead of serving unchecked provider content.
	listed := summary("The Matrix")
	f := &movieFake{
		list:        []library.MovieSummary{listed},
		detail:      library.MovieDetail{MovieSummary: listed},
		eligibility: map[int64]string{8: ""},
	}
	ts := movieServer(t, f, auth.RightLibraryRead)
	var page MoviePage
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}
	if got := page.Items[0]; got.Name != "" || got.NameUnavailableReason != "source_unavailable" ||
		got.PosterPath != "" || got.MetadataState != "unavailable" {
		t.Fatalf("missing eligibility row = %+v", got)
	}

	// A nil map carries no key at all, so the row is withheld as absent.
	f.eligNil = true
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK {
		t.Fatalf("nil eligibility status = %d", code)
	}
	if got := page.Items[0]; got.Name != "" || got.NameUnavailableReason != "source_unavailable" {
		t.Fatalf("nil eligibility row = %+v", got)
	}

	// An eligibility read failure is a service failure, never a silent serve.
	f.eligNil = false
	f.eligErr = errors.New("read failed")
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusServiceUnavailable {
		t.Fatalf("eligibility failure status = %d, want 503", code)
	}
}

func TestExpiredProviderFieldsAreWithheldAtRead(t *testing.T) {
	expired := summary("The Matrix")
	year := 1999
	expired.Year = &year
	expired.Overview = "A hacker."
	expired.PosterPath = "/matrix.jpg"
	healthy := summary("Arrival")
	healthy.ID = 8
	f := &movieFake{
		list: []library.MovieSummary{expired, healthy},
		detail: library.MovieDetail{
			MovieSummary: expired,
			Files:        []library.MovieFile{{ID: 3, RootKey: "movies", RelativePath: "The Matrix (1999)/The Matrix.mkv", SizeBytes: 1000, Quality: "Bluray-1080p"}},
			History:      []library.MovieHistoryEntry{{ID: 4, Kind: "added", Detail: "publisher=603", CreatedAt: 1}},
		},
		eligibility: map[int64]string{7: "rights_unavailable", 8: ""},
	}
	ts := movieServer(t, f, auth.RightLibraryRead)

	var page MoviePage
	if code := getJSON(t, ts.URL+"/api/v1/movies", &page); code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}
	if len(page.Items) != 2 {
		t.Fatalf("list = %+v", page.Items)
	}
	got := page.Items[0]
	if got.Name != "" || got.NameUnavailableReason != "rights_unavailable" || got.Year != nil ||
		got.Overview != "" || got.PosterPath != "" || got.MetadataState != "unavailable" {
		t.Fatalf("expired list row = %+v", got)
	}
	if page.Items[1].Name != "Arrival" || page.Items[1].MetadataState != "known" {
		t.Fatalf("eligible list row = %+v", page.Items[1])
	}

	var detail MovieDetail
	if code := getJSON(t, ts.URL+"/api/v1/movies/7", &detail); code != http.StatusOK {
		t.Fatalf("detail status = %d", code)
	}
	if detail.Name != "" || detail.PosterPath != "" || detail.MetadataState != "unavailable" ||
		!slices.Contains(detail.Reasons, MovieReasonRightsUnavailable) {
		t.Fatalf("expired detail = %+v", detail.Movie)
	}
	if len(detail.Files) != 1 || detail.Files[0].RelativePath == "" || len(detail.History) != 1 || detail.History[0].Detail != "publisher=603" {
		t.Fatalf("independent detail state did not survive expiry: files=%+v history=%+v", detail.Files, detail.History)
	}
	if len(detail.Reasons) > 0 && slices.Contains(detail.Reasons, MovieReasonSourceUnavailable) {
		t.Fatalf("expired detail kept the source reason: %+v", detail.Reasons)
	}

	f.eligibility[7] = "source_unavailable"
	detail = MovieDetail{}
	if code := getJSON(t, ts.URL+"/api/v1/movies/7", &detail); code != http.StatusOK {
		t.Fatalf("source-unavailable detail status = %d", code)
	}
	if detail.NameUnavailableReason != "source_unavailable" || !slices.Contains(detail.Reasons, MovieReasonSourceUnavailable) {
		t.Fatalf("source-unavailable detail = %+v reasons %+v", detail.Movie, detail.Reasons)
	}

	f.eligibility[7] = ""
	detail = MovieDetail{}
	if code := getJSON(t, ts.URL+"/api/v1/movies/7", &detail); code != http.StatusOK {
		t.Fatalf("restored detail status = %d", code)
	}
	if detail.Name != "The Matrix" || detail.PosterPath != "/matrix.jpg" || detail.Year == nil || *detail.Year != 1999 {
		t.Fatalf("restored detail = %+v", detail.Movie)
	}
}

// TestAutomaticSearchWire proves the served automatic-search operations carry
// the checkpoint and result page shapes, bind the page cursor to its search,
// and refuse a foreign continuation.
func TestAutomaticSearchWire(t *testing.T) {
	f := &movieFake{
		searchCheckpoint: SearchCheckpoint{
			ID: 5, Revision: 3, State: "partial", Outcome: "partial",
			CompletedQueries: 1, TotalQueries: 2, Searches: []int64{5, 6},
			Queries: []QueryCheckpoint{
				{QueryID: 11, SearchID: 5, SourceID: 2, State: "complete", ResultCount: 1},
				{QueryID: 12, SearchID: 6, SourceID: 3, State: "unavailable", Reason: "feed_malformed"},
			},
		},
		searchPage: SearchResultPage{
			SearchID: 5, Revision: 3, Total: 1,
			Items: []ReleaseSummary{{ID: 21, SourceID: 2, SearchID: 5, QueryID: 11, Key: "g-1", Name: "Good.Movie.2024.1080p", Protocol: "usenet"}},
		},
	}
	f.searchPage.Checkpoint = f.searchCheckpoint
	mux := http.NewServeMux()
	New(mux, f)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithActor(r.Context(), auth.Actor{})
		ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryManage}})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer ts.Close()
	post := func(body string) (int, SearchCheckpoint) {
		resp, err := http.Post(ts.URL+"/api/v1/movies/7/search", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var checkpoint SearchCheckpoint
		if resp.StatusCode == http.StatusAccepted {
			if err := json.NewDecoder(resp.Body).Decode(&checkpoint); err != nil {
				t.Fatal(err)
			}
		}
		return resp.StatusCode, checkpoint
	}
	code, checkpoint := post(`{"slotId":9,"mode":"automatic","expectedRevision":4,"requestId":"0123456789abcdef0123456789abcdef"}`)
	if code != http.StatusAccepted || checkpoint.ID != 5 || checkpoint.State != "partial" || checkpoint.Outcome != "partial" || len(checkpoint.Queries) != 2 || checkpoint.Queries[1].State != "unavailable" {
		t.Fatalf("search wire = %d %+v", code, checkpoint)
	}
	if f.searchTitleID != 7 || f.searchReq.SlotID != 9 || f.searchReq.Mode != "automatic" || f.searchReq.ExpectedRevision != 4 || f.searchReq.RequestID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("service request = title %d %+v", f.searchTitleID, f.searchReq)
	}
	if code, _ := post(`{"mode":"interactive","requestId":"0123456789abcdef0123456789abcdef"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("interactive mode on the automatic operation = %d, want 422", code)
	}
	var page SearchResultPage
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5", &page); code != http.StatusOK {
		t.Fatalf("search page status = %d", code)
	}
	if page.SearchID != 5 || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Name != "Good.Movie.2024.1080p" || page.Checkpoint.State != "partial" {
		t.Fatalf("search page = %+v", page)
	}
	if f.pageTitleID != 7 || f.pageSearchID != 5 || f.pageQuery.Offset != 0 {
		t.Fatalf("page service call = title %d search %d %+v", f.pageTitleID, f.pageSearchID, f.pageQuery)
	}
	cursor := EncodeSearchCursor(5, 7, 3, 1)
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5?cursor="+cursor, &page); code != http.StatusOK || f.pageQuery.Offset != 1 {
		t.Fatalf("continuation = %d offset %d, want 200/1", code, f.pageQuery.Offset)
	}
	foreign := EncodeSearchCursor(6, 7, 3, 1)
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5?cursor="+foreign, nil); code != http.StatusConflict {
		t.Fatalf("foreign cursor = %d, want 409 cursor_stale", code)
	}
	foreignTitle := EncodeSearchCursor(5, 8, 3, 1)
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5?cursor="+foreignTitle, nil); code != http.StatusConflict {
		t.Fatalf("foreign-title cursor = %d, want 409 cursor_stale", code)
	}
	forged := EncodeSearchCursor(5, 7, 0, 1)
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5?cursor="+forged, nil); code != http.StatusConflict {
		t.Fatalf("forged zero-revision cursor = %d, want 409 cursor_stale", code)
	}
	forgedAtStart := EncodeSearchCursor(5, 7, 0, 0)
	if code := getJSON(t, ts.URL+"/api/v1/movies/7/searches/5?cursor="+forgedAtStart, nil); code != http.StatusConflict {
		t.Fatalf("forged zero-revision offset-0 cursor = %d, want 409 cursor_stale", code)
	}
}

// TestSearchOnAddRunsAutomaticSearch proves search-on-add runs the automatic
// search exactly once for a monitored add and never for an unmonitored one.
func TestSearchOnAddRunsAutomaticSearch(t *testing.T) {
	f := &movieFake{
		detail:      library.MovieDetail{MovieSummary: summary("The Matrix")},
		facts:       metadata.MovieFacts{TMDBID: 603, Title: "The Matrix"},
		eligibility: map[int64]string{7: "current"},
		searchCheckpoint: SearchCheckpoint{
			ID: 5, Revision: 1, State: "complete", Outcome: "results",
			CompletedQueries: 1, TotalQueries: 1, Searches: []int64{5},
			Queries: []QueryCheckpoint{{QueryID: 11, SearchID: 5, SourceID: 2, State: "complete", ResultCount: 1}},
		},
	}
	mux := http.NewServeMux()
	New(mux, f)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithActor(r.Context(), auth.Actor{})
		ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	post := func(body string) int {
		t.Helper()
		resp, err := http.Post(ts.URL+"/api/v1/movies", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	if code := post(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true,"searchOnAdd":true}`); code != http.StatusCreated {
		t.Fatalf("monitored search-on-add status = %d, want 201", code)
	}
	if f.searchCalls != 1 || f.searchTitleID != 7 || f.searchReq.Mode != "automatic" || len(f.searchReq.RequestID) != 32 {
		t.Fatalf("search-on-add calls = %d title %d req %+v, want exactly one automatic run", f.searchCalls, f.searchTitleID, f.searchReq)
	}
	if code := post(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":false,"searchOnAdd":true}`); code != http.StatusCreated {
		t.Fatalf("unmonitored search-on-add status = %d, want 201", code)
	}
	if f.searchCalls != 1 {
		t.Fatalf("search calls after unmonitored add = %d, want still 1 (no run)", f.searchCalls)
	}
	if code := post(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true,"searchOnAdd":false}`); code != http.StatusCreated {
		t.Fatalf("monitored no-search-on-add status = %d, want 201", code)
	}
	if f.searchCalls != 1 {
		t.Fatalf("search calls after searchOnAdd=false add = %d, want still 1 (no run)", f.searchCalls)
	}
	if code := post(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","searchOnAdd":true}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("omitted-monitored search-on-add status = %d, want 422 (monitored is required, never defaults into a run)", code)
	}
	if f.searchCalls != 1 {
		t.Fatalf("search calls after omitted-monitored add = %d, want still 1 (no run)", f.searchCalls)
	}
	if code := post(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true}`); code != http.StatusCreated {
		t.Fatalf("omitted-searchOnAdd monitored status = %d, want 201", code)
	}
	if f.searchCalls != 1 {
		t.Fatalf("search calls after omitted-searchOnAdd add = %d, want still 1 (no run)", f.searchCalls)
	}
}

// TestSearchOnAddRefusalIsVisible proves a refused automatic search still
// commits the add (201) but carries the typed refusal code in the body.
func TestSearchOnAddRefusalIsVisible(t *testing.T) {
	f := &movieFake{
		detail:      library.MovieDetail{MovieSummary: summary("The Matrix")},
		facts:       metadata.MovieFacts{TMDBID: 603, Title: "The Matrix"},
		eligibility: map[int64]string{7: "current"},
		searchErr:   NewProblem(http.StatusTooManyRequests, "budget_exhausted"),
	}
	mux := http.NewServeMux()
	New(mux, f)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithActor(r.Context(), auth.Actor{})
		ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	resp, err := http.Post(ts.URL+"/api/v1/movies", "application/json", strings.NewReader(`{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true,"searchOnAdd":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refused search-on-add status = %d, want 201 (the add committed)", resp.StatusCode)
	}
	var body struct {
		SearchOnAddRefused string `json:"searchOnAddRefused"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.SearchOnAddRefused != "budget_exhausted" {
		t.Fatalf("searchOnAddRefused = %q, want budget_exhausted", body.SearchOnAddRefused)
	}
	if f.searchCalls != 1 {
		t.Fatalf("search calls = %d, want 1", f.searchCalls)
	}
}
