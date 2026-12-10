package indexer

import (
	"context"
	"database/sql"
	"encoding/base64"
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

const hdbitUser = "hdbit-user"
const hdbitPass = "secret-pass"

var hdbitWantAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(hdbitUser+":"+hdbitPass))

type hdbitCaptured struct {
	method string
	path   string
	raw    string
	body   string
	auth   string
	count  int
}

func hdbitServer(t *testing.T, captured *hdbitCaptured, answer func(body string) (int, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.method, captured.path, captured.raw = r.Method, r.URL.Path, r.URL.RawQuery
		captured.body = string(raw)
		captured.auth = r.Header.Get("Authorization")
		captured.count++
		if captured.auth != hdbitWantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		status, body := answer(captured.body)
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "3600")
		}
		if status != 0 {
			w.WriteHeader(status)
		}
		_, _ = fmt.Fprint(w, body)
	}))
}

func hdbitEntry(id any, fields map[string]any) string {
	entry := map[string]any{
		"id": id, "name": fmt.Sprintf("Neutral.Show.%v.1080p", id),
		"size": int64(830512414), "seeders": int64(12), "leechers": int64(2),
		"imdb": int64(100), "tvdb": "700100",
		"uploaded": "2024-01-02 03:04:05", "freeleech": "yes",
	}
	for k, v := range fields {
		if v == nil {
			delete(entry, k)
		} else {
			entry[k] = v
		}
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func hdbitEnvelope(rows ...string) string {
	return `{"status":0,"data":[` + strings.Join(rows, ",") + `]}`
}

// hdbitSentBody decodes a captured request body by its literal wire keys,
// never through the hdbitRequest struct the production code marshals.
func hdbitSentBody(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatalf("decode sent body %q: %v", body, err)
	}
	return fields
}

func hdbitSentInt(t *testing.T, fields map[string]json.RawMessage, key string) int64 {
	t.Helper()
	raw, ok := fields[key]
	if !ok {
		t.Fatalf("sent body %v missing literal key %q", fields, key)
	}
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("sent key %q = %s: %v", key, raw, err)
	}
	return value
}

func hdbitSentInts(t *testing.T, fields map[string]json.RawMessage, key string) []int {
	t.Helper()
	raw, ok := fields[key]
	if !ok {
		t.Fatalf("sent body %v missing literal key %q", fields, key)
	}
	var value []int
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("sent key %q = %s: %v", key, raw, err)
	}
	return value
}

