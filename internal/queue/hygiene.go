package queue

// Configured queue hygiene: one durable policy plus per-item condition
// episodes. Deliberate waits (pause, queue, checking, moving, metadata
// fetch, bandwidth, tracker, seeding) never strike. A genuine stall, slow
// transfer or metadata wait strikes only when the configured duration
// threshold crosses, at most once per episode, and only in the item's
// current session generation with a strictly newer sequence. Reaching the
// configured strike count parks the row in action_pending with no handling
// operation: this file never pauses or removes anything on a client.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	HygieneStalled       = "stalled"
	HygieneSlow          = "slow"
	HygieneMetadataStuck = "metadata_stuck"
)

const (
	HygieneWatching      = "watching"
	HygieneNotice        = "notice"
	HygieneActionPending = "action_pending"
	HygieneResolved      = "resolved"
)

var (
	ErrHygieneInvalid      = errors.New("queue: invalid hygiene evidence")
	ErrHygieneConflict     = errors.New("queue: hygiene conflict")
	ErrHygieneUnconfigured = errors.New("queue: hygiene policy not configured")
)

// HygienePolicy is the one configured hygiene row (client_hygiene_policy).
// Zero thresholds are never defaults: an unconfigured policy refuses all
// evaluation instead of inventing limits.
type HygienePolicy struct {
	Revision           int64  `json:"revision"`
	StalledSeconds     int64  `json:"stalledSeconds"`
	SlowBytesPerSecond int64  `json:"slowBytesPerSecond"`
	SlowSeconds        int64  `json:"slowSeconds"`
	MetadataSeconds    int64  `json:"metadataSeconds"`
	Strikes            int64  `json:"strikes"`
	Action             string `json:"action"`
	ProvenanceDigest   string `json:"provenanceDigest"`
	UpdatedAt          int64  `json:"updatedAt"`
}

// HygieneProvenanceDigest digests the configured thresholds and action, so a
// stored row can be checked against the exact policy it claims to carry.
func HygieneProvenanceDigest(p HygienePolicy) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("hygiene-policy|%d|%d|%d|%d|%d|%s",
		p.StalledSeconds, p.SlowBytesPerSecond, p.SlowSeconds, p.MetadataSeconds, p.Strikes, p.Action)))
	return hex.EncodeToString(sum[:])
}

func ValidateHygienePolicy(p HygienePolicy) error {
	if p.Revision < 0 || p.UpdatedAt < 0 {
		return fmt.Errorf("%w: revision and time", ErrHygieneInvalid)
	}
	for _, v := range []int64{p.StalledSeconds, p.SlowSeconds, p.MetadataSeconds} {
		if v < 1 || v > 604800 {
			return fmt.Errorf("%w: threshold %d outside configured bounds", ErrHygieneInvalid, v)
		}
	}
	if p.SlowBytesPerSecond < 0 {
		return fmt.Errorf("%w: slow rate bound", ErrHygieneInvalid)
	}
	if p.Strikes < 1 || p.Strikes > 10 {
		return fmt.Errorf("%w: strikes bound", ErrHygieneInvalid)
	}
	switch p.Action {
	case "notice", "pause", "remove_record", "remove_payload", "blocklist_research":
	default:
		return fmt.Errorf("%w: action %q", ErrHygieneInvalid, p.Action)
	}
	return nil
}

const hygienePolicyColumns = `revision, stalled_seconds, slow_bytes_per_second, slow_seconds,
	metadata_seconds, strikes, action, provenance_digest, updated_at`

func scanHygienePolicy(row interface{ Scan(...any) error }) (HygienePolicy, error) {
	var p HygienePolicy
	err := row.Scan(&p.Revision, &p.StalledSeconds, &p.SlowBytesPerSecond, &p.SlowSeconds,
		&p.MetadataSeconds, &p.Strikes, &p.Action, &p.ProvenanceDigest, &p.UpdatedAt)
	return p, err
}

