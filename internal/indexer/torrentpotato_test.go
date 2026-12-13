package indexer

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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

const potatoUser = "potato-user"
const potatoPass = "secret-key"

var potatoWantAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(potatoUser+":"+potatoPass))

var potatoBinaryProfile = TorrentPotatoProfile{
	SizeUnit: torrentPotatoUnitBinaryMiB, SourceContractDigest: torrentPotatoDigestBinaryMiB,
}

// potatoDecimalRejectedProfile names the separate consumer parser's decimal
// reading. It is not an admitted producer unit: every use below expects a
// typed refusal, never a conversion.
var potatoDecimalRejectedProfile = TorrentPotatoProfile{
	SizeUnit: "decimal_megabytes", SourceContractDigest: "069a49902b10eb28ce3e94e8a55eab976cef3b49",
}

type potatoCaptured struct {
	method string
	path   string
	query  url.Values
	raw    string
	auth   string
	count  int
}

func potatoServer(t *testing.T, captured *potatoCaptured, answer func(q url.Values) (int, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		captured.method, captured.path, captured.raw = r.Method, r.URL.Path, r.URL.RawQuery
		captured.query = r.URL.Query()
		captured.auth = r.Header.Get("Authorization")
		captured.count++
		if captured.auth != potatoWantAuth {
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

func potatoEntry(id any, fields map[string]any) string {
	entry := map[string]any{
		"release_name": fmt.Sprintf("Neutral.Movie.%v.1080p", id),
		"download_url": fmt.Sprintf("https://peer.test/dl/%v.torrent", id),
		"details_url":  fmt.Sprintf("https://peer.test/details/%v", id),
		"size":         int64(2), "seeders": int64(12), "leechers": int64(3),
		"publish_date": "2024-01-02 03:04:05",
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

func potatoEnvelope(rows ...string) string {
	return fmt.Sprintf(`{"results":[%s]}`, strings.Join(rows, ","))
}

func potatoTestSource(t *testing.T) (*Source, *store.DB) {
	t.Helper()
	return potatoTestSourceWithSlot(t, func(context.Context) (func(), error) { return func() {}, nil })
}

// potatoTestSourceWithSlot builds a test source whose outbound slot is the
// given hook: the slot runs after the profile load and before the send
// guard, the blocked-send seam a mid-flight profile mutation needs.
func potatoTestSourceWithSlot(t *testing.T, slot func(context.Context) (func(), error)) (*Source, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:    slot,
		Version: "test",
	})
	return New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return time.Unix(1705028645, 0) }}), db
}

func savePotato(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	return savePotatoProfile(t, source, baseURL, potatoBinaryProfile)
}

func savePotatoProfile(t *testing.T, source *Source, baseURL string, profile TorrentPotatoProfile) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "torrentpotato", Name: "TorrentPotato Tracker", Kind: "torrentpotato", BaseURL: baseURL, APIPath: "/api",
		Username: potatoUser, Passkey: potatoPass,
		SizeUnit: profile.SizeUnit, SourceContractDigest: profile.SourceContractDigest,
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.SizeUnit != profile.SizeUnit || saved.SourceContractDigest != profile.SourceContractDigest {
		t.Fatalf("saved profile = %q %q, want the configured pair", saved.SizeUnit, saved.SourceContractDigest)
	}
	return saved
}

