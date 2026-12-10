package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Per-slot monitoring scope. A preview freezes the exact accepted episode set
// and future rule; apply reconciles only that slot's slot_episode membership
// and records one durable policy revision.

const (
	scopePreviewTTL       = 15 * time.Minute
	scopeMembershipAction = "series_scope.membership"
	maxScopeEpisodes      = 500
	maxScopeMembers       = 1000000
	scopeMembershipBatch  = 500
)

// Target kinds of one ScopeChange.
const (
	TargetSeries   = "series"
	TargetSeason   = "season"
	TargetEpisodes = "episodes"
)

// The eight monitoring presets.
const (
	PresetAll          = "all"
	PresetFuture       = "future"
	PresetMissing      = "missing"
	PresetExisting     = "existing"
	PresetFirstSeason  = "first_season"
	PresetLatestSeason = "latest_season"
	PresetPilot        = "pilot"
	PresetNone         = "none"
)

// Future-rule kinds. A rule never renews itself from the calendar.
const (
	FutureNone           = "none"
	FutureRegular        = "regular"
	FutureSelectedSeason = "selected_seasons"
)

// Scope errors keep the preview and apply refusal classes distinct.
var (
	ErrScopeNotFound  = errors.New("library: scope preview not found")
	ErrScopeStale     = errors.New("library: scope preview stale")
	ErrScopeConflict  = errors.New("library: scope conflict")
	ErrScopeForbidden = errors.New("library: scope forbidden")
)

// ScopePrincipal is the already-resolved subject a scope operation runs for.
// It is the mapping principal shape, reused so one management predicate
// decides both reviewed operations.
type ScopePrincipal = MappingPrincipal

// TargetScope names the canonical episodes a change addresses. A season target
// binds the numbering revision the season number was read under.
type TargetScope struct {
	Kind            string  `json:"kind"`
	Season          int     `json:"season,omitempty"`
	EpisodeIDs      []int64 `json:"episodeIds,omitempty"`
	MappingRevision int64   `json:"mappingRevision"`
}

// FutureRule is the explicit future interest persisted with the policy.
type FutureRule struct {
	Kind            string `json:"kind"`
	Seasons         []int  `json:"seasons,omitempty"`
	MappingRevision int64  `json:"mappingRevision,omitempty"`
}

// ScopeChange is one monitoring selection request.
type ScopeChange struct {
	SlotID           int64
	Target           TargetScope
	Preset           string
	FutureRule       FutureRule
	EvaluationZone   string
	ExpectedRevision int64
	RequestID        string
	// now pins the captured evaluation boundary. Production leaves it nil and
	// the server clock is used; tests set it to prove the frozen boundary.
	now func() time.Time
}

// ScopePreview is one frozen selection. Items is the first bounded page; the
// complete membership is persisted under ID/revision.
type ScopePreview struct {
	ID                   ScopeID
	Revision             int64
	TitleID              int64
	SlotID               int64
	Target               TargetScope
	Preset               string
	FutureRule           FutureRule
	EvaluatedAt          int64
	EvaluationZone       string
	BaseMappingRevision  int64
	BaseCoverageRevision int64
	SelectedCount        int
	SelectedDigest       string
	ExpiresAt            int64
	Items                []EpisodeID
	NextCursor           *int64
}

// ScopeOperation is the durable membership reconciliation.
type ScopeOperation struct {
	ID        OperationID
	Revision  int64
	Action    string
	State     string
	Applied   int64
	Total     int64
	Reason    string
	CreatedAt int64
}

// SeriesScope is the durable per-slot policy. ID names its operation, if any.
type SeriesScope struct {
	ID                 ScopeID
	Revision           int64
	TitleID            int64
	SlotID             int64
	Preset             string
	DesiredSetRevision int64
	FutureRule         FutureRule
	Follow             string
	StopReason         string
}

// ScopePage selects one bounded keyset page of preview membership. FromOrdinal
// is inclusive and is zero for the first page.
type ScopePage struct {
	Limit       int
	FromOrdinal int64
}

type scopePayload struct {
	Change               scopeChangePayload `json:"change"`
	EvaluatedAt          int64              `json:"evaluatedAt"`
	ExpiresAt            int64              `json:"expiresAt"`
	EvaluationZone       string             `json:"evaluationZone"`
	BaseMappingRevision  int64              `json:"baseMappingRevision"`
	BaseCoverageRevision int64              `json:"baseCoverageRevision"`
	TargetDigest         string             `json:"targetDigest"`
}