// ReadHygienePolicy reads the configured policy; configured is false when no
// owner has saved one yet.
func ReadHygienePolicy(ctx context.Context, tx *sql.Tx) (HygienePolicy, bool, error) {
	p, err := scanHygienePolicy(tx.QueryRowContext(ctx,
		`SELECT `+hygienePolicyColumns+` FROM client_hygiene_policy WHERE id = 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return HygienePolicy{}, false, nil
	}
	return p, err == nil, err
}

// SaveHygienePolicy writes the next policy revision under a compare-and-swap
// on the caller's expected revision (0 inserts revision 1). The stored
// provenance digest is computed here, never taken from the caller.
func SaveHygienePolicy(ctx context.Context, tx *sql.Tx, p HygienePolicy, now int64) (HygienePolicy, error) {
	p.UpdatedAt = now
	if err := ValidateHygienePolicy(p); err != nil {
		return HygienePolicy{}, err
	}
	p.ProvenanceDigest = HygieneProvenanceDigest(p)
	if p.Revision == 0 {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_hygiene_policy
			(id, revision, stalled_seconds, slow_bytes_per_second, slow_seconds, metadata_seconds,
			 strikes, action, provenance_digest, updated_at)
			VALUES (1, 1, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.StalledSeconds, p.SlowBytesPerSecond, p.SlowSeconds, p.MetadataSeconds,
			p.Strikes, p.Action, p.ProvenanceDigest, now)
		if err != nil {
			return HygienePolicy{}, fmt.Errorf("%w: policy exists: %v", ErrHygieneConflict, err)
		}
		p.Revision = 1
		return p, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE client_hygiene_policy SET
		revision = revision + 1, stalled_seconds = ?, slow_bytes_per_second = ?, slow_seconds = ?,
		metadata_seconds = ?, strikes = ?, action = ?, provenance_digest = ?, updated_at = ?
		WHERE id = 1 AND revision = ?`,
		p.StalledSeconds, p.SlowBytesPerSecond, p.SlowSeconds, p.MetadataSeconds,
		p.Strikes, p.Action, p.ProvenanceDigest, now, p.Revision)
	if err != nil {
		return HygienePolicy{}, err
	}
	if moved, _ := res.RowsAffected(); moved != 1 {
		return HygienePolicy{}, fmt.Errorf("%w: stale policy revision %d", ErrHygieneConflict, p.Revision)
	}
	p.Revision++
	return p, nil
}

func (p HygienePolicy) thresholdSeconds(condition string) int64 {
	switch condition {
	case HygieneStalled:
		return p.StalledSeconds
	case HygieneSlow:
		return p.SlowSeconds
	case HygieneMetadataStuck:
		return p.MetadataSeconds
	}
	return 0
}

// DeliberateWait reports whether a client reason token names a deliberate
// wait. The vocabulary is closed: an unrecognized token is never relabeled
// deliberate, so it cannot earn strike immunity by naming.
func DeliberateWait(reason string) bool {
	token := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(reason))
	switch token {
	case "paused", "pause", "queued", "queue", "checking", "rechecking", "moving",
		"metadatafetch", "fetchingmetadata", "ratelimited", "bandwidthlimited",
		"trackerwaiting", "seeding", "uploading", "stalledup", "queuedup",
		"pausedup", "forcedup", "checkingup":
		return true
	}
	return false
}

// HygieneEvidence is one session-ordered observation a caller evaluated
// hygiene over. The adapter supplies the condition facts; the queue owns
// the strike decision. Slow evidence must carry the observed rate: without
// it slowness cannot be proven and the evidence is refused.
type HygieneEvidence struct {
	ItemRecordID        int64
	Condition           string
	SessionGeneration   string
	Sequence            uint64
	ObservationID       int64
	ObservationRevision int64
	ObservedAt          int64
	RateBytesPerSecond  *int64
	Deliberate          bool
	Resolved            bool
	Reason              string
}

func validateHygieneEvidence(ev HygieneEvidence) error {
	if ev.ItemRecordID < 1 || ev.ObservationID < 1 || ev.ObservationRevision < 1 || ev.ObservedAt < 0 {
		return fmt.Errorf("%w: item, observation and time", ErrHygieneInvalid)
	}
	if len(ev.SessionGeneration) < 1 || len(ev.SessionGeneration) > 128 {
		return fmt.Errorf("%w: session generation bound", ErrHygieneInvalid)
	}
	if len(ev.Reason) > 64 {
		return fmt.Errorf("%w: reason bound", ErrHygieneInvalid)
	}
	if ev.Deliberate && ev.Reason != "" && !DeliberateWait(ev.Reason) {
		return fmt.Errorf("%w: %q is not a deliberate wait", ErrHygieneInvalid, ev.Reason)
	}
	switch ev.Condition {
	case HygieneStalled, HygieneSlow, HygieneMetadataStuck:
	default:
		if !ev.Deliberate && !ev.Resolved {
			return fmt.Errorf("%w: condition %q", ErrHygieneInvalid, ev.Condition)
		}
	}
	if ev.Condition == HygieneSlow && !ev.Deliberate && !ev.Resolved {
		if ev.RateBytesPerSecond == nil || *ev.RateBytesPerSecond < 0 {
			return fmt.Errorf("%w: slow evidence needs its observed rate", ErrHygieneInvalid)
		}
	}
	return nil
}

