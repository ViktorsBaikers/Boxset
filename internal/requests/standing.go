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

var (
	// ErrNotStanding refuses expansion of a scope that names no
	// standing season demand.
	ErrNotStanding = errors.New("request_not_standing")
	// ErrExpansionUnavailable refuses expansion because the accepted
	// scope on the current schema carries no pinned future rule,
	// expansion cursor or spent ledger, so admitting new episode
	// targets here would fabricate membership. The accepted demand
	// is retained unchanged; expansion resumes only when that
	// durable producer exists.
	ErrExpansionUnavailable = errors.New("request_expansion_unavailable")
)

// Standing is the truthful wait projection of one accepted request:
// what was demanded, why it waits, whether the member must act, and
// the persisted freshness of that picture.
type Standing struct {
	Demand       string
	Wait         string
	MemberAction bool
	Revision     int64
	UpdatedAt    time.Time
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

// ExpandStanding rechecks the caller against current authority and
// the caller's own accepted scope, then refuses honestly: the
// current schema stores no pinned future rule, cursor or spent
// ledger, so no new target can be admitted without inventing
// membership or refilling an unrecorded budget. It writes nothing:
// the accepted selector, need and link persist exactly as accepted,
// and unrelated scopes are unaffected. A foreign or unauthorized
// caller learns only that no such request stands for them.
func (s *Service) ExpandStanding(ctx context.Context, actor auth.Actor, id int64) (Detail, error) {
	var out Detail
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsWriteOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		// An admin with no link of their own has no standing demand
		// to expand; loadOwnDetail keeps that denial opaque.
		d, err := loadOwnDetail(ctx, q, id, userID)
		if err != nil {
			return err
		}
		out = d
		if d.Standing.Demand != DemandSelectedSeason {
			return ErrNotStanding
		}
		return ErrExpansionUnavailable
	})
	if err != nil {
		return Detail{}, err
	}
	return out, nil
}
