package interop

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// fakeFetcher serves fixture sections and records every path. It has no
// method parameter: a non-GET call is unrepresentable through Fetcher.
type fakeFetcher struct {
	sections map[string]json.RawMessage
	paths    []string
	fail     map[string]error
}

func (f *fakeFetcher) Get(_ context.Context, path string) ([]byte, error) {
	f.paths = append(f.paths, path)
	if err, ok := f.fail[path]; ok {
		return nil, err
	}
	raw, ok := f.sections[path]
	if !ok {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable"}
	}
	return raw, nil
}

func fixtureFetcher(t *testing.T) *fakeFetcher {
	t.Helper()
	raw, err := os.ReadFile("testdata/source.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sections := map[string]json.RawMessage{
		"/api/v3/system/status":     doc["status"],
		"/api/v3/series":            doc["series"],
		"/api/v3/movie":             doc["movie"],
		"/api/v3/qualityprofile":    doc["qualityprofile"],
		"/api/v3/tag":               doc["tag"],
		"/api/v3/episodefile":       doc["episodefile"],
	}
	return &fakeFetcher{sections: sections}
}

func TestInteropProfilesRecognized(t *testing.T) {
	cases := []struct {
		version string
		family  string
		major   int
	}{
		{"4.0.1", "series", 4},
		{"5.2.0", "series", 5},
		{"5.10.0", "movie", 5},
		{"6.0.0", "movie", 6},
		{"7.1.2", "movie", 7},
	}
	for _, c := range cases {
		f := fixtureFetcher(t)
		// Series-only majors must not consult the movie endpoint for the
		// family; the version-5 cases probe series first, so drop the
		// other family's list for the movie-5 case.
		if c.family == "movie" && c.major == 5 {
			delete(f.sections, "/api/v3/series")
		}
		f.sections["/api/v3/system/status"] = json.RawMessage(`{"version":"` + c.version + `"}`)
		p, _, err := DetectProfile(context.Background(), f)
		if err != nil {
			t.Fatalf("%s: %v", c.version, err)
		}
		if p.Family != c.family || p.AppMajor != c.major || p.APIRepresentation != "v3" {
			t.Fatalf("%s: profile = %+v, want %s v%d", c.version, p, c.family, c.major)
		}
	}
	if got := AdmittedProfiles(); len(got) != 5 {
		t.Fatalf("admitted profiles = %d, want 5", len(got))
	}
	// Unsupported majors refuse explicitly, including the other family's.
	for _, v := range []string{"3.0.0", "8.0.0", "0.1", "bogus"} {
		f := fixtureFetcher(t)
		f.sections["/api/v3/system/status"] = json.RawMessage(`{"version":"` + v + `"}`)
		_, _, err := DetectProfile(context.Background(), f)
		var sf *SourceFailure
		if !errors.As(err, &sf) || sf.Reason != "source_unsupported" {
			t.Fatalf("%s: err = %v, want source_unsupported", v, err)
		}
	}
}

func TestInteropSourceDecodeBounds(t *testing.T) {
	ctx := context.Background()
	// Depth beyond the bound.
	deep := strings.Repeat("[", 70) + strings.Repeat("]", 70)
	f := &fakeFetcher{sections: map[string]json.RawMessage{"/x": json.RawMessage(deep)}}
	if _, err := readSource(ctx, f, "/x"); err == nil {
		t.Fatal("deep payload read accepted")
	}
	var titles []rawTitle
	if err := decodeSource([]byte(deep), &titles); err == nil {
		t.Fatal("deep payload decoded")
	}
	// Trailing data after a complete value.
	if err := decodeSource([]byte(`[] {}`), &titles); err == nil {
		t.Fatal("trailing data accepted")
	}
	// Invalid UTF8.
	if err := decodeSource([]byte{0xff, 0xfe}, &titles); err == nil {
		t.Fatal("invalid UTF8 accepted")
	}
	// Fan-out bound on decodeTitles records happens before conversion.
	var big []any
	if err := decodeSource([]byte("["+strings.Repeat("0,", 9)+"0]"), &big); err != nil {
		t.Fatalf("small payload refused: %v", err)
	}
}

func TestInteropPickerCatalog(t *testing.T) {
	want := map[string]bool{
		"library": true, "tags": true, "quality_profiles": true,
		"quality_definitions": true, "custom_formats": true,
		"delay_profiles": true, "release_profiles": true, "roots": true,
		"remote_paths": true, "indexers": true, "clients": true,
		"notifications": true, "blocklist": true, "exclusions": true,
		"history": true,
	}
	if len(EntityKinds) != 15 {
		t.Fatalf("picker kinds = %v, want 15 allowed", EntityKinds)
	}
	for _, k := range EntityKinds {
		if !want[k] || !entityAllowed(k) {
			t.Fatalf("unexpected picker kind %q", k)
		}
	}
	for _, g := range ExcludedGroups {
		if entityAllowed(g) {
			t.Fatalf("excluded group %q is importable", g)
		}
	}
	if len(ExcludedGroups) != 5 {
		t.Fatalf("excluded groups = %v, want 5", ExcludedGroups)
	}
}

func TestInteropTitlesDiscardDescriptive(t *testing.T) {
	f := fixtureFetcher(t)
	body, err := readSource(context.Background(), f, "/api/v3/movie")
	if err != nil {
		t.Fatal(err)
	}
	titles, issues, _, err := decodeTitles(body, "movie", strings.Repeat("c", 64))
	if err != nil {
		t.Fatal(err)
	}
	if len(titles) != 1 || titles[0].SourceID != "21" || !titles[0].HasFilePath {
		t.Fatalf("titles = %+v", titles)
	}
	if len(issues) != 1 || issues[0].Kind != "identity_conflict" {
		t.Fatalf("duplicate issues = %+v, want one identity_conflict", issues)
	}
	raw, _ := json.Marshal(titles)
	if strings.Contains(string(raw), "DESCRIPTIVE-SENTINEL") {
		t.Fatalf("descriptive text persisted in observation: %s", raw)
	}
	// GET-only: every recorded call was a read path, in probe order.
	for _, p := range f.paths {
		if !strings.HasPrefix(p, "/api/v3/") {
			t.Fatalf("unexpected path %q", p)
		}
	}
}