// HygieneState is one durable condition episode row, policy revision scoped.
type HygieneState struct {
	ItemRecordID            int64  `json:"itemRecordId"`
	PolicyRevision          int64  `json:"policyRevision"`
	Revision                int64  `json:"revision"`
	Condition               string `json:"condition"`
	SessionGeneration       string `json:"sessionGeneration"`
	LastObservationID       int64  `json:"lastObservationId"`
	LastObservationRevision int64  `json:"lastObservationRevision"`
	Sequence                uint64 `json:"sequence"`
	FirstEvidencedAt        int64  `json:"firstEvidencedAt"`
	LastEvidencedAt         int64  `json:"lastEvidencedAt"`
	Strikes                 int64  `json:"strikes"`
	State                   string `json:"state"`
	CausalEventDigest       string `json:"causalEventDigest"`
	HandlingOperationID     *int64 `json:"handlingOperationId,omitempty"`
	Reason                  string `json:"reason,omitempty"`
	Deliberate              bool   `json:"-"`
}

const hygieneStateColumns = `item_record_id, policy_revision, revision, condition, session_generation,
	last_observation_id, last_observation_revision, sequence_u64, first_evidenced_at,
	last_evidenced_at, strikes, state, causal_event_digest, handling_operation_id, reason`

func scanHygieneState(row interface{ Scan(...any) error }) (HygieneState, error) {
	var s HygieneState
	var seq string
	var handling sql.NullInt64
	if err := row.Scan(&s.ItemRecordID, &s.PolicyRevision, &s.Revision, &s.Condition,
		&s.SessionGeneration, &s.LastObservationID, &s.LastObservationRevision, &seq,
		&s.FirstEvidencedAt, &s.LastEvidencedAt, &s.Strikes, &s.State,
		&s.CausalEventDigest, &handling, &s.Reason); err != nil {
		return HygieneState{}, err
	}
	v, err := strconv.ParseUint(seq, 10, 64)
	if err != nil {
		return HygieneState{}, fmt.Errorf("%w: stored sequence %q", ErrHygieneConflict, seq)
	}
	s.Sequence = v
	if handling.Valid {
		s.HandlingOperationID = &handling.Int64
	}
	return s, nil
}

func hygieneCausalDigest(policyRevision int64, ev HygieneEvidence) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("hygiene|%d|%d|%s|%d|%s|%d|%d",
		ev.ItemRecordID, policyRevision, ev.Condition, ev.Sequence, ev.SessionGeneration,
		ev.ObservationID, ev.ObservationRevision)))
	return hex.EncodeToString(sum[:])
}

func hygieneStateFor(strikes, policyStrikes int64) string {
	switch {
	case strikes <= 0:
		return HygieneWatching
	case strikes < policyStrikes:
		return HygieneNotice
	default:
		return HygieneActionPending
	}
}

