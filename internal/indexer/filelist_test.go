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

const fileListUser = "filelist-user"
const fileListPass = "secret-pass"

var fileListWantAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(fileListUser+":"+fileListPass))

type filelistCaptured struct {
	method string
	path   string
	query  url.Values
	raw    string
	auth   string
	count  int
}

// filelistServer answers the admitted JSON array shape. A call without the
// exact Basic credential for the configured origin is refused 401.
func filelistServer(t *testing.T, captured *filelistCaptured, answer func(q url.Values) (int, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		captured.method, captured.path, captured.raw = r.Method, r.URL.Path, r.URL.RawQuery
		captured.query = r.URL.Query()
		captured.auth = r.Header.Get("Authorization")
		captured.count++
		if captured.auth != fileListWantAuth {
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

func filelistEntry(id int64, fields map[string]any) string {
	entry := map[string]any{
		"id": id, "name": fmt.Sprintf("Neutral.Show.S01E01.%d.1080p", id),
		"size": int64(830512414), "seeders": int64(12), "leechers": int64(2),
		"imdb": "tt0000100", "upload_date": "2024-01-02 03:04:05",
		"freeleech": float64(1), "internal": float64(0),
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

func filelistTestSource(t *testing.T) (*Source, *store.DB) {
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

func saveFileList(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "filelist", Name: "FileList Tracker", Kind: "filelist", BaseURL: baseURL, APIPath: "/api",
		Username: fileListUser, Passkey: fileListPass,
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func enableFileList(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.FileListTest(t.Context(), saved.ID); err != nil {
		t.Fatalf("filelist test: %v", err)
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

func TestM06FileList(t *testing.T) {
	t.Run("positive text search retains admitted facts and no secret", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("action") == "latest-torrents" {
				return 0, `[]`
			}
			return 0, "[" + filelistEntry(1234, nil) + "," +
				filelistEntry(1235, map[string]any{"size": nil}) + "," +
				filelistEntry(1236, map[string]any{"size": int64(0), "seeders": int64(0), "leechers": nil, "freeleech": float64(0), "internal": float64(1)}) + "," +
				filelistEntry(1237, map[string]any{"seeders": nil, "leechers": int64(5), "freeleech": true, "internal": false, "imdb": int64(100), "upload_date": "2024-01-02T03:04:05Z"}) + "]"
		})
		defer srv.Close()
		source, db := filelistTestSource(t)
		saved := saveFileList(t, source, srv.URL)
		enabled := enableFileList(t, source, saved)

		result, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "neutral show"})
		if err != nil {
			t.Fatal(err)
		}
		if captured.method != "GET" || captured.path != "/api.php" || captured.auth != fileListWantAuth {
			t.Fatalf("wire = %s %s auth %q", captured.method, captured.path, captured.auth)
		}
		if captured.query.Get("action") != "search-torrents" || captured.query.Get("search") != "neutral show" {
			t.Fatalf("query = %s", captured.raw)
		}
		if strings.Contains(captured.raw, fileListPass) || strings.Contains(captured.raw, fileListUser) || strings.Contains(captured.raw, "apikey") {
			t.Fatalf("credential travelled in the URL query %q", captured.raw)
		}
		if result.State != "complete" || len(result.Releases) != 3 {
			t.Fatalf("result = %+v, want the sized entries only (missing size skipped)", result)
		}
		first := result.Releases[0]
		if !strings.HasSuffix(first.Key, "1234") || first.SizeBytes != 830512414 {
			t.Fatalf("first release = %+v", first)
		}
		if first.Seeders.State != FactKnown || first.Seeders.Value != 12 || first.Peers.State != FactKnown || first.Peers.Value != 14 {
			t.Fatalf("counts = %+v peers %+v, want seeders 12 and peers summed 14 (admitted parser sums peers)", first.Seeders, first.Peers)
		}
		if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("published = %d", first.Published)
		}
		if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
			t.Fatalf("imdb = %+v", first.ProviderIdentities.IMDB)
		}
		hasFreeleech, hasInternal := false, false
		for _, flag := range first.IndexerFlags {
			hasFreeleech = hasFreeleech || flag == "freeleech"
			hasInternal = hasInternal || flag == "internal"
		}
		if !hasFreeleech || hasInternal {
			t.Fatalf("flags = %v, want numeric1 freeleech only", first.IndexerFlags)
		}
		second := result.Releases[1]
		if second.Seeders.State != FactKnown || second.Seeders.Value != 0 {
			t.Fatalf("known-zero seeders = %+v, want known 0", second.Seeders)
		}
		if second.Peers.State != FactUnknown {
			t.Fatalf("missing leechers peers = %+v, want unknown not a sum", second.Peers)
		}
		third := result.Releases[2]
		if third.Seeders.State != FactUnknown || third.Peers.State != FactUnknown {
			t.Fatalf("missing-seeders counts = %+v peers %+v, want both unknown (leechers alone cannot sum)", third.Seeders, third.Peers)
		}
		if third.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("rfc3339 published = %d", third.Published)
		}
		if third.ProviderIdentities.IMDB == nil || third.ProviderIdentities.IMDB.Value != "tt0000100" {
			t.Fatalf("numeric imdb = %+v, want tt0000100", third.ProviderIdentities.IMDB)
		}
		thirdFreeleech := false
		for _, flag := range third.IndexerFlags {
			thirdFreeleech = thirdFreeleech || flag == "freeleech"
			if flag == "internal" {
				t.Fatalf("bool false internal flag retained: %v", third.IndexerFlags)
			}
		}
		if !thirdFreeleech {
			t.Fatalf("bool freeleech flag = %v, want freeleech", third.IndexerFlags)
		}
		encoded, _ := json.Marshal(enabled)
		if strings.Contains(string(encoded), fileListPass) || strings.Contains(encodedString(encoded), fileListUser) {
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
			var locator string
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
		if strings.Contains(persisted, fileListPass) || strings.Contains(persisted, fileListUser) {
			t.Fatalf("secret in persisted rows: %s", persisted)
		}
	})

	t.Run("caps knowledge and taxonomy are admitted FileList shape", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, _ := filelistTestSource(t)
		saved := saveFileList(t, source, srv.URL)
		caps, status, err := source.FileListTest(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "ok" || caps.Representation != "filelist" || caps.Protocol != "torrent" || caps.PageLimit != nil {
			t.Fatalf("caps = %+v status %+v", caps, status)
		}
		if captured.query.Get("action") != "latest-torrents" {
			t.Fatalf("test action = %q, want latest-torrents", captured.query.Get("action"))
		}
		var textOK, movieUnsupported bool
		for _, mode := range caps.SearchModes {
			textOK = textOK || (mode.Mode == "text" && mode.State == "supported" && len(mode.Params) == 1 && mode.Params[0] == "search")
			movieUnsupported = movieUnsupported || (mode.Mode == "movie" && mode.State == "unsupported")
		}
		if !textOK || !movieUnsupported {
			t.Fatalf("modes = %+v, want text-only supported claim", caps.SearchModes)
		}
		enabled := enableFileList(t, source, saved)
		if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "x", Categories: []int{21, 24, 21}}); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("category") != "21,24" {
			t.Fatalf("category = %q, want deduplicated admitted ids", captured.query.Get("category"))
		}
		admitted := []int{1, 2, 3, 4, 6, 7, 13, 15, 19, 20, 21, 23, 24, 25, 26, 27, 28}
		if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "x", Categories: admitted}); err != nil {
			t.Fatalf("admitted taxonomy err = %v", err)
		}
		if captured.query.Get("category") != "1,2,3,4,6,7,13,15,19,20,21,23,24,25,26,27,28" {
			t.Fatalf("admitted category = %q", captured.query.Get("category"))
		}
		for _, id := range []int{0, 5, 8, 22, 29} {
			before := captured.count
			if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "x", Categories: []int{id}}); !errors.Is(err, ErrCapabilityUnsupported) {
				t.Fatalf("unadmitted category %d err = %v, want capability unsupported", id, err)
			}
			if captured.count != before {
				t.Fatalf("unadmitted category %d was sent", id)
			}
		}
		before := captured.count
		if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "x", Categories: []int{999}}); !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("unknown category err = %v, want capability unsupported", err)
		}
		if captured.count != before {
			t.Fatal("unsupported taxonomy was sent")
		}
		if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{IMDb: "tt0000100", Season: 1, Episode: 2}); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("imdb") != "tt0000100" || captured.query.Get("season") != "1" || captured.query.Get("episode") != "2" {
			t.Fatalf("id query = %s", captured.raw)
		}
		if _, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "anime", AbsoluteEpisode: 12}); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("season") != "0" || captured.query.Get("episode") != "12" {
			t.Fatalf("absolute query = %s, want season 0", captured.raw)
		}
		for _, bad := range []FileListFilter{
			{},
			{Season: -1},
			{Season: 1, AbsoluteEpisode: 3},
			{Year: 2024},
			{Year: -1, Text: "x"},
		} {
			before = captured.count
			if _, err := source.FileListQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("filter %+v err = %v, want ErrInvalidInput", bad, err)
			}
			if captured.count != before {
				t.Fatalf("invalid filter %+v was sent", bad)
			}
		}
	})

	t.Run("auth and quota wire refusals are typed with one send", func(t *testing.T) {
		for _, cell := range []struct {
			status int
			want   error
		}{
			{http.StatusUnauthorized, ErrFileListAuth},
			{http.StatusTooManyRequests, ErrFileListQuota},
		} {
			captured := &filelistCaptured{}
			srv := filelistServer(t, captured, func(q url.Values) (int, string) {
				return cell.status, `[]`
			})
			// The stub itself refuses a wrong credential with 401; force the
			// wire status by answering past its gate only on the exact auth
			// presented by the client, which is the correct credential here.
			source, _ := filelistTestSource(t)
			saved := saveFileList(t, source, srv.URL)
			_, status, err := source.FileListTest(t.Context(), saved.ID)
			if !errors.Is(err, cell.want) {
				t.Fatalf("wire %d err = %v want %v", cell.status, err, cell.want)
			}
			if status.State != "failed" || captured.count != 1 {
				t.Fatalf("wire %d status %+v sends %d, want failed exactly one send", cell.status, status, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("wrong credential is one auth refusal on the query path", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, _ := filelistTestSource(t)
		saved, err := source.Save(t.Context(), SaveInput{
			Key: "filelist", Name: "FileList Tracker", Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			Username: fileListUser, Passkey: "wrong-pass",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, status, err := source.FileListTest(t.Context(), saved.ID)
		if !errors.Is(err, ErrFileListAuth) || status.State != "failed" || captured.count != 1 {
			t.Fatalf("err = %v status %+v sends %d, want one auth refusal", err, status, captured.count)
		}
	})

	t.Run("body refusals defeat generic JSON success", func(t *testing.T) {
		bodies := map[string]string{
			"empty":     ``,
			"html":      `<html><body>denied</body></html>`,
			"object":    `{"id":1234}`,
			"null":      `null`,
			"truncated": `[{"id":1234,`,
		}
		for name, body := range bodies {
			captured := &filelistCaptured{}
			srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, body })
			source, _ := filelistTestSource(t)
			saved := saveFileList(t, source, srv.URL)
			if _, _, err := source.FileListTest(t.Context(), saved.ID); !errors.Is(err, ErrProviderBody) {
				t.Fatalf("%s err = %v, want provider body", name, err)
			}
			if captured.count != 1 {
				t.Fatalf("%s sends = %d, want exactly one", name, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("zero matches completes empty and rss is latest-torrents", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("action") == "latest-torrents" {
				return 0, "[" + filelistEntry(7, nil) + "]"
			}
			return 0, `[]`
		})
		defer srv.Close()
		source, _ := filelistTestSource(t)
		enabled := enableFileList(t, source, saveFileList(t, source, srv.URL))
		result, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "nothing"})
		if err != nil || result.State != "complete" || len(result.Releases) != 0 {
			t.Fatalf("zero result = %+v err %v", result, err)
		}
		result, err = source.FileListRSS(t.Context(), enabled.ID, 30, nil)
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("rss = %+v err %v", result, err)
		}
		if captured.query.Get("action") != "latest-torrents" {
			t.Fatalf("rss action = %q", captured.query.Get("action"))
		}
	})

	t.Run("credential never crosses to a redirected origin", func(t *testing.T) {
		other := &filelistCaptured{}
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			other.auth = r.Header.Get("Authorization")
			other.count++
			_, _ = fmt.Fprint(w, `[]`)
		}))
		defer otherSrv.Close()
		captured := &filelistCaptured{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured.count++
			captured.auth = r.Header.Get("Authorization")
			http.Redirect(w, r, otherSrv.URL+"/api.php?action=latest-torrents", http.StatusFound)
		}))
		defer srv.Close()
		source, _ := filelistTestSource(t)
		saved := saveFileList(t, source, srv.URL)
		if _, _, err := source.FileListTest(t.Context(), saved.ID); err == nil {
			t.Fatal("redirect to another origin was followed")
		}
		if captured.auth != fileListWantAuth {
			t.Fatalf("approved origin auth = %q", captured.auth)
		}
		if other.count != 0 || other.auth != "" {
			t.Fatalf("redirected origin sends %d auth %q, want no send and no credential", other.count, other.auth)
		}
	})

	t.Run("dispatch through Source.Test Search RSS fails closed", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("action") == "latest-torrents" {
				return 0, `[]`
			}
			return 0, "[" + filelistEntry(9, nil) + "]"
		})
		defer srv.Close()
		source, _ := filelistTestSource(t)
		enabled := enableFileList(t, source, saveFileList(t, source, srv.URL))
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("dispatched search = %+v err %v", result, err)
		}
		if captured.query.Get("action") != "search-torrents" || captured.query.Get("search") != "neutral" {
			t.Fatalf("dispatched query = %s", captured.raw)
		}
		if _, err := source.RSS(t.Context(), enabled.ID, 30, nil); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("action") != "latest-torrents" {
			t.Fatalf("dispatched rss action = %q", captured.query.Get("action"))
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
			Key: "filelistraw", Name: "FileList Raw", Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			Username: fileListUser, Passkey: fileListPass,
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

	t.Run("query auth quota and body refusals close unavailable with one send", func(t *testing.T) {
		for _, cell := range []struct {
			name   string
			status int
			body   string
			want   error
		}{
			{"unauthorized", http.StatusUnauthorized, `[]`, ErrFileListAuth},
			{"quota", http.StatusTooManyRequests, `[]`, ErrFileListQuota},
			{"body", 0, `<html><body>denied</body></html>`, ErrProviderBody},
		} {
			captured := &filelistCaptured{}
			failStatus, failBody := 0, ""
			srv := filelistServer(t, captured, func(q url.Values) (int, string) {
				if failStatus != 0 || failBody != "" {
					return failStatus, failBody
				}
				return 0, `[]`
			})
			source, db := filelistTestSource(t)
			enabled := enableFileList(t, source, saveFileList(t, source, srv.URL))
			failStatus, failBody = cell.status, cell.body
			before := captured.count
			result, err := source.FileListQuery(t.Context(), enabled.ID, FileListFilter{Text: "x"})
			if !errors.Is(err, cell.want) {
				t.Fatalf("%s err = %v, want %v", cell.name, err, cell.want)
			}
			if result.State != "unavailable" || result.SearchID == 0 || captured.count != before+1 {
				t.Fatalf("%s result = %+v sends %d, want unavailable one send", cell.name, result, captured.count-before)
			}
			var state string
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, int64(result.SearchID)).Scan(&state)
			}); err != nil {
				t.Fatal(err)
			}
			if state != "unavailable" {
				t.Fatalf("%s persisted search state = %q, want unavailable", cell.name, state)
			}
			status, err := source.Status(t.Context(), enabled.ID)
			if err != nil || status.State != "failed" {
				t.Fatalf("%s recorded status = %+v err %v, want failed", cell.name, status, err)
			}
			srv.Close()
		}
	})

	t.Run("grab refuses typed with zero sends and no credential", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, _ := filelistTestSource(t)
		enabled := enableFileList(t, source, saveFileList(t, source, srv.URL))
		release := seedGrabArtifact(t, source, int64(enabled.ID), "torrent", srv.URL+"/download.php?id=1234")
		before := captured.count
		_, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil))
		if !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("grab err = %v, want capability unsupported", err)
		}
		if captured.count != before {
			t.Fatalf("grab sent %d requests, want zero", captured.count-before)
		}
		for _, secret := range []string{fileListPass, fileListUser, "apikey", "passkey"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("grab error carries %q: %v", secret, err)
			}
		}
	})

	t.Run("kind change away from filelist needs a fresh credential", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, _ := filelistTestSource(t)
		saved := saveFileList(t, source, srv.URL)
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
		if err != nil || got.Kind != "filelist" {
			t.Fatalf("after refused swap kind = %q err %v, want filelist retained", got.Kind, err)
		}
		edit.APIKey = "fresh-key"
		updated, err := source.Save(t.Context(), edit)
		if err != nil || updated.Kind != "newznab" {
			t.Fatalf("kind swap with fresh key = %+v err %v, want newznab", updated, err)
		}
	})

	t.Run("kind change to filelist needs a fresh credential", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, db := filelistTestSource(t)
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
			ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: "filelist", BaseURL: saved.BaseURL,
			APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
			GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds,
			ExpectedRevision: saved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), edit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("kind swap to filelist without credential err = %v, want invalid input", err)
		}
		if captured.count != 0 {
			t.Fatalf("refused kind swap sent %d requests, want zero", captured.count)
		}
		got, err := source.Get(t.Context(), saved.ID)
		if err != nil || got.Kind != "newznab" {
			t.Fatalf("after refused swap kind = %q err %v, want newznab retained", got.Kind, err)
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
		edit.Username, edit.Passkey = fileListUser, fileListPass
		updated, err := source.Save(t.Context(), edit)
		if err != nil || updated.Kind != "filelist" {
			t.Fatalf("kind swap with fresh credential = %+v err %v, want filelist", updated, err)
		}
	})

	t.Run("credential fields are required as a pair on save", func(t *testing.T) {
		source, _ := filelistTestSource(t)
		base := "https://peer.test"
		for name, in := range map[string]SaveInput{
			"passkey only":                 {Key: "a", Name: "A", Kind: "filelist", BaseURL: base, Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"username only":                {Key: "b", Name: "B", Kind: "filelist", BaseURL: base, Username: "u", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"api key instead":              {Key: "c", Name: "C", Kind: "filelist", BaseURL: base, APIKey: "k", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"colon username":               {Key: "d", Name: "D", Kind: "filelist", BaseURL: base, Username: "u:x", Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
			"filelist fields on feed kind": {Key: "e", Name: "E", Kind: "newznab", BaseURL: base, Username: "u", Passkey: "p", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60},
		} {
			if _, err := source.Save(t.Context(), in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s err = %v, want invalid input", name, err)
			}
		}
	})
}

func encodedString(b []byte) string { return string(b) }
