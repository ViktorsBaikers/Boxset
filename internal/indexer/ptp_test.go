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
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const ptpUser = "ptp-user"
const ptpPass = "secret-key"

var ptpWantAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(ptpUser+":"+ptpPass))

type ptpCaptured struct {
	method string
	path   string
	query  url.Values
	raw    string
	auth   string
	count  int
}

func ptpServer(t *testing.T, captured *ptpCaptured, answer func(q url.Values) (int, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		captured.method, captured.path, captured.raw = r.Method, r.URL.Path, r.URL.RawQuery
		captured.query = r.URL.Query()
		captured.auth = r.Header.Get("Authorization")
		captured.count++
		if captured.auth != ptpWantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		status, body := answer(r.URL.Query())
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

func ptpEntry(id any, fields map[string]any) string {
	entry := map[string]any{
		"id": id, "name": fmt.Sprintf("Neutral.Movie.%v.1080p", id),
		"size": int64(830512414), "seeders": int64(12),
		"uploaded": "2024-01-02 03:04:05", "golden": float64(1), "approved": true,
		"freeleech": float64(1), "scene": float64(0),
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

func ptpEnvelope(total int64, movies ...string) string {
	return fmt.Sprintf(`{"TotalResults":%d,"Movies":[%s]}`, total, strings.Join(movies, ","))
}

func ptpMovieJSON(imdb any, torrents ...string) string {
	return fmt.Sprintf(`{"imdb":%s,"Torrents":[%s]}`, json.RawMessage(fmt.Sprint(imdb)), strings.Join(torrents, ","))
}

func ptpTestSource(t *testing.T) (*Source, *store.DB) {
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

func savePTP(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "ptp", Name: "PassThePopcorn Tracker", Kind: "ptp", BaseURL: baseURL, APIPath: "/api",
		Username: ptpUser, Passkey: ptpPass, RequiredFlags: []string{"golden"},
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func enablePTP(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.PTPTest(t.Context(), saved.ID); err != nil {
		t.Fatalf("ptp test: %v", err)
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

func TestM06PTP(t *testing.T) {
	t.Run("positive movie search retains admitted facts and no secret", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("action") == "advanced" && q.Get("searchstr") == "" && q.Get("imdb") == "" {
				return 0, ptpEnvelope(0)
			}
			return 0, ptpEnvelope(3,
				ptpMovieJSON(`"tt0000100"`, ptpEntry("1234", nil),
					ptpEntry(int64(1235), map[string]any{"size": nil})),
				ptpMovieJSON(int64(200), ptpEntry(int64(1236), map[string]any{
					"size": int64(0), "seeders": nil, "golden": float64(0), "approved": false,
					"freeleech": float64(0), "scene": true, "uploaded": "2024-01-02T03:04:05Z",
					"internal": float64(1),
				})),
			)
		})
		defer srv.Close()
		source, db := ptpTestSource(t)
		saved := savePTP(t, source, srv.URL)
		enabled := enablePTP(t, source, saved)

		result, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{Text: "neutral movie", Year: 2024})
		if err != nil {
			t.Fatal(err)
		}
		if captured.method != "GET" || captured.path != "/torrents.php" || captured.auth != ptpWantAuth {
			t.Fatalf("wire = %s %s auth %q", captured.method, captured.path, captured.auth)
		}
		if captured.query.Get("action") != "advanced" || captured.query.Get("json") != "noredirect" ||
			captured.query.Get("grouping") != "0" || captured.query.Get("searchstr") != "neutral movie 2024" {
			t.Fatalf("query = %s, want literal action/json/grouping/searchstr keys", captured.raw)
		}
		if strings.Contains(captured.raw, ptpPass) || strings.Contains(captured.raw, ptpUser) || strings.Contains(captured.raw, "apikey") {
			t.Fatalf("credential travelled in the URL query %q", captured.raw)
		}
		if result.State != "complete" || len(result.Releases) != 2 {
			t.Fatalf("result = %+v, want the sized entries only (missing size skipped)", result)
		}
		first := result.Releases[0]
		if !strings.HasSuffix(first.Key, "1234") || first.SizeBytes != 830512414 {
			t.Fatalf("first release = %+v", first)
		}
		if first.Seeders.State != FactKnown || first.Seeders.Value != 12 || first.Peers.State != FactUnknown {
			t.Fatalf("counts = %+v peers %+v, want seeders 12 and peers unknown (no leechers admitted)", first.Seeders, first.Peers)
		}
		if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("published = %d", first.Published)
		}
		if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
			t.Fatalf("imdb = %+v", first.ProviderIdentities.IMDB)
		}
		if fmt.Sprint(first.IndexerFlags) != "[golden approved freeleech]" {
			t.Fatalf("flags = %v, want golden/approved/freeleech only (scene off, internal not in vocabulary)", first.IndexerFlags)
		}
		second := result.Releases[1]
		if second.Seeders.State != FactUnknown {
			t.Fatalf("missing seeders = %+v, want unknown", second.Seeders)
		}
		if fmt.Sprint(second.IndexerFlags) != "[scene]" {
			t.Fatalf("flags = %v, want scene only", second.IndexerFlags)
		}
		if second.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("second published = %d, want the admitted upload time", second.Published)
		}
		encoded, _ := json.Marshal(enabled)
		if strings.Contains(string(encoded), ptpPass) || strings.Contains(string(encoded), ptpUser) {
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
			if want := srv.URL + "/torrents.php?action=download&id=1234"; locator != want {
				return fmt.Errorf("locator = %q, want credential-free %q", locator, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(persisted, ptpPass) || strings.Contains(persisted, ptpUser) {
			t.Fatalf("secret in persisted rows: %s", persisted)
		}
	})

	t.Run("caps knowledge is admitted PassThePopcorn shape", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) { return 0, ptpEnvelope(0) })
		defer srv.Close()
		source, _ := ptpTestSource(t)
		saved := savePTP(t, source, srv.URL)
		caps, status, err := source.PTPTest(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "ok" || caps.Representation != "ptp" || caps.Protocol != "torrent" || caps.PageLimit != nil {
			t.Fatalf("caps = %+v status %+v", caps, status)
		}
		want := map[string]string{"movie": "supported", "series": "unsupported", "special": "unsupported"}
		if len(caps.SearchModes) != len(want) {
			t.Fatalf("modes = %+v", caps.SearchModes)
		}
		for _, mode := range caps.SearchModes {
			if want[mode.Mode] != mode.State {
				t.Fatalf("modes = %+v, want %v", caps.SearchModes, want)
			}
		}
		if captured.query.Get("action") != "advanced" || captured.query.Get("searchstr") != "" {
			t.Fatalf("test query = %s, want term-free advanced form", captured.raw)
		}
	})

	t.Run("flag vocabulary and required-flag bounds", func(t *testing.T) {
		if got := fmt.Sprint(PTPFlagVocabulary()); got != "[approved freeleech golden scene]" {
			t.Fatalf("vocabulary = %s", got)
		}
		cells := []struct {
			required []string
			emitted  []string
			want     string
		}{
			{nil, []string{"golden"}, "satisfied"},                              // known-empty configuration is not unknown
			{nil, nil, "satisfied"},                                             // empty differs from unknown source flag
			{[]string{"golden"}, []string{"golden", "scene"}, "satisfied"},      // any-match
			{[]string{"freeleech", "golden"}, []string{"scene"}, "unsatisfied"}, // complete nonmatch
			{[]string{"golden"}, nil, "unsatisfied"},
			{[]string{"internal"}, []string{"internal"}, "unknown"}, // held, never a bit comparison
			{[]string{"bogus"}, []string{"golden"}, "unknown"},
			{[]string{"golden"}, []string{"bogus"}, "unsatisfied"}, // unknown emitted token never counts
		}
		for _, cell := range cells {
			if got := PTPRequiredFlagState(cell.required, cell.emitted); got != cell.want {
				t.Fatalf("state(%v,%v) = %s, want %s", cell.required, cell.emitted, got, cell.want)
			}
		}
		if _, err := ValidatePTPRequiredFlags(make([]string, 33)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("33 flags err = %v, want invalid", err)
		}
		if _, err := ValidatePTPRequiredFlags([]string{"bogus"}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unknown flag err = %v, want invalid", err)
		}
		out, err := ValidatePTPRequiredFlags([]string{"golden", "golden", "scene"})
		if err != nil || fmt.Sprint(out) != "[golden scene]" {
			t.Fatalf("deduped = %v err %v", out, err)
		}
	})

	t.Run("unsupported modes and invalid filters refuse before send", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) { return 0, ptpEnvelope(0) })
		defer srv.Close()
		source, _ := ptpTestSource(t)
		enabled := enablePTP(t, source, savePTP(t, source, srv.URL))
		for _, bad := range []PTPFilter{{Text: "x", Series: true}, {Text: "x", Special: true}} {
			before := captured.count
			if _, err := source.PTPQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrCapabilityUnsupported) {
				t.Fatalf("filter %+v err = %v, want capability unsupported", bad, err)
			}
			if captured.count != before {
				t.Fatalf("unsupported filter %+v was sent", bad)
			}
		}
		for _, bad := range []PTPFilter{{}, {Year: -1}, {Text: strings.Repeat("x", 513)}, {IMDb: strings.Repeat("x", 33)}} {
			before := captured.count
			if _, err := source.PTPQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("filter %+v err = %v, want ErrInvalidInput", bad, err)
			}
			if captured.count != before {
				t.Fatalf("invalid filter %+v was sent", bad)
			}
		}
		if _, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{IMDb: "tt0000100", Text: "ignored"}); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("imdb") != "tt0000100" || captured.query.Get("searchstr") != "" {
			t.Fatalf("imdb sent = %s, want literal imdb key and no searchstr", captured.raw)
		}
		// Save-side bounds: unknown vocabulary and non-ptp applicability refuse.
		base := SaveInput{
			Key: "ptpbad", Name: "Bad", Kind: "ptp", BaseURL: srv.URL, APIPath: "/api",
			Username: ptpUser, Passkey: ptpPass,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		}
		unknown := base
		unknown.RequiredFlags = []string{"bogus"}
		if _, err := source.Save(t.Context(), unknown); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unknown required flag save err = %v, want invalid", err)
		}
		feedKind := base
		feedKind.Kind, feedKind.Username, feedKind.Passkey, feedKind.APIKey, feedKind.RequiredFlags = "newznab", "", "", "k", []string{"golden"}
		if _, err := source.Save(t.Context(), feedKind); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("non-ptp requiredFlags save err = %v, want invalid", err)
		}
	})

	t.Run("body refusals defeat HTTP success", func(t *testing.T) {
		bodies := map[string]string{
			"missing total":               `{"Movies":[]}`,
			"negative total":              `{"TotalResults":-1,"Movies":[]}`,
			"total without movies":        `{"TotalResults":2}`,
			"positive total empty movies": `{"TotalResults":1,"Movies":[]}`,
			"zero total with movies":      `{"TotalResults":0,"Movies":[{"imdb":"tt0000100","Torrents":[{"id":7,"name":"Neutral.Movie.7.1080p","size":1000}]}]}`,
			"null movies":                 `{"TotalResults":2,"Movies":null}`,
			"over body bound":             strings.Repeat("x", (1<<20)+1),
			"empty":                       ``,
			"html":                        `<html><body>denied</body></html>`,
			"array not envelope":          `[]`,
			"truncated":                   `{"TotalResults":1,"Movies":[`,
		}
		for name, body := range bodies {
			captured := &ptpCaptured{}
			srv := ptpServer(t, captured, func(q url.Values) (int, string) { return 0, body })
			source, _ := ptpTestSource(t)
			saved := savePTP(t, source, srv.URL)
			if _, _, err := source.PTPTest(t.Context(), saved.ID); !errors.Is(err, ErrProviderBody) {
				t.Fatalf("%s err = %v, want provider body", name, err)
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
			{http.StatusUnauthorized, ErrPTPAuth},
			{http.StatusTooManyRequests, ErrPTPQuota},
		} {
			captured := &ptpCaptured{}
			srv := ptpServer(t, captured, func(q url.Values) (int, string) { return cell.status, ptpEnvelope(0) })
			source, _ := ptpTestSource(t)
			saved := savePTP(t, source, srv.URL)
			_, status, err := source.PTPTest(t.Context(), saved.ID)
			if !errors.Is(err, cell.want) {
				t.Fatalf("wire %d err = %v want %v", cell.status, err, cell.want)
			}
			if status.State != "failed" || captured.count != 1 {
				t.Fatalf("wire %d status %+v sends %d, want failed exactly one send", cell.status, status, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("zero matches completes empty and rss is term-free", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("searchstr") == "" && q.Get("imdb") == "" {
				return 0, ptpEnvelope(1, ptpMovieJSON(`"tt0000100"`, ptpEntry(int64(7), nil)))
			}
			return 0, ptpEnvelope(0)
		})
		defer srv.Close()
		source, _ := ptpTestSource(t)
		enabled := enablePTP(t, source, savePTP(t, source, srv.URL))
		result, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{Text: "nothing"})
		if err != nil || result.State != "complete" || len(result.Releases) != 0 {
			t.Fatalf("zero result = %+v err %v", result, err)
		}
		result, err = source.PTPRSS(t.Context(), enabled.ID, 30, nil)
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("rss = %+v err %v", result, err)
		}
		if captured.query.Get("searchstr") != "" || captured.query.Get("imdb") != "" {
			t.Fatalf("rss sent a term: %s", captured.raw)
		}
	})

	t.Run("credential never crosses to a redirected origin", func(t *testing.T) {
		other := &ptpCaptured{}
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			other.auth = r.Header.Get("Authorization")
			other.count++
			_, _ = fmt.Fprint(w, ptpEnvelope(0))
		}))
		defer otherSrv.Close()
		captured := &ptpCaptured{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured.count++
			captured.auth = r.Header.Get("Authorization")
			http.Redirect(w, r, otherSrv.URL+"/torrents.php", http.StatusFound)
		}))
		defer srv.Close()
		source, _ := ptpTestSource(t)
		saved := savePTP(t, source, srv.URL)
		if _, _, err := source.PTPTest(t.Context(), saved.ID); err == nil {
			t.Fatal("redirect to another origin was followed")
		}
		if captured.auth != ptpWantAuth {
			t.Fatalf("approved origin auth = %q", captured.auth)
		}
		if other.count != 0 || other.auth != "" {
			t.Fatalf("redirected origin sends %d auth %q, want no send and no credential", other.count, other.auth)
		}
	})

	t.Run("dispatch through Source.Test Search RSS fails closed", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			return 0, ptpEnvelope(1, ptpMovieJSON(`"tt0000100"`, ptpEntry(int64(9), nil)))
		})
		defer srv.Close()
		source, db := ptpTestSource(t)
		enabled := enablePTP(t, source, savePTP(t, source, srv.URL))
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("dispatched search = %+v err %v", result, err)
		}
		if captured.method != "GET" || captured.path != "/torrents.php" {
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
			Key: "ptpraw", Name: "PTP Raw", Kind: "ptp", BaseURL: srv.URL, APIPath: "/api",
			Username: ptpUser, Passkey: ptpPass,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		before = captured.count
		if _, err := source.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested search err = %v, want disabled", err)
		}
		if captured.count != before {
			t.Fatal("untested ptp search was sent")
		}
		// Kind-swap guards both directions need a fresh credential.
		feedEdit := SaveInput{
			ID: enabled.ID, Key: enabled.Key, Name: enabled.Name, Kind: "newznab", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: enabled.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), feedEdit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ptp-to-feed without fresh key err = %v, want invalid", err)
		}
		feedSaved, err := source.Save(t.Context(), SaveInput{
			Key: "feedswap", Name: "Feed Swap", Kind: "newznab", BaseURL: srv.URL, APIPath: "/api", APIKey: "k",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		ptpEdit := SaveInput{
			ID: feedSaved.ID, Key: feedSaved.Key, Name: feedSaved.Name, Kind: "ptp", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: feedSaved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), ptpEdit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("feed-to-ptp without fresh pair err = %v, want invalid", err)
		}
		// Pair-to-pair swaps also refuse without a fresh credential.
		filelistSaved, err := source.Save(t.Context(), SaveInput{
			Key: "flswap", Name: "FileList Swap", Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			Username: "fl-user", Passkey: "fl-pass",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		ptpToFilelist := SaveInput{
			ID: enabled.ID, Key: enabled.Key, Name: enabled.Name, Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: enabled.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), ptpToFilelist); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ptp-to-filelist without fresh pair err = %v, want invalid", err)
		}
		filelistToPTP := SaveInput{
			ID: filelistSaved.ID, Key: filelistSaved.Key, Name: filelistSaved.Name, Kind: "ptp", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: filelistSaved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), filelistToPTP); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("filelist-to-ptp without fresh pair err = %v, want invalid", err)
		}
		// With a fresh credential both directions succeed and reseal the secret.
		secretVersion := func(key string) (int64, string) {
			var version int64
			var cipher []byte
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT version, ciphertext FROM secret WHERE purpose = ? AND is_current = 1`, Purpose(key)).Scan(&version, &cipher)
			}); err != nil {
				t.Fatal(err)
			}
			return version, string(cipher)
		}
		beforeVersion, beforeCipher := secretVersion(enabled.Key)
		feedEdit.APIKey = "fresh-key"
		swapped, err := source.Save(t.Context(), feedEdit)
		if err != nil {
			t.Fatalf("ptp-to-feed with fresh key err = %v, want success", err)
		}
		if swapped.Kind != "newznab" {
			t.Fatalf("swapped kind = %q, want newznab", swapped.Kind)
		}
		if v, c := secretVersion(enabled.Key); v == beforeVersion && c == beforeCipher {
			t.Fatal("ptp-to-feed with fresh key did not reseal the secret")
		}
		ptpEdit.Username, ptpEdit.Passkey = "fresh-user", "fresh-pass"
		swapped, err = source.Save(t.Context(), ptpEdit)
		if err != nil {
			t.Fatalf("feed-to-ptp with fresh pair err = %v, want success", err)
		}
		if swapped.Kind != "ptp" {
			t.Fatalf("swapped kind = %q, want ptp", swapped.Kind)
		}
	})

	t.Run("query body refusal persists unavailable with one send and zero rows", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("searchstr") == "neutral" {
				return 0, `{"TotalResults":1,"Movies":[]}`
			}
			return 0, ptpEnvelope(0)
		})
		defer srv.Close()
		source, db := ptpTestSource(t)
		enabled := enablePTP(t, source, savePTP(t, source, srv.URL))
		before := captured.count
		result, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{Text: "neutral"})
		if !errors.Is(err, ErrProviderBody) {
			t.Fatalf("query err = %v, want provider body", err)
		}
		if result.State != "unavailable" {
			t.Fatalf("query result = %+v, want unavailable", result)
		}
		if captured.count != before+1 {
			t.Fatalf("sends = %d, want exactly one", captured.count-before)
		}
		var state string
		var rows int64
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, int64(result.SearchID)).Scan(&state); err != nil {
				return err
			}
			return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_cache`).Scan(&rows)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "unavailable" || rows != 0 {
			t.Fatalf("persisted search state = %q rows = %d, want unavailable and zero", state, rows)
		}
	})

	t.Run("download locator honours non-default APIPath", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			return 0, ptpEnvelope(1, ptpMovieJSON(`"tt0000100"`, ptpEntry(int64(42), nil)))
		})
		defer srv.Close()
		source, db := ptpTestSource(t)
		saved, err := source.Save(t.Context(), SaveInput{
			Key: "ptpprefix", Name: "PTP Prefix", Kind: "ptp", BaseURL: srv.URL, APIPath: "/prefix",
			Username: ptpUser, Passkey: ptpPass,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		enabled := enablePTP(t, source, saved)
		if _, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{Text: "neutral"}); err != nil {
			t.Fatal(err)
		}
		if captured.path != "/prefix/torrents.php" {
			t.Fatalf("search path = %q, want /prefix/torrents.php", captured.path)
		}
		var locator string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT a.locator FROM release_artifact a JOIN release_cache r ON r.artifact_id = a.id ORDER BY r.id LIMIT 1`).Scan(&locator)
		}); err != nil {
			t.Fatal(err)
		}
		if want := srv.URL + "/prefix/torrents.php?action=download&id=42"; locator != want {
			t.Fatalf("locator = %q, want %q", locator, want)
		}
	})

	t.Run("grab refuses typed with zero sends", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) {
			return 0, ptpEnvelope(1, ptpMovieJSON(`"tt0000100"`, ptpEntry(int64(9), nil)))
		})
		defer srv.Close()
		source, _ := ptpTestSource(t)
		enabled := enablePTP(t, source, savePTP(t, source, srv.URL))
		result, err := source.PTPQuery(t.Context(), enabled.ID, PTPFilter{Text: "neutral"})
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("seed search = %+v err %v", result, err)
		}
		before := captured.count
		if _, err := source.FetchArtifact(t.Context(), result.Releases[0].Ref.ID, result.Releases[0].Ref.Revision, nil); !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("grab err = %v, want capability unsupported", err)
		}
		if captured.count != before {
			t.Fatal("ptp grab reached the wire")
		}
	})
}
