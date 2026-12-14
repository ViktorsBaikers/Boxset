package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Complete-refresh and correction fencing (SLICE-003), pure half: a
// streamed correspondence set seals only when every row validates, a
// correction fences new effects by per-title revisions, and a refresh
// diff classifies added/removed/changed references for review without
// touching files. Durable generation/pin/correction persistence is the
// 00029/00030 lifecycle and is not claimed here; activation consumes a
// seal, never a partial set.

const maxAnimeGenerationRows = 1000000

// AnimeGenerationSeal binds one complete validated correspondence set.
type AnimeGenerationSeal struct {
	Rows   int
	SHA256 string
}

func animeRefKey(r EpisodeReference) string {
	prov := ""
	if r.ProviderEpisode != nil {
		prov = r.ProviderEpisode.Namespace + "\x00" + r.ProviderEpisode.ID
	}
	s := r.Scope
	sv := func(v ScopeValue) string { return v.State + "/" + v.Value }
	return fmt.Sprintf("%d\x00%q\x00%q\x00%q\x00%q\x00%q\x00%q\x00%d\x00%q\x00%q\x00%q\x00%q\x00%q\x00%q\x00%q\x00%q",
		s.TitleID, s.Source.Family, s.Source.Release, s.Source.Schema, s.Source.PayloadSHA256,
		s.Source.LicenceID, s.Source.AttributionID, s.Source.ObservedAt, s.Order, r.Token, r.TokenKind, prov,
		sv(s.Release), sv(s.Season), sv(s.Cour), sv(s.ReleaseGroup))
}

func animeCorrLine(c Correspondence) string {
	var b strings.Builder
	b.WriteString(animeRefKey(c.Reference))
	fmt.Fprintf(&b, "\x00%q\x00%q", c.Disposition, c.EvidenceSHA256)
	for _, t := range sortedTargets(c.Targets) {
		fmt.Fprintf(&b, "\x00%d/%d", t.EpisodeID, t.PartID)
	}
	return b.String()
}

// SealAnimeCorrespondence validates a complete staged set and binds it by
// a deterministic digest. Any malformed late row refuses the whole seal,
// so inactive data can never become authoritative on partial input.
func SealAnimeCorrespondence(corrs []Correspondence) (AnimeGenerationSeal, error) {
	if len(corrs) == 0 {
		return AnimeGenerationSeal{}, invalid("correspondences", "complete generation needs at least one row")
	}
	if len(corrs) > maxAnimeGenerationRows {
		return AnimeGenerationSeal{}, invalid("correspondences", "at most 1000000 rows per generation")
	}
	lines := make([]string, len(corrs))
	for i, c := range corrs {
		if err := c.validate(); err != nil {
			return AnimeGenerationSeal{}, err
		}
		lines[i] = animeCorrLine(c)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return AnimeGenerationSeal{Rows: len(corrs), SHA256: hex.EncodeToString(sum[:])}, nil
}

// CheckAnimeFence reports whether every expected title revision is still
// current. A superseded or conflicting accepted correction therefore
// fences the next file effect; extra current titles do not fence.
func CheckAnimeFence(expected, current []AnimeKeyedRevision) (bool, error) {
	exp, err := fenceMap(expected, "expected_revision")
	if err != nil {
		return false, err
	}
	cur, err := fenceMap(current, "current_revision")
	if err != nil {
		return false, err
	}
	for title, want := range exp {
		if got, ok := cur[title]; !ok || got != want {
			return false, nil
		}
	}
	return true, nil
}

// AnimeCorrespondenceChange is one refresh classification. It is review
// evidence only: upstream renumbering recorded here moves no files and
// changes no canonical identity.
type AnimeCorrespondenceChange struct {
	Reference EpisodeReference
	Change    string // confirmed | added | removed | changed | ambiguous
	Before    []AnimeTarget
	After     []AnimeTarget
}

// DiffAnimeCorrespondences classifies references between two complete
// sets. Duplicate references on either side are ambiguous, never a
// guessed match.
func DiffAnimeCorrespondences(before, after []Correspondence) ([]AnimeCorrespondenceChange, error) {
	if len(before) > maxAnimeGenerationRows || len(after) > maxAnimeGenerationRows {
		return nil, invalid("correspondences", "at most 1000000 rows per generation")
	}
	index := func(set []Correspondence) (map[string][]Correspondence, error) {
		out := make(map[string][]Correspondence, len(set))
		for _, c := range set {
			if err := c.validate(); err != nil {
				return nil, err
			}
			k := animeRefKey(c.Reference)
			out[k] = append(out[k], c)
		}
		return out, nil
	}
	b, err := index(before)
	if err != nil {
		return nil, err
	}
	a, err := index(after)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(b)+len(a))
	for k := range b {
		keys = append(keys, k)
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]AnimeCorrespondenceChange, 0, len(keys))
	for _, k := range keys {
		bs, as := b[k], a[k]
		ref := (afterRef(bs, as)).Reference
		switch {
		case len(bs) > 1 || len(as) > 1:
			out = append(out, AnimeCorrespondenceChange{Reference: ref, Change: "ambiguous"})
		case len(bs) == 0:
			out = append(out, AnimeCorrespondenceChange{Reference: ref, Change: "added", After: sortedTargets(as[0].Targets)})
		case len(as) == 0:
			out = append(out, AnimeCorrespondenceChange{Reference: ref, Change: "removed", Before: sortedTargets(bs[0].Targets)})
		case bs[0].Disposition == as[0].Disposition && bs[0].EvidenceSHA256 == as[0].EvidenceSHA256 && sameTargets(sortedTargets(bs[0].Targets), sortedTargets(as[0].Targets)):
			out = append(out, AnimeCorrespondenceChange{Reference: ref, Change: "confirmed", Before: sortedTargets(bs[0].Targets), After: sortedTargets(as[0].Targets)})
		default:
			out = append(out, AnimeCorrespondenceChange{Reference: ref, Change: "changed", Before: sortedTargets(bs[0].Targets), After: sortedTargets(as[0].Targets)})
		}
	}
	return out, nil
}

func afterRef(bs, as []Correspondence) Correspondence {
	if len(as) > 0 {
		return as[0]
	}
	return bs[0]
}
