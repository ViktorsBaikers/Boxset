package requests

import (
	"context"
	"database/sql"
	"errors"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
	"strings"
	"unicode"
)

// Manual decision words an Admin may record against one request.
const (
	DecisionApproved = "approved"
	DecisionDenied   = "denied"
)

var (
	// ErrDecisionInvalid refuses a malformed decision: an unknown
	// decision word, a denial without its mandatory private
	// reason, a note over 500 bytes or with control characters,
	// or a missing/oversized client request key.
	ErrDecisionInvalid = errors.New("request_decision_invalid")
	// ErrDecisionConflict refuses a decision whose expected
	// revision no longer matches the stored request: the request
	// changed after the reviewer read it.
	ErrDecisionConflict = errors.New("request_decision_conflict")
	// ErrDecisionUnavailable refuses to commit a decision because
	// the reduced 00043 schema cannot record one honestly: its
	// status check admits no terminal approved/denied state, its
	// reason_code holds at most 64 bytes, its operation codes admit
	// no decision replay record, and it has no decider or
	// private-note column. Encoding a decision into those columns
	// would fake the committed state, so the request is left
	// exactly as accepted until a forward migration adds the
	// durable decision record.
	ErrDecisionUnavailable = errors.New("request_decision_unavailable")
)

// DecideInput is one Admin manual decision: the exact request and
// the revision the reviewer read, the decision word, the private
// reason shown to the requester (mandatory for a denial, at most
// 500 bytes of plain text), and the client key that makes a
// repeated or lost-response call converge on one outcome.
type DecideInput struct {
	ID               int64
	ExpectedRevision int64
	Decision         string
	Note             string
	ClientRequestID  string
}

func (in DecideInput) validate() error {
	switch in.Decision {
	case DecisionApproved:
	case DecisionDenied:
		if strings.TrimSpace(in.Note) == "" {
			return ErrDecisionInvalid
		}
	default:
		return ErrDecisionInvalid
	}
	if in.ID < 1 || in.ExpectedRevision < 1 || len(in.ClientRequestID) == 0 || len(in.ClientRequestID) > 128 {
		return ErrDecisionInvalid
	}
	if len(in.Note) > 500 {
		return ErrDecisionInvalid
	}
	for _, r := range in.Note {
		if unicode.IsControl(r) {
			return ErrDecisionInvalid
		}
	}
	return nil
}

// DecideRequest rechecks the caller against current authority
// with the approve right inside the writer transaction (so the
// recheck runs after the writer wait, never on a stale actor),
// refuses a stale revision, and then refuses to commit: see
// ErrDecisionUnavailable. It writes nothing on every refusal, so
// a repeated call converges on the same outcome with no second
// decision, charge, event or intent.
func (s *Service) DecideRequest(ctx context.Context, actor auth.Actor, in DecideInput) (Detail, error) {
	if err := in.validate(); err != nil {
		return Detail{}, err
	}
	var out Detail
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, _, err := userIDOf(ctx, actor, q, auth.RightRequestsApprove, s.now().UTC(), s.current); err != nil {
			return err
		}
		r, err := q.GetHouseholdRequest(ctx, in.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		if r.Revision != in.ExpectedRevision {
			return ErrDecisionConflict
		}
		out = detailOf(r, 0, "")
		return ErrDecisionUnavailable
	})
	if err != nil {
		return Detail{}, err
	}
	return out, nil
}
