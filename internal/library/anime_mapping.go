package library

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Scoped anime correspondence (SLICE-002): a filename, episode number or
// alias key never supplies a canonical target. Only a unique verified
// correspondence inside one complete scope (title, source revision, order,
// release/season/cour/release-group) yields actionable targets; every
// absent, conflicting, duplicate, recut or out-of-scope answer is a review
// decision with no targets, so no publication can consume it by mistake.
// Persistence of generations and pins is the 00029 lifecycle; this resolver
// is the pure decision over one already-staged correspondence set.

type ScopeValue struct {
	State string // known | unknown | not_applicable
	Value string
}

func (v ScopeValue) validate(name string) error {
	switch v.State {
	case "known":
		if len(v.Value) > 256 || !utf8.ValidString(v.Value) || strings.ContainsAny(v.Value, "\x00\x01") {
			return invalid(name, "known scope value must be clean UTF-8 of at most 256 bytes")
		}
	case "unknown", "not_applicable":
		if v.Value != "" {
			return invalid(name, v.State+" scope value carries no value")
		}
	default:
		return invalid(name, "scope state must be known, unknown or not_applicable")
	}
	return nil
}

var animeOrders = map[string]bool{
	"aired": true, "dvd": true, "scene": true, "absolute": true, "anidb_cour": true,
}

type ScopeRef struct {
	TitleID      TitleID
	Source       SourceRef
	Order        string
	Release      ScopeValue
	Season       ScopeValue
	Cour         ScopeValue
	ReleaseGroup ScopeValue
}

func (s ScopeRef) validate() error {
	if s.TitleID <= 0 {
		return invalid("scope_title_id", "must be positive")
	}
	if err := s.Source.validate(); err != nil {
		return err
	}
	if !animeOrders[s.Order] {
		return invalid("scope_order", "is not an admitted source order")
	}
	for _, f := range []struct {
		name string
		v    ScopeValue
	}{{"scope_release", s.Release}, {"scope_season", s.Season}, {"scope_cour", s.Cour}, {"scope_release_group", s.ReleaseGroup}} {
		if err := f.v.validate(f.name); err != nil {
			return err
		}
	}
	return nil
}


type EpisodeReference struct {
	Scope           ScopeRef
	Token           string
	TokenKind       string // integer | decimal_special | provider_episode
	ProviderEpisode *ExternalTitleRef
	EvidenceSHA256  string
}

func (r EpisodeReference) validate() error {
	if err := r.Scope.validate(); err != nil {
		return err
	}
	if len(r.Token) < 1 || len(r.Token) > 64 || !utf8.ValidString(r.Token) || strings.ContainsAny(r.Token, "\x00\x01") {
		return invalid("episode_token", "must be 1-64 bytes of clean UTF-8")
	}
	switch r.TokenKind {
	case "integer":
		n := 0
		for _, c := range []byte(r.Token) {
			if c < '0' || c > '9' {
				return invalid("episode_token", "integer token must be decimal digits")
			}
			n = n*10 + int(c-'0')
			if n > 999999 {
				return invalid("episode_token", "integer token exceeds 999999")
			}
		}
		if r.Token != fmt.Sprint(n) {
			return invalid("episode_token", "integer token must be canonical (no leading zeros)")
		}
		if r.ProviderEpisode != nil {
			return invalid("provider_episode", "integer token carries no provider episode")
		}
	case "decimal_special":
		for _, c := range []byte(r.Token) {
			if (c < '0' || c > '9') && c != '.' {
				return invalid("episode_token", "special token must be decimal digits and one dot")
			}
		}
		if strings.Count(r.Token, ".") > 1 {
			return invalid("episode_token", "special token has more than one dot")
		}
		if r.ProviderEpisode != nil {
			return invalid("provider_episode", "special token carries no provider episode")
		}
	case "provider_episode":
		if r.ProviderEpisode == nil {
			return invalid("provider_episode", "provider token needs its external ref")
		}
		if err := r.ProviderEpisode.validate(); err != nil {
			return err
		}
	default:
		return invalid("token_kind", "must be integer, decimal_special or provider_episode")
	}
	if !validDigest(r.EvidenceSHA256) {
		return invalid("evidence_sha256", "must be 64 lowercase hex digits")
	}
	return nil
}

