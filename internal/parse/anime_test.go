// SPDX-License-Identifier: GPL-3.0

package parse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// Synthetic anime-syntax cases worked out by hand from the retained parser
// tables. These are not admitted SP01 labels: the about-200 independently
// labelled hard-case population stays unresolved in
// testdata/parser/populations.json (upstream-anime-200) until admitted
// source labels exist, and no case here invents canonical correspondence.
func TestAnimeSyntaxFamilies(t *testing.T) {
	p, err := NewParser(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		input     string
		title     string
		seasons   []int
		episodes  []int
		absolute  []int
		special   []string
		group     string
		hash      string
		part      int
		partial   bool
		specialFl bool
	}{
		{"fansub absolute with hash", "[SubsPlease] Frieren Beyond Journeys End - 07 (1080p) [ABCDEF12].mkv",
			"Frieren Beyond Journeys End", []int{0}, nil, []int{7}, nil, "SubsPlease", "ABCDEF12", 0, false, false},
		{"long running absolute", "[Erai-raws] Long Show - 1234 [1080p].mkv",
			"Long Show", []int{0}, nil, []int{1234}, nil, "Erai-raws", "", 0, false, false},
		{"version suffix keeps absolute", "[Group] Show Name - 07v2 [1080p].mkv",
			"Show Name", []int{0}, nil, []int{7}, nil, "Group", "", 0, false, false},
		{"decimal special stays exact text", "[Group] Show Name - 12.5 [1080p].mkv",
			"Show Name", []int{0}, nil, nil, []string{"12.5"}, "Group", "", 0, false, true},
		{"absolute range", "[Group] Show Name - 01-12 [1080p].mkv",
			"Show Name", []int{0}, nil, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, nil, "Group", "", 0, false, false},
		{"SxxEyy preference over trailing number", "Long Show S02E05 - 0999 1080p.mkv",
			"Long Show", []int{2}, []int{5}, nil, nil, "", "", 0, false, false},
		{"SxxEyy multi episode", "Show.Name.S01E01E02.1080p.mkv",
			"Show Name", []int{1}, []int{1, 2}, nil, nil, "", "", 0, false, false},
		{"season volume part", "Show.Name.S02.Vol.2.1080p.mkv",
			"Show Name", []int{2}, nil, nil, nil, "", "", 2, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt, err := p.ParseTitle(context.Background(), tc.input, KindSeries)
			if err != nil {
				t.Fatalf("ParseTitle: %v", err)
			}
			e := pt.Episode
			if e == nil {
				t.Fatalf("ParseTitle(%q): nil episode", tc.input)
			}
			if e.SeriesTitle != tc.title || !slices.Equal(e.SeasonNumbers, tc.seasons) ||
				!slices.Equal(e.EpisodeNumbers, tc.episodes) || !slices.Equal(e.AbsoluteEpisodeNumbers, tc.absolute) ||
				!slices.Equal(e.SpecialAbsoluteEpisodeNumbers, tc.special) || e.ReleaseGroup != tc.group ||
				e.ReleaseHash != tc.hash || e.SeasonPart != tc.part || e.IsPartialSeason != tc.partial || e.Special != tc.specialFl {
				t.Errorf("ParseTitle(%q) = title %q seasons %v eps %v abs %v specialAbs %v group %q hash %q part %d partial %v special %v",
					tc.input, e.SeriesTitle, e.SeasonNumbers, e.EpisodeNumbers, e.AbsoluteEpisodeNumbers,
					e.SpecialAbsoluteEpisodeNumbers, e.ReleaseGroup, e.ReleaseHash, e.SeasonPart, e.IsPartialSeason, e.Special)
			}
		})
	}
}

func TestAnimeHardCasePopulationStaysUnresolved(t *testing.T) {
	data, err := os.ReadFile("../../testdata/parser/populations.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Populations []struct {
			Name     string `json:"name"`
			Status   string `json:"status"`
			Declared string `json:"declared"`
		} `json:"populations"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, pop := range manifest.Populations {
		if pop.Name == "upstream-anime-200" {
			if pop.Status != "unresolved" || pop.Declared != "200 distinct" {
				t.Fatalf("upstream-anime-200 = %+v, want unresolved 200 distinct", pop)
			}
			return
		}
	}
	t.Fatal("upstream-anime-200 population missing")
}

func TestAnimeHostileNamesFailClosed(t *testing.T) {
	p, err := NewParser(Options{})
	if err != nil {
		t.Fatal(err)
	}
	long := "[Group] Show Name - 07 " + strings.Repeat("a", 4096) + ".mkv"
	if len(long) <= 4096 {
		t.Fatalf("control length = %d", len(long))
	}
	for name, input := range map[string]string{"too long": long, "invalid utf8": "\xff\xfe Show - 07"} {
		_, err := p.ParseTitle(context.Background(), input, KindSeries)
		var re *ReasonError
		if !errors.As(err, &re) {
			t.Errorf("%s: error = %v, want *ReasonError", name, err)
		}
	}
}