// RecordHygiene folds one evidence observation into the item's condition
// episode under the stored configured policy. Deliberate waits and resolved
// evidence write no strike. Stale or repeated sequences return the retained
// row unchanged; the same causal evidence replays to the same row. Nothing
// here sends a client action: action_pending only parks the episode for the
// later guarded owner.
func RecordHygiene(ctx context.Context, tx *sql.Tx, ev HygieneEvidence) (HygieneState, error) {
	if err := validateHygieneEvidence(ev); err != nil {
		return HygieneState{}, err
	}
	if ev.Deliberate {
		return HygieneState{ItemRecordID: ev.ItemRecordID, Condition: ev.Condition,
			State: HygieneWatching, Deliberate: true}, nil
	}
	policy, configured, err := ReadHygienePolicy(ctx, tx)
	if err != nil {
		return HygieneState{}, err
	}
	if !configured {
		return HygieneState{}, ErrHygieneUnconfigured
	}
	if policy.ProvenanceDigest != HygieneProvenanceDigest(policy) {
		return HygieneState{}, fmt.Errorf("%w: stored policy digest mismatch", ErrHygieneConflict)
	}
	if ev.Condition == HygieneSlow && ev.RateBytesPerSecond != nil && *ev.RateBytesPerSecond >= policy.SlowBytesPerSecond {
		// At or above the configured rate this transfer is not slow: no
		// episode opens and no strike is recorded.
		return HygieneState{ItemRecordID: ev.ItemRecordID, Condition: ev.Condition,
			PolicyRevision: policy.Revision, State: HygieneWatching}, nil
	}
	digest := hygieneCausalDigest(policy.Revision, ev)
	var existing HygieneState
	row := tx.QueryRowContext(ctx, `SELECT `+hygieneStateColumns+`
		FROM client_hygiene_state WHERE causal_event_digest = ? AND item_record_id = ? AND condition = ?`,
		digest, ev.ItemRecordID, ev.Condition)
	if prior, err := scanHygieneState(row); err == nil {
		return prior, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return HygieneState{}, err
	}

	seq := strconv.FormatUint(ev.Sequence, 10)
	stored, err := scanHygieneState(tx.QueryRowContext(ctx, `SELECT `+hygieneStateColumns+`
		FROM client_hygiene_state WHERE item_record_id = ? AND policy_revision = ? AND condition = ?`,
		ev.ItemRecordID, policy.Revision, ev.Condition))
	if errors.Is(err, sql.ErrNoRows) {
		if ev.Resolved {
			return HygieneState{ItemRecordID: ev.ItemRecordID, Condition: ev.Condition,
				PolicyRevision: policy.Revision, State: HygieneResolved}, nil
		}
		state := HygieneState{
			ItemRecordID: ev.ItemRecordID, PolicyRevision: policy.Revision, Revision: 1,
			Condition: ev.Condition, SessionGeneration: ev.SessionGeneration,
			LastObservationID: ev.ObservationID, LastObservationRevision: ev.ObservationRevision,
			Sequence: ev.Sequence, FirstEvidencedAt: ev.ObservedAt, LastEvidencedAt: ev.ObservedAt,
			Strikes: 0, State: HygieneWatching, CausalEventDigest: digest, Reason: boundedReason(ev.Reason, ""),
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_hygiene_state
			(item_record_id, policy_revision, revision, condition, session_generation,
			 last_observation_id, last_observation_revision, sequence_u64, first_evidenced_at,
			 last_evidenced_at, strikes, state, causal_event_digest, handling_operation_namespace,
			 handling_operation_id, reason)
			VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, 0, 'watching', ?, NULL, NULL, ?)`,
			state.ItemRecordID, state.PolicyRevision, state.Condition, state.SessionGeneration,
			state.LastObservationID, state.LastObservationRevision, seq,
			state.FirstEvidencedAt, state.LastEvidencedAt, digest, state.Reason); err != nil {
			return HygieneState{}, err
		}
		return state, nil
	}
	if err != nil {
		return HygieneState{}, err
	}
	existing = stored
	// Session/sequence CAS: only strictly newer evidence in the retained
	// generation advances the row. A new generation restarts the episode
	// window but never refunds retained strikes.
	sameSession := existing.SessionGeneration == ev.SessionGeneration
	if sameSession && ev.Sequence <= existing.Sequence {
		return existing, nil
	}
	if existed := existing; existed.LastEvidencedAt > ev.ObservedAt && sameSession {
		return existing, nil
	}
	first := existing.FirstEvidencedAt
	strikes := existing.Strikes
	prevDuration := existing.LastEvidencedAt - first
	if prevDuration < 0 {
		prevDuration = 0
	}
	if !sameSession {
		first = ev.ObservedAt
		prevDuration = 0
	}
	var stateName string
	if ev.Resolved {
		stateName = HygieneResolved
		first = ev.ObservedAt
	} else {
		duration := ev.ObservedAt - first
		if duration < 0 {
			duration = 0
		}
		if prevDuration < policy.thresholdSeconds(ev.Condition) && duration >= policy.thresholdSeconds(ev.Condition) {
			strikes++
		}
		stateName = hygieneStateFor(strikes, policy.Strikes)
	}
	res, err := tx.ExecContext(ctx, `UPDATE client_hygiene_state SET
		revision = revision + 1, session_generation = ?, last_observation_id = ?,
		last_observation_revision = ?, sequence_u64 = ?, first_evidenced_at = ?,
		last_evidenced_at = ?, strikes = ?, state = ?, causal_event_digest = ?, reason = ?
		WHERE item_record_id = ? AND policy_revision = ? AND condition = ? AND revision = ?`,
		ev.SessionGeneration, ev.ObservationID, ev.ObservationRevision, seq, first,
		ev.ObservedAt, strikes, stateName, digest, boundedReason(ev.Reason, existing.Reason),
		ev.ItemRecordID, policy.Revision, ev.Condition, existing.Revision)
	if err != nil {
		return HygieneState{}, err
	}
	if moved, _ := res.RowsAffected(); moved != 1 {
		return HygieneState{}, fmt.Errorf("%w: hygiene row changed under evidence", ErrHygieneConflict)
	}
	existing.Revision++
	existing.SessionGeneration = ev.SessionGeneration
	existing.LastObservationID = ev.ObservationID
	existing.LastObservationRevision = ev.ObservationRevision
	existing.Sequence = ev.Sequence
	existing.FirstEvidencedAt = first
	existing.LastEvidencedAt = ev.ObservedAt
	existing.Strikes = strikes
	existing.State = stateName
	existing.CausalEventDigest = digest
	return existing, nil
}