type scopeChangePayload struct {
	SlotID           int64       `json:"slotId"`
	Target           TargetScope `json:"target"`
	Preset           string      `json:"preset"`
	FutureRule       FutureRule  `json:"futureRule"`
	EvaluationZone   string      `json:"evaluationZone"`
	ExpectedRevision int64       `json:"expectedRevision"`
}

type scopeEpisode struct {
	id      int64
	season  int
	number  int
	airKind string
	airDate string
	airUTC  sql.NullInt64
	airZone string
	state   string
}

// PreviewScope evaluates one server-side selection and persists its frozen
// membership. The evaluation boundary is captured once; apply never reaches
// for a newer clock or reruns missing/existing.
func (l *Library) PreviewScope(ctx context.Context, principal ScopePrincipal, titleID int64, change ScopeChange) (ScopePreview, error) {
	if !principal.allowed() {
		return ScopePreview{}, ErrScopeForbidden
	}
	if titleID < 1 {
		return ScopePreview{}, ErrNotFound
	}
	change.FutureRule = normalizeFutureRule(change.FutureRule)
	if err := change.validate(); err != nil {
		return ScopePreview{}, err
	}
	now := time.Now()
	if change.now != nil {
		now = change.now()
	}
	evaluatedAt := now.Unix()
	zone, err := time.LoadLocation(change.EvaluationZone)
	if err != nil {
		return ScopePreview{}, invalid("evaluation_zone", "is not a known zone")
	}
	var out ScopePreview
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if err := scopeTitle(ctx, tx, titleID); err != nil {
			return err
		}
		if _, err := scopeSlot(ctx, tx, titleID, change.SlotID); err != nil {
			return err
		}
		mapping, err := scopeMappingRevision(ctx, tx, titleID)
		if err != nil {
			return err
		}
		if change.Target.MappingRevision == 0 {
			change.Target.MappingRevision = mapping
		}
		if change.Target.MappingRevision != mapping {
			return fmt.Errorf("%w: mapping revision %d, want %d", ErrScopeStale, mapping, change.Target.MappingRevision)
		}
		if change.FutureRule.Kind == FutureSelectedSeason {
			if change.FutureRule.MappingRevision == 0 {
				change.FutureRule.MappingRevision = mapping
			}
			if change.FutureRule.MappingRevision != mapping {
				return fmt.Errorf("%w: future mapping revision %d, want %d", ErrScopeStale,
					change.FutureRule.MappingRevision, mapping)
			}
		}
		revision, err := scopePolicyRevision(ctx, tx, titleID, change.SlotID)
		if err != nil {
			return err
		}
		if revision != change.ExpectedRevision {
			return fmt.Errorf("%w: scope revision %d, want %d", ErrScopeStale, revision, change.ExpectedRevision)
		}
		coverage, err := scopeCoverageRevision(ctx, tx, titleID, change.SlotID)
		if err != nil {
			return err
		}
		rows, err := scopeTargetRows(ctx, tx, titleID, change.SlotID, change.Target)
		if err != nil {
			return err
		}
		affected := affectedScopeEpisodes(rows, change.Target.Kind, change.Preset)
		if len(affected) > maxScopeMembers {
			return invalid("scope preview", "membership exceeds its bound")
		}
		selected := evaluateScope(affected, change.Preset, evaluatedAt, zone)
		targetIDs := make([]int64, 0, len(affected))
		for _, ep := range affected {
			targetIDs = append(targetIDs, ep.id)
		}
		selectedIDs := make([]int64, 0, len(selected))
		for _, ep := range selected {
			selectedIDs = append(selectedIDs, ep.id)
		}
		digest := scopeDigest(selectedIDs)
		payload, err := json.Marshal(scopePayload{
			Change: scopeChangePayload{
				SlotID: change.SlotID, Target: change.Target, Preset: change.Preset,
				FutureRule: change.FutureRule, EvaluationZone: change.EvaluationZone,
				ExpectedRevision: change.ExpectedRevision,
			},
			EvaluatedAt:          evaluatedAt,
			ExpiresAt:            evaluatedAt + int64(scopePreviewTTL/time.Second),
			EvaluationZone:       change.EvaluationZone,
			BaseMappingRevision:  mapping,
			BaseCoverageRevision: coverage,
			TargetDigest:         scopeDigest(targetIDs),
		})
		if err != nil {
			return err
		}
		if len(payload) > 1048576 {
			return invalid("scope preview", "payload exceeds its bound")
		}
		var previewID int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO scope_operation (revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
			VALUES (1, ?, ?, ?, ?, ?, 0)
			RETURNING id`, titleID, change.SlotID, string(payload), len(selectedIDs), digest).
			Scan(&previewID); err != nil {
			return err
		}
		for start := 0; start < len(selectedIDs); start += scopeMembershipBatch {
			end := min(start+scopeMembershipBatch, len(selectedIDs))
			for ordinal := start; ordinal < end; ordinal++ {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO scope_operation_item
						(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id)
					VALUES (?, 1, ?, ?, ?, ?)`,
					previewID, titleID, change.SlotID, int64(ordinal), selectedIDs[ordinal]); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scope_operation SET sealed = 1 WHERE id = ?`, previewID); err != nil {
			return err
		}
		out = ScopePreview{
			ID: ScopeID(previewID), Revision: 1, TitleID: titleID, SlotID: change.SlotID,
			Target: change.Target, Preset: change.Preset, FutureRule: change.FutureRule,
			EvaluatedAt: evaluatedAt, EvaluationZone: change.EvaluationZone,
			BaseMappingRevision: mapping, BaseCoverageRevision: coverage,
			SelectedCount: len(selectedIDs), SelectedDigest: digest,
			ExpiresAt: evaluatedAt + int64(scopePreviewTTL/time.Second),
			Items:     firstScopeItems(selectedIDs, maxScopeEpisodes),
		}
		if len(selectedIDs) > maxScopeEpisodes {
			cursor := int64(maxScopeEpisodes)
			out.NextCursor = &cursor
		}
		return nil
	})
	if err != nil {
		return ScopePreview{}, err
	}
	return out, nil
}

// ReadScopePreview reopens one exact frozen preview. It reads the stored
// boundary and membership; it never reconstructs either from current rows.
func (l *Library) ReadScopePreview(ctx context.Context, principal ScopePrincipal, titleID, previewID, expectedRevision int64, page ScopePage) (ScopePreview, error) {
	if !principal.allowed() {
		return ScopePreview{}, ErrScopeForbidden
	}
	page, err := validateScopePage(page)
	if err != nil {
		return ScopePreview{}, err
	}
	var out ScopePreview
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var payloadText string
		var sealed int
		if err := tx.QueryRowContext(ctx, `
			SELECT id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed
			FROM scope_operation WHERE title_id = ? AND id = ? AND revision = ?`,
			titleID, previewID, expectedRevision).
			Scan(&out.ID, &out.Revision, &out.TitleID, &out.SlotID, &payloadText, &out.SelectedCount,
				&out.SelectedDigest, &sealed); err != nil {
			return notFound(err, "scope preview "+strconv.FormatInt(previewID, 10))
		}
		if sealed != 1 {
			return fmt.Errorf("%w: preview is not sealed", ErrScopeConflict)
		}
		var payload scopePayload
		if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
			return fmt.Errorf("%w: preview payload", ErrScopeConflict)
		}
		if payload.Change.SlotID != out.SlotID {
			return fmt.Errorf("%w: preview slot", ErrScopeConflict)
		}
		out.Target = payload.Change.Target
		out.Preset = payload.Change.Preset
		out.FutureRule = payload.Change.FutureRule
		out.EvaluatedAt = payload.EvaluatedAt
		out.EvaluationZone = payload.EvaluationZone
		out.BaseMappingRevision = payload.BaseMappingRevision
		out.BaseCoverageRevision = payload.BaseCoverageRevision
		out.ExpiresAt = payload.ExpiresAt
		rows, err := tx.QueryContext(ctx, `
			SELECT ordinal, episode_id FROM scope_operation_item
			WHERE title_id = ? AND slot_id = ? AND operation_id = ? AND operation_revision = ? AND ordinal >= ?
			ORDER BY ordinal LIMIT ?`,
			titleID, out.SlotID, previewID, expectedRevision, page.FromOrdinal, page.Limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var last int64
		more := false
		for rows.Next() {
			var ordinal int64
			var episode int64
			if err := rows.Scan(&ordinal, &episode); err != nil {
				return err
			}
			if len(out.Items) == page.Limit {
				more = true
				break
			}
			out.Items = append(out.Items, EpisodeID(episode))
			last = ordinal
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if more {
			next := last + 1
			out.NextCursor = &next
		}
		return nil
	})
	if err != nil {
		return ScopePreview{}, err
	}
	return out, nil
}

// ApplyScope reconciles one frozen preview into the slot's membership. The
// policy revision and the operation intent commit atomically; membership
// updates then commit in bounded batches, and Applied is the exact committed
// selected-item prefix.
func (l *Library) ApplyScope(ctx context.Context, principal ScopePrincipal, titleID, previewID, expectedRevision int64, requestID string) (ScopeOperation, error) {
	if !principal.allowed() {
		return ScopeOperation{}, ErrScopeForbidden
	}
	if titleID < 1 || previewID < 1 {
		return ScopeOperation{}, ErrScopeNotFound
	}
	if requestID == "" || len(requestID) > 128 {
		return ScopeOperation{}, invalid("request_id", "must be 1-128 bytes")
	}
	var out ScopeOperation
	var payload scopePayload
	var items []int64
	var target []int64
	selected := map[int64]bool{}
	reason := scopeApplyReason(previewID, expectedRevision)
	var resume bool
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		slotID, payloadText, count, digest, err := scopePreviewHeader(ctx, tx, titleID, previewID, expectedRevision)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
			return fmt.Errorf("%w: preview payload", ErrScopeConflict)
		}
		if payload.Change.SlotID != slotID || payload.Change.ExpectedRevision < 0 {
			return fmt.Errorf("%w: preview change", ErrScopeConflict)
		}
		items, err = scopePreviewItems(ctx, tx, titleID, slotID, previewID, expectedRevision)
		if err != nil {
			return err
		}
		if count != int64(len(items)) || digest != scopeDigest(items) {
			return fmt.Errorf("%w: preview membership", ErrScopeConflict)
		}
		if op, found, err := scopeOperationByRequest(ctx, tx, titleID, requestID); err != nil {
			return err
		} else if found {
			if op.Reason != reason || op.Total != int64(len(items)) {
				return fmt.Errorf("%w: request payload changed", ErrScopeConflict)
			}
			out = op
			if op.State == "succeeded" {
				return nil
			}
			resume = true
		}
		if _, err := scopeSlot(ctx, tx, titleID, slotID); err != nil {
			return err
		}
		if !resume {
			if time.Now().Unix() >= payload.ExpiresAt {
				return ErrScopeStale
			}
			mapping, err := scopeMappingRevision(ctx, tx, titleID)
			if err != nil {
				return err
			}
			if mapping != payload.BaseMappingRevision {
				return fmt.Errorf("%w: mapping revision moved", ErrScopeStale)
			}
			revision, err := scopePolicyRevision(ctx, tx, titleID, slotID)
			if err != nil {
				return err
			}
			if revision != payload.Change.ExpectedRevision {
				return fmt.Errorf("%w: scope revision %d, want %d", ErrScopeStale, revision, payload.Change.ExpectedRevision)
			}
		}
		rows, err := scopeTargetRows(ctx, tx, titleID, slotID, payload.Change.Target)
		if err != nil {
			return err
		}
		affected := affectedScopeEpisodes(rows, payload.Change.Target.Kind, payload.Change.Preset)
		target = target[:0]
		for _, ep := range affected {
			target = append(target, ep.id)
		}
		if payload.TargetDigest != scopeDigest(target) {
			return fmt.Errorf("%w: evaluated target changed", ErrScopeStale)
		}
		for _, id := range items {
			selected[id] = true
		}
		if resume {
			return nil
		}
		next, err := scopeClaim(ctx, tx, titleID, slotID, requestID, reason, payload, len(items))
		if err != nil {
			return err
		}
		out = next
		return nil
	})
	if err != nil {
		return ScopeOperation{}, err
	}
	if out.State == "succeeded" {
		return out, nil
	}
	index := scopeResumeIndex(target, selected, out.Applied)
	for start := index; start < len(target); start += scopeMembershipBatch {
		if err := ctx.Err(); err != nil {
			return l.scopeOperation(ctx, titleID, out.ID, err)
		}
		end := min(start+scopeMembershipBatch, len(target))
		batch := target[start:end]
		batchSelected := int64(0)
		for _, id := range batch {
			if selected[id] {
				batchSelected++
			}
		}
		err := l.db.Write(ctx, func(tx *sql.Tx) error {
			if err := l.authorize(ctx, tx); err != nil {
				return err
			}
			if err := scopeFencePolicy(ctx, tx, titleID, payload.Change.SlotID, payload); err != nil {
				return err
			}
			current, err := scopeOperationByID(ctx, tx, titleID, int64(out.ID))
			if err != nil {
				return err
			}
			if current.State == "succeeded" {
				out = current
				return nil
			}
			if current.Applied != out.Applied {
				return fmt.Errorf("%w: concurrent membership progress", ErrScopeConflict)
			}
			changes := make([]SlotEpisodeChange, 0, len(batch))
			for _, id := range batch {
				var monitored, size int64
				var state string
				if err := tx.QueryRowContext(ctx, `SELECT monitored, state, size_bytes FROM slot_episode
					WHERE slot_id = ? AND episode_id = ?`, payload.Change.SlotID, id).
					Scan(&monitored, &state, &size); err != nil {
					return notFound(err, "slot episode "+strconv.FormatInt(id, 10))
				}
				want := selected[id]
				if monitored == int64(b2i(want)) {
					continue
				}
				changes = append(changes, SlotEpisodeChange{
					SlotID: SlotID(payload.Change.SlotID), EpisodeID: EpisodeID(id),
					Monitored: want, State: state, SizeBytes: size,
				})
			}
			// One slot per batch: rows land together and the slot's rollup is
			// applied once for the whole batch, not once per changed mark.
			if err := setSlotEpisodes(ctx, tx, changes); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE series_operation SET applied = applied + ?, updated_at = ?
				WHERE id = ? AND title_id = ? AND applied = ?`,
				batchSelected, time.Now().Unix(), int64(out.ID), titleID, out.Applied)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("%w: membership progress moved", ErrScopeConflict)
			}
			out.Applied += batchSelected
			return nil
		})
		if err != nil {
			return l.scopeOperation(ctx, titleID, out.ID, err)
		}
		if out.State == "succeeded" {
			return out, nil
		}
	}
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if err := scopeFencePolicy(ctx, tx, titleID, payload.Change.SlotID, payload); err != nil {
			return err
		}
		current, err := scopeOperationByID(ctx, tx, titleID, int64(out.ID))
		if err != nil {
			return err
		}
		if current.State == "succeeded" {
			out = current
			return nil
		}
		if current.Applied != current.Total {
			return fmt.Errorf("%w: membership prefix is incomplete", ErrScopeConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE series_operation SET state = 'succeeded', updated_at = ?
			WHERE id = ? AND title_id = ?`, time.Now().Unix(), int64(out.ID), titleID); err != nil {
			return err
		}
		out = current
		out.State = "succeeded"
		return nil
	})
	if err != nil {
		return l.scopeOperation(ctx, titleID, out.ID, err)
	}
	return out, nil
}

// ReadSeriesScope returns the durable policy of one slot. Absence is
// ErrScopeNotFound; no slot or title is inferred from a label or profile.
func (l *Library) ReadSeriesScope(ctx context.Context, titleID, slotID int64) (SeriesScope, error) {
	var out SeriesScope
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var future string
		var stop sql.NullString
		if err := tx.QueryRowContext(ctx, `
			SELECT title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason
			FROM series_scope_policy WHERE title_id = ? AND slot_id = ?`, titleID, slotID).
			Scan(&out.TitleID, &out.SlotID, &out.Revision, &out.Preset, &out.DesiredSetRevision,
				&future, &out.Follow, &stop); err != nil {
			return notFound(err, "series scope")
		}
		out.StopReason = stop.String
		return json.Unmarshal([]byte(future), &out.FutureRule)
	})
	if err != nil {
		return SeriesScope{}, err
	}
	return out, nil
}

func (c ScopeChange) validate() error {
	if c.SlotID < 1 {
		return invalid("slot", "must be positive")
	}
	if c.RequestID == "" || len(c.RequestID) > 128 {
		return invalid("request_id", "must be 1-128 bytes")
	}
	if c.ExpectedRevision < 0 {
		return invalid("expected_revision", "is negative")
	}
	switch c.Preset {
	case PresetAll, PresetFuture, PresetMissing, PresetExisting, PresetFirstSeason,
		PresetLatestSeason, PresetPilot, PresetNone:
	default:
		return invalid("preset", c.Preset)
	}
	if err := c.Target.validate(); err != nil {
		return err
	}
	if err := c.FutureRule.validate(); err != nil {
		return err
	}
	if c.Preset == PresetNone && c.FutureRule.Kind != FutureNone {
		return invalid("future_rule", "none clears future interest")
	}
	if c.EvaluationZone == "" {
		return invalid("evaluation_zone", "is required")
	}
	if _, err := time.LoadLocation(c.EvaluationZone); err != nil {
		return invalid("evaluation_zone", "is not a known zone")
	}
	return nil
}

func (t TargetScope) validate() error {
	if t.MappingRevision < 0 {
		return invalid("target", "mapping revision is negative")
	}
	switch t.Kind {
	case TargetSeries:
		if t.Season != 0 || len(t.EpisodeIDs) != 0 {
			return invalid("target", "series takes no season or episodes")
		}
	case TargetSeason:
		if t.Season < 1 || t.Season > maxSeason || len(t.EpisodeIDs) != 0 {
			return invalid("target", "season takes one positive season")
		}
	case TargetEpisodes:
		if t.Season != 0 || len(t.EpisodeIDs) == 0 || len(t.EpisodeIDs) > maxScopeEpisodes {
			return invalid("target", "episodes take 1-500 explicit ids")
		}
		seen := make(map[int64]bool, len(t.EpisodeIDs))
		for _, id := range t.EpisodeIDs {
			if id < 1 || seen[id] {
				return invalid("target", "episode ids must be distinct and positive")
			}
			seen[id] = true
		}
	default:
		return invalid("target", t.Kind)
	}
	return nil
}

func (r FutureRule) validate() error {
	switch r.Kind {
	case FutureNone, FutureRegular:
		if len(r.Seasons) != 0 {
			return invalid("future_rule", "seasons need selected_seasons")
		}
	case FutureSelectedSeason:
		if r.MappingRevision < 0 {
			return invalid("future_rule", "mapping revision is negative")
		}
		seen := make(map[int]bool, len(r.Seasons))
		for _, season := range r.Seasons {
			if season < 1 || season > maxSeason || seen[season] {
				return invalid("future_rule", "seasons must be distinct and positive")
			}
			seen[season] = true
		}
	default:
		return invalid("future_rule", r.Kind)
	}
	return nil
}

func normalizeFutureRule(rule FutureRule) FutureRule {
	if rule.Kind == "" {
		rule.Kind = FutureNone
	}
	return rule
}

func scopeTitle(ctx context.Context, tx *sql.Tx, titleID int64) error {
	var kind string
	if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, titleID).Scan(&kind); err != nil {
		return notFound(err, "title "+strconv.FormatInt(titleID, 10))
	}
	if kind != kindSeries {
		return invalid("title", strconv.FormatInt(titleID, 10)+" is not a series")
	}
	return nil
}

// scopeSlot keeps slot identity explicit and refuses remote, unresolved or
// identity-conflicted slots. A label or profile never selects a slot.
func scopeSlot(ctx context.Context, tx *sql.Tx, titleID, slotID int64) (slotRow, error) {
	s, err := loadSlot(ctx, tx, SlotID(slotID))
	if err != nil {
		return s, err
	}
	if s.title != TitleID(titleID) {
		return s, fmt.Errorf("%w: slot %d", ErrNotFound, slotID)
	}
	if s.owner != OwnerLocal {
		return s, fmt.Errorf("%w: slot %d is owned by %s", ErrScopeConflict, slotID, s.owner)
	}
	var held string
	err = tx.QueryRowContext(ctx, `SELECT scope_key FROM review_hold WHERE reason_code = 'identity_conflict'
		AND (slot_id = ? OR (title_id = ? AND slot_id IS NULL)) ORDER BY id LIMIT 1`, slotID, titleID).Scan(&held)
	switch {
	case err == nil:
		return s, fmt.Errorf("%w: identity_conflict at %s", ErrScopeConflict, held)
	case !errors.Is(err, sql.ErrNoRows):
		return s, err
	}
	return s, nil
}

func scopeMappingRevision(ctx context.Context, tx *sql.Tx, titleID int64) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_authority WHERE title_id = ?`, titleID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	return revision, err
}

func scopePolicyRevision(ctx context.Context, tx *sql.Tx, titleID, slotID int64) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT revision FROM series_scope_policy WHERE title_id = ? AND slot_id = ?`,
		titleID, slotID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return revision, err
}

func scopeCoverageRevision(ctx context.Context, tx *sql.Tx, titleID, slotID int64) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT revision FROM title_rollup WHERE title_id = ? AND slot_id = ?`,
		titleID, slotID).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return revision, err
}