func enablePotato(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.TorrentPotatoTest(t.Context(), saved.ID); err != nil {
		t.Fatalf("torrentpotato test: %v", err)
	}
	got, err := source.Get(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(t.Context(), SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		SizeUnit: got.SizeUnit, SourceContractDigest: got.SourceContractDigest,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	return enabled
}

func TestM06TorrentPotato(t *testing.T) {
	t.Run("producer binary golden bytes are digest-bound and checked", func(t *testing.T) {
		// The admitted discriminator: the producer truncates 1048576 source
		// bytes to wire 1 MiB; converting that wire value back at the
		// producer scale gives 1048576. A separate consumer parser reads
		// wire 1 as 1000000 bytes — that reading is not a producer unit,
		// admits no profile here, and its digest refuses as unproved. The
		// endpoint name never chooses a unit.
		cells := []struct {
			wire    int64
			profile TorrentPotatoProfile
			want    int64
		}{
			{0, potatoBinaryProfile, 0},
			{1, potatoBinaryProfile, 1048576},
			{1048576, potatoBinaryProfile, 1099511627776},
			{math.MaxInt64 / 1048576, potatoBinaryProfile, (math.MaxInt64 / 1048576) * 1048576},
		}
		for _, cell := range cells {
			got, err := torrentPotatoBytes(cell.wire, cell.profile)
			if err != nil || got != cell.want {
				t.Fatalf("bytes(%d,%q) = %d err %v, want %d", cell.wire, cell.profile.SizeUnit, got, err, cell.want)
			}
		}
		for _, bad := range []struct {
			wire    int64
			profile TorrentPotatoProfile
			want    error
		}{
			{1, potatoDecimalRejectedProfile, ErrTorrentPotatoProfileUnknown},
			{math.MaxInt64/1048576 + 1, potatoBinaryProfile, ErrTorrentPotatoSize},
			{-1, potatoBinaryProfile, ErrTorrentPotatoSize},
			{1, TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown},
			{1, TorrentPotatoProfile{SizeUnit: "decimal_megabytes", SourceContractDigest: torrentPotatoDigestBinaryMiB}, ErrTorrentPotatoProfileUnknown},
			{1, TorrentPotatoProfile{SizeUnit: torrentPotatoUnitBinaryMiB, SourceContractDigest: potatoDecimalRejectedProfile.SourceContractDigest}, ErrTorrentPotatoProfileUnknown},
			{1, TorrentPotatoProfile{SizeUnit: torrentPotatoUnitBinaryMiB, SourceContractDigest: strings.Repeat("0", 64)}, ErrTorrentPotatoProfileUnknown},
			{1, TorrentPotatoProfile{SizeUnit: "megabytes", SourceContractDigest: torrentPotatoDigestBinaryMiB}, ErrTorrentPotatoProfileUnknown},
		} {
			if _, err := torrentPotatoBytes(bad.wire, bad.profile); !errors.Is(err, bad.want) {
				t.Fatalf("bytes(%d,%+v) err = %v, want %v", bad.wire, bad.profile, err, bad.want)
			}
		}
		for _, bad := range []TorrentPotatoProfile{
			{SizeUnit: "decimal_megabytes", SourceContractDigest: torrentPotatoDigestBinaryMiB},
			{SizeUnit: torrentPotatoUnitBinaryMiB, SourceContractDigest: potatoDecimalRejectedProfile.SourceContractDigest},
			{SizeUnit: torrentPotatoUnitBinaryMiB, SourceContractDigest: strings.Repeat("0", 64)},
			{SizeUnit: "megabytes", SourceContractDigest: torrentPotatoDigestBinaryMiB},
			{SizeUnit: "", SourceContractDigest: ""},
		} {
			if _, err := ValidateTorrentPotatoProfile(bad.SizeUnit, bad.SourceContractDigest); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("validate(%+v) err = %v, want invalid", bad, err)
			}
		}
		if got := fmt.Sprint(TorrentPotatoSizeUnits()); got != "[binary_mebibytes]" {
			t.Fatalf("size units = %s", got)
		}
	})

	t.Run("positive movie search retains admitted facts and no secret", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("search") == "-" {
				return 0, potatoEnvelope()
			}
			return 0, potatoEnvelope(
				potatoEntry("magnet1", map[string]any{
					"download_url": "magnet:?xt=urn:btih:ABCDEF0123&dn=Neutral",
					"size":         int64(2),
				}),
				potatoEntry(int64(7), map[string]any{
					"download_url": "https://peer.test/dl/7.torrent?passkey=secret-key",
					"size":         int64(0), "seeders": int64(-1), "leechers": nil,
					"publish_date": "2024-01-02T03:04:05Z",
				}),
				potatoEntry(int64(8), map[string]any{"size": nil}),
				potatoEntry(int64(9), map[string]any{"size": math.MaxInt64/1048576 + 1}),
				potatoEntry(int64(10), map[string]any{"size": int64(-5)}),
			)
		})
		defer srv.Close()
		source, db := potatoTestSource(t)
		saved := savePotato(t, source, srv.URL)
		enabled := enablePotato(t, source, saved)

		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral movie", Year: 2024})
		if err != nil {
			t.Fatal(err)
		}
		if captured.method != "GET" || captured.path != "/" || captured.auth != potatoWantAuth {
			t.Fatalf("wire = %s %s auth %q", captured.method, captured.path, captured.auth)
		}
		if captured.query.Get("search") != "neutral movie 2024" || captured.query.Get("imdbid") != "" {
			t.Fatalf("query = %s, want literal search key with title year", captured.raw)
		}
		if strings.Contains(captured.raw, potatoPass) || strings.Contains(captured.raw, potatoUser) || strings.Contains(captured.raw, "apikey") {
			t.Fatalf("credential travelled in the URL query %q", captured.raw)
		}
		if result.State != "complete" || len(result.Releases) != 2 {
			t.Fatalf("result = %+v, want the two representable entries only (missing/overflow/negative skipped)", result)
		}
		first := result.Releases[0]
		if first.SizeBytes != 2097152 {
			t.Fatalf("magnet size = %d, want 2 binary mebibytes exact", first.SizeBytes)
		}
		if !strings.Contains(first.Key, "ABCDEF0123") {
			t.Fatalf("magnet key = %q, want the retained magnet hash identity", first.Key)
		}
		if first.Seeders.State != FactKnown || first.Seeders.Value != 12 || first.Peers.State != FactKnown || first.Peers.Value != 15 {
			t.Fatalf("counts = %+v peers %+v, want seeders 12 and peers 12+3 summed", first.Seeders, first.Peers)
		}
		if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("published = %d", first.Published)
		}
		second := result.Releases[1]
		if second.SizeBytes != 0 {
			t.Fatalf("known zero wire size became %d bytes, want exact zero", second.SizeBytes)
		}
		if second.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
			t.Fatalf("second published = %d, want the RFC3339 row retained", second.Published)
		}
		if second.Seeders.State != FactUnknown || second.Peers.State != FactUnknown {
			t.Fatalf("counts = %+v peers %+v, want -1 seeders and missing leechers unknown", second.Seeders, second.Peers)
		}
		encoded, _ := json.Marshal(enabled)
		if strings.Contains(string(encoded), potatoPass) || strings.Contains(string(encoded), potatoUser) {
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
			if want := "magnet:?xt=urn:btih:ABCDEF0123&dn=Neutral"; locator != want {
				return fmt.Errorf("locator = %q, want retained magnet %q", locator, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(persisted, potatoPass) || strings.Contains(persisted, potatoUser) {
			t.Fatalf("secret in persisted rows: %s", persisted)
		}
	})

	t.Run("caps knowledge is admitted TorrentPotato shape bound to the profile", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) { return 0, potatoEnvelope() })
		defer srv.Close()
		source, _ := potatoTestSource(t)
		saved := savePotato(t, source, srv.URL)
		caps, status, err := source.TorrentPotatoTest(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "ok" || caps.Representation != "torrentpotato" || caps.Protocol != "torrent" || caps.PageLimit != nil {
			t.Fatalf("caps = %+v status %+v", caps, status)
		}
		if caps.SizeUnit != potatoBinaryProfile.SizeUnit || caps.SourceContractDigest != potatoBinaryProfile.SourceContractDigest {
			t.Fatalf("caps profile = %q %q, want the configured digest-bound pair", caps.SizeUnit, caps.SourceContractDigest)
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
		if captured.query.Get("search") != "-" {
			t.Fatalf("test query = %s, want the verified recent search=- form", captured.raw)
		}
	})

	t.Run("unsupported modes and invalid filters refuse before send", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) { return 0, potatoEnvelope() })
		defer srv.Close()
		source, _ := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		for _, bad := range []TorrentPotatoFilter{{Text: "x", Series: true}, {Text: "x", Special: true}} {
			before := captured.count
			if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrCapabilityUnsupported) {
				t.Fatalf("filter %+v err = %v, want capability unsupported", bad, err)
			}
			if captured.count != before {
				t.Fatalf("unsupported filter %+v was sent", bad)
			}
		}
		for _, bad := range []TorrentPotatoFilter{{}, {Year: -1}, {Text: strings.Repeat("x", 513)}, {IMDb: strings.Repeat("x", 33)}} {
			before := captured.count
			if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("filter %+v err = %v, want ErrInvalidInput", bad, err)
			}
			if captured.count != before {
				t.Fatalf("invalid filter %+v was sent", bad)
			}
		}
		if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{IMDb: "tt0000100", Text: "ignored"}); err != nil {
			t.Fatal(err)
		}
		if captured.query.Get("imdbid") != "tt0000100" || captured.query.Get("search") != "" {
			t.Fatalf("imdb sent = %s, want literal imdbid key and no search", captured.raw)
		}
		// Save-side bounds: the profile is required, digest-bound, and potato-only.
		base := SaveInput{
			Key: "potbad", Name: "Bad", Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/api",
			Username: potatoUser, Passkey: potatoPass,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		}
		missing := base
		if _, err := source.Save(t.Context(), missing); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("missing profile save err = %v, want invalid", err)
		}
		mismatch := base
		mismatch.SizeUnit, mismatch.SourceContractDigest = "decimal_megabytes", potatoBinaryProfile.SourceContractDigest
		if _, err := source.Save(t.Context(), mismatch); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("mismatched profile save err = %v, want invalid", err)
		}
		unknown := base
		unknown.SizeUnit, unknown.SourceContractDigest = potatoBinaryProfile.SizeUnit, strings.Repeat("0", 64)
		if _, err := source.Save(t.Context(), unknown); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unknown digest save err = %v, want invalid", err)
		}
		feedKind := base
		feedKind.Kind, feedKind.Username, feedKind.Passkey, feedKind.APIKey = "newznab", "", "", "k"
		feedKind.SizeUnit, feedKind.SourceContractDigest = potatoBinaryProfile.SizeUnit, potatoBinaryProfile.SourceContractDigest
		if _, err := source.Save(t.Context(), feedKind); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("non-potato profile save err = %v, want invalid", err)
		}
	})

	t.Run("body refusals defeat HTTP success", func(t *testing.T) {
		bodies := map[string]string{
			"missing results":    `{}`,
			"null results":       `{"results":null}`,
			"nonintegral size":   `{"results":[{"release_name":"Neutral.Movie.1.1080p","download_url":"https://peer.test/dl/1.torrent","size":1.5}]}`,
			"string size":        `{"results":[{"release_name":"Neutral.Movie.1.1080p","download_url":"https://peer.test/dl/1.torrent","size":"1183"}]}`,
			"exponent size":      `{"results":[{"release_name":"Neutral.Movie.1.1080p","download_url":"https://peer.test/dl/1.torrent","size":1e3}]}`,
			"over maxint64 size": `{"results":[{"release_name":"Neutral.Movie.1.1080p","download_url":"https://peer.test/dl/1.torrent","size":9223372036854775808}]}`,
			"over body bound":    strings.Repeat("x", (1<<20)+1),
			"empty":              ``,
			"html":               `<html><body>denied</body></html>`,
			"array not envelope": `[]`,
			"truncated":          `{"results":[`,
		}
		for name, body := range bodies {
			captured := &potatoCaptured{}
			srv := potatoServer(t, captured, func(q url.Values) (int, string) { return 0, body })
			source, _ := potatoTestSource(t)
			saved := savePotato(t, source, srv.URL)
			if _, _, err := source.TorrentPotatoTest(t.Context(), saved.ID); !errors.Is(err, ErrProviderBody) {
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
			{http.StatusUnauthorized, ErrTorrentPotatoAuth},
			{http.StatusTooManyRequests, ErrTorrentPotatoQuota},
		} {
			captured := &potatoCaptured{}
			srv := potatoServer(t, captured, func(q url.Values) (int, string) { return cell.status, potatoEnvelope() })
			source, _ := potatoTestSource(t)
			saved := savePotato(t, source, srv.URL)
			_, status, err := source.TorrentPotatoTest(t.Context(), saved.ID)
			if !errors.Is(err, cell.want) {
				t.Fatalf("wire %d err = %v want %v", cell.status, err, cell.want)
			}
			if status.State != "failed" || captured.count != 1 {
				t.Fatalf("wire %d status %+v sends %d, want failed exactly one send", cell.status, status, captured.count)
			}
			srv.Close()
		}
	})

	t.Run("zero matches completes empty and rss is the recent form", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("search") == "-" {
				return 0, potatoEnvelope(potatoEntry(int64(7), nil))
			}
			return 0, potatoEnvelope()
		})
		defer srv.Close()
		source, _ := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "nothing"})
		if err != nil || result.State != "complete" || len(result.Releases) != 0 {
			t.Fatalf("zero result = %+v err %v", result, err)
		}
		result, err = source.TorrentPotatoRSS(t.Context(), enabled.ID, 30, nil)
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("rss = %+v err %v", result, err)
		}
		if captured.query.Get("search") != "-" {
			t.Fatalf("rss sent %s, want the verified recent form", captured.raw)
		}
		if len(result.Releases) == 1 && result.Releases[0].SizeBytes != 2097152 {
			t.Fatalf("rss size = %d, want exact binary conversion", result.Releases[0].SizeBytes)
		}
	})

	t.Run("credential never crosses to a redirected origin", func(t *testing.T) {
		other := &potatoCaptured{}
		otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			other.auth = r.Header.Get("Authorization")
			other.count++
			_, _ = fmt.Fprint(w, potatoEnvelope())
		}))
		defer otherSrv.Close()
		captured := &potatoCaptured{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured.count++
			captured.auth = r.Header.Get("Authorization")
			http.Redirect(w, r, otherSrv.URL+"/", http.StatusFound)
		}))
		defer srv.Close()
		source, _ := potatoTestSource(t)
		saved := savePotato(t, source, srv.URL)
		if _, _, err := source.TorrentPotatoTest(t.Context(), saved.ID); err == nil {
			t.Fatal("redirect to another origin was followed")
		}
		if captured.auth != potatoWantAuth {
			t.Fatalf("approved origin auth = %q", captured.auth)
		}
		if other.count != 0 || other.auth != "" {
			t.Fatalf("redirected origin sends %d auth %q, want no send and no credential", other.count, other.auth)
		}
	})

	t.Run("dispatch through Source.Test Search RSS fails closed", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			return 0, potatoEnvelope(potatoEntry(int64(9), nil))
		})
		defer srv.Close()
		source, db := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("dispatched search = %+v err %v", result, err)
		}
		if captured.method != "GET" || captured.path != "/" {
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
			Key: "potraw", Name: "Potato Raw", Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/api",
			Username: potatoUser, Passkey: potatoPass,
			SizeUnit: potatoBinaryProfile.SizeUnit, SourceContractDigest: potatoBinaryProfile.SourceContractDigest,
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
			t.Fatal("untested torrentpotato search was sent")
		}
		// Digest/config race: a capability payload stamped at a stale config
		// revision, or carrying a mismatched digest, refuses before send.
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE indexer_capability SET config_revision = config_revision + 999 WHERE source_id = ?`, int64(enabled.ID))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		before = captured.count
		if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"}); !errors.Is(err, ErrTorrentPotatoProfileUnknown) {
			t.Fatalf("stale profile err = %v, want profile unknown", err)
		}
		if captured.count != before {
			t.Fatal("stale-profile query was sent")
		}
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE indexer_capability SET config_revision = config_revision - 999 WHERE source_id = ?`, int64(enabled.ID))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		// Enabling under a changed, unproved profile refuses at validation:
		// only the one admitted producer profile can ever be unchanged.
		changed := SaveInput{
			ID: enabled.ID, Key: enabled.Key, Name: enabled.Name, Kind: enabled.Kind, BaseURL: enabled.BaseURL,
			APIPath: enabled.APIPath, Enabled: true,
			SizeUnit: potatoDecimalRejectedProfile.SizeUnit, SourceContractDigest: potatoDecimalRejectedProfile.SourceContractDigest,
			APILimit: enabled.APILimit, APIWindowSeconds: enabled.APIWindowSeconds,
			GrabLimit: enabled.GrabLimit, GrabWindowSeconds: enabled.GrabWindowSeconds,
			ExpectedRevision: enabled.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), changed); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("enable with unproved profile err = %v, want invalid", err)
		}
		// Kind-swap guards both directions need a fresh credential.
		feedEdit := SaveInput{
			ID: enabled.ID, Key: enabled.Key, Name: enabled.Name, Kind: "newznab", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: enabled.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), feedEdit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("potato-to-feed without fresh key err = %v, want invalid", err)
		}
		feedSaved, err := source.Save(t.Context(), SaveInput{
			Key: "feedswap", Name: "Feed Swap", Kind: "newznab", BaseURL: srv.URL, APIPath: "/api", APIKey: "k",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		potatoEdit := SaveInput{
			ID: feedSaved.ID, Key: feedSaved.Key, Name: feedSaved.Name, Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/api",
			SizeUnit: potatoBinaryProfile.SizeUnit, SourceContractDigest: potatoBinaryProfile.SourceContractDigest,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: feedSaved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), potatoEdit); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("feed-to-potato without fresh pair err = %v, want invalid", err)
		}
		filelistSaved, err := source.Save(t.Context(), SaveInput{
			Key: "flswap", Name: "FileList Swap", Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			Username: "fl-user", Passkey: "fl-pass",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		potatoToFilelist := SaveInput{
			ID: enabled.ID, Key: enabled.Key, Name: enabled.Name, Kind: "filelist", BaseURL: srv.URL, APIPath: "/api",
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: enabled.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), potatoToFilelist); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("potato-to-filelist without fresh pair err = %v, want invalid", err)
		}
		filelistToPotato := SaveInput{
			ID: filelistSaved.ID, Key: filelistSaved.Key, Name: filelistSaved.Name, Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/api",
			SizeUnit: potatoBinaryProfile.SizeUnit, SourceContractDigest: potatoBinaryProfile.SourceContractDigest,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
			ExpectedRevision: filelistSaved.ConfigRevision,
		}
		if _, err := source.Save(t.Context(), filelistToPotato); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("filelist-to-potato without fresh pair err = %v, want invalid", err)
		}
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
			t.Fatalf("potato-to-feed with fresh key err = %v, want success", err)
		}
		if swapped.Kind != "newznab" {
			t.Fatalf("swapped kind = %q, want newznab", swapped.Kind)
		}
		if v, c := secretVersion(enabled.Key); v == beforeVersion && c == beforeCipher {
			t.Fatal("potato-to-feed with fresh key did not reseal the secret")
		}
		potatoEdit.Username, potatoEdit.Passkey = "fresh-user", "fresh-pass"
		swapped, err = source.Save(t.Context(), potatoEdit)
		if err != nil {
			t.Fatalf("feed-to-potato with fresh pair err = %v, want success", err)
		}
		if swapped.Kind != "torrentpotato" {
			t.Fatalf("swapped kind = %q, want torrentpotato", swapped.Kind)
		}
	})

	t.Run("query body refusal persists unavailable with one send and zero rows", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("search") == "neutral" {
				return 0, `{}`
			}
			return 0, potatoEnvelope()
		})
		defer srv.Close()
		source, db := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		before := captured.count
		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"})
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

	t.Run("search path honours non-default APIPath", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			return 0, potatoEnvelope(potatoEntry(int64(42), nil))
		})
		defer srv.Close()
		source, _ := potatoTestSource(t)
		saved, err := source.Save(t.Context(), SaveInput{
			Key: "potprefix", Name: "Potato Prefix", Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/prefix",
			Username: potatoUser, Passkey: potatoPass,
			SizeUnit: potatoBinaryProfile.SizeUnit, SourceContractDigest: potatoBinaryProfile.SourceContractDigest,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		})
		if err != nil {
			t.Fatal(err)
		}
		enabled := enablePotato(t, source, saved)
		if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"}); err != nil {
			t.Fatal(err)
		}
		if captured.path != "/prefix" {
			t.Fatalf("search path = %q, want /prefix", captured.path)
		}
	})

	t.Run("grab refuses typed with zero sends", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			return 0, potatoEnvelope(potatoEntry(int64(9), nil))
		})
		defer srv.Close()
		source, _ := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"})
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("seed search = %+v err %v", result, err)
		}
		before := captured.count
		if _, err := source.FetchArtifact(t.Context(), result.Releases[0].Ref.ID, result.Releases[0].Ref.Revision, nil); !errors.Is(err, ErrCapabilityUnsupported) {
			t.Fatalf("grab err = %v, want capability unsupported", err)
		}
		if captured.count != before {
			t.Fatal("torrentpotato grab reached the wire")
		}
	})

	t.Run("producer wire size converts at the producer scale on the search surface", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("search") == "-" {
				return 0, potatoEnvelope()
			}
			return 0, potatoEnvelope(potatoEntry(int64(1183), map[string]any{"size": int64(1183)}))
		})
		defer srv.Close()
		source, _ := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"})
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("producer search = %+v err %v", result, err)
		}
		if result.Releases[0].SizeBytes != 1240465408 {
			t.Fatalf("producer bytes = %d, want literal 1183 binary mebibytes", result.Releases[0].SizeBytes)
		}
	})

	t.Run("unproved decimal profile refuses save with zero sends", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) { return 0, potatoEnvelope() })
		defer srv.Close()
		source, _ := potatoTestSource(t)
		if _, err := source.Save(t.Context(), SaveInput{
			Key: "potdec", Name: "Decimal", Kind: "torrentpotato", BaseURL: srv.URL, APIPath: "/api",
			Username: potatoUser, Passkey: potatoPass,
			SizeUnit: potatoDecimalRejectedProfile.SizeUnit, SourceContractDigest: potatoDecimalRejectedProfile.SourceContractDigest,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("decimal profile save err = %v, want invalid", err)
		}
		if captured.count != 0 {
			t.Fatal("decimal profile save reached the wire")
		}
	})

	t.Run("magnet without btih hashes the locator", func(t *testing.T) {
		captured := &potatoCaptured{}
		locator := "magnet:?dn=Neutral.Movie&xt=urn:sha1:ABCDEF0123"
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			if q.Get("search") == "-" {
				return 0, potatoEnvelope()
			}
			return 0, potatoEnvelope(potatoEntry(int64(3), map[string]any{"download_url": locator}))
		})
		defer srv.Close()
		source, _ := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		result, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"})
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("search = %+v err %v", result, err)
		}
		want := "torrentpotato:" + sha256Hex([]byte(locator))
		if result.Releases[0].Key != want {
			t.Fatalf("key = %q, want hashed locator %q", result.Releases[0].Key, want)
		}
		if strings.Contains(result.Releases[0].Key, "magnet:") || strings.Contains(result.Releases[0].Key, "Neutral") {
			t.Fatalf("key carries the verbatim locator: %q", result.Releases[0].Key)
		}
	})

	t.Run("profile changed after load refuses at the send guard with zero sends", func(t *testing.T) {
		for _, mutation := range []string{"revision", "digest"} {
			captured := &potatoCaptured{}
			srv := potatoServer(t, captured, func(q url.Values) (int, string) {
				return 0, potatoEnvelope(potatoEntry(int64(5), nil))
			})
			var db *store.DB
			var savedID int64
			armed := false
			source, opened := potatoTestSourceWithSlot(t, func(ctx context.Context) (func(), error) {
				if armed {
					armed = false
					_ = db.Write(ctx, func(tx *sql.Tx) error {
						if mutation == "digest" {
							var payload string
							if err := tx.QueryRowContext(ctx, `SELECT payload FROM indexer_capability WHERE source_id = ?`, savedID).Scan(&payload); err != nil {
								return err
							}
							payload = strings.Replace(payload, potatoBinaryProfile.SourceContractDigest, strings.Repeat("0", 64), 1)
							_, err := tx.ExecContext(ctx, `UPDATE indexer_capability SET payload = ? WHERE source_id = ?`, payload, savedID)
							return err
						}
						_, err := tx.ExecContext(ctx, `UPDATE indexer_capability SET config_revision = config_revision + 999 WHERE source_id = ?`, savedID)
						return err
					})
				}
				return func() {}, nil
			})
			db = opened
			enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
			savedID = int64(enabled.ID)
			before := captured.count
			armed = true
			_, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"})
			if err == nil || !strings.Contains(err.Error(), "policy_conflict") || !strings.Contains(err.Error(), "profile_changed") {
				t.Fatalf("%s mutation err = %v, want policy-conflict profile_changed refusal", mutation, err)
			}
			if captured.count != before {
				t.Fatalf("%s mutation sent %d requests, want zero sends", mutation, captured.count-before)
			}
			srv.Close()
		}
	})

	t.Run("mismatched payload and absent capability profile refuse before send", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) {
			return 0, potatoEnvelope(potatoEntry(int64(5), nil))
		})
		defer srv.Close()
		source, db := potatoTestSource(t)
		enabled := enablePotato(t, source, savePotato(t, source, srv.URL))
		mutate := func(sqlText string, args ...any) {
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), sqlText, args...)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		var payload string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT payload FROM indexer_capability WHERE source_id = ?`, int64(enabled.ID)).Scan(&payload)
		}); err != nil {
			t.Fatal(err)
		}
		mismatched := strings.Replace(payload, potatoBinaryProfile.SourceContractDigest, strings.Repeat("0", 64), 1)
		mutate(`UPDATE indexer_capability SET payload = ? WHERE source_id = ?`, mismatched, int64(enabled.ID))
		before := captured.count
		if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"}); !errors.Is(err, ErrTorrentPotatoProfileUnknown) {
			t.Fatalf("mismatched payload err = %v, want profile unknown", err)
		}
		mutate(`DELETE FROM indexer_capability WHERE source_id = ?`, int64(enabled.ID))
		if _, err := source.TorrentPotatoQuery(t.Context(), enabled.ID, TorrentPotatoFilter{Text: "neutral"}); !errors.Is(err, ErrTorrentPotatoProfileUnknown) {
			t.Fatalf("absent capability err = %v, want profile unknown", err)
		}
		if captured.count != before {
			t.Fatal("profile refusal reached the wire")
		}
	})
}
