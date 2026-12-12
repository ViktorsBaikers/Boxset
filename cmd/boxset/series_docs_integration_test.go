//go:build integration && unix

package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// TestSeriesImportUserExamples executes the documented commands in
// docs/user/series-import.md against one synthetic installation and checks
// the guide's reason table names every verdict reason the search can
// return. The sealed first-access harness keeps its own want list; this
// test owns only the series guide.
func TestSeriesImportUserExamples(t *testing.T) {
	path := "../../docs/user/series-import.md"
	examples := docExamples(t, path)
	want := []string{
		"boxset serve",
		"boxset healthcheck",
	}
	for _, example := range examples {
		if !slices.Contains(want, example) {
			t.Fatalf("undocumented example %q in %s", example, path)
		}
	}
	for _, example := range want {
		if !slices.Contains(examples, example) {
			t.Fatalf("documented example %q is missing from %s", example, path)
		}
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{
		"in_scope",
		"season_pack_in_scope",
		"episode_out_of_scope",
		"release_unparsed",
		"daily_needs_date_scope",
		"no_episode_evidence",
		"season_unknown",
		"scope_not_found",
		"request_conflict",
		"cursor_stale",
	} {
		if !strings.Contains(string(body), "`"+reason+"`") {
			t.Fatalf("docs/user/series-import.md lacks the reason row for %q", reason)
		}
	}

	dir := t.TempDir()
	s := start(t, dir)
	s.waitReady(t)
	if out, code := runDoc(t, dir, exampleArgs(t, examples, "boxset healthcheck", nil)...); code != 0 || strings.TrimSpace(out) != "ready" {
		t.Fatalf("documented healthcheck: %d %q", code, out)
	}
	terminate(t, s)
	t.Logf("SERIES-USER-EXAMPLES-PASS commands=%d", len(examples))
}
