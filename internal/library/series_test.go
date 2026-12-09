package library_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	seriesReadT0   = int64(1700000000)
	seriesRef      = "tmdb_season_fixture"
	seriesPageBody = `{"id":401,"season_number":2,"episodes":[{"id":202,"show_id":101,"season_number":2,"episode_number":4},{"id":201,"show_id":101,"season_number":2,"episode_number":3,"air_date":"2026-11-07"}]}`
	seriesTestKey  = "0123456789abcdef0123456789abcdef"
	seriesSourceID = "series:101:season:2"
)

func seriesRead() library.SeriesReadContext {
	return library.SeriesReadContext{
		Series:          library.ProviderRef{Provider: "tmdb", ID: "101"},
		RequestedOrder:  "tmdb_default",
		RequestedSeason: 2,
		Language:        "en",
		Representation:  "season_details",
		ConfigRevision:  7,
		SourceRef:       seriesRef,
	}
}

func seriesPage(body string, read library.SeriesReadContext) metadata.SeriesPageResult {
	digest := sha256.Sum256([]byte(body))
	return metadata.SeriesPageResult{
		Request: metadata.SeriesPageRequest{
			Provider: read.Series.Provider, ProviderID: read.Series.ID,
			Order: read.RequestedOrder, Season: read.RequestedSeason,
			Language: read.Language, Representation: read.Representation,
			ConfigRevision: read.ConfigRevision, SourceRef: read.SourceRef,
		},
		APIVersion: "3",
		SourceRef:  read.SourceRef,
		Body:       []byte(body),
		Evidence: metadata.SeriesPageEvidence{
			Provider: read.Series.Provider, APIVersion: "3", SourceRef: read.SourceRef,
			Provenance: metadata.Provenance{
				Owner: "provider", Source: "tmdb", SourceID: seriesSourceID,
				InputSHA256: hex.EncodeToString(digest[:]),
			},
			ObservedAt:            seriesReadT0,
			CacheState:            metadata.CacheNetwork,
			ConfigurationRevision: read.ConfigRevision,
			Language:              read.Language,
			Representation:        read.Representation,
		},
	}
}

