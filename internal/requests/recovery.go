package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Recovery words. Ordinary restart (restore epoch 1, never advanced by
// a restore) and historical restore (epoch above 1, advanced only by
// the install restore reconciliation) present the same current-world
// classification; only the mode label differs, and neither reading nor
// choosing the scope grants, renews or resumes anything.
const (
	RecoveryCurrent    = "current"
	RecoveryHistorical = "historical"

	RecoveryChecked  = "checked"
	RecoveryExcluded = "excluded"
	RecoveryUnknown  = "unknown"
)

var (
	ErrRecoveryConflict = errors.New("request_recovery_conflict")
	ErrRecoveryInvalid  = errors.New("request_recovery_invalid")
)

// RecoveryItem is one household request as the recovery review reads
// it, dated by its own created/updated instants. Bucket is the
// server-derived classification: a terminal decision is excluded and
// never revived, an open request with no live linked need is unknown
// and stays in review, and an open request with a live need is
// checked against current-world evidence.
type RecoveryItem struct {
	ID        int64
	TitleID   int64
	Status    string
	Reason    string
	Bucket    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RecoveryScope is the dated checked/excluded/unknown partition of
// the requests a recovery review covers, fenced by the installation's
// current restore epoch.
type RecoveryScope struct {
	RestoreEpoch int64
	Mode         string
	Checked      []RecoveryItem
	Excluded     []RecoveryItem
	Unknown      []RecoveryItem
}

// RecoveryChoice is the owner's dated choice over one presented
// scope: every presented request exactly once, fenced by the epoch
// the owner read. Only a checked item may move, and only to excluded.
type RecoveryChoice struct {
	RestoreEpoch int64
	CheckedIDs   []int64
	ExcludedIDs  []int64
	UnknownIDs   []int64
}

func recoveryBucket(status string, activeNeeds int64) string {
	switch status {
	case StatusDenied, StatusCancelled:
		return RecoveryExcluded
	case StatusRequested, StatusAwaitingApproval, StatusApproved:
		if activeNeeds == 0 {
			return RecoveryUnknown
		}
		return RecoveryChecked
	default:
		return RecoveryUnknown
	}
}

func recoveryScope(ctx context.Context, tx *sql.Tx, limit int64) (RecoveryScope, error) {
	var epoch int64
	if err := tx.QueryRowContext(ctx,
		`SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
		return RecoveryScope{}, err
	}
	mode := RecoveryCurrent
	if epoch > 1 {
		mode = RecoveryHistorical
	}
	scope := RecoveryScope{
		RestoreEpoch: epoch, Mode: mode,
		Checked: []RecoveryItem{}, Excluded: []RecoveryItem{}, Unknown: []RecoveryItem{},
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT r.id, r.title_id, r.status, r.reason_code, r.created_at, r.updated_at,
			(SELECT count(*) FROM request_need_link l
			 JOIN version_need n ON n.id = l.need_id
			 WHERE l.request_id = r.id AND n.state = 'active')
		FROM household_request r ORDER BY r.id LIMIT ?`, limit)
	if err != nil {
		return RecoveryScope{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var item RecoveryItem
		var active int64
		var created, updated int64
		if err := rows.Scan(&item.ID, &item.TitleID, &item.Status, &item.Reason,
			&created, &updated, &active); err != nil {
			return RecoveryScope{}, err
		}
		item.CreatedAt = time.Unix(created, 0).UTC()
		item.UpdatedAt = time.Unix(updated, 0).UTC()
		item.Bucket = recoveryBucket(item.Status, active)
		switch item.Bucket {
		case RecoveryChecked:
			scope.Checked = append(scope.Checked, item)
		case RecoveryExcluded:
			scope.Excluded = append(scope.Excluded, item)
		default:
			scope.Unknown = append(scope.Unknown, item)
		}
	}
	if err := rows.Err(); err != nil {
		return RecoveryScope{}, err
	}
	return scope, nil
}

func recoveryLimit(limit int64) int64 {
	if limit < 1 || limit > 500 {
		return 50
	}
	return limit
}

// recoveryPartition is the persisted effective partition of one
// durable choice: the request ids in each bucket, in scope order.
type recoveryPartition struct {
	Checked  []int64 `json:"checked"`
	Excluded []int64 `json:"excluded"`
	Unknown  []int64 `json:"unknown"`
}

func recoveryPartitionDigest(epoch, actorID int64, partitionJSON string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%d\x00%s", epoch, actorID, partitionJSON)))
	return hex.EncodeToString(sum[:])
}

func recoveryItemIDs(items []RecoveryItem) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func recoveryPartitionOf(scope RecoveryScope) recoveryPartition {
	return recoveryPartition{
		Checked:  recoveryItemIDs(scope.Checked),
		Excluded: recoveryItemIDs(scope.Excluded),
		Unknown:  recoveryItemIDs(scope.Unknown),
	}
}

// applyRecoveryPartition overlays a persisted choice on the
// current-world classification. Facts of the current world still
// bind: an unknown item is never promoted and a terminal decision
// is never revived, whatever the stored partition says, and ids the
// partition does not cover (created after the choice, or beyond the
// presented limit) keep their current bucket.
func applyRecoveryPartition(scope RecoveryScope, p recoveryPartition) RecoveryScope {
	chosen := make(map[int64]string, len(p.Checked)+len(p.Excluded)+len(p.Unknown))
	for _, id := range p.Checked {
		chosen[id] = RecoveryChecked
	}
	for _, id := range p.Excluded {
		chosen[id] = RecoveryExcluded
	}
	for _, id := range p.Unknown {
		chosen[id] = RecoveryUnknown
	}
	out := RecoveryScope{
		RestoreEpoch: scope.RestoreEpoch, Mode: scope.Mode,
		Checked: []RecoveryItem{}, Excluded: []RecoveryItem{}, Unknown: []RecoveryItem{},
	}
	for _, items := range [][]RecoveryItem{scope.Checked, scope.Excluded, scope.Unknown} {
		for _, item := range items {
			bucket := item.Bucket
			if picked, ok := chosen[item.ID]; ok &&
				(item.Bucket != RecoveryUnknown || picked == RecoveryUnknown) &&
				(item.Bucket != RecoveryExcluded || picked == RecoveryExcluded) {
				bucket = picked
			}
			item.Bucket = bucket
			switch bucket {
			case RecoveryChecked:
				out.Checked = append(out.Checked, item)
			case RecoveryExcluded:
				out.Excluded = append(out.Excluded, item)
			default:
				out.Unknown = append(out.Unknown, item)
			}
		}
	}
	return out
}

// persistedScope returns scope overlaid with the latest durable
// choice for its epoch, when one exists and its digest still
// verifies. A missing or unverifiable choice leaves the plain
// current-world classification untouched.
func persistedScope(ctx context.Context, q *storedb.Queries, scope RecoveryScope) (RecoveryScope, error) {
	row, err := q.GetLatestRecoveryChoice(ctx, scope.RestoreEpoch)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return scope, nil
		}
		return RecoveryScope{}, err
	}
	if row.PartitionDigest != recoveryPartitionDigest(row.RestoreEpoch, row.ActorID, row.PartitionJSON) {
		return scope, nil
	}
	var p recoveryPartition
	if err := json.Unmarshal([]byte(row.PartitionJSON), &p); err != nil {
		return scope, nil
	}
	return applyRecoveryPartition(scope, p), nil
}

// GetHouseholdRecovery returns the current dated recovery scope to a
// caller holding system:recover, rechecked against current authority.
// Reading it changes nothing: an ordinary restart reconciles the same
// accepted work with no repeated grant, and a historical restore
// presents this scope for owner choice instead of resuming silently.
// When the owner has already chosen under the current epoch, the
// durable choice is the effective scope presented here.
func (s *Service) GetHouseholdRecovery(ctx context.Context, actor auth.Actor, limit int64) (RecoveryScope, error) {
	var out RecoveryScope
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, _, err := userIDOf(ctx, actor, q, auth.RightSystemRecover, s.now().UTC(), s.current); err != nil {
			return err
		}
		scope, err := recoveryScope(ctx, tx, recoveryLimit(limit))
		if err != nil {
			return err
		}
		out, err = persistedScope(ctx, q, scope)
		return err
	})
	if err != nil {
		return RecoveryScope{}, err
	}
	return out, nil
}

