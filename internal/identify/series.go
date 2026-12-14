// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Series pack progress (AC-014): an accepted pack is planned from the
// complete accepted target set, never from a pack label, file count or file
// order. Each member is judged on its own slot, episode/part, quality and
// custody evidence, so one ambiguous or protected sibling holds only itself.

// SeriesEpisodeKey names one accepted episode/part of one slot.
type SeriesEpisodeKey struct {
	SlotID         int64
	EpisodeID      int64
	RequiredPartID int64 // 0 when the episode needs no specific part
	Season         int
	Number         int
}

func (k SeriesEpisodeKey) String() string {
	return fmt.Sprintf("%d/%d/%d/s%02de%02d", k.SlotID, k.EpisodeID, k.RequiredPartID, k.Season, k.Number)
}

// SeriesPackTarget is one row of the complete accepted membership a pack may
// publish into. A member claim outside this set never widens it.
type SeriesPackTarget struct {
	SeriesEpisodeKey
}

// SeriesEpisodeClaim is one member's evidence-backed episode claim. EpisodeID
// and RequiredPartID are filled by plan resolution from Season/Number when
// the claim carries only coordinates.
type SeriesEpisodeClaim struct {
	Season         int
	Number         int
	EpisodeID      int64
	RequiredPartID int64
}

// SeriesPackMember is one physical pack member with its accepted evidence.
type SeriesPackMember struct {
	Ordinal         int64
	SlotID          int64
	Filename        string
	RelativePath    string // rooted source path, relative to the media root
	SizeBytes       int64
	SourceSHA256    string // exact source bytes hash; "" is unverified
	Quality         string
	Protected       bool   // pending/shared/seeding custody forbids publication
	AmbiguousReason string // non-empty: contextual evidence is not unique
	Claims          []SeriesEpisodeClaim
}

// SeriesPackPolicy is the accepted policy a pack plan is frozen under.
type SeriesPackPolicy struct {
	TitleID          int64
	WorkID           int64
	Revision         int64
	SeriesFolder     string // accepted series folder token (sanitised at publish)
	AllowedQualities []string
}

// SeriesPackDispositions.
const (
	PackEligible = "eligible"
	PackHeld     = "held"
)

// Series pack hold reason codes.
const (
	PackReasonAmbiguous        = "ambiguous_evidence"
	PackReasonProtected        = "protected_payload"
	PackReasonUnassigned       = "unassigned_member"
	PackReasonConflict         = "episode_conflict"
	PackReasonOutsideScope     = "outside_accepted_scope"
	PackReasonRequiredPart     = "required_part_missing"
	PackReasonQuality          = "quality_not_allowed"
	PackReasonSourceUnverified = "source_unverified"
	PackReasonSeasonSpan       = "season_span_ambiguous"
)

// SeriesMemberPlan is one member's immutable planned disposition.
type SeriesMemberPlan struct {
	Member      SeriesPackMember
	Disposition string
	Reason      string
	Targets     []SeriesEpisodeKey // resolved accepted keys, empty when held
}

// SeriesPackPlan is the immutable per-member plan for one accepted pack.
type SeriesPackPlan struct {
	Policy        SeriesPackPolicy
	Members       []SeriesMemberPlan
	Accepted      []SeriesEpisodeKey // complete accepted membership, sorted
	EligibleKeys  []SeriesEpisodeKey
	HeldKeys      []SeriesEpisodeKey // accepted keys no eligible member covers... see RemainingKeys
	RemainingKeys []SeriesEpisodeKey // accepted keys not covered by an eligible member
	InputSHA256   string
	SourceSHA256  string
	PolicySHA256  string
	PlanSHA256    string
}

// Complete reports whether every accepted key is covered by an eligible member.
func (p SeriesPackPlan) Complete() bool { return len(p.RemainingKeys) == 0 && len(p.Accepted) > 0 }

// EligibleMembers returns the members cleared for independent publication.
func (p SeriesPackPlan) EligibleMembers() []SeriesMemberPlan {
	var out []SeriesMemberPlan
	for _, m := range p.Members {
		if m.Disposition == PackEligible {
			out = append(out, m)
		}
	}
	return out
}