func TestSeriesNormalizationContract(t *testing.T) {
	read := seriesRead()
	observation, err := library.DecodeTMDBSeason(t.Context(), seriesPage(seriesPageBody, read), read)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if observation.Series != (library.ProviderRef{Provider: "tmdb", ID: "101"}) ||
		observation.RequestedOrder != "tmdb_default" || observation.ObservedOrder != "" ||
		observation.Enumeration != library.EnumerationPartial {
		t.Fatalf("observation envelope = %+v", observation)
	}
	if len(observation.Episodes) != 2 {
		t.Fatalf("episodes = %d, want 2", len(observation.Episodes))
	}
	first, second := observation.Episodes[0], observation.Episodes[1]
	if first.ProviderID != "201" || first.Season != 2 || first.Number != 3 ||
		first.Air.Precision != library.AirDate || first.Air.SourceDate != "2026-11-07" ||
		first.Air.SourceUTC != 0 || first.Air.SourceZone != "" {
		t.Fatalf("first tuple = %+v", first)
	}
	if second.ProviderID != "202" || second.Number != 4 || second.Air.Precision != library.AirUnknown ||
		second.Air.SourceDate != "" || second.Air.SourceUTC != 0 {
		t.Fatalf("second tuple = %+v", second)
	}
	wantEvidence := library.SourceEvidence{
		Provider: "tmdb", APIVersion: "3", SourceRef: seriesRef,
		InputSHA256:           seriesPage(seriesPageBody, read).Evidence.Provenance.InputSHA256,
		FetchedAt:             seriesReadT0,
		ConfigurationRevision: 7, Language: "en", Representation: "season_details",
		CacheState: string(metadata.CacheNetwork),
	}
	if observation.Evidence != wantEvidence {
		t.Fatalf("catalogue evidence = %+v, want %+v", observation.Evidence, wantEvidence)
	}
	for _, episode := range observation.Episodes {
		if episode.Air.Evidence != observation.Evidence {
			t.Fatalf("episode %s air evidence diverged: %+v", episode.ProviderID, episode.Air.Evidence)
		}
	}
	if first.Name != nil || first.Overview != nil {
		t.Fatal("absent descriptions became present facts")
	}

	t.Run("identity and shape refusals", func(t *testing.T) {
		swap := func(old, replacement string) string {
			return strings.Replace(seriesPageBody, old, replacement, 1)
		}
		cases := map[string]string{
			"wrong show_id":        swap(`"show_id":101`, `"show_id":999`),
			"wrong episode season": swap(`"season_number":2,"episode_number":3`, `"season_number":3,"episode_number":3`),
			"missing identity":     strings.Replace(seriesPageBody, `"id":202,`, "", 1),
			"null identity":        swap(`"id":202`, `"id":null`),
			"zero identity":        swap(`"id":202`, `"id":0`),
			"fraction identity":    swap(`"id":202`, `"id":202.5`),
			"exponent identity":    swap(`"id":202`, `"id":2e2`),
			"overflow identity":    swap(`"id":202`, `"id":99999999999999999999`),
			"quoted identity":      swap(`"id":202`, `"id":"202"`),
			"duplicate identity":   swap(`"id":202`, `"id":201`),
			"duplicate coordinate": swap(`"episode_number":4`, `"episode_number":3`),
			"missing episodes":     `{"id":401,"season_number":2}`,
			"null episodes":        `{"id":401,"season_number":2,"episodes":null}`,
			"non-array episodes":   `{"id":401,"season_number":2,"episodes":{}}`,
			"missing season id":    swap(`"id":401,`, ""),
			"wrong season number":  swap(`"season_number":2,"episodes"`, `"season_number":3,"episodes"`),
			"truncated":            seriesPageBody[:len(seriesPageBody)-1],
			"trailing value":       seriesPageBody + `{}`,
			"invalid utf8":         seriesPageBody + string([]byte{0xff}),
			"deep nesting":         swap(`"season_number":2`, `"season_number":2,"deep":`+strings.Repeat("[", 70)+strings.Repeat("]", 70)),
		}
		for name, body := range cases {
			if _, err := library.DecodeTMDBSeason(t.Context(), seriesPage(body, read), read); !errors.Is(err, library.ErrSeriesPayload) {
				t.Fatalf("%s error = %v, want payload refusal", name, err)
			}
		}
		var many strings.Builder
		many.WriteString(`{"id":401,"season_number":2,"episodes":[`)
		for i := range 501 {
			if i > 0 {
				many.WriteString(",")
			}
			many.WriteString(`{"id":` + strconv.Itoa(1000+i) + `,"show_id":101,"season_number":2,"episode_number":` + strconv.Itoa(i) + `}`)
		}
		many.WriteString(`]}`)
		if _, err := library.DecodeTMDBSeason(t.Context(), seriesPage(many.String(), read), read); !errors.Is(err, library.ErrSeriesPayload) {
			t.Fatalf("501 episodes error = %v, want payload refusal", err)
		}
		huge := `{"id":401,"season_number":2,"episodes":[{"id":201,"show_id":101,"season_number":2,"episode_number":3,"overview":"` +
			strings.Repeat("a", 1<<20) + `"}]}`
		if _, err := library.DecodeTMDBSeason(t.Context(), seriesPage(huge, read), read); !errors.Is(err, library.ErrSeriesPayload) {
			t.Fatalf("oversized body error = %v, want payload refusal", err)
		}
	})

	t.Run("unsupported order is explicit", func(t *testing.T) {
		for _, order := range []string{"tvdb_aired", "alternate", "group"} {
			unsupported := read
			unsupported.RequestedOrder = order
			_, err := library.DecodeTMDBSeason(t.Context(), seriesPage(seriesPageBody, unsupported), unsupported)
			if !errors.Is(err, library.ErrSeriesUnsupported) {
				t.Fatalf("order %q error = %v, want unsupported", order, err)
			}
		}
	})

	t.Run("date precision", func(t *testing.T) {
		air := func(field string) library.EpisodeObservation {
			t.Helper()
			body := `{"id":401,"season_number":2,"episodes":[{"id":201,"show_id":101,"season_number":2,"episode_number":3` + field + `}]}`
			observation, err := library.DecodeTMDBSeason(t.Context(), seriesPage(body, read), read)
			if err != nil {
				t.Fatalf("decode %q: %v", field, err)
			}
			return observation.Episodes[0]
		}
		if leap := air(`,"air_date":"2024-02-29"`); leap.Air.Precision != library.AirDate || leap.Air.SourceDate != "2024-02-29" {
			t.Fatalf("leap day = %+v", leap.Air)
		}
		for _, field := range []string{`,"air_date":"2023-02-29"`, `,"air_date":"2026-11-07T00:00:00Z"`, `,"air_date":"07/11/2026"`} {
			body := `{"id":401,"season_number":2,"episodes":[{"id":201,"show_id":101,"season_number":2,"episode_number":3` + field + `}]}`
			if _, err := library.DecodeTMDBSeason(t.Context(), seriesPage(body, read), read); !errors.Is(err, library.ErrSeriesPayload) {
				t.Fatalf("%s error = %v, want payload refusal", field, err)
			}
		}
		for _, field := range []string{`,"air_date":null`, `,"air_date":""`, ``} {
			if got := air(field); got.Air.Precision != library.AirUnknown || got.Air.SourceDate != "" {
				t.Fatalf("%q air = %+v, want unknown", field, got.Air)
			}
		}
	})

	t.Run("large identity stays exact", func(t *testing.T) {
		body := strings.Replace(seriesPageBody, `"id":202`, `"id":9007199254740993`, 1)
		observation, err := library.DecodeTMDBSeason(t.Context(), seriesPage(body, read), read)
		if err != nil {
			t.Fatal(err)
		}
		if observation.Episodes[1].ProviderID != "9007199254740993" {
			t.Fatalf("identity = %q, want the exact decimal", observation.Episodes[1].ProviderID)
		}
	})

	t.Run("evidence refusals", func(t *testing.T) {
		mutations := map[string]func(*metadata.SeriesPageResult){
			"wrong digest": func(p *metadata.SeriesPageResult) { p.Evidence.Provenance.InputSHA256 = strings.Repeat("0", 64) },
			"upper digest": func(p *metadata.SeriesPageResult) {
				p.Evidence.Provenance.InputSHA256 = strings.ToUpper(p.Evidence.Provenance.InputSHA256)
			},
			"absent fetchedAt": func(p *metadata.SeriesPageResult) { p.Evidence.ObservedAt = 0 },
			"unknown cache":    func(p *metadata.SeriesPageResult) { p.Evidence.CacheState = "bogus" },
			"wrong sourceRef":  func(p *metadata.SeriesPageResult) { p.Evidence.SourceRef = "other" },
			"wrong subject":    func(p *metadata.SeriesPageResult) { p.Evidence.Provenance.SourceID = "series:999:season:2" },
			"wrong language":   func(p *metadata.SeriesPageResult) { p.Evidence.Language = "fr" },
			"wrong config":     func(p *metadata.SeriesPageResult) { p.Evidence.ConfigurationRevision++ },
			"wrong provider":   func(p *metadata.SeriesPageResult) { p.Evidence.Provider = "tvdb" },
			"wrong request":    func(p *metadata.SeriesPageResult) { p.Request.Language = "fr" },
		}
		for name, mutate := range mutations {
			page := seriesPage(seriesPageBody, read)
			mutate(&page)
			if _, err := library.DecodeTMDBSeason(t.Context(), page, read); !errors.Is(err, library.ErrSeriesEvidence) {
				t.Fatalf("%s error = %v, want evidence refusal", name, err)
			}
		}
	})
}

