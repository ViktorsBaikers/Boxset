package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type animeFake struct {
	fakeService
	facts          library.AnimeFacts
	sources        library.AnimeSourcePage
	setErr         error
	lastDef        library.AnimeDefaults
	lastExp        int64
	lastTitle      int64
	lastOrder      string
	lastDisplayExp int64
	displayErr     error
}

func (f *animeFake) AnimeView(_ context.Context, titleID, slotID int64) (library.AnimeFacts, error) {
	return f.facts, nil
}

func (f *animeFake) AnimeSources(_ context.Context, _ *library.SourceKey, _ int) (library.AnimeSourcePage, error) {
	return f.sources, nil
}

func (f *animeFake) SetAnimeDefaults(_ context.Context, _ library.LibraryID, d library.AnimeDefaults, expected int64) (library.AnimeDefaults, error) {
	f.lastDef, f.lastExp = d, expected
	d.Revision = expected + 1
	return d, f.setErr
}

func (f *animeFake) SetAnimeDisplay(_ context.Context, titleID int64, order string, expected int64) (library.AnimeDisplay, error) {
	f.lastTitle, f.lastOrder, f.lastDisplayExp = titleID, order, expected
	return library.AnimeDisplay{TitleID: library.TitleID(titleID), PreferredOrder: order, Revision: expected + 1}, f.displayErr
}