func hdbitTestSource(t *testing.T) (*Source, *store.DB) {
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

func saveHDBits(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "hdbit", Name: "HDBits Tracker", Kind: "hdbit", BaseURL: baseURL, APIPath: "/api",
		Username: hdbitUser, Passkey: hdbitPass,
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func enableHDBits(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.HDBitsTest(t.Context(), saved.ID); err != nil {
		t.Fatalf("hdbit test: %v", err)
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

func TestM06HDBits(t *testing.T) {
	t.Run("positive text search retains admitted facts and no secret", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) {
			return 0, hdbitEnvelope(
				hdbitEntry("1234", nil),
				hdbitEntry(int64(1235), map[string]any{"size": nil}),
				hdbitEntry(int64(1236), map[string]any{"size": int64(0), "seeders": nil, "leechers": int64(5), "freeleech": "no", "uploaded": "2024-01-02T03:04:05Z"}),
			)
		})
		defer srv.Close()
		source, db := hdbitTestSource(t)
		saved := saveHDBits(t, source, srv.URL)
		enabled := enableHDBits(t, source, saved)

		result, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{Text: "neutral show"})
		if err != nil {
			t.Fatal(err)
		}
		if captured.method != "POST" || captured.path != "/api/torrents" || captured.auth != hdbitWantAuth {
			t.Fatalf("wire = %s %s auth %q", captured.method, captured.path, captured.auth)
		}
		if strings.Contains(captured.raw, hdbitPass) || strings.Contains(captured.raw, hdbitUser) || strings.Contains(captured.raw, "apikey") {
			t.Fatalf("credential travelled in the URL query %q", captured.raw)
		}
		if strings.Contains(captured.body, hdbitPass) || strings.Contains(captured.body, hdbitUser) {
			t.Fatalf("credential travelled in the request body %q", captured.body)
		}
		sent := hdbitSentBody(t, captured.body)
		if string(sent["text"]) != `"neutral show"` || hdbitSentInt(t, sent, "limit") != 100 {
			t.Fatalf("sent = %s, want literal text/limit keys", captured.body)
		}
		if result.State != "complete" || len(result.Releases) != 2 {
			t.Fatalf("result = %+v, want the sized entries only (missing size skipped)", result)
		}
		first := result.Releases[0]
		if !strings.HasSuffix(first.Key, "1234") || first.SizeBytes != 830512414 {
			t.Fatalf("first release = %+v", first)
		}
		if first.Seeders.State != FactKnown || first.Seeders.Value != 12 || first.Peers.State != FactKnown || first.Peers.Value != 2 {
			t.Fatalf("counts = %+v peers %+v, want direct counts", first.Seeders, first.Peers)
		}
		if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("published = %d", first.Published)
		}
		if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
			t.Fatalf("imdb = %+v", first.ProviderIdentities.IMDB)
		}
		if first.ProviderIdentities.TVDB == nil || first.ProviderIdentities.TVDB.Value != 700100 {
			t.Fatalf("tvdb = %+v", first.ProviderIdentities.TVDB)
		}
		if len(first.IndexerFlags) != 1 || first.IndexerFlags[0] != "freeleech" {
			t.Fatalf("flags = %v, want freeleech yes only", first.IndexerFlags)
		}
		second := result.Releases[1]
		if second.Seeders.State != FactUnknown || second.Peers.State != FactKnown || second.Peers.Value != 5 {
			t.Fatalf("missing-seeders counts = %+v peers %+v, want seeders unknown, direct peers 5", second.Seeders, second.Peers)
		}
		if len(second.IndexerFlags) != 0 {
			t.Fatalf("freeleech no flags = %v, want none", second.IndexerFlags)
		}
		encoded, _ := json.Marshal(enabled)
		if strings.Contains(string(encoded), hdbitPass) || strings.Contains(string(encoded), hdbitUser) {
			t.Fatalf("secret in public view: %s", encoded)
		}
		var persisted string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT group_concat(body) FROM release_cache`).Scan(&persisted); err != nil {
				return err
			}
			var payload, locator string
			if err := tx.QueryRowContext(t.Context(), `SELECT payload FROM indexer_capability WHERE source_id = ?`, int64(enabled.ID)).Scan(&payload); err != nil {
				return err
			}
			persisted += payload
			if err := tx.QueryRowContext(t.Context(), `SELECT a.locator FROM release_artifact a JOIN release_cache r ON r.artifact_id = a.id ORDER BY r.id LIMIT 1`).Scan(&locator); err != nil {
				return err
			}
			if want := srv.URL + "/download.php?id=1234"; locator != want {
				return fmt.Errorf("locator = %q, want credential-free %q", locator, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(persisted, hdbitPass) || strings.Contains(persisted, hdbitUser) {
			t.Fatalf("secret in persisted rows: %s", persisted)
		}
	})

	t.Run("caps knowledge is admitted HDBits shape", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		saved := saveHDBits(t, source, srv.URL)
		caps, status, err := source.HDBitsTest(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "ok" || caps.Representation != "hdbit" || caps.Protocol != "torrent" || caps.PageLimit != nil {
			t.Fatalf("caps = %+v status %+v", caps, status)
		}
		want := map[string]string{"text": "supported", "anime-episode": "unsupported", "special": "unsupported", "movie": "unsupported"}
		if len(caps.SearchModes) != len(want) {
			t.Fatalf("modes = %+v", caps.SearchModes)
		}
		for _, mode := range caps.SearchModes {
			if want[mode.Mode] != mode.State {
				t.Fatalf("modes = %+v, want %v", caps.SearchModes, want)
			}
		}
		if strings.Contains(captured.body, "page") {
			t.Fatalf("test sent a page field: %s", captured.body)
		}
	})

	t.Run("taxonomy and codec medium bounds reach the query", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		sixtyFour := make([]int, 64)
		for i := range sixtyFour {
			sixtyFour[i] = i + 1
		}
		sixtyFiveCategories := make([]int, 65)
		for i := range sixtyFiveCategories {
			sixtyFiveCategories[i] = 2
		}
		if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{
			Text: "x", Categories: []int{2, 3, 2, 1}, Codecs: sixtyFour, Mediums: []int{4, 4, 5},
		}); err != nil {
			t.Fatal(err)
		}
		sent := hdbitSentBody(t, captured.body)
		if fmt.Sprint(hdbitSentInts(t, sent, "category")) != "[2 3 1]" || len(hdbitSentInts(t, sent, "codec")) != 64 || fmt.Sprint(hdbitSentInts(t, sent, "medium")) != "[4 5]" {
			t.Fatalf("sent taxonomy = %s, want literal category/codec/medium keys", captured.body)
		}
		for _, bad := range []HDBitsFilter{
			{Text: "x", Categories: []int{99}},
			{Text: "x", Categories: []int{0}},
		} {
			before := captured.count
			if _, err := source.HDBitsQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrCapabilityUnsupported) {
				t.Fatalf("filter %+v err = %v, want capability unsupported", bad, err)
			}
			if captured.count != before {
				t.Fatalf("unsupported filter %+v was sent", bad)
			}
		}
		for _, bad := range []HDBitsFilter{
			{Text: "x", Codecs: make([]int, 65)},
			{Text: "x", Mediums: make([]int, 65)},
			{Text: "x", Codecs: []int{-1}},
			{Text: "x", Mediums: []int{-1}},
			{Text: "x", Codecs: []int{0}},
			{Text: "x", Mediums: []int{0}},
			{Text: "x", Categories: sixtyFiveCategories},
			{},
			{TVDBID: -1},
			{Episode: 2},
			{Anime: true},
			{IMDb: "tt0"},
			{IMDb: "abc"},
		} {
			before := captured.count
			if _, err := source.HDBitsQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("filter %+v err = %v, want ErrInvalidInput", bad, err)
			}
			if captured.count != before {
				t.Fatalf("invalid filter %+v was sent", bad)
			}
		}
		if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{TVDBID: 700100, Season: 1, Episode: 2}); err != nil {
			t.Fatal(err)
		}
		sent = hdbitSentBody(t, captured.body)
		if hdbitSentInt(t, sent, "tvdb") != 700100 || hdbitSentInt(t, sent, "season") != 1 || hdbitSentInt(t, sent, "episode") != 2 {
			t.Fatalf("series sent = %s, want literal tvdb/season/episode keys", captured.body)
		}
		if _, ok := sent["imdb"]; ok {
			t.Fatalf("series sent an imdb key: %s", captured.body)
		}
		if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{IMDb: "tt0000100"}); err != nil {
			t.Fatal(err)
		}
		sent = hdbitSentBody(t, captured.body)
		if hdbitSentInt(t, sent, "imdb") != 100 {
			t.Fatalf("movie sent = %s, want literal imdb key with bare numeric 100", captured.body)
		}
	})

	t.Run("business body refusals defeat HTTP success", func(t *testing.T) {
		bodies := map[string]struct {
			body string
			want error
		}{
			"status5 auth":       {`{"status":5,"message":"Invalid authentication credentials","data":[]}`, ErrHDBitsAuth},
			"status3 business":   {`{"status":3,"message":"refused","data":[]}`, ErrProviderBody},
			"missing status":     {`{"data":[]}`, ErrProviderBody},
			"missing data":       {`{"status":0}`, ErrProviderBody},
			"null data":          {`{"status":0,"data":null}`, ErrProviderBody},
			"empty":              {``, ErrProviderBody},
			"html":               {`<html><body>denied</body></html>`, ErrProviderBody},
			"array not envelope": {`[]`, ErrProviderBody},
			"truncated":          {`{"status":0,"data":[`, ErrProviderBody},
		}
		for name, cell := range bodies {
			captured := &hdbitCaptured{}
			srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, cell.body })
			source, _ := hdbitTestSource(t)
			saved := saveHDBits(t, source, srv.URL)
			if _, _, err := source.HDBitsTest(t.Context(), saved.ID); !errors.Is(err, cell.want) {
				t.Fatalf("%s err = %v, want %v", name, err, cell.want)
			}
			if captured.count != 1 {
				t.Fatalf("%s sends = %d, want exactly one", name, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("auth and quota wire refusals are typed with one send", func(t *testing.T) {
		for _, cell := range []struct {
			status int
			want   error
		}{
			{http.StatusUnauthorized, ErrHDBitsAuth},
			{http.StatusTooManyRequests, ErrHDBitsQuota},
		} {
			captured := &hdbitCaptured{}
			srv := hdbitServer(t, captured, func(body string) (int, string) { return cell.status, hdbitEnvelope() })
			source, _ := hdbitTestSource(t)
			saved := saveHDBits(t, source, srv.URL)
			_, status, err := source.HDBitsTest(t.Context(), saved.ID)
			if !errors.Is(err, cell.want) {
				t.Fatalf("wire %d err = %v want %v", cell.status, err, cell.want)
			}
			if status.State != "failed" || captured.count != 1 {
				t.Fatalf("wire %d status %+v sends %d, want failed exactly one send", cell.status, status, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("zero matches completes empty and rss is unfiltered", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) {
			fields := map[string]json.RawMessage{}
			_ = json.Unmarshal([]byte(body), &fields)
			_, hasText := fields["text"]
			_, hasTVDB := fields["tvdb"]
			_, hasIMDb := fields["imdb"]
			if !hasText && !hasTVDB && !hasIMDb {
				return 0, hdbitEnvelope(hdbitEntry(int64(7), nil))
			}
			return 0, hdbitEnvelope()
		})
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		result, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{Text: "nothing"})
		if err != nil || result.State != "complete" || len(result.Releases) != 0 {
			t.Fatalf("zero result = %+v err %v", result, err)
		}
		result, err = source.HDBitsRSS(t.Context(), enabled.ID, 30, nil)
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("rss = %+v err %v", result, err)
		}
		sent := hdbitSentBody(t, captured.body)
		if hdbitSentInt(t, sent, "limit") != 100 {
			t.Fatalf("rss sent = %s, want literal limit key 100", captured.body)
		}
		if _, ok := sent["text"]; ok {
			t.Fatalf("rss sent a text key: %s", captured.body)
		}
		if strings.Contains(captured.body, "page") {
			t.Fatalf("rss sent a page field: %s", captured.body)
		}
	})

	t.Run("credential never crosses to a redirected origin", func(t *testing.T) {
		other := &hdbitCaptured{}
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			other.auth = r.Header.Get("Authorization")
			other.count++
			_, _ = fmt.Fprint(w, hdbitEnvelope())
		}))
		defer otherSrv.Close()
		captured := &hdbitCaptured{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured.count++
			captured.auth = r.Header.Get("Authorization")
			http.Redirect(w, r, otherSrv.URL+"/api/torrents", http.StatusFound)
		}))
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		saved := saveHDBits(t, source, srv.URL)
		if _, _, err := source.HDBitsTest(t.Context(), saved.ID); err == nil {
			t.Fatal("redirect to another origin was followed")
		}
		if captured.auth != hdbitWantAuth {
			t.Fatalf("approved origin auth = %q", captured.auth)
		}
		if other.count != 0 || other.auth != "" {
			t.Fatalf("redirected origin sends %d auth %q, want no send and no credential", other.count, other.auth)
		}
	})

	t.Run("dispatch through Source.Test Search RSS fails closed", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) {
			return 0, hdbitEnvelope(hdbitEntry(int64(9), nil))
		})
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("dispatched search = %+v err %v", result, err)
		}
		if captured.method != "POST" || captured.path != "/api/torrents" {
			t.Fatalf("dispatched wire = %s %s", captured.method, captured.path)
		}
		if _, err := source.RSS(t.Context(), enabled.ID, 30, nil); err != nil {
			t.Fatal(err)
		}
		before := captured.count
		if _, err := source.Search(t.Context(), SourceID(9999), "neutral"); !errors.Is(err, ErrSourceNotFound) {
			t.Fatalf("missing source err = %v, want not found", err)
		}
		if _, _, err := source.Test(t.Context(), SourceID(9999)); !errors.Is(err, ErrSourceNotFound) {
			t.Fatalf("missing test err = %v, want not found", err)
		}
		if captured.count != before {
			t.Fatal("a Get error fell through to a send")
		}
		raw, err := source.Save(t.Context(), SaveInput{
			Key: "hdbitraw", Name: "HDBits Raw", Kind: "hdbit", BaseURL: srv.URL, APIPath: "/api",
			Username: hdbitUser, Passkey: hdbitPass,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		before = captured.count
		if _, err := source.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested search err = %v, want source disabled", err)
		}
		if captured.count != before {
			t.Fatal("untested source was sent")
		}
	})

	t.Run("query business refusal closes unavailable with one send", func(t *testing.T) {
		captured := &hdbitCaptured{}
		fail := false
		status3 := false
		srv := hdbitServer(t, captured, func(body string) (int, string) {
			if status3 {
				return 0, `{"status":3,"message":"refused","data":[]}`
			}
			if fail {
				return 0, `{"status":5,"message":"Invalid authentication credentials","data":[]}`
			}
			return 0, hdbitEnvelope()
		})
		source, db := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		fail = true
		before := captured.count
		result, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{Text: "x"})
		if !errors.Is(err, ErrHDBitsAuth) {
			t.Fatalf("err = %v, want hdbit auth", err)
		}
		if result.State != "unavailable" || result.SearchID == 0 || captured.count != before+1 {
			t.Fatalf("result = %+v sends %d, want unavailable one send", result, captured.count-before)
		}
		var state string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, int64(result.SearchID)).Scan(&state)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "unavailable" {
			t.Fatalf("persisted search state = %q, want unavailable", state)
		}
		fail = false
		second, _ := hdbitTestSource(t)
		secondEnabled := enableHDBits(t, second, saveHDBits(t, second, srv.URL))
		status3 = true
		before = captured.count
		result, err = second.HDBitsQuery(t.Context(), secondEnabled.ID, HDBitsFilter{Text: "x"})
		if !errors.Is(err, ErrProviderBody) {
			t.Fatalf("status3 query err = %v, want provider body", err)
		}
		if result.State != "unavailable" || captured.count != before+1 {
			t.Fatalf("status3 query = %+v sends %d, want unavailable exactly one send", result, captured.count-before)
		}
		srv.Close()
	})

	t.Run("grab refuses typed with zero sends and no credential", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		release := seedGrabArtifact(t, source, int64(enabled.ID), "torrent", srv.URL+"/download.php?id=1234")
		before := captured.count
		_, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil))
		if !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("grab err = %v, want capability unsupported", err)
		}
		if captured.count != before {
			t.Fatalf("grab sent %d requests, want zero", captured.count-before)
		}
		for _, secretWord := range []string{hdbitPass, hdbitUser, "apikey", "passkey="} {
			if strings.Contains(err.Error(), secretWord) {
				t.Fatalf("grab error carries %q: %v", secretWord, err)
			}
		}
	})

	t.Run("kind change away from hdbit needs a fresh credential", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, _ := hdbitTestSource(t)
		saved := saveHDBits(t, source, srv.URL)
		edit := SaveInput{
			ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: "newznab", BaseURL: saved.BaseURL,
			APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
			GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds,
			ExpectedRevision: saved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), edit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("kind swap without credential err = %v, want invalid input", err)
		}
		got, err := source.Get(t.Context(), saved.ID)
		if err != nil || got.Kind != "hdbit" {
			t.Fatalf("after refused swap kind = %q err %v, want hdbit retained", got.Kind, err)
		}
		edit.APIKey = "fresh-key"
		updated, err := source.Save(t.Context(), edit)
		if err != nil || updated.Kind != "newznab" {
			t.Fatalf("kind swap with fresh key = %+v err %v, want newznab", updated, err)
		}
	})

	t.Run("kind change to hdbit needs a fresh credential", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, db := hdbitTestSource(t)
		saved, err := source.Save(t.Context(), SaveInput{
			Key: "nz", Name: "Colon Key", Kind: "newznab", BaseURL: srv.URL, APIPath: "/api",
			APIKey: "leak:colon:key", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		var secretBefore int64
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT secret_id FROM indexer_config WHERE id = ?`, int64(saved.ID)).Scan(&secretBefore)
		}); err != nil {
			t.Fatal(err)
		}
		edit := SaveInput{
			ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: "hdbit", BaseURL: saved.BaseURL,
			APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
			GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds,
			ExpectedRevision: saved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), edit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("kind swap to hdbit without credential err = %v, want invalid input", err)
		}
		if captured.count != 0 {
			t.Fatalf("refused kind swap sent %d requests, want zero", captured.count)
		}
		var secretAfter int64
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT secret_id FROM indexer_config WHERE id = ?`, int64(saved.ID)).Scan(&secretAfter)
		}); err != nil {
			t.Fatal(err)
		}
		if secretAfter != secretBefore {
			t.Fatalf("stored secret changed on refused swap: %d -> %d", secretBefore, secretAfter)
		}
		edit.Username, edit.Passkey = hdbitUser, hdbitPass
		updated, err := source.Save(t.Context(), edit)
		if err != nil || updated.Kind != "hdbit" {
			t.Fatalf("kind swap with fresh credential = %+v err %v, want hdbit", updated, err)
		}
	})

	t.Run("kind change between pair kinds needs a fresh credential", func(t *testing.T) {
		for _, cell := range []struct{ from, to, user, pass string }{
			{"hdbit", "filelist", fileListUser, fileListPass},
			{"filelist", "hdbit", hdbitUser, hdbitPass},
		} {
			captured := &hdbitCaptured{}
			srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
			source, db := hdbitTestSource(t)
			var saved Indexer
			if cell.from == "hdbit" {
				saved = saveHDBits(t, source, srv.URL)
			} else {
				saved = saveFileList(t, source, srv.URL)
			}
			var secretBefore int64
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT secret_id FROM indexer_config WHERE id = ?`, int64(saved.ID)).Scan(&secretBefore)
			}); err != nil {
				t.Fatal(err)
			}
			edit := SaveInput{
				ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: cell.to, BaseURL: saved.BaseURL,
				APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
				GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds,
				ExpectedRevision: saved.ConfigRevision,
			}
			if _, err := source.Save(t.Context(), edit); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s->%s without credential err = %v, want invalid input", cell.from, cell.to, err)
			}
			if captured.count != 0 {
				t.Fatalf("%s->%s refused swap sent %d requests, want zero", cell.from, cell.to, captured.count)
			}
			var secretAfter int64
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT secret_id FROM indexer_config WHERE id = ?`, int64(saved.ID)).Scan(&secretAfter)
			}); err != nil {
				t.Fatal(err)
			}
			if secretAfter != secretBefore {
				t.Fatalf("%s->%s stored secret changed on refused swap: %d -> %d", cell.from, cell.to, secretBefore, secretAfter)
			}
			got, err := source.Get(t.Context(), saved.ID)
			if err != nil || got.Kind != cell.from {
				t.Fatalf("%s->%s after refused swap kind = %q err %v, want %s retained", cell.from, cell.to, got.Kind, err, cell.from)
			}
			edit.Username, edit.Passkey = cell.user, cell.pass
			updated, err := source.Save(t.Context(), edit)
			if err != nil || updated.Kind != cell.to {
				t.Fatalf("%s->%s with fresh credential = %+v err %v, want %s", cell.from, cell.to, updated, err, cell.to)
			}
			srv.Close()
		}
	})

	t.Run("corrupt stored secret is the hdbit auth refusal", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, db := hdbitTestSource(t)
		enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			secretID, err := source.sealKey(t.Context(), tx, enabled.Key, "nocolon")
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(t.Context(), `UPDATE indexer_config SET secret_id = ? WHERE id = ?`, secretID, int64(enabled.ID))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		before := captured.count
		if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{Text: "x"}); !errors.Is(err, ErrHDBitsAuth) || strings.Contains(strings.ToLower(err.Error()), "filelist") {
			t.Fatalf("query err = %v, want hdbit auth without filelist naming", err)
		}
		if _, _, err := source.HDBitsTest(t.Context(), enabled.ID); !errors.Is(err, ErrHDBitsAuth) || strings.Contains(strings.ToLower(err.Error()), "filelist") {
			t.Fatalf("test err = %v, want hdbit auth without filelist naming", err)
		}
		if captured.count != before {
			t.Fatalf("corrupt secret sent %d requests, want zero", captured.count-before)
		}
	})

	t.Run("credential fields are required as a pair on save", func(t *testing.T) {
		source, _ := hdbitTestSource(t)
		base := "https://peer.test"
		for name, in := range map[string]SaveInput{
			"passkey only":              {Key: "a", Name: "A", Kind: "hdbit", BaseURL: base, Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"username only":             {Key: "b", Name: "B", Kind: "hdbit", BaseURL: base, Username: "u", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"both empty":                {Key: "g", Name: "G", Kind: "hdbit", BaseURL: base, APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"api key instead":           {Key: "c", Name: "C", Kind: "hdbit", BaseURL: base, APIKey: "k", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"colon username":            {Key: "d", Name: "D", Kind: "hdbit", BaseURL: base, Username: "u:x", Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"hdbit fields on feed kind": {Key: "e", Name: "E", Kind: "newznab", BaseURL: base, Username: "u", Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"hdbit fields on btn kind":  {Key: "f", Name: "F", Kind: "btn", BaseURL: base, Username: "u", Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
		} {
			if _, err := source.Save(t.Context(), in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s err = %v, want invalid input", name, err)
			}
		}
	})
}

// TestM06HDBitsMissingAnimeOrSpecialUnmet: normal episode and anime-season
// queries are served, while an anime episode and a special refuse typed
// with zero sends — the unmet branches stay visible, never an empty
// success.
func TestM06HDBitsMissingAnimeOrSpecialUnmet(t *testing.T) {
	captured := &hdbitCaptured{}
	srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
	defer srv.Close()
	source, _ := hdbitTestSource(t)
	enabled := enableHDBits(t, source, saveHDBits(t, source, srv.URL))

	if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{TVDBID: 700100, Season: 1, Episode: 2}); err != nil {
		t.Fatalf("normal episode err = %v, want served", err)
	}
	if _, err := source.HDBitsQuery(t.Context(), enabled.ID, HDBitsFilter{TVDBID: 700100, Season: 1, Anime: true}); err != nil {
		t.Fatalf("anime season err = %v, want served", err)
	}
	sent := hdbitSentBody(t, captured.body)
	if hdbitSentInt(t, sent, "tvdb") != 700100 || hdbitSentInt(t, sent, "season") != 1 {
		t.Fatalf("anime season sent = %s, want literal tvdb/season keys", captured.body)
	}
	if _, ok := sent["episode"]; ok {
		t.Fatalf("anime season sent an episode key: %s", captured.body)
	}
	for name, filter := range map[string]HDBitsFilter{
		"anime episode": {TVDBID: 700100, Season: 1, Episode: 2, Anime: true},
		"special":       {TVDBID: 700100, Special: true},
		"special text":  {Text: "x", Special: true},
	} {
		before := captured.count
		if _, err := source.HDBitsQuery(t.Context(), enabled.ID, filter); !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("%s err = %v, want capability unsupported", name, err)
		}
		if captured.count != before {
			t.Fatalf("%s was sent, want zero sends", name)
		}
	}
}