func seriesNoopSlot(context.Context) (func(), error) { return func() {}, nil }

func TestSeriesCatalogueContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(seriesPageBody))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	transport := outbound.New(outbound.Config{
		Slot: seriesNoopSlot, Version: "test",
		Now: func() time.Time { return time.Unix(seriesReadT0, 0) },
	})
	t.Cleanup(func() { _ = transport.Close(context.Background()) })
	client := metadata.NewClient(db, transport, secret.New(db, dir), metadata.Config{
		EnvKey: seriesTestKey, BaseURL: srv.URL,
		Now: func() time.Time { return time.Unix(seriesReadT0, 0) },
	})
	request := metadata.SeriesPageRequest{
		Provider: "tmdb", ProviderID: "101", Order: "tmdb_default", Season: 2,
		Language: "en", Representation: "season_details", ConfigRevision: 7,
		SourceRef: seriesRef,
	}
	page, err := client.ReadSeriesPage(t.Context(), metadata.NewSeriesCache(), request)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	observation, err := library.DecodeTMDBSeason(t.Context(), page, seriesRead())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	snapshot := library.SeriesAuthoritySnapshot{
		TitleID: 7, Revision: 3, State: "provider", ActiveOrder: "tmdb_default",
		Episodes: []library.CanonicalEpisode{
			{EpisodeID: 51, Season: 2, Number: 3, Provider: "tmdb", ProviderID: "201"},
			{EpisodeID: 52, Season: 2, Number: 4, Provider: "tmdb", ProviderID: "999"},
		},
	}
	original := snapshot
	original.Episodes = append([]library.CanonicalEpisode(nil), snapshot.Episodes...)
	proposal, err := library.PrepareSeriesCatalogue(t.Context(), observation, snapshot)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if proposal.BaseRevision != 3 || proposal.Admission != library.AdmissionStage || proposal.Reason != "partial_observation" {
		t.Fatalf("proposal = %+v", proposal)
	}
	if len(proposal.Entries) != 2 {
		t.Fatalf("entries = %+v", proposal.Entries)
	}
	matched, fresh := proposal.Entries[0], proposal.Entries[1]
	if matched.Disposition != library.DispositionMatched || matched.EpisodeID != 51 || matched.ProviderID != "201" {
		t.Fatalf("matched entry = %+v", matched)
	}
	if fresh.Disposition != library.DispositionNew || fresh.EpisodeID != 0 || fresh.ProviderID != "202" {
		t.Fatalf("same-number episode was merged: %+v", fresh)
	}
	if !reflect.DeepEqual(snapshot, original) {
		t.Fatal("preparation mutated the authority snapshot")
	}

	t.Run("established foreign authority reviews", func(t *testing.T) {
		foreign := snapshot
		foreign.ActiveOrder = "tvdb_aired"
		proposal, err := library.PrepareSeriesCatalogue(t.Context(), observation, foreign)
		if err != nil {
			t.Fatal(err)
		}
		if proposal.Admission != library.AdmissionReview || proposal.Reason != "authority_review" {
			t.Fatalf("foreign authority admission = %+v", proposal)
		}
	})

	t.Run("changed coordinates are ambiguous", func(t *testing.T) {
		moved := snapshot
		moved.Episodes = []library.CanonicalEpisode{{EpisodeID: 51, Season: 2, Number: 5, Provider: "tmdb", ProviderID: "201"}}
		proposal, err := library.PrepareSeriesCatalogue(t.Context(), observation, moved)
		if err != nil {
			t.Fatal(err)
		}
		if proposal.Admission != library.AdmissionReview || len(proposal.Entries) != 2 ||
			proposal.Entries[0].Disposition != library.DispositionAmbiguous || proposal.Entries[0].EpisodeID != 51 {
			t.Fatalf("changed coordinates proposal = %+v", proposal)
		}
	})

	t.Run("complete enumeration can remove", func(t *testing.T) {
		complete := observation
		complete.Enumeration = library.EnumerationComplete
		proposal, err := library.PrepareSeriesCatalogue(t.Context(), complete, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, entry := range proposal.Entries {
			if entry.Disposition == library.DispositionRemoved {
				if entry.EpisodeID != 52 {
					t.Fatalf("removed entry = %+v", entry)
				}
				found = true
			}
		}
		if !found || proposal.Admission != library.AdmissionReview {
			t.Fatalf("complete proposal = %+v", proposal)
		}
	})

	t.Run("unsupported order admits nothing", func(t *testing.T) {
		unsupported := observation
		unsupported.RequestedOrder = "tvdb_aired"
		proposal, err := library.PrepareSeriesCatalogue(t.Context(), unsupported, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if proposal.Admission != library.AdmissionUnsupported || len(proposal.Entries) != 0 {
			t.Fatalf("unsupported proposal = %+v", proposal)
		}
	})

	t.Run("malformed observation refused", func(t *testing.T) {
		broken := observation
		broken.Episodes = append([]library.EpisodeObservation(nil), observation.Episodes...)
		broken.Episodes[1].ProviderID = broken.Episodes[0].ProviderID
		if _, err := library.PrepareSeriesCatalogue(t.Context(), broken, snapshot); !errors.Is(err, library.ErrSeriesPayload) {
			t.Fatalf("duplicate observation error = %v", err)
		}
		broken = observation
		broken.Evidence.InputSHA256 = ""
		if _, err := library.PrepareSeriesCatalogue(t.Context(), broken, snapshot); !errors.Is(err, library.ErrSeriesEvidence) {
			t.Fatalf("evidence error = %v", err)
		}
	})
}