func animeServer(t *testing.T, svc *animeFake, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func animeDigestStr(c string) string { return strings.Repeat(c, 64) }

func TestAnimeAttribution(t *testing.T) {
	src := library.SourceKey{Family: "fribb_anime_lists", Release: "2026-01", Schema: "v1", PayloadSHA256: animeDigestStr("a")}
	f := &animeFake{facts: library.AnimeFacts{
		TitleID: 9007199254740993, Kind: "series", SlotID: 42,
		Property: library.AnimeProperty{LibraryID: 3, PreferredOrder: "seasonal", Revision: 2}, HasProperty: true,
		CrossIDs: []library.CrossID{{
			Left:        library.ExternalTitleRef{Namespace: "anidb", ID: "123"},
			Right:       library.ExternalTitleRef{Namespace: "anilist", ID: "456"},
			Disposition: "corroborated", Source: src,
		}},
		Aliases: []library.AnimeAlias{{
			Text: "進撃の巨人", Role: "original", Language: "ja", Script: "Jpan",
			Direction: "ltr", Ambiguity: "collision", Source: src,
		}},
	}}
	ts := animeServer(t, f, auth.RightLibraryRead)
	var got AnimeView
	if code := getJSON(t, ts.URL+"/api/v1/series/9007199254740993/anime?slotId=42", &got); code != http.StatusOK {
		t.Fatalf("anime view status = %d, want 200", code)
	}
	if got.TitleID != "9007199254740993" || got.SlotID != "42" || got.Revision != "2" ||
		!got.Anime || got.PreferredOrder != "seasonal" {
		t.Fatalf("view identity = %+v, want exact decimal strings and seeded property", got)
	}
	if len(got.Attributions) != 1 || got.Attributions[0].ID != "fribb-anime-lists" ||
		got.Attributions[0].LicenceID != "attribution-required" {
		t.Fatalf("attributions = %+v, want the fribb notice exactly once", got.Attributions)
	}
	if len(got.Aliases) != 1 || got.Aliases[0].Ambiguity != "collision" || got.Aliases[0].Language != "ja" {
		t.Fatalf("aliases = %+v, want the ja collision alias", got.Aliases)
	}
	if len(got.CrossIDs) != 1 || got.CrossIDs[0].LeftID != "123" || got.CrossIDs[0].RightNamespace != "anilist" {
		t.Fatalf("cross IDs = %+v", got.CrossIDs)
	}
	// Leading-zero and non-decimal IDs never reach the service.
	if code := getJSON(t, ts.URL+"/api/v1/series/007/anime?slotId=42", nil); code == http.StatusOK {
		t.Fatal("leading-zero title ID accepted, want refusal")
	}
	if code := getJSON(t, ts.URL+"/api/v1/series/9007199254740993/anime", nil); code == http.StatusOK {
		t.Fatal("missing slotId accepted, want refusal")
	}
	// Sources page carries the same visible attribution and a stale cursor
	// from another revision is refused.
	f.sources = library.AnimeSourcePage{
		Sources: []library.SourceKey{src}, Total: 1, Revision: 5,
	}
	var page AnimeSourcePage
	if code := getJSON(t, ts.URL+"/api/v1/anime/sources", &page); code != http.StatusOK {
		t.Fatalf("sources status = %d, want 200", code)
	}
	if len(page.Items) != 1 || page.Items[0].Attribution.ID != "fribb-anime-lists" ||
		page.CollectionRevision != "5" {
		t.Fatalf("sources page = %+v", page)
	}
	stale := encodeAnimeCursor(src, 4)
	if code := getJSON(t, ts.URL+"/api/v1/anime/sources?cursor="+stale, &page); code != http.StatusConflict {
		t.Fatalf("stale cursor status = %d, want 409", code)
	}
	if code := getJSON(t, ts.URL+"/api/v1/anime/sources?cursor=not-a-cursor", &page); code != http.StatusBadRequest {
		t.Fatalf("malformed cursor status = %d, want 400", code)
	}
}

func TestAnimeDefaultsAPI(t *testing.T) {
	f := &animeFake{}
	ts := animeServer(t, f, auth.RightLibraryRead, auth.RightLibraryManage)
	body := `{"enabled":true,"preferredOrder":"absolute","metadataSources":["anime_offline_database"],"indexerIds":["nix"],"expectedRevision":0}`
	resp, err := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/libraries/7/anime-defaults", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Header.Set("Content-Type", "application/json")
	out, err := http.DefaultClient.Do(resp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Body.Close() }()
	if out.StatusCode != http.StatusOK {
		t.Fatalf("put defaults status = %d, want 200", out.StatusCode)
	}
	var got AnimeDefaultsView
	if err := json.NewDecoder(out.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.LibraryID != "7" || got.Revision != "1" || !got.Enabled || got.PreferredOrder != "absolute" {
		t.Fatalf("defaults view = %+v", got)
	}
	if f.lastDef.PreferredOrder != "absolute" || len(f.lastDef.IndexerIDs) != 1 || f.lastExp != 0 {
		t.Fatalf("service saw %+v exp=%d", f.lastDef, f.lastExp)
	}
}

func TestAnimeDisplayAPI(t *testing.T) {
	f := &animeFake{}
	ts := animeServer(t, f, auth.RightLibraryRead, auth.RightLibraryManage)
	do := func(body string) *http.Response {
		req, err := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/series/7/anime/display", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		out, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := do(`{"preferredOrder":"absolute","expectedRevision":1}`)
	defer func() { _ = out.Body.Close() }()
	if out.StatusCode != http.StatusOK {
		t.Fatalf("patch display status = %d, want 200", out.StatusCode)
	}
	var got AnimeDisplayView
	if err := json.NewDecoder(out.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.TitleID != "7" || got.PreferredOrder != "absolute" || got.Revision != "2" {
		t.Fatalf("display view = %+v", got)
	}
	if f.lastTitle != 7 || f.lastOrder != "absolute" || f.lastDisplayExp != 1 {
		t.Fatalf("service saw title=%d order=%q exp=%d", f.lastTitle, f.lastOrder, f.lastDisplayExp)
	}
	// A revived reader without manage right is refused before the service.
	f2 := &animeFake{}
	ts2 := animeServer(t, f2, auth.RightLibraryRead)
	req, _ := http.NewRequest(http.MethodPatch, ts2.URL+"/api/v1/series/7/anime/display", strings.NewReader(`{"preferredOrder":"seasonal","expectedRevision":2}`))
	req.Header.Set("Content-Type", "application/json")
	denied, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = denied.Body.Close() }()
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only display status = %d, want 403", denied.StatusCode)
	}
	if f2.lastTitle != 0 {
		t.Fatal("denied write reached the service")
	}
	// Stale CAS surfaces as a revision conflict.
	f.displayErr = library.ErrIdentityConflict
	conflict := do(`{"preferredOrder":"seasonal","expectedRevision":1}`)
	defer func() { _ = conflict.Body.Close() }()
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("stale display status = %d, want 409", conflict.StatusCode)
	}
}
