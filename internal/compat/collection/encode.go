package collection

import (
	"encoding/json"
	"io"
	"slices"
	"sort"
)

// Encode writes the represented collection as deterministic JSON:
// titles by wire ID, files by wire ID, episodes by (season, number).
// Determinism is what lets a spooled body be checked byte-for-byte
// against an independent fresh build (AC-017), regardless of the
// order rows arrived in. It streams through one JSON encoder; the
// caller spools the stream to disk, never a whole-body buffer.
func Encode(w io.Writer, titles []RepresentedTitle) error {
	sorted := slices.Clone(titles)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].WireID < sorted[j].WireID })
	if sorted == nil {
		sorted = []RepresentedTitle{}
	}
	for i := range sorted {
		s := &sorted[i].Slot
		if s.Files == nil {
			s.Files = []RepresentedFile{}
		}
		if s.Episodes == nil {
			s.Episodes = []RepresentedEpisode{}
		}
		sort.Slice(s.Files, func(a, b int) bool { return s.Files[a].WireID < s.Files[b].WireID })
		sort.Slice(s.Episodes, func(a, b int) bool {
			if s.Episodes[a].Season != s.Episodes[b].Season {
				return s.Episodes[a].Season < s.Episodes[b].Season
			}
			return s.Episodes[a].Number < s.Episodes[b].Number
		})
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(sorted)
}
