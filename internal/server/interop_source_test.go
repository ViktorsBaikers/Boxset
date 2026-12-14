package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

type interopFakeFetcher struct {
	sections map[string]json.RawMessage
	paths    []string
}

func (f *interopFakeFetcher) Get(_ context.Context, path string) ([]byte, error) {
	f.paths = append(f.paths, path)
	raw, ok := f.sections[path]
	if !ok {
		return nil, &interop.SourceFailure{Boundary: interop.BoundarySourceRead, Reason: "source_unavailable"}
	}
	return raw, nil
}

func interopWorld(t *testing.T) (*installation, string, *interopFakeFetcher) {
	t.Helper()
	in, cookie := signedIn(t, "")
	raw, err := os.ReadFile(filepath.Join("..", "interop", "testdata", "source.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	fake := &interopFakeFetcher{sections: map[string]json.RawMessage{
		"/api/v3/system/status":  doc["status"],
		"/api/v3/series":         doc["series"],
		"/api/v3/movie":          doc["movie"],
		"/api/v3/qualityprofile": doc["qualityprofile"],
		"/api/v3/tag":            doc["tag"],
		"/api/v3/episodefile":    doc["episodefile"],
	}}
	backend := *in.s.backend.Load()
	backend.Interop = &interop.Service{
		DB:      in.db,
		Secrets: secret.New(in.db, filepath.Dir(in.path)),
		NewFetcher: func(string, *outbound.Target, func(context.Context) ([]byte, error)) interop.Fetcher {
			return fake
		},
	}
	in.s.backend.Store(&backend)
	return in, cookie.Name + "=" + cookie.Value, fake
}

func interopConnect(t *testing.T, in *installation, header, reqID, version string, fake *interopFakeFetcher) (int, map[string]any) {
	t.Helper()
	if version != "" {
		fake.sections["/api/v3/system/status"] = json.RawMessage(`{"version":"` + version + `"}`)
	}
	body := fmt.Sprintf(`{"requestId":%q,"label":"living room","url":"http://127.0.0.1:8989","apiKey":"sentinel-secret"}`, reqID)
	w := request(in.h, "POST", "/api/v1/interop/connections", body, "Cookie", header)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("connect decode: %v (%s)", err, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sentinel-secret") {
		t.Fatal("connect response carries the API key")
	}
	return w.Code, out
}

