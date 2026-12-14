package mediaserver

import (
	"testing"
	"time"
)

func TestMatchObservationRules(t *testing.T) {
	req := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	fresh := time.Date(2026, 1, 1, 12, 1, 0, 0, time.UTC)
	stale := time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)
	item := func(files []string, ts time.Time, has bool) observedItem {
		return observedItem{ProviderItemID: "i1", FilePaths: files, HasTimestamp: has, ProviderUpdatedAt: ts}
	}
	cases := []struct {
		name  string
		items []observedItem
		path  string
		want  matchState
	}{
		{"exact fresh", []observedItem{item([]string{"/media/Film.mkv"}, fresh, true)}, "/media/Film.mkv", matchFresh},
		{"exact at request second", []observedItem{item([]string{"/media/Film.mkv"}, req, true)}, "/media/Film.mkv", matchFresh},
		{"exact stale", []observedItem{item([]string{"/media/Film.mkv"}, stale, true)}, "/media/Film.mkv", matchStale},
		{"no timestamp cannot be fresh", []observedItem{item([]string{"/media/Film.mkv"}, time.Time{}, false)}, "/media/Film.mkv", matchStale},
		{"basename in another directory", []observedItem{item([]string{"/media/other/Film.mkv"}, fresh, true)}, "/media/Film.mkv", matchNone},
		{"parent directory is not the file", []observedItem{item([]string{"/media"}, fresh, true)}, "/media/Film.mkv", matchNone},
		{"windows separators match", []observedItem{item([]string{`\media\Film.mkv`}, fresh, true)}, "/media/Film.mkv", matchFresh},
		{"second file in set matches", []observedItem{item([]string{"/media/Film.mkv", "/media/Film.srt"}, fresh, true)}, "/media/Film.srt", matchFresh},
		{"no items", nil, "/media/Film.mkv", matchNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, got := matchObservation(tc.items, tc.path, req)
			if got != tc.want {
				t.Fatalf("match = %v, want %v", got, tc.want)
			}
		})
	}
}
