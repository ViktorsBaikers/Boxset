package naming

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// TestSeriesNamingCorpus fixes the metadata-independent naming contract:
// with no descriptive episode title the default policy publishes the
// canonical-coordinate fallback, the explicit title wait retains the
// candidate instead, and a late-arriving episode title changes nothing
// about the rendered destination.
func TestSeriesNamingCorpus(t *testing.T) {
	f, err := os.Open("../../testdata/import/series-naming.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	type row struct {
		SeriesTitle  string  `json:"series_title"`
		EpisodeTitle *string `json:"episode_title"`
		Season       int     `json:"season"`
		Number       int     `json:"number"`
		WaitForTitle bool    `json:"wait_for_title"`
		Folder       string  `json:"folder"`
		File         string  `json:"file"`
		Wait         bool    `json:"wait"`
		Fallback     bool    `json:"fallback"`
	}
	line := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line++
		var r row
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("line %d: %v", line, err)
		}
		in := SeriesInput{
			SeriesTitle: metadata.Fact[string]{State: metadata.FactKnown, Value: r.SeriesTitle},
			Season:      r.Season,
			Number:      r.Number,
		}
		switch {
		case r.EpisodeTitle == nil:
			// unobserved descriptive title
		case *r.EpisodeTitle == "":
			in.EpisodeTitle = metadata.Fact[string]{State: metadata.FactKnown, Value: ""}
		default:
			in.EpisodeTitle = metadata.Fact[string]{State: metadata.FactKnown, Value: *r.EpisodeTitle}
		}
		got, err := SeriesNamingDecision(NamingConfig{WaitForTitle: r.WaitForTitle}, in)
		if err != nil {
			t.Fatalf("line %d: %v", line, err)
		}
		if got.Wait != r.Wait || got.Fallback != r.Fallback || got.Folder != r.Folder || got.File != r.File {
			t.Fatalf("line %d: got %+v, want folder=%q file=%q wait=%v fallback=%v", line, got, r.Folder, r.File, r.Wait, r.Fallback)
		}
		if r.Wait {
			if got.Publish || got.Reason.Code != SeriesWaitReason {
				t.Fatalf("line %d: wait decision = %+v, want retained wait with reason %q", line, got, SeriesWaitReason)
			}
		} else if !got.Publish {
			t.Fatalf("line %d: decision = %+v, want publish", line, got)
		}
		if strings.Contains(got.Folder, "..") || strings.Contains(got.File, "/") || strings.Contains(got.File, "\\") {
			t.Fatalf("line %d: decision escapes one component: %+v", line, got)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if line != 6 {
		t.Fatalf("corpus lines = %d, want 6", line)
	}
}

// TestSeriesNamingRefusals fixes the identity boundary: a missing or
// conflicting series title and impossible coordinates refuse instead of
// inventing a folder, while a hostile known series title is sanitised
// into one safe component.
func TestSeriesNamingRefusals(t *testing.T) {
	base := SeriesInput{
		SeriesTitle: metadata.Fact[string]{State: metadata.FactKnown, Value: "Neutral Show"},
		Season:      1,
		Number:      2,
	}
	cases := []struct {
		name   string
		mutate func(*SeriesInput)
		code   string
	}{
		{"series title unknown", func(in *SeriesInput) { in.SeriesTitle = metadata.Fact[string]{} }, "naming_fact_unknown"},
		{"series title conflict", func(in *SeriesInput) { in.SeriesTitle.State = metadata.FactConflict }, "naming_fact_conflict"},
		{"series title empty", func(in *SeriesInput) { in.SeriesTitle.Value = "" }, "naming_fact_invalid"},
		{"season negative", func(in *SeriesInput) { in.Season = -1 }, "naming_input_invalid"},
		{"number zero", func(in *SeriesInput) { in.Number = 0 }, "naming_input_invalid"},
	}
	for _, tc := range cases {
		in := base
		tc.mutate(&in)
		if _, err := SeriesNamingDecision(NamingConfig{}, in); err == nil || !strings.Contains(err.Error(), tc.code) {
			t.Fatalf("%s: err = %v, want %s", tc.name, err, tc.code)
		}
	}

	// Conflicting descriptive title is not a truthful title: the explicit
	// wait retains the candidate rather than publishing under a guess.
	in := base
	in.EpisodeTitle = metadata.Fact[string]{State: metadata.FactConflict, Value: "One of two"}
	got, err := SeriesNamingDecision(NamingConfig{WaitForTitle: true}, in)
	if err != nil || !got.Wait || got.Reason.Code != SeriesWaitReason {
		t.Fatalf("conflicting episode title under wait = %+v, %v; want retained wait", got, err)
	}

	hostile := base
	hostile.SeriesTitle.Value = "Bad/Show: *2026*?"
	got, err = SeriesNamingDecision(NamingConfig{}, hostile)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Publish || strings.Count(got.Folder, "/") != 1 {
		t.Fatalf("hostile series title decision = %+v, want one sanitised folder component", got)
	}
	if folder := strings.Split(got.Folder, "/")[0]; strings.ContainsAny(folder, `/\:*?"<>|`) {
		t.Fatalf("hostile series folder component = %q, want sanitised", folder)
	}
	if got.File != "S01E02" {
		t.Fatalf("hostile decision file = %q, want S01E02", got.File)
	}
}
