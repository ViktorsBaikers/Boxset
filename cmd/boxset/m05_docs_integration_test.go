//go:build integration && unix

package main

import (
	"os"
	"strings"
	"testing"
)

// TestM05UserExamples executes the admitted M05 user-page examples in
// docs/user/libraries-versions.md against one synthetic installation and
// prints TESTM05DOCS-PASS only on real success. The page currently carries
// no executable example block, so the test fails with an explicit BLOCKED
// reason naming the absent examples instead of inventing commands the
// guide does not publish.
func TestM05UserExamples(t *testing.T) {
	path := "../../docs/user/libraries-versions.md"
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var examples []string
	in := false
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case !in && trimmed == exampleFence:
			in = true
		case in && trimmed == "```":
			in = false
		case in && trimmed != "":
			examples = append(examples, trimmed)
		}
	}
	if in {
		t.Fatalf("%s: unterminated %s block", path, exampleFence)
	}
	if len(examples) == 0 {
		t.Fatalf("BLOCKED: %s publishes no %s examples to execute", path, exampleFence)
	}

	dir := t.TempDir()
	s := start(t, dir)
	s.waitReady(t)
	for _, example := range examples {
		args := exampleArgs(t, examples, example, nil)
		out, code := runDoc(t, dir, args...)
		if code != 0 {
			t.Fatalf("documented example %q: exit %d output %q", example, code, out)
		}
	}
	terminate(t, s)
	t.Logf("TESTM05DOCS-PASS commands=%d", len(examples))
}