func providerRefEqual(a, b *ExternalTitleRef) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (r EpisodeReference) sameScope(o EpisodeReference) bool {
	return r.Scope == o.Scope
}

func (r EpisodeReference) sameReference(o EpisodeReference) bool {
	return r.sameScope(o) && r.Token == o.Token && r.TokenKind == o.TokenKind &&
		providerRefEqual(r.ProviderEpisode, o.ProviderEpisode)
}

// AnimeTarget is one canonical episode/part a verified correspondence
// points at. PartID 0 means the episode needs no specific part.
type AnimeTarget struct {
	EpisodeID EpisodeID
	PartID    PartID
}

// Correspondence is one staged mapping row for one reference.
type Correspondence struct {
	Reference      EpisodeReference
	Disposition    string // verified | missing | conflicting | recut
	Targets        []AnimeTarget
	EvidenceSHA256 string
	Reason         string
}

func (c Correspondence) validate() error {
	if err := c.Reference.validate(); err != nil {
		return err
	}
	if len(c.Targets) > 500 {
		return invalid("targets", "at most 500 targets per correspondence")
	}
	seen := map[AnimeTarget]bool{}
	for _, tg := range c.Targets {
		if tg.EpisodeID <= 0 || tg.PartID < 0 {
			return invalid("target", "episode and part IDs must be positive (part may be 0)")
		}
		if seen[tg] {
			return invalid("targets", "duplicate target in one correspondence")
		}
		seen[tg] = true
	}
	switch c.Disposition {
	case "verified":
		if len(c.Targets) == 0 {
			return invalid("targets", "verified correspondence needs targets")
		}
	case "missing":
		if len(c.Targets) != 0 {
			return invalid("targets", "missing correspondence carries no targets")
		}
	case "conflicting", "recut":
		// Candidate evidence may be exposed for review, never acted on.
	default:
		return invalid("disposition", "must be verified, missing, conflicting or recut")
	}
	if !validDigest(c.EvidenceSHA256) {
		return invalid("evidence_sha256", "must be 64 lowercase hex digits")
	}
	if len(c.Reason) > 256 || !utf8.ValidString(c.Reason) {
		return invalid("reason", "must be clean UTF-8 of at most 256 bytes")
	}
	return nil
}

// AnimeKeyedRevision is one title's authority/correspondence revision pair.
// Fences compare these per title, never an unexplained aggregate.
type AnimeKeyedRevision struct {
	TitleID                TitleID
	AuthorityRevision      int64
	CorrespondenceRevision int64
}

// Review causes for a non-verified decision. Verified decisions have none.
const (
	AnimeCauseMissing      = "missing"
	AnimeCauseConflict     = "conflict"
	AnimeCauseDuplicate    = "duplicate"
	AnimeCauseRecut        = "recut"
	AnimeCauseScopeUnknown = "scope_unknown"
	AnimeCauseGap          = "gap"
)

// AnimeMappingDecision is the resolver's answer. Targets is non-empty only
// when Verified; Candidates carries review evidence and is never actionable.
type AnimeMappingDecision struct {
	Verified       bool
	Cause          string
	Targets        []AnimeTarget
	Candidates     []AnimeTarget
	EvidenceSHA256 string
	Reference      EpisodeReference
}

func sortedTargets(in []AnimeTarget) []AnimeTarget {
	out := append([]AnimeTarget(nil), in...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].EpisodeID != out[j].EpisodeID {
			return out[i].EpisodeID < out[j].EpisodeID
		}
		return out[i].PartID < out[j].PartID
	})
	return out
}

