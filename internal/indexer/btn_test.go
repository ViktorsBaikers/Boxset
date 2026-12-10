package indexer

import (
	"context"
	"database/sql"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// btnFixtureEntry is one documented Torrent shape. Size and counts are
// numeric strings; Origin is provider provenance, never a flag.
func btnFixtureEntry(torrentID, name, size string) string {
	entry := map[string]any{
		"GroupName": "Neutral Series", "GroupID": "55", "TorrentID": torrentID, "SeriesID": "66",
		"Series": "Neutral Show", "Category": "Episode", "Snatched": "0", "Seeders": "7", "Leechers": "3",
		"Source": "Internal", "Container": "MKV", "Codec": "x264", "Resolution": "1080p", "Origin": "Internal",
		"ReleaseName": name, "Size": size, "Time": "1704153600", "TvdbID": "274835", "TvrageID": nil,
		"ImdbID": "tt0000100", "InfoHash": "0123456789abcdef0123456789abcdef01234567",
		"Tags": []string{}, "Genres": []string{}, "DownloadURL": "https://peer.test/dl/" + torrentID,
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

type btnCaptured struct {
	method   string
	path     string
	query    string
	body     string
	id       int64
	search   json.RawMessage
	offset   int
	count    int
	response string
}

// btnServer answers the documented envelope. The key must arrive in params;
// a call carrying it anywhere else is refused with the documented code.
func btnServer(t *testing.T, captured *btnCaptured, answer func(id int64, offset int) string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Key     string          `json:"key"`
				Search  json.RawMessage `json:"search"`
				Results int             `json:"results"`
				Offset  int             `json:"offset"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		captured.method, captured.path, captured.query = r.Method, r.URL.Path, r.URL.RawQuery
		captured.body, captured.id, captured.search, captured.offset = string(body), req.ID, req.Params.Search, req.Params.Offset
		captured.count++
		w.Header().Set("Content-Type", "application/json")
		if req.Params.Key != "secret-key" {
			_, _ = fmt.Fprintf(w, `{"id":%d,"result":null,"error":{"code":-32001,"message":"Invalid API Key"}}`, req.ID)
			return
		}
		out := answer(req.ID, req.Params.Offset)
		captured.response = out
		_, _ = fmt.Fprint(w, out)
	}))
}

func btnTestSource(t *testing.T) (*Source, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	return New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return time.Unix(1705028645, 0) }}), db
}

func saveBTN(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "btn", Name: "BTN Tracker", Kind: "btn", BaseURL: baseURL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func enableBTN(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.BTNTest(t.Context(), saved.ID); err != nil {
		t.Fatalf("btn test: %v", err)
	}
	got, err := source.Get(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(t.Context(), SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	return enabled
}

func TestM06BTN(t *testing.T) {
	t.Run("positive text search retains admitted facts and no secret", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if offset == 0 && id == 1 && strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"2","torrents":{"200":%s,"100":%s}}}`,
				id, btnFixtureEntry("200", "Neutral.Show.S01E02.1080p", "505099926"),
				btnFixtureEntry("100", "Neutral.Show.S01E01.1080p", "505099926"))
		})
		defer srv.Close()
		source, db := btnTestSource(t)
		saved := saveBTN(t, source, srv.URL)
		enabled := enableBTN(t, source, saved)

		if captured.method != "POST" || captured.id != 1 {
			t.Fatalf("wire = %s id %d", captured.method, captured.id)
		}
		if strings.Contains(captured.query, "secret-key") || strings.Contains(captured.query, "apikey") {
			t.Fatalf("credential travelled in the URL query %q", captured.query)
		}
		if !strings.Contains(captured.body, `"key":"secret-key"`) || !strings.Contains(captured.body, `"method":"getTorrents"`) {
			t.Fatalf("body = %s", captured.body)
		}
		if strings.Contains(captured.body, "jsonrpc") {
			t.Fatalf("v1 envelope carries no jsonrpc field: %s", captured.body)
		}

		result, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "neutral show"})
		if err != nil {
			t.Fatal(err)
		}
		if result.State != "complete" || len(result.Releases) != 2 {
			t.Fatalf("result = %+v", result)
		}
		first := result.Releases[0]
		if !strings.HasSuffix(first.Key, "100") || first.SizeBytes != 505099926 {
			t.Fatalf("first release = %+v", first)
		}
		if first.Protocol != "torrent" || first.Seeders.State != FactKnown || first.Seeders.Value != 7 || first.Peers.Value != 3 {
			t.Fatalf("counts = %+v", first)
		}
		if len(first.IndexerFlags) != 0 {
			t.Fatalf("provider Origin became a flag: %v", first.IndexerFlags)
		}
		if first.Published != 1704153600 {
			t.Fatalf("epoch time = %d", first.Published)
		}
		if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
			t.Fatalf("imdb = %+v", first.ProviderIdentities.IMDB)
		}
		if first.ProviderIdentities.TVDB == nil || first.ProviderIdentities.TVDB.Value != 274835 {
			t.Fatalf("tvdb identity = %+v", first.ProviderIdentities.TVDB)
		}
		if first.Torrent == nil || first.Torrent.Hash.State != FactKnown {
			t.Fatalf("hash fact = %+v", first.Torrent)
		}
		if string(captured.search) != `"neutral show"` {
			t.Fatalf("text search form = %s", captured.search)
		}
		encoded, _ := json.Marshal(enabled)
		if strings.Contains(string(encoded), "secret-key") {
			t.Fatalf("secret in public view: %s", encoded)
		}
		if saved.Masked == "" || strings.Contains(saved.Masked, "secret") {
			t.Fatalf("masked = %q", saved.Masked)
		}
		var persisted string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT group_concat(body) FROM release_cache`).Scan(&persisted); err != nil {
				return err
			}
			var payload string
			if err := tx.QueryRowContext(t.Context(), `SELECT payload FROM indexer_capability WHERE source_id = ?`, int64(enabled.ID)).Scan(&payload); err != nil {
				return err
			}
			persisted += payload
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(persisted, "secret-key") {
			t.Fatalf("secret in persisted rows: %s", persisted)
		}
	})

	t.Run("caps knowledge is admitted BTN shape", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		saved := saveBTN(t, source, srv.URL)
		caps, status, err := source.BTNTest(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "ok" || caps.Representation != "btn" || caps.Protocol != "torrent" || caps.Version != "1.1.1" {
			t.Fatalf("caps = %+v status %+v", caps, status)
		}
		if caps.PageLimit == nil || *caps.PageLimit != 1000 || caps.PageDefault != nil {
			t.Fatalf("paging = %+v", caps)
		}
		var textSupported, movieUnsupported bool
		for _, mode := range caps.SearchModes {
			textSupported = textSupported || (mode.Mode == "text" && mode.State == "supported")
			movieUnsupported = movieUnsupported || (mode.Mode == "movie" && mode.State == "unsupported")
		}
		if !textSupported || !movieUnsupported {
			t.Fatalf("modes = %+v", caps.SearchModes)
		}
	})

	t.Run("auth and quota envelopes refuse typed", func(t *testing.T) {
		for code, want := range map[int64]error{-32001: ErrBTNAuth, -32003: ErrBTNAuth, -32004: ErrBTNAuth, -32002: ErrBTNQuota, -32602: ErrProviderBody} {
			captured := &btnCaptured{}
			srv := btnServer(t, captured, func(id int64, offset int) string {
				return fmt.Sprintf(`{"id":%d,"result":null,"error":{"code":%d,"message":"refused"}}`, id, code)
			})
			source, _ := btnTestSource(t)
			saved := saveBTN(t, source, srv.URL)
			_, status, err := source.BTNTest(t.Context(), saved.ID)
			if !errors.Is(err, want) {
				t.Fatalf("code %d err = %v want %v", code, err, want)
			}
			if status.State != "failed" {
				t.Fatalf("code %d status = %+v", code, status)
			}
			if captured.count != 1 {
				t.Fatalf("code %d sends = %d, want exactly one (no retry after refusal)", code, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("body refusals defeat generic JSON success", func(t *testing.T) {
		bodies := map[string]string{
			"empty":         ``,
			"html":          `<html><body>denied</body></html>`,
			"missing id":    `{"result":{"results":"0"}}`,
			"mismatched id": `{"id":9,"result":{"results":"0"}}`,
			"null result":   `{"id":1,"result":null}`,
			"not json":      `{"id":1,`,
		}
		for name, body := range bodies {
			captured := &btnCaptured{}
			srv := btnServer(t, captured, func(id int64, offset int) string { return body })
			source, _ := btnTestSource(t)
			saved := saveBTN(t, source, srv.URL)
			if _, _, err := source.BTNTest(t.Context(), saved.ID); !errors.Is(err, ErrProviderBody) {
				t.Fatalf("%s err = %v", name, err)
			}
			if captured.count != 1 {
				t.Fatalf("%s sends = %d, want exactly one (no retry after body refusal)", name, captured.count)
			}
			srv.Close()
		}
		if _, err := parseBTNEnvelope(`{"id":1,"result":{"torrents":{}}}`, 1); !errors.Is(err, ErrProviderPartial) {
			t.Fatalf("missing total err = %v", err)
		}
	})

	t.Run("zero matches with omitted torrents completes empty", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		result, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "nothing"})
		if err != nil || result.State != "complete" || len(result.Releases) != 0 {
			t.Fatalf("result = %+v err %v", result, err)
		}
	})

	t.Run("tvdb precedes tvrage and unsupported category sends nothing", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		if _, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{TVDBID: 274835, TVRageID: 9999, Category: "Episode"}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(captured.search), `"tvdb":274835`) || strings.Contains(string(captured.search), "tvrage") {
			t.Fatalf("search = %s", captured.search)
		}
		if !strings.Contains(string(captured.search), `"category":"Episode"`) {
			t.Fatalf("search = %s", captured.search)
		}
		before := captured.count
		if _, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Category: "Movie"}); !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("unsupported err = %v", err)
		}
		if captured.count != before {
			t.Fatal("unsupported filter was sent")
		}
		if _, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("empty filter err = %v", err)
		}
	})

	t.Run("paging stops at the physical bound as typed partial", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			var torrents strings.Builder
			for i := range 100 {
				n := offset + i + 1
				fmt.Fprintf(&torrents, `%s"%d":%s`, comma(i), n, btnFixtureEntry(fmt.Sprint(n), "Neutral.Show", "1000"))
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"1000","torrents":{%s}}}`, id, torrents.String())
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		result, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "many"})
		if !errors.Is(err, ErrBTNPartial) {
			t.Fatalf("err = %v count=%d response=%.300q", err, captured.count, captured.response)
		}
		if result.State != "partial" || len(result.Releases) != 300 {
			t.Fatalf("partial result = state %s releases %d", result.State, len(result.Releases))
		}
		status, err := source.Status(t.Context(), enabled.ID)
		if err != nil || status.State != "ok" {
			t.Fatalf("bound partial bricked the source: %+v %v", status, err)
		}
	})

	t.Run("rss uses the documented recent age criterion", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"1","torrents":{"7":%s}}}`,
				id, btnFixtureEntry("7", "Neutral.Show.S01E03.1080p", "2000"))
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		result, err := source.BTNRSS(t.Context(), enabled.ID, 30, nil)
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("rss = %+v err %v", result, err)
		}
		if string(captured.search) != `{"age":"\u003c=86400"}` {
			t.Fatalf("recent search = %s, want exactly the age object", captured.search)
		}
	})

	t.Run("wire status refusal maps typed with one send", func(t *testing.T) {
		for _, cell := range []struct {
			status int
			header string
			want   error
		}{
			{http.StatusUnauthorized, "", ErrBTNAuth},
			{http.StatusTooManyRequests, "3600", ErrBTNQuota},
		} {
			captured := &btnCaptured{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				captured.method = r.Method
				captured.query = r.URL.RawQuery
				captured.count++
				if cell.header != "" {
					w.Header().Set("Retry-After", cell.header)
				}
				w.WriteHeader(cell.status)
			}))
			source, _ := btnTestSource(t)
			saved := saveBTN(t, source, srv.URL)
			if _, _, err := source.BTNTest(t.Context(), saved.ID); !errors.Is(err, cell.want) {
				t.Fatalf("wire %d err = %v want %v", cell.status, err, cell.want)
			}
			if captured.count != 1 || captured.method != "POST" {
				t.Fatalf("wire %d sends = %d method %s, want one POST", cell.status, captured.count, captured.method)
			}
			srv.Close()
		}
	})

	t.Run("documented filter criteria reach the wire and invalid filters send nothing", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		wire := []struct {
			filter BTNFilter
			want   string
			forbid string
		}{
			{BTNFilter{IMDb: "tt0000100"}, `"imdb":"tt0000100"`, "search"},
			{BTNFilter{Hash: "0123456789abcdef0123456789abcdef01234567"}, `"hash":"0123456789abcdef0123456789abcdef01234567"`, "search"},
			{BTNFilter{Tags: []string{"x", "y"}}, `"tags":["x","y"]`, "search"},
			{BTNFilter{TVRageID: 9999}, `"tvrage":9999`, "tvdb"},
			{BTNFilter{TVDBID: 274835, Category: "Season"}, `"category":"Season"`, "Episode"},
		}
		for _, cell := range wire {
			if _, err := source.BTNQuery(t.Context(), enabled.ID, cell.filter); err != nil {
				t.Fatalf("filter %+v err = %v", cell.filter, err)
			}
			if !strings.Contains(string(captured.search), cell.want) || strings.Contains(string(captured.search), cell.forbid) {
				t.Fatalf("filter %+v search = %s, want %s and no %s", cell.filter, captured.search, cell.want, cell.forbid)
			}
		}
		before := captured.count
		refused := []BTNFilter{
			{TVDBID: -1},
			{TVRageID: -2},
			{Tags: []string{" ", ""}},
			{Tags: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q"}},
		}
		for _, filter := range refused {
			if _, err := source.BTNQuery(t.Context(), enabled.ID, filter); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("filter %+v err = %v, want ErrInvalidInput", filter, err)
			}
		}
		if captured.count != before {
			t.Fatal("an invalid filter was sent")
		}
	})

	t.Run("short or empty page with outstanding total is typed partial", func(t *testing.T) {
		for name, torrents := range map[string]string{
			"short": func() string {
				var b strings.Builder
				for i := range 10 {
					fmt.Fprintf(&b, `%s"%d":%s`, comma(i), i+1, btnFixtureEntry(fmt.Sprint(i+1), "Neutral.Show", "1000"))
				}
				return fmt.Sprintf(`,"torrents":{%s}`, b.String())
			}(),
			"empty": ``,
		} {
			captured := &btnCaptured{}
			srv := btnServer(t, captured, func(id int64, offset int) string {
				if strings.Contains(captured.body, `"results":1,`) {
					return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
				}
				return fmt.Sprintf(`{"id":%d,"result":{"results":"50"%s}}`, id, torrents)
			})
			source, _ := btnTestSource(t)
			enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
			result, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "short"})
			if !errors.Is(err, ErrBTNPartial) {
				t.Fatalf("%s page err = %v, want ErrBTNPartial", name, err)
			}
			want := 0
			if name == "short" {
				want = 10
			}
			if result.State != "partial" || len(result.Releases) != want {
				t.Fatalf("%s page result = state %s releases %d, want partial/%d", name, result.State, len(result.Releases), want)
			}
			status, err := source.Status(t.Context(), enabled.ID)
			if err != nil || status.State != "ok" {
				t.Fatalf("%s page bricked the source: %+v %v", name, status, err)
			}
			srv.Close()
		}
	})

	t.Run("mid-paging refusal keeps collected releases and records failure", func(t *testing.T) {
		captured := &btnCaptured{}
		srv := btnServer(t, captured, func(id int64, offset int) string {
			if strings.Contains(captured.body, `"results":1,`) {
				return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
			}
			if offset > 0 {
				return fmt.Sprintf(`{"id":%d,"result":null,"error":{"code":-32001,"message":"refused"}}`, id)
			}
			var b strings.Builder
			for i := range 100 {
				fmt.Fprintf(&b, `%s"%d":%s`, comma(i), i+1, btnFixtureEntry(fmt.Sprint(i+1), "Neutral.Show", "1000"))
			}
			return fmt.Sprintf(`{"id":%d,"result":{"results":"250","torrents":{%s}}}`, id, b.String())
		})
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		before := captured.count
		result, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "many"})
		if !errors.Is(err, ErrBTNAuth) {
			t.Fatalf("mid-paging err = %v, want ErrBTNAuth", err)
		}
		if len(result.Releases) != 100 {
			t.Fatalf("mid-paging releases = %d, want the first page retained", len(result.Releases))
		}
		if captured.count-before != 2 {
			t.Fatalf("mid-paging sends = %d, want two pages", captured.count-before)
		}
		status, err := source.Status(t.Context(), enabled.ID)
		if err != nil || status.State != "failed" {
			t.Fatalf("mid-paging refusal did not record failure: %+v %v", status, err)
		}
	})

	t.Run("wire auth refusal on the send path records failure", func(t *testing.T) {
		captured := &btnCaptured{}
		refuse := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			captured.method, captured.body = r.Method, string(body)
			captured.count++
			if refuse {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				ID int64 `json:"id"`
			}
			_ = json.Unmarshal(body, &req)
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(string(body), `"results":1,`) {
				_, _ = fmt.Fprintf(w, `{"id":%d,"result":{"results":"0"}}`, req.ID)
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":%d,"result":{"results":"1","torrents":{"7":%s}}}`, req.ID, btnFixtureEntry("7", "Neutral.Show", "1000"))
		}))
		defer srv.Close()
		source, _ := btnTestSource(t)
		enabled := enableBTN(t, source, saveBTN(t, source, srv.URL))
		refuse = true
		before := captured.count
		if _, err := source.BTNQuery(t.Context(), enabled.ID, BTNFilter{Text: "wire"}); !errors.Is(err, ErrBTNAuth) {
			t.Fatalf("wire auth query err = %v, want ErrBTNAuth", err)
		}
		if captured.count-before != 1 {
			t.Fatalf("wire auth sends = %d, want one", captured.count-before)
		}
		status, err := source.Status(t.Context(), enabled.ID)
		if err != nil || status.State != "failed" {
			t.Fatalf("wire auth refusal did not record failure: %+v %v", status, err)
		}
	})
}

func comma(n int) string {
	if n == 0 {
		return ""
	}
	return ","
}