func scopeTargetRows(ctx context.Context, tx *sql.Tx, titleID, slotID int64, target TargetScope) ([]scopeEpisode, error) {
	query := `SELECT e.id, e.season, e.number, e.air_precision, COALESCE(e.air_source_date, ''),
		e.air_utc, COALESCE(e.air_source_zone, ''), se.state
		FROM episode e JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
		WHERE e.title_id = ? AND se.slot_id = ?`
	args := []any{titleID, slotID}
	switch target.Kind {
	case TargetSeason:
		query += ` AND e.season = ?`
		args = append(args, target.Season)
	case TargetEpisodes:
		query += ` AND e.id IN (`
		for i, id := range target.EpisodeIDs {
			if i > 0 {
				query += `,`
			}
			query += `?`
			args = append(args, id)
		}
		query += `)`
	}
	query += ` ORDER BY e.season, e.number, e.id`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []scopeEpisode
	for rows.Next() {
		var ep scopeEpisode
		if err := rows.Scan(&ep.id, &ep.season, &ep.number, &ep.airKind, &ep.airDate,
			&ep.airUTC, &ep.airZone, &ep.state); err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if target.Kind == TargetEpisodes && len(out) != len(target.EpisodeIDs) {
		return nil, fmt.Errorf("%w: episode target", ErrNotFound)
	}
	return out, nil
}

// affectedScopeEpisodes drops specials from regular presets. An explicit
// episode target keeps every chosen episode; none clears specials too.
func affectedScopeEpisodes(rows []scopeEpisode, targetKind, preset string) []scopeEpisode {
	out := rows[:0]
	for _, ep := range rows {
		if targetKind != TargetEpisodes && preset != PresetNone && ep.season == 0 {
			continue
		}
		out = append(out, ep)
	}
	return out
}

func evaluateScope(rows []scopeEpisode, preset string, evaluatedAt int64, zone *time.Location) []scopeEpisode {
	first, latest := 0, 0
	for _, ep := range rows {
		if ep.season < 1 {
			continue
		}
		if first == 0 || ep.season < first {
			first = ep.season
		}
		if ep.season > latest {
			latest = ep.season
		}
	}
	out := make([]scopeEpisode, 0, len(rows))
	for _, ep := range rows {
		selected := false
		switch preset {
		case PresetAll:
			selected = true
		case PresetFuture:
			selected = scopeFuture(ep, evaluatedAt, zone)
		case PresetMissing:
			selected = !scopeCovered(ep.state)
		case PresetExisting:
			selected = scopeCovered(ep.state)
		case PresetFirstSeason:
			selected = first > 0 && ep.season == first
		case PresetLatestSeason:
			selected = latest > 0 && ep.season == latest
		case PresetPilot:
			selected = first > 0 && ep.season == first && ep.number == 1
		case PresetNone:
			selected = false
		}
		if selected {
			out = append(out, ep)
		}
	}
	return out
}

// scopeFuture uses known precision without treating unknown as released. An
// instant equal to the boundary and an equal civil date are not future.
func scopeFuture(ep scopeEpisode, evaluatedAt int64, zone *time.Location) bool {
	switch ep.airKind {
	case AirInstant:
		return ep.airUTC.Valid && ep.airUTC.Int64 > evaluatedAt
	case AirDate:
		if ep.airDate == "" {
			return true
		}
		loc := zone
		if ep.airZone != "" {
			if source, err := time.LoadLocation(ep.airZone); err == nil {
				loc = source
			}
		}
		boundary := time.Unix(evaluatedAt, 0).In(loc).Format("2006-01-02")
		return ep.airDate > boundary
	default:
		return true
	}
}

func scopeCovered(state string) bool { return state == stateOnDisk || state == stateUpgrade }

func scopeDigest(ids []int64) string {
	digest := sha256.New()
	for _, id := range ids {
		digest.Write(strconv.AppendInt(nil, id, 10))
		digest.Write([]byte{'\n'})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func firstScopeItems(ids []int64, limit int) []EpisodeID {
	if len(ids) <= limit {
		limit = len(ids)
	}
	out := make([]EpisodeID, limit)
	for i := range limit {
		out[i] = EpisodeID(ids[i])
	}
	return out
}

func validateScopePage(page ScopePage) (ScopePage, error) {
	if page.Limit == 0 {
		page.Limit = 50
	}
	if page.Limit < 1 || page.Limit > maxScopeEpisodes || page.FromOrdinal < 0 {
		return page, invalid("scope page", "must be 1-500 items")
	}
	return page, nil
}

func scopePreviewHeader(ctx context.Context, tx *sql.Tx, titleID, previewID, revision int64) (int64, string, int64, string, error) {
	var slotID, count int64
	var payload, digest string
	var sealed int
	err := tx.QueryRowContext(ctx, `SELECT slot_id, payload, selected_count, selected_digest, sealed
		FROM scope_operation WHERE title_id = ? AND id = ? AND revision = ?`,
		titleID, previewID, revision).
		Scan(&slotID, &payload, &count, &digest, &sealed)
	if err != nil {
		return 0, "", 0, "", notFound(err, "scope preview "+strconv.FormatInt(previewID, 10))
	}
	if sealed != 1 {
		return 0, "", 0, "", fmt.Errorf("%w: preview is not sealed", ErrScopeConflict)
	}
	return slotID, payload, count, digest, nil
}

func scopePreviewItems(ctx context.Context, tx *sql.Tx, titleID, slotID, previewID, revision int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT episode_id FROM scope_operation_item
		WHERE title_id = ? AND slot_id = ? AND operation_id = ? AND operation_revision = ?
		ORDER BY ordinal`, titleID, slotID, previewID, revision)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func scopeClaim(ctx context.Context, tx *sql.Tx, titleID, slotID int64,
	requestID, reason string, payload scopePayload, total int) (ScopeOperation, error) {
	future, err := json.Marshal(payload.Change.FutureRule)
	if err != nil {
		return ScopeOperation{}, err
	}
	revision, err := scopePolicyRevision(ctx, tx, titleID, slotID)
	if err != nil {
		return ScopeOperation{}, err
	}
	if revision != payload.Change.ExpectedRevision {
		return ScopeOperation{}, fmt.Errorf("%w: scope revision %d, want %d",
			ErrScopeStale, revision, payload.Change.ExpectedRevision)
	}
	next := revision + 1
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_scope_policy
			(title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
		VALUES (?, ?, ?, ?, ?, ?, 'enabled', NULL)
		ON CONFLICT (title_id, slot_id) DO UPDATE SET
			revision = excluded.revision,
			preset = excluded.preset,
			desired_set_revision = excluded.desired_set_revision,
			future_rule = excluded.future_rule`,
		titleID, slotID, next, payload.Change.Preset, next, string(future)); err != nil {
		return ScopeOperation{}, err
	}
	now := time.Now().Unix()
	var id int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO series_operation
			(revision, title_id, slot_id, action, state, applied, total, reason, request_id, created_at, updated_at)
		VALUES (1, ?, ?, ?, 'running', 0, ?, ?, ?, ?, ?)
		RETURNING id`,
		titleID, slotID, scopeMembershipAction, total, reason, requestID, now, now).Scan(&id); err != nil {
		return ScopeOperation{}, err
	}
	return ScopeOperation{
		ID: OperationID(id), Revision: 1, Action: scopeMembershipAction, State: "running",
		Applied: 0, Total: int64(total), Reason: reason, CreatedAt: now,
	}, nil
}

func scopeOperationByRequest(ctx context.Context, tx *sql.Tx, titleID int64, requestID string) (ScopeOperation, bool, error) {
	var out ScopeOperation
	var reason sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, action, state, applied, total, reason, created_at
		FROM series_operation WHERE title_id = ? AND request_id = ? AND action = ?`,
		titleID, requestID, scopeMembershipAction).
		Scan(&out.ID, &out.Revision, &out.Action, &out.State, &out.Applied, &out.Total, &reason, &out.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out.Reason = reason.String
	return out, true, nil
}

func scopeOperationByID(ctx context.Context, tx *sql.Tx, titleID, operationID int64) (ScopeOperation, error) {
	var out ScopeOperation
	var reason sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, action, state, applied, total, reason, created_at
		FROM series_operation WHERE id = ? AND title_id = ? AND action = ?`,
		operationID, titleID, scopeMembershipAction).
		Scan(&out.ID, &out.Revision, &out.Action, &out.State, &out.Applied, &out.Total, &reason, &out.CreatedAt)
	if err != nil {
		return out, notFound(err, "scope operation "+strconv.FormatInt(operationID, 10))
	}
	out.Reason = reason.String
	return out, nil
}

// scopeOperation reloads the durable prefix after a failed batch. The caller's
// context may already be cancelled; the reload uses a detached context so the
// committed prefix is still reported.
func (l *Library) scopeOperation(ctx context.Context, titleID int64, operationID OperationID, cause error) (ScopeOperation, error) {
	var out ScopeOperation
	reload := context.WithoutCancel(ctx)
	err := l.db.Read(reload, func(tx *sql.Tx) error {
		var loadErr error
		out, loadErr = scopeOperationByID(reload, tx, titleID, int64(operationID))
		return loadErr
	})
	if err != nil {
		return ScopeOperation{}, cause
	}
	return out, cause
}

// scopeFencePolicy refuses a batch or final commit whose accepted policy
// revision has been replaced by a newer apply.
func scopeFencePolicy(ctx context.Context, tx *sql.Tx, titleID, slotID int64, payload scopePayload) error {
	revision, err := scopePolicyRevision(ctx, tx, titleID, slotID)
	if err != nil {
		return err
	}
	want := payload.Change.ExpectedRevision + 1
	if revision != want {
		return fmt.Errorf("%w: policy revision %d, want %d", ErrScopeStale, revision, want)
	}
	return nil
}

func scopeApplyReason(previewID, revision int64) string {
	return "scope_apply:" + strconv.FormatInt(previewID, 10) + ":" + strconv.FormatInt(revision, 10)
}

func scopeResumeIndex(target []int64, selected map[int64]bool, applied int64) int {
	if applied <= 0 {
		return 0
	}
	count := int64(0)
	for i, id := range target {
		if selected[id] {
			count++
			if count == applied {
				return i + 1
			}
		}
	}
	return len(target)
}
