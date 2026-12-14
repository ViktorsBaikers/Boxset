package library

import (
	"strings"
	"testing"
)

func animeScopeValue(state, v string) ScopeValue { return ScopeValue{State: state, Value: v} }

func animeRefFixture() EpisodeReference {
	src := animeSourceRef()
	return EpisodeReference{
		Scope: ScopeRef{
			TitleID: 7, Source: src, Order: "anidb_cour",
			Release:      animeScopeValue("known", "season2"),
			Season:       animeScopeValue("known", "2"),
			Cour:         animeScopeValue("known", "part2"),
			ReleaseGroup: animeScopeValue("unknown", ""),
		},
		Token: "1", TokenKind: "integer", EvidenceSHA256: animeDigest("b"),
	}
}

func animeCorr(ref EpisodeReference, disp string, targets []AnimeTarget) Correspondence {
	return Correspondence{Reference: ref, Disposition: disp, Targets: targets, EvidenceSHA256: animeDigest("c")}
}

func TestAnimeScopedMapping(t *testing.T) {
	ref := animeRefFixture()
	verified := animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 42, PartID: 501}})

	tests := []struct {
		name       string
		corrs      []Correspondence
		ref        EpisodeReference
		wantVer    bool
		wantCause  string
		wantTarget int
	}{
		{"unique verified", []Correspondence{verified}, ref, true, "", 1},
		{"verified dup identical rows", []Correspondence{verified, verified}, ref, true, "", 1},
		{"absent", nil, ref, false, AnimeCauseMissing, 0},
		{"missing disposition", []Correspondence{animeCorr(ref, "missing", nil)}, ref, false, AnimeCauseMissing, 0},
		{"conflicting disposition", []Correspondence{animeCorr(ref, "conflicting", []AnimeTarget{{EpisodeID: 42}})}, ref, false, AnimeCauseConflict, 0},
		{"recut", []Correspondence{animeCorr(ref, "recut", []AnimeTarget{{EpisodeID: 42}})}, ref, false, AnimeCauseRecut, 0},
		{"two verified disagree", []Correspondence{verified, animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 43}})}, ref, false, AnimeCauseConflict, 0},
		{"verified plus conflicting", []Correspondence{verified, animeCorr(ref, "conflicting", []AnimeTarget{{EpisodeID: 43}})}, ref, false, AnimeCauseConflict, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveAnimeCorrespondence(tc.corrs, tc.ref, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Verified != tc.wantVer || got.Cause != tc.wantCause || len(got.Targets) != tc.wantTarget {
				t.Fatalf("decision = %+v, want verified=%v cause=%q targets=%d", got, tc.wantVer, tc.wantCause, tc.wantTarget)
			}
			if !got.Verified && len(got.Targets) != 0 {
				t.Fatalf("review decision carries actionable targets: %+v", got.Targets)
			}
		})
	}

	// Same token under another cour is scope-unknown, never the cour-1 target.
	other := ref
	other.Scope.Cour = animeScopeValue("known", "part1")
	got, err := ResolveAnimeCorrespondence([]Correspondence{verified}, other, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verified || got.Cause != AnimeCauseScopeUnknown || len(got.Targets) != 0 {
		t.Fatalf("cross-cour = %+v, want scope_unknown review", got)
	}

	// Absolute-order ref must not match the cour correspondence by token alone.
	abs := ref
	abs.Scope.Order = "absolute"
	got, _ = ResolveAnimeCorrespondence([]Correspondence{verified}, abs, nil, nil)
	if got.Verified || got.Cause != AnimeCauseScopeUnknown {
		t.Fatalf("cross-order = %+v, want scope_unknown review", got)
	}

	// Stale fence: expected revision no longer current → review, no targets.
	exp := []AnimeKeyedRevision{{TitleID: 7, AuthorityRevision: 3, CorrespondenceRevision: 5}}
	cur := []AnimeKeyedRevision{{TitleID: 7, AuthorityRevision: 3, CorrespondenceRevision: 6}}
	got, err = ResolveAnimeCorrespondence([]Correspondence{verified}, ref, exp, cur)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verified || got.Cause != AnimeCauseConflict || len(got.Targets) != 0 || len(got.Candidates) != 1 {
		t.Fatalf("stale fence = %+v, want conflict review with candidate evidence only", got)
	}
	// Matching fence verifies.
	got, _ = ResolveAnimeCorrespondence([]Correspondence{verified}, ref, exp, exp)
	if !got.Verified || len(got.Targets) != 1 || got.Targets[0] != (AnimeTarget{EpisodeID: 42, PartID: 501}) {
		t.Fatalf("fenced verified = %+v", got)
	}
}

func TestAnimeMappingValidation(t *testing.T) {
	ref := animeRefFixture()
	// Verified with no targets is malformed evidence, not a negative answer.
	if _, err := ResolveAnimeCorrespondence([]Correspondence{animeCorr(ref, "verified", nil)}, ref, nil, nil); err == nil {
		t.Fatal("verified without targets accepted")
	}
	// Missing with targets is malformed.
	if _, err := ResolveAnimeCorrespondence([]Correspondence{animeCorr(ref, "missing", []AnimeTarget{{EpisodeID: 1}})}, ref, nil, nil); err == nil {
		t.Fatal("missing with targets accepted")
	}
	// Non-positive target identity refused.
	if _, err := ResolveAnimeCorrespondence([]Correspondence{animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 0}})}, ref, nil, nil); err == nil {
		t.Fatal("zero episode target accepted")
	}
	// Bad evidence digest refused.
	bad := animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 1}})
	bad.EvidenceSHA256 = strings.Repeat("Z", 64)
	if _, err := ResolveAnimeCorrespondence([]Correspondence{bad}, ref, nil, nil); err == nil {
		t.Fatal("bad digest accepted")
	}
	// Unknown scope-value state refused.
	badRef := ref
	badRef.Scope.Cour = animeScopeValue("wildcard", "")
	if _, err := ResolveAnimeCorrespondence(nil, badRef, nil, nil); err == nil {
		t.Fatal("wildcard scope accepted")
	}
	// Duplicate fence titles refused.
	dup := []AnimeKeyedRevision{{TitleID: 7, AuthorityRevision: 1, CorrespondenceRevision: 1}, {TitleID: 7, AuthorityRevision: 1, CorrespondenceRevision: 1}}
	if _, err := ResolveAnimeCorrespondence(nil, ref, dup, dup); err == nil {
		t.Fatal("duplicate fence title accepted")
	}
}
