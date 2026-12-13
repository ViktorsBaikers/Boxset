// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestSeriesUnicodeClaims proves the independently labelled multilingual
// corpus: a season-and-episode label in any supported script or digit
// system yields the exact claim, while a bare ordinal, an episode-only
// label or a conflicting/duplicate cross-script label yields no claim.
func TestSeriesUnicodeClaims(t *testing.T) {
	data, err := os.ReadFile("../../testdata/import/series-unicode.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var cases int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c struct {
			Filename string `json:"filename"`
			Season   int    `json:"season"`
			Numbers  []int  `json:"numbers"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		cases++
		claims, reason := SeriesContextClaims(c.Filename)
		if reason != c.Reason {
			t.Fatalf("%q reason = %q, want %q (claims %+v)", c.Filename, reason, c.Reason, claims)
		}
		if c.Reason != "" {
			if len(claims) != 0 {
				t.Fatalf("%q claims = %+v, want none under reason %q", c.Filename, claims, c.Reason)
			}
			continue
		}
		if len(claims) != len(c.Numbers) {
			t.Fatalf("%q claims = %+v, want %d numbers", c.Filename, claims, len(c.Numbers))
		}
		for i, cl := range claims {
			if cl.Season != c.Season || cl.Number != c.Numbers[i] {
				t.Fatalf("%q claim %d = S%02dE%02d, want S%02dE%02d", c.Filename, i, cl.Season, cl.Number, c.Season, c.Numbers[i])
			}
		}
	}
	if cases != 19 {
		t.Fatalf("corpus cases = %d, want 19", cases)
	}
}

// TestSeriesUnicodeFold proves the scanning fold: fullwidth and
// Arabic-Indic digits fold to ASCII and NFD composes to NFC, in the
// comparison copy only.
func TestSeriesUnicodeFold(t *testing.T) {
	if got, want := seriesUnicodeFold("Ｓ０１Ｅ０２ ١٢٣"), "S01E02 123"; got != want {
		t.Fatalf("fold = %q, want %q", got, want)
	}
	if got := seriesUnicodeFold("Café"); got != "Café" {
		t.Fatalf("fold(NFD) = %q, want composed %q", got, "Café")
	}
}
