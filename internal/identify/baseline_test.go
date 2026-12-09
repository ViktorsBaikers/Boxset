package identify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

// labelledCase is one independent IM corpus label. The label names the final
// enhanced outcome; the baseline records only the pre-enhancement observation.
type labelledCase struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"`
	Filename          string `json:"filename"`
	Release           string `json:"release"`
	Client            string `json:"client"`
	ObservationClient string `json:"observationClient"`
	Members           int    `json:"members"`
	Completed         int    `json:"completed"`
	Materials         int    `json:"materials"`
	Slot              int64  `json:"slot"`
	Title             int64  `json:"title"`
	TargetSet         int64  `json:"targetSet"`
	TargetRevision    int64  `json:"targetRevision"`
	CurrentTargetSet  int64  `json:"currentTargetSet"`
	CurrentRevision   int64  `json:"currentTargetRevision"`
	Expect            string `json:"expect"`
	ExpectCode        string `json:"expectCode"`
}

// baselineRecord is one observed basic-import outcome before contextual or
// inspection recovery. It carries the input identity so a relabelled fixture
// cannot silently reuse the baseline.
type baselineRecord struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Filename    string `json:"filename"`
	InputDigest string `json:"inputDigest"`
	Outcome     string `json:"outcome"`
	Code        string `json:"code"`
	Title       string `json:"title"`
	Year        int    `json:"year"`
	Quality     string `json:"quality"`
}

func readCases(t *testing.T) []labelledCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "import", "cases.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []labelledCase
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c labelledCase
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("case line %q: %v", line, err)
		}
		if c.ID == "" || seen[c.ID] {
			t.Fatalf("case id %q is missing or duplicated", c.ID)
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func baselineInputDigest(c labelledCase) string {
	sum := sha256.Sum256([]byte(c.ID + "\x00" + c.Filename + "\x00" + c.Release))
	return hex.EncodeToString(sum[:])
}

func baselinePath() string {
	return filepath.Join("..", "..", "testdata", "import", "baseline.jsonl")
}

// TestBaseline records and then checks the observed basic-import outcomes on
// the independent labelled corpus. The baseline is written once from a real
// run with BOXSET_UPDATE_BASELINE=1; every later run compares those bytes.
func TestBaseline(t *testing.T) {
	cases := readCases(t)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	identifier := NewIdentifier(parser, nil)
	records := make([]baselineRecord, 0, len(cases))
	for _, c := range cases {
		basic := identifier.Basic(context.Background(), c.Filename)
		records = append(records, baselineRecord{
			ID: c.ID, Source: "basic_import_v1", Filename: c.Filename,
			InputDigest: baselineInputDigest(c), Outcome: basic.Outcome, Code: basic.Code,
			Title: basic.Title, Year: basic.Year, Quality: basic.Quality,
		})
	}

	var expected bytes.Buffer
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		expected.Write(data)
		expected.WriteByte('\n')
	}
	if os.Getenv("BOXSET_UPDATE_BASELINE") == "1" {
		// The baseline is an observation recorded once, before enhancement.
		// A recorded file is never rewritten to match later behaviour.
		if _, err := os.Stat(baselinePath()); err == nil {
			t.Fatal("baseline already recorded; it is never rewritten after the enhancement")
		}
		if err := os.WriteFile(baselinePath(), expected.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recorded, err := os.ReadFile(baselinePath())
	if err != nil {
		t.Fatalf("missing observed baseline: %v (record it with BOXSET_UPDATE_BASELINE=1 only before enhancement)", err)
	}
	if !bytes.Equal(recorded, expected.Bytes()) {
		t.Fatalf("basic-import baseline differs from the observed run:\n%s", recorded)
	}

	seen := map[string]bool{}
	for _, record := range records {
		seen[record.ID] = true
	}
	if len(seen) != len(cases) {
		t.Fatalf("baseline denominator = %d, want %d", len(seen), len(cases))
	}
	for i, c := range cases {
		if records[i].ID != c.ID {
			t.Fatalf("baseline order %d = %q, want %q", i, records[i].ID, c.ID)
		}
		// The basic path must not accept a negative or non-media label: an
		// automatic assignment there is the exact failure the enhancement fixes.
		if c.Kind != "positive" && records[i].Outcome == OutcomeAccepted {
			t.Fatalf("basic importer accepted %s label %s", c.Kind, c.ID)
		}
	}
	if records[0].ID == "im-001-unique-generic" && records[0].Outcome == OutcomeAccepted {
		t.Fatal("the generic movies.mp4 must stay review before contextual recovery")
	}
}
