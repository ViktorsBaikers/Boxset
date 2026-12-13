package requests

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Demand kinds a stored exact scope can honestly name. The selected
// season kind is standing demand: it names the season, and episodes
// join it only when the canonical selector admits them later; on the
// current schema no episode or part is claimed before that admission.
const (
	DemandExactEpisode   = "exact_episode"
	DemandSelectedSeason = "selected_season"
	DemandTitle          = "title"
)

// Wait kinds derived from the stored reason only. An unrecognized
// reason is unknown: never rendered as cleared, available or needing
// no action beyond what the stored words prove.
const (
	WaitAwaitingApproval = "awaiting_approval"
	WaitUnknown          = "unknown"
)

// MaxExpansionBatch bounds one expansion batch: at most this many
// new episode targets are admitted in one atomic transaction.
const MaxExpansionBatch = 500

var (
	// ErrNotStanding refuses expansion of a scope that names no
	// standing season demand.
	ErrNotStanding = errors.New("request_not_standing")
	// ErrExpansionUnavailable is retained for callers that mapped the
	// pre-00046 honest refusal; expansion now admits through the
	// durable cursor ledger instead.
	ErrExpansionUnavailable = errors.New("request_expansion_unavailable")
	// ErrExpansionConflict refuses an expansion whose pinned season
	// or cursor revision no longer matches the stored ledger.
	ErrExpansionConflict = errors.New("request_expansion_conflict")
)

// Standing is the truthful wait projection of one accepted request:
// what was demanded, why it waits, whether the member must act, and
// the persisted freshness of that picture. Expansion fields are
// populated on the detail ExpandStanding returns.
type Standing struct {
	Demand           string
	Wait             string
	MemberAction     bool
	Revision         int64
	UpdatedAt        time.Time
	ExpansionCursor  int64
	ExpansionSpent   int64
	ExpansionTargets int64
}

// standingOf derives the projection from stored fields alone, so a
// reopened read names the same demand and wait as the acceptance did.
func standingOf(d Detail) Standing {
	demand := DemandTitle
	switch {
	case d.Scope.Episode != nil:
		demand = DemandExactEpisode
	case d.Scope.Season != nil:
		demand = DemandSelectedSeason
	}
	wait := WaitUnknown
	if d.Reason == ReasonAwaitingAdmin || d.Status == StatusAwaitingApproval {
		wait = WaitAwaitingApproval
	}
	return Standing{
		Demand: demand, Wait: wait, MemberAction: false,
		Revision: d.Revision, UpdatedAt: d.UpdatedAt,
	}
}

// ExpandStanding admits new episode targets for the caller's own
// accepted selected-season demand in one bounded batch. The pinned
// future rule is the season stored in the immutable accepted scope;
// the cursor is a monotonic keyset over episode ids and the spent
// ledger counts committed batches, never refilling. Replay after a
// lost response admits nothing new and spends nothing. Foreign or
// unauthorized callers learn only that no such request stands for
// them, and unrelated scopes are unaffected.
func (s *Service) ExpandStanding(ctx context.Context, actor auth.Actor, id int64) (Detail, error) {
	var out Detail
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsWriteOwn, now, s.current)
		if err != nil {
			return err
		}
		d, err := loadOwnDetail(ctx, q, id, userID)
		if err != nil {
			return err
		}
		if d.Standing.Demand != DemandSelectedSeason {
			return ErrNotStanding
		}
		season := int64(*d.Scope.Season)
		cursor, err := q.GetRequestExpansionCursor(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			cursor, err = q.InsertRequestExpansionCursor(ctx, storedb.InsertRequestExpansionCursorParams{
				RequestID: id, Revision: 1, PinnedSeason: season,
				CursorEpisodeID: 0, SpentCalls: 0, UpdatedAt: now.Unix(),
			})
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if cursor.PinnedSeason != season {
			return ErrExpansionConflict
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT id FROM episode WHERE title_id = ? AND season = ? AND id > ? ORDER BY id LIMIT ?`,
			d.TitleID, season, cursor.CursorEpisodeID, MaxExpansionBatch)
		if err != nil {
			return err
		}
		var candidates []int64
		for rows.Next() {
			var episodeID int64
			if err := rows.Scan(&episodeID); err != nil {
				_ = rows.Close()
				return err
			}
			candidates = append(candidates, episodeID)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// One atomic batch: target membership, cursor advance and the
		// spent increment commit or roll back together in this tx.
		for _, episodeID := range candidates {
			if err := q.InsertRequestExpansionTarget(ctx, storedb.InsertRequestExpansionTargetParams{
				RequestID: id, EpisodeID: episodeID, CreatedAt: now.Unix(),
			}); err != nil {
				return err
			}
		}
		if len(candidates) > 0 {
			advanced, err := q.AdvanceRequestExpansionCursor(ctx, storedb.AdvanceRequestExpansionCursorParams{
				CursorEpisodeID: candidates[len(candidates)-1], UpdatedAt: now.Unix(),
				RequestID: id, ExpectedRevision: cursor.Revision,
			})
			if errors.Is(err, sql.ErrNoRows) {
				return ErrExpansionConflict
			}
			if err != nil {
				return err
			}
			cursor = advanced
		}
		targets, err := q.CountRequestExpansionTargets(ctx, id)
		if err != nil {
			return err
		}
		d.Standing.ExpansionCursor = cursor.CursorEpisodeID
		d.Standing.ExpansionSpent = cursor.SpentCalls
		d.Standing.ExpansionTargets = targets
		out = d
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return out, nil
}