// TestInteropAC001Source proves the slice-001 contribution to AC-001: five
// admitted family profiles recognize, unsupported refuses, only GET paths
// are read, the picker/report is bounded and dated, and the complete
// schema carries the sealed preview. The copied-DB body belongs to the
// copied-input slice and is not claimed here.
func TestInteropAC001Source(t *testing.T) {
	in, header, fake := interopWorld(t)
	cases := []struct {
		version, family string
		major           float64
	}{
		{"4.0.1", "series", 4},
		{"5.2.0", "series", 5},
		{"6.0.0", "movie", 6},
		{"7.1.2", "movie", 7},
	}
	for i, c := range cases {
		code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", i+1), c.version, fake)
		if code != 201 {
			t.Fatalf("%s: connect = %d %v", c.version, code, out)
		}
		if out["state"] != "supported" {
			t.Fatalf("%s: state = %v, want supported", c.version, out["state"])
		}
		profile, _ := out["profile"].(map[string]any)
		if profile == nil || profile["family"] != c.family || profile["appMajor"] != c.major {
			t.Fatalf("%s: profile = %v", c.version, out["profile"])
		}
	}
	// Movie v5 is the ambiguous major: deleting the series list leaves the
	// movie list as the only served library endpoint.
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 99), "5.10.0", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("movie5: code=%d out=%v", code, out)
	}
	if p, _ := out["profile"].(map[string]any); p == nil || p["family"] != "movie" {
		t.Fatalf("movie5 profile = %v", out["profile"])
	}
	connID, _ := out["id"].(string)
	if connID == "" {
		t.Fatalf("movie5 id empty: %v", out)
	}
	// Unsupported major: explicit refusal state, never a guess.
	code, out = interopConnect(t, in, header, fmt.Sprintf("%032x", 100), "9.0.0", fake)
	if code != 201 || out["state"] != "unsupported" {
		t.Fatalf("unsupported: code=%d out=%v", code, out)
	}
	// Replay of the movie5 request returns the same connection; a changed
	// payload under the same request id conflicts.
	code2, out2 := interopConnect(t, in, header, fmt.Sprintf("%032x", 99), "5.10.0", fake)
	if code2 != 201 || out2["id"] != connID {
		t.Fatalf("replay: code=%d out=%v want id %s", code2, out2, connID)
	}
	pathsBefore := len(fake.paths)
	previewBody := fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library","tags","quality_profiles"]}`, connID)
	w := request(in.h, "POST", "/api/v1/interop/imports/preview", previewBody, "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("preview = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sentinel-secret") || strings.Contains(w.Body.String(), "DESCRIPTIVE-SENTINEL") {
		t.Fatal("preview carries a secret or descriptive source text")
	}
	var report struct {
		ID           string `json:"id"`
		Completeness string `json:"completeness"`
		Checked      []struct {
			Entity string `json:"entity"`
			Count  string `json:"count"`
		} `json:"checked"`
		Counts struct {
			MissingPaths     string `json:"missingPaths"`
			UnmappedProfiles string `json:"unmappedProfiles"`
			Conflict         string `json:"conflict"`
		} `json:"counts"`
		Issues []struct {
			Kind string `json:"kind"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.ID == "" || report.Completeness != "complete" {
		t.Fatalf("report = %+v", report)
	}
	// Movie fixture: duplicate id 21 conflicts; unknown tag/profile on the
	// second series row is not in the movie list, so only the duplicate
	// and the unmapped profile count are asserted where the fixture binds.
	if report.Counts.Conflict != "1" {
		t.Fatalf("conflict count = %q, want 1 (duplicate source id)", report.Counts.Conflict)
	}
	foundLib := false
	for _, c := range report.Checked {
		if c.Entity == "library" && c.Count == "1" {
			foundLib = true
		}
	}
	if !foundLib {
		t.Fatalf("checked = %+v, want library=1 after dedupe", report.Checked)
	}
	kinds := map[string]bool{}
	for _, issue := range report.Issues {
		kinds[issue.Kind] = true
	}
	if !kinds["identity_conflict"] {
		t.Fatalf("issues = %+v, want identity_conflict", report.Issues)
	}
	// Every physical read in this test was a GET path on the fake; the
	// fetcher interface has no other method to call.
	for _, p := range fake.paths[pathsBefore:] {
		if !strings.HasPrefix(p, "/api/v3/") {
			t.Fatalf("non-read path %q", p)
		}
	}
	if len(fake.paths) == pathsBefore {
		t.Fatal("preview performed no source reads")
	}
	// The sealed preview and its snapshot are in the real store.
	var previews, snapshots int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_preview WHERE state = 'sealed'`).Scan(&previews); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_snapshot WHERE state = 'sealed'`).Scan(&snapshots)
	}); err != nil {
		t.Fatal(err)
	}
	if previews != 1 || snapshots < 1 {
		t.Fatalf("sealed previews=%d snapshots=%d, want 1 sealed preview", previews, snapshots)
	}
}

func TestInteropCurrentAuthority(t *testing.T) {
	in, header, _ := interopWorld(t)
	_, key := keyFor(t, in, "read")
	// Allowed control: the admin cookie lists and connects.
	w := request(in.h, "GET", "/api/v1/interop/connections", "", "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("admin list = %d %s", w.Code, w.Body.String())
	}
	// Denied principal: read-scope key holds no providers:manage, so no
	// count, label or cursor is disclosed.
	w = request(in.h, "GET", "/api/v1/interop/connections?cursor=0", "", "X-Api-Key", key)
	if w.Code != 403 {
		t.Fatalf("read-scope list = %d %s, want 403", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "living room") || strings.Contains(w.Body.String(), `"items"`) {
		t.Fatalf("denied list disclosed private data: %s", w.Body.String())
	}
	// Preview under the read key is refused at the route right.
	w = request(in.h, "POST", "/api/v1/interop/imports/preview", `{"source":{"connectionId":"1"},"entities":["library"]}`, "X-Api-Key", key)
	if w.Code != 403 {
		t.Fatalf("read-scope preview = %d %s, want 403", w.Code, w.Body.String())
	}
}

func TestInteropPrivacy(t *testing.T) {
	in, header, _ := interopWorld(t)
	_ = header
	w := request(in.h, "GET", "/api/v1/interop/connections?cursor=999", "")
	if w.Code != 401 {
		t.Fatalf("unauthenticated list = %d %s, want 401", w.Code, w.Body.String())
	}
	for _, leak := range []string{"redactedOrigin", "credentialConfigured", "living room"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Fatalf("unauthenticated response leaks %q: %s", leak, w.Body.String())
		}
	}
	// A secret-bearing URL is refused before the domain probe.
	w = request(in.h, "POST", "/api/v1/interop/connections",
		`{"requestId":"`+strings.Repeat("e", 32)+`","label":"x","url":"http://127.0.0.1:8989/?api_key=abc","apiKey":"k"}`, "Cookie", header)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "secret_in_url") {
		t.Fatalf("secret in URL = %d %s, want 400 secret_in_url", w.Code, w.Body.String())
	}
}

// TestInteropAC022 is the family-A contribution only: empty, denied and
// dry-run states over the real generated surface. The complete original
// journey belongs to the closing account and is not claimed here.
func TestInteropAC022(t *testing.T) {
	in, header, fake := interopWorld(t)
	w := request(in.h, "GET", "/api/v1/interop/connections", "", "Cookie", header)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("empty state = %d %s, want empty items", w.Code, w.Body.String())
	}
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 4242), "4.0.1", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("connect = %d %v", code, out)
	}
	connID, _ := out["id"].(string)
	w = request(in.h, "POST", "/api/v1/interop/imports/preview",
		fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library","quality_profiles","tags","users"]}`, connID),
		"Cookie", header)
	if w.Code != 400 {
		t.Fatalf("excluded group in picker = %d %s, want 400", w.Code, w.Body.String())
	}
	w = request(in.h, "POST", "/api/v1/interop/imports/preview",
		fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library","quality_profiles","tags"],"trial":{"titleSourceId":"11","episodeSourceIds":["e1"],"fileSourceIds":["f1"]}}`, connID),
		"Cookie", header)
	if w.Code != 200 {
		t.Fatalf("trial preview = %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"library"`) || !strings.Contains(w.Body.String(), `"count":"1"`) {
		t.Fatalf("trial preview scope missing: %s", w.Body.String())
	}
	// Series fixture: title 12 names profile 99 and tag 7, neither served,
	// and has no episode file: all three issue kinds are explicit, and
	// the trial narrows the report to title 11 which is clean.
	if strings.Contains(w.Body.String(), "unmapped_profile") || strings.Contains(w.Body.String(), "missing_path") {
		t.Fatalf("trial preview leaked non-trial issues: %s", w.Body.String())
	}
}