func sameTargets(a, b []AnimeTarget) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func fenceMap(in []AnimeKeyedRevision, name string) (map[TitleID]AnimeKeyedRevision, error) {
	out := make(map[TitleID]AnimeKeyedRevision, len(in))
	for _, k := range in {
		if k.TitleID <= 0 || k.AuthorityRevision < 0 || k.CorrespondenceRevision < 0 {
			return nil, invalid(name, "title and revisions must be non-negative with a positive title")
		}
		if _, dup := out[k.TitleID]; dup {
			return nil, invalid(name, "duplicate title revision")
		}
		out[k.TitleID] = k
	}
	return out, nil
}

// ResolveAnimeCorrespondence decides one reference against one staged
// correspondence set. Malformed evidence is an error; absent or disputed
// evidence is a review decision with no actionable targets.
func ResolveAnimeCorrespondence(corrs []Correspondence, ref EpisodeReference, expected, current []AnimeKeyedRevision) (AnimeMappingDecision, error) {
	if err := ref.validate(); err != nil {
		return AnimeMappingDecision{}, err
	}
	exp, err := fenceMap(expected, "expected_revision")
	if err != nil {
		return AnimeMappingDecision{}, err
	}
	cur, err := fenceMap(current, "current_revision")
	if err != nil {
		return AnimeMappingDecision{}, err
	}
	if len(corrs) > 1000000 {
		return AnimeMappingDecision{}, invalid("correspondences", "at most 1000000 rows per resolution")
	}

	var exact []Correspondence
	scopeNear := false
	for _, c := range corrs {
		if err := c.validate(); err != nil {
			return AnimeMappingDecision{}, err
		}
		if c.Reference.sameReference(ref) {
			exact = append(exact, c)
			continue
		}
		if c.Reference.Scope.TitleID == ref.Scope.TitleID && c.Reference.Token == ref.Token {
			scopeNear = true
		}
	}

	review := func(cause, evidence string, candidates []AnimeTarget) AnimeMappingDecision {
		return AnimeMappingDecision{Cause: cause, EvidenceSHA256: evidence, Candidates: candidates, Reference: ref}
	}
	if len(exact) == 0 {
		if scopeNear {
			return review(AnimeCauseScopeUnknown, ref.EvidenceSHA256, nil), nil
		}
		return review(AnimeCauseMissing, ref.EvidenceSHA256, nil), nil
	}

	// Collapse exact rows: one disposition, one target set, one evidence.
	cause := ""
	var cand []AnimeTarget
	verifiedTargets := []AnimeTarget{}
	evidence := exact[0].EvidenceSHA256
	for _, c := range exact {
		if c.EvidenceSHA256 != evidence {
			cause = AnimeCauseConflict
		}
		switch c.Disposition {
		case "verified":
			tg := sortedTargets(c.Targets)
			if len(verifiedTargets) == 0 {
				verifiedTargets = tg
			} else if !sameTargets(verifiedTargets, tg) {
				cause = AnimeCauseConflict
			}
		case "missing":
			if cause == "" {
				cause = AnimeCauseMissing
			}
		case "conflicting":
			cause = AnimeCauseConflict
			cand = append(cand, sortedTargets(c.Targets)...)
		case "recut":
			if cause == "" {
				cause = AnimeCauseRecut
			}
			cand = append(cand, sortedTargets(c.Targets)...)
		}
	}
	if cause != "" {
		if len(verifiedTargets) > 0 && (cause == AnimeCauseMissing || cause == AnimeCauseRecut) {
			// A verified row alongside a missing/recut row is a dispute,
			// not a licence to publish.
			cause = AnimeCauseConflict
		}
		return review(cause, evidence, cand), nil
	}
	if len(verifiedTargets) == 0 {
		return review(AnimeCauseMissing, evidence, nil), nil
	}

	// Fence: every expected title must still be at its expected revisions.
	for title, want := range exp {
		got, ok := cur[title]
		if !ok || got != want {
			return review(AnimeCauseConflict, evidence, verifiedTargets), nil
		}
	}
	return AnimeMappingDecision{
		Verified: true, Targets: verifiedTargets,
		EvidenceSHA256: evidence, Reference: ref,
	}, nil
}