func sortKeys(keys []SeriesEpisodeKey) {
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.SlotID != b.SlotID {
			return a.SlotID < b.SlotID
		}
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		if a.EpisodeID != b.EpisodeID {
			return a.EpisodeID < b.EpisodeID
		}
		return a.RequiredPartID < b.RequiredPartID
	})
}

func keySet(keys []SeriesEpisodeKey) map[SeriesEpisodeKey]bool {
	out := make(map[SeriesEpisodeKey]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// BuildSeriesPackPlan freezes one member's disposition per member from the
// complete accepted target set and policy. It is a pure function of its
// inputs: identical inputs give identical hashes, and no member widens the
// accepted set, monitoring scope or acquisition scope.
func BuildSeriesPackPlan(members []SeriesPackMember, targets []SeriesPackTarget, policy SeriesPackPolicy) (SeriesPackPlan, error) {
	if len(members) == 0 {
		return SeriesPackPlan{}, fmt.Errorf("identify: series pack needs at least one member")
	}
	if len(targets) == 0 {
		return SeriesPackPlan{}, fmt.Errorf("identify: series pack needs an accepted target set")
	}
	accepted := make([]SeriesEpisodeKey, 0, len(targets))
	byCoord := map[[3]int64]SeriesPackTarget{} // slot, season, number
	byID := map[[3]int64]SeriesPackTarget{}    // slot, episode, part
	for _, t := range targets {
		k := t.SeriesEpisodeKey
		if k.SlotID <= 0 || k.EpisodeID <= 0 || k.Season < 0 || k.Number < 0 {
			return SeriesPackPlan{}, fmt.Errorf("identify: accepted series target %q is malformed", k)
		}
		accepted = append(accepted, k)
		byCoord[[3]int64{k.SlotID, int64(k.Season), int64(k.Number)}] = t
		byID[[3]int64{k.SlotID, k.EpisodeID, k.RequiredPartID}] = t
	}
	sortKeys(accepted)

	// Resolve every claim first so a duplicate claim holds all claimants.
	type resolved struct {
		keys   []SeriesEpisodeKey
		reason string
	}
	res := make([]resolved, len(members))
	claimants := map[SeriesEpisodeKey][]int{}
	allowedQuality := map[string]bool{}
	for _, q := range policy.AllowedQualities {
		allowedQuality[q] = true
	}
	for i, m := range members {
		r := resolved{}
		switch {
		case m.AmbiguousReason != "":
			r.reason = PackReasonAmbiguous
		case m.Protected:
			r.reason = PackReasonProtected
		case m.SlotID <= 0:
			r.reason = PackReasonOutsideScope
		case len(m.Claims) == 0:
			r.reason = PackReasonUnassigned
		case len(allowedQuality) > 0 && !allowedQuality[m.Quality]:
			r.reason = PackReasonQuality
		case m.SourceSHA256 == "" || m.SizeBytes <= 0:
			r.reason = PackReasonSourceUnverified
		}
		seasons := map[int]bool{}
		for _, c := range m.Claims {
			seasons[c.Season] = true
			var t SeriesPackTarget
			var ok bool
			if c.EpisodeID > 0 {
				t, ok = byID[[3]int64{m.SlotID, c.EpisodeID, c.RequiredPartID}]
				if !ok && c.RequiredPartID == 0 {
					// A part-specific target exists for this episode but the
					// claim names no part: required part is missing, not scope.
					for _, cand := range targets {
						if cand.SlotID == m.SlotID && cand.EpisodeID == c.EpisodeID && cand.RequiredPartID > 0 {
							if r.reason == "" {
								r.reason = PackReasonRequiredPart
							}
							ok = true
							t = cand
							break
						}
					}
					if ok {
						continue
					}
				}
			} else {
				t, ok = byCoord[[3]int64{m.SlotID, int64(c.Season), int64(c.Number)}]
			}
			if !ok {
				if r.reason == "" {
					r.reason = PackReasonOutsideScope
				}
				continue
			}
			if t.RequiredPartID > 0 && c.RequiredPartID != 0 && c.RequiredPartID != t.RequiredPartID {
				if r.reason == "" {
					r.reason = PackReasonRequiredPart
				}
				continue
			}
			if t.RequiredPartID > 0 && c.EpisodeID == 0 && c.RequiredPartID == 0 {
				// Coordinated claim against a part-specific target: the part
				// is named by the claim only when the evidence carries it.
				if r.reason == "" {
					r.reason = PackReasonRequiredPart
				}
				continue
			}
			r.keys = append(r.keys, t.SeriesEpisodeKey)
			claimants[t.SeriesEpisodeKey] = append(claimants[t.SeriesEpisodeKey], i)
		}
		if len(seasons) > 1 && r.reason == "" {
			r.reason = PackReasonSeasonSpan
		}
		sortKeys(r.keys)
		res[i] = r
	}
	// A key claimed by two members is ambiguous for both; neither publishes it.
	for _, idxs := range claimants {
		if len(idxs) < 2 {
			continue
		}
		for _, i := range idxs {
			if res[i].reason == "" {
				res[i].reason = PackReasonConflict
			}
		}
	}

	plan := SeriesPackPlan{Policy: policy, Accepted: accepted}
	covered := map[SeriesEpisodeKey]bool{}
	for i, m := range members {
		mp := SeriesMemberPlan{Member: m, Disposition: PackEligible}
		if res[i].reason != "" || len(res[i].keys) == 0 {
			mp.Disposition = PackHeld
			mp.Reason = res[i].reason
			if mp.Reason == "" {
				mp.Reason = PackReasonUnassigned
			}
		} else {
			mp.Targets = res[i].keys
			for _, k := range res[i].keys {
				covered[k] = true
				plan.EligibleKeys = append(plan.EligibleKeys, k)
			}
		}
		plan.Members = append(plan.Members, mp)
	}
	sortKeys(plan.EligibleKeys)
	eligible := keySet(plan.EligibleKeys)
	for _, k := range accepted {
		if !eligible[k] {
			plan.RemainingKeys = append(plan.RemainingKeys, k)
			plan.HeldKeys = append(plan.HeldKeys, k)
		}
	}
	plan.InputSHA256 = packInputDigest(members, targets)
	plan.SourceSHA256 = packSourceDigest(members)
	plan.PolicySHA256 = packPolicyDigest(policy)
	plan.PlanSHA256 = packPlanDigest(plan)
	_ = covered
	return plan, nil
}

func packInputDigest(members []SeriesPackMember, targets []SeriesPackTarget) string {
	h := sha256.New()
	for _, t := range targets {
		_, _ = fmt.Fprintf(h, "t:%s\n", t.SeriesEpisodeKey)
	}
	for _, m := range members {
		_, _ = fmt.Fprintf(h, "m:%d:%d:%s:%s:%d:%s:%t:%s:%v\n", m.Ordinal, m.SlotID, m.Filename, m.RelativePath, m.SizeBytes, m.SourceSHA256, m.Protected, m.AmbiguousReason, m.Claims)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func packSourceDigest(members []SeriesPackMember) string {
	h := sha256.New()
	sorted := append([]SeriesPackMember(nil), members...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Ordinal < sorted[j].Ordinal })
	for _, m := range sorted {
		_, _ = fmt.Fprintf(h, "%d:%s:%d:%s\n", m.Ordinal, m.RelativePath, m.SizeBytes, m.SourceSHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func packPolicyDigest(p SeriesPackPolicy) string {
	h := sha256.New()
	quals := append([]string(nil), p.AllowedQualities...)
	sort.Strings(quals)
	_, _ = fmt.Fprintf(h, "%d:%d:%d:%s:%s", p.TitleID, p.WorkID, p.Revision, p.SeriesFolder, strings.Join(quals, ","))
	return hex.EncodeToString(h.Sum(nil))
}

func packPlanDigest(p SeriesPackPlan) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "in:%s\nsrc:%s\npol:%s\n", p.InputSHA256, p.SourceSHA256, p.PolicySHA256)
	for _, m := range p.Members {
		_, _ = fmt.Fprintf(h, "%d:%s:%s:%v\n", m.Member.Ordinal, m.Disposition, m.Reason, m.Targets)
	}
	for _, k := range p.Accepted {
		_, _ = fmt.Fprintf(h, "a:%s\n", k)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Contextual series assignment: only labelled season/episode evidence in the
// member's own name may assign it. File order, position in a pack and a bare
// leading ordinal never decide identity; conflicting or duplicate labels
// and a season-less number stay ambiguous with their own reason.
const (
	CodeSeriesConflictingLabels = "conflicting_labels"
	CodeSeriesDuplicateLabel    = "duplicate_label"
	CodeSeriesSeasonUnlabelled  = "season_unlabelled"
	CodeSeriesUnlabelled        = "unlabelled"
	CodeSeriesOutsideScope      = "outside_scope"
	CodeSeriesRequiredPart      = "required_part_ambiguous"
	CodeSeriesSeasonSpan        = "season_span"
)

var (
	seriesLabelRe = regexp.MustCompile(`(?i)\bs(\d{1,2})\s*(?:e|\.|_|-)?\s*(\d{1,3})(?:e(\d{1,3}))?`)
)

// SeriesContextClaims reads the labelled season/episode evidence from one
// file name. A multi-episode label (S01E03E04) yields one claim per number;
// two seasons, a repeated label or a bare number yield no claim and the
// reason that keeps the member reviewable. Supported word-form labels in
// other scripts and digit systems are read from a folded comparison copy
// (see series_unicode.go); the original name bytes are never rewritten.
func SeriesContextClaims(filename string) ([]SeriesEpisodeClaim, string) {
	base := seriesUnicodeFold(path.Base(filename))
	var claims []SeriesEpisodeClaim
	for _, g := range seriesLabelRe.FindAllStringSubmatch(base, -1) {
		season, err1 := strconv.Atoi(g[1])
		number, err2 := strconv.Atoi(g[2])
		if err1 != nil || err2 != nil {
			return nil, CodeSeriesUnlabelled
		}
		claims = append(claims, SeriesEpisodeClaim{Season: season, Number: number})
		if g[3] != "" {
			extra, err := strconv.Atoi(g[3])
			if err != nil {
				return nil, CodeSeriesUnlabelled
			}
			claims = append(claims, SeriesEpisodeClaim{Season: season, Number: extra})
		}
	}
	wordClaims, episodeOnly, seasonOnly := seriesUnicodeClaims(base)
	claims = append(claims, wordClaims...)
	if len(claims) == 0 {
		switch {
		case leadingOrdinal(base):
			return nil, CodeSeriesSeasonUnlabelled
		case seasonOnly && !episodeOnly:
			return nil, CodeSeriesUnlabelled
		case episodeOnly || bareTrailingNumber(base):
			// An episode-only label or a lone trailing number has two
			// meanings: episode number or part of the title. Never guess.
			return nil, CodeSeriesSeasonUnlabelled
		default:
			return nil, CodeSeriesUnlabelled
		}
	}
	seen := map[[2]int]bool{}
	seasons := map[int]bool{}
	for _, c := range claims {
		if seen[[2]int{c.Season, c.Number}] {
			return nil, CodeSeriesDuplicateLabel
		}
		seen[[2]int{c.Season, c.Number}] = true
		seasons[c.Season] = true
	}
	if len(seasons) > 1 {
		return nil, CodeSeriesConflictingLabels
	}
	return claims, ""
}

func bareTrailingNumber(base string) bool {
	fields := strings.FieldsFunc(base, func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == ' ' || r == '[' || r == ']'
	})
	for _, f := range fields {
		if len(f) >= 1 && len(f) <= 2 {
			if _, err := strconv.Atoi(f); err == nil {
				return true
			}
		}
	}
	return false
}

// SeriesAssignment is one member's contextual resolution.
type SeriesAssignment struct {
	State   string // assigned | ambiguous
	Reason  string
	Targets []SeriesEpisodeClaim // resolved canonical claims when assigned
}

var ErrSeriesAssignment = errors.New("identify: series assignment refused")

// AssignSeriesMember resolves one retained member from its labelled name
// against the slot's canonical episodes/required parts in the same
// transaction. Unique consistent labels insert the exact target rows;
// every other outcome records the member ambiguous with its reason and no
// target row. An already assigned or published member is never rewritten.
func AssignSeriesMember(ctx context.Context, tx *sql.Tx, workID, slotID int64, filename string, now int64) (SeriesAssignment, error) {
	if workID <= 0 || slotID <= 0 || now < 0 {
		return SeriesAssignment{}, fmt.Errorf("%w: member identity", ErrSeriesAssignment)
	}
	var titleID int64
	var state string
	err := tx.QueryRowContext(ctx, `SELECT title_id, state FROM series_import_member WHERE selected_work_id = ? AND slot_id = ?`, workID, slotID).Scan(&titleID, &state)
	if err != nil {
		return SeriesAssignment{}, fmt.Errorf("%w: member not retained", ErrSeriesAssignment)
	}
	if state == "assigned" || state == "published" {
		return SeriesAssignment{}, fmt.Errorf("%w: member already %s", ErrSeriesAssignment, state)
	}
	claims, reason := SeriesContextClaims(filename)
	ambiguous := func(code string) (SeriesAssignment, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE series_import_member SET state = 'ambiguous', reason = ?, revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND slot_id = ?`, code, now, workID, slotID); err != nil {
			return SeriesAssignment{}, err
		}
		return SeriesAssignment{State: "ambiguous", Reason: code}, nil
	}
	dailyKey, dailyReason := SeriesDailyKey(filename)
	if dailyReason != "" {
		return ambiguous(dailyReason)
	}
	if dailyKey.SourceDate != "" {
		if len(claims) > 0 || reason == CodeSeriesConflictingLabels || reason == CodeSeriesDuplicateLabel {
			return ambiguous(CodeSeriesConflictingLabels)
		}
		daily, err := assignSeriesDailyMember(ctx, tx, workID, slotID, titleID, now, filename, dailyKey, ambiguous)
		if err != nil || daily.State != "assigned" || len(daily.Targets) != 1 {
			return daily, err
		}
		// The daily helper owns its insert; the dispatcher owns the
		// correspondence fence, so a refusal here unwinds the daily
		// target row in the same transaction before recording the
		// member ambiguous.
		_, _, fenceReason, err := checkSeriesCorrespondence(ctx, tx, titleID, daily.Targets)
		if err != nil {
			return SeriesAssignment{}, err
		}
		if fenceReason == "" {
			return daily, nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM series_member_target WHERE selected_work_id = ? AND slot_id = ?`, workID, slotID); err != nil {
			return SeriesAssignment{}, err
		}
		return ambiguous(fenceReason)
	}
	if reason != "" {
		return ambiguous(reason)
	}
	type target struct {
		episodeID, partID, season, number, mappingRevision, authorityRevision int64
	}
	byCoord := map[[2]int][]target{}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, p.id, e.season, e.number, COALESCE((SELECT mapping_revision FROM episode_coordinate c WHERE c.episode_id = e.id AND c.title_id = e.title_id AND c.active = 1 ORDER BY c.mapping_revision DESC LIMIT 1), 1),
		       COALESCE((SELECT authority_revision FROM episode_coordinate c WHERE c.episode_id = e.id AND c.title_id = e.title_id AND c.active = 1 ORDER BY c.authority_revision DESC LIMIT 1), 1)
		FROM slot_episode se
		JOIN episode e ON e.id = se.episode_id AND e.title_id = se.title_id
		JOIN episode_required_part p ON p.episode_id = e.id AND p.title_id = e.title_id
		WHERE se.slot_id = ? AND se.title_id = ? AND se.monitored = 1`, slotID, titleID)
	if err != nil {
		return SeriesAssignment{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.episodeID, &t.partID, &t.season, &t.number, &t.mappingRevision, &t.authorityRevision); err != nil {
			return SeriesAssignment{}, err
		}
		byCoord[[2]int{int(t.season), int(t.number)}] = append(byCoord[[2]int{int(t.season), int(t.number)}], t)
	}
	if err := rows.Err(); err != nil {
		return SeriesAssignment{}, err
	}
	type resolvedTarget struct {
		claim  SeriesEpisodeClaim
		target target
	}
	// Resolve every claim before inserting any target: a multi-episode
	// label whose later number is outside scope must leave no partial
	// target rows behind for the ambiguous member.
	var pending []resolvedTarget
	for _, c := range claims {
		cands := byCoord[[2]int{c.Season, c.Number}]
		if len(cands) == 0 {
			return ambiguous(CodeSeriesOutsideScope)
		}
		if len(cands) > 1 {
			return ambiguous(CodeSeriesRequiredPart)
		}
		pending = append(pending, resolvedTarget{claim: c, target: cands[0]})
	}
	if err := rows.Close(); err != nil {
		return SeriesAssignment{}, err
	}
	fenceClaims := make([]SeriesEpisodeClaim, 0, len(pending))
	for _, p := range pending {
		c := p.claim
		c.EpisodeID = p.target.episodeID
		c.RequiredPartID = p.target.partID
		fenceClaims = append(fenceClaims, c)
	}
	fenceRev, hasAuthority, fenceReason, err := checkSeriesCorrespondence(ctx, tx, titleID, fenceClaims)
	if err != nil {
		return SeriesAssignment{}, err
	}
	if fenceReason != "" {
		return ambiguous(fenceReason)
	}
	var resolved []SeriesEpisodeClaim
	for _, p := range pending {
		c, t := p.claim, p.target
		claim := c
		claim.EpisodeID = t.episodeID
		claim.RequiredPartID = t.partID
		resolved = append(resolved, claim)
		if hasAuthority {
			t.mappingRevision = fenceRev
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%d/%d/%d/med:%d", workID, slotID, path.Base(filename), t.episodeID, t.partID, c.Season, c.Number)))
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, workID, slotID, titleID, t.episodeID, t.partID, t.season, t.number, t.mappingRevision, t.authorityRevision, hex.EncodeToString(sum[:]), now); err != nil {
			return SeriesAssignment{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE series_import_member SET state = 'assigned', reason = '', revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND slot_id = ?`, now, workID, slotID); err != nil {
		return SeriesAssignment{}, err
	}
	return SeriesAssignment{State: "assigned", Targets: resolved}, nil
}

// RecordSeriesEpisodeLink links one published file to its canonical
// episode/required part and marks the member published, in the caller's
// transaction. The publication receipt reference is the real fileplace
// receipt id the placement committed.
func RecordSeriesEpisodeLink(ctx context.Context, tx *sql.Tx, workID, slotID, episodeID, requiredPartID, fileID, mappingRevision, revision, now int64, receiptID int64) error {
	if workID <= 0 || slotID <= 0 || episodeID <= 0 || requiredPartID <= 0 || fileID <= 0 || receiptID <= 0 || mappingRevision <= 0 || revision <= 0 {
		return fmt.Errorf("%w: episode link identity", ErrSeriesAssignment)
	}
	var titleID, storedRev int64
	if err := tx.QueryRowContext(ctx, `SELECT title_id, mapping_revision FROM series_member_target WHERE selected_work_id = ? AND slot_id = ? AND episode_id = ? AND required_part_id = ?`, workID, slotID, episodeID, requiredPartID).Scan(&titleID, &storedRev); err != nil {
		return fmt.Errorf("%w: no assigned target for link", ErrSeriesAssignment)
	}
	// Stale-generation fence: the link must carry the revision the target
	// was assigned under, and that revision must still be the authority's
	// current mapping revision. A superseded generation never relinks by
	// numbers alone; prior links stay untouched.
	currentRev, hasAuthority, err := seriesCorrespondenceCurrentRev(ctx, tx, titleID)
	if err != nil {
		return err
	}
	if mappingRevision != storedRev || (hasAuthority && storedRev != currentRev) {
		return fmt.Errorf("%w: %s: link revision %d, stored %d, current %d", ErrSeriesAssignment, CodeSeriesCorrespondenceStale, mappingRevision, storedRev, currentRev)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, episodeID, titleID, requiredPartID, slotID, fileID, strconv.FormatInt(receiptID, 10), fmt.Sprintf("%d/%d", workID, slotID), mappingRevision, revision); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE series_import_member SET state = 'published', revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND slot_id = ?`, now, workID, slotID)
	return err
}