// ChooseHouseholdRecovery validates the owner's dated choice against
// the current epoch and current-world classification, persists it as
// one append-only durable row, and returns the effective scope. The
// latest choice under an epoch wins. The choice is fenced: a stale
// epoch conflicts, the partition must cover the presented scope
// exactly once, an unknown item may not be promoted to checked, and
// a terminal decision may not be revived. Choosing persists no grant
// and resumes no work — checked needs keep exactly their original
// accepted scope, and no new acquisition follows from this call.
func (s *Service) ChooseHouseholdRecovery(ctx context.Context, actor auth.Actor, in RecoveryChoice) (RecoveryScope, error) {
	if in.RestoreEpoch < 1 || len(in.CheckedIDs) > 500 || len(in.ExcludedIDs) > 500 || len(in.UnknownIDs) > 500 {
		return RecoveryScope{}, ErrRecoveryInvalid
	}
	var out RecoveryScope
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		actorID, _, err := userIDOf(ctx, actor, q, auth.RightSystemRecover, now, s.current)
		if err != nil {
			return err
		}
		scope, err := recoveryScope(ctx, tx, 500)
		if err != nil {
			return err
		}
		if in.RestoreEpoch != scope.RestoreEpoch {
			return ErrRecoveryConflict
		}
		chosen := make(map[int64]string, len(in.CheckedIDs)+len(in.ExcludedIDs)+len(in.UnknownIDs))
		for _, id := range in.CheckedIDs {
			if id < 1 || chosen[id] != "" {
				return ErrRecoveryInvalid
			}
			chosen[id] = RecoveryChecked
		}
		for _, id := range in.ExcludedIDs {
			if id < 1 || chosen[id] != "" {
				return ErrRecoveryInvalid
			}
			chosen[id] = RecoveryExcluded
		}
		for _, id := range in.UnknownIDs {
			if id < 1 || chosen[id] != "" {
				return ErrRecoveryInvalid
			}
			chosen[id] = RecoveryUnknown
		}
		present := func(items []RecoveryItem) error {
			for _, item := range items {
				bucket, ok := chosen[item.ID]
				if !ok {
					return ErrRecoveryInvalid
				}
				// Unknown evidence and terminal decisions are facts
				// of the current world, not owner choices.
				if item.Bucket == RecoveryUnknown && bucket != RecoveryUnknown {
					return ErrRecoveryInvalid
				}
				if item.Bucket == RecoveryExcluded && bucket != RecoveryExcluded {
					return ErrRecoveryInvalid
				}
				delete(chosen, item.ID)
				item.Bucket = bucket
				switch bucket {
				case RecoveryChecked:
					out.Checked = append(out.Checked, item)
				case RecoveryExcluded:
					out.Excluded = append(out.Excluded, item)
				default:
					out.Unknown = append(out.Unknown, item)
				}
			}
			return nil
		}
		out = RecoveryScope{
			RestoreEpoch: scope.RestoreEpoch, Mode: scope.Mode,
			Checked: []RecoveryItem{}, Excluded: []RecoveryItem{}, Unknown: []RecoveryItem{},
		}
		for _, items := range [][]RecoveryItem{scope.Checked, scope.Excluded, scope.Unknown} {
			if err := present(items); err != nil {
				return err
			}
		}
		if len(chosen) != 0 {
			return ErrRecoveryInvalid
		}
		partitionJSON, err := json.Marshal(recoveryPartitionOf(out))
		if err != nil {
			return err
		}
		var choiceID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM recovery_choice`).Scan(&choiceID); err != nil {
			return err
		}
		_, err = q.InsertRecoveryChoice(ctx, storedb.InsertRecoveryChoiceParams{
			ID: choiceID, Revision: 1, RestoreEpoch: out.RestoreEpoch, ActorID: actorID,
			PartitionJSON:   string(partitionJSON),
			PartitionDigest: recoveryPartitionDigest(out.RestoreEpoch, actorID, string(partitionJSON)),
			CreatedAt:       now.Unix(),
		})
		return err
	})
	if err != nil {
		return RecoveryScope{}, err
	}
	return out, nil
}
