package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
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
	// revision no longer matches the stored request, a client key
	// replayed with a different payload, or a second decision on
	// an already-decided request.
	ErrDecisionConflict = errors.New("request_decision_conflict")
	// ErrDecisionUnavailable refuses an approval with no logical
	// delivery intent on record: the handoff created at acceptance
	// is the one approval path, and it must exist before commit.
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

func decisionDigest(in DecideInput) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d\x00%d\x00%s\x00%s", in.ID, in.ExpectedRevision, in.Decision, in.Note)
	return hex.EncodeToString(h.Sum(nil))
}

// DecideRequest rechecks the caller against current authority with
// the approve right inside the writer transaction (so the recheck
// runs after the writer wait, never on a stale actor), refuses a
// stale revision, and commits one immutable decision row plus the
// terminal status CAS in the same transaction. An approval first
// evaluates and charges the limit and requires the logical delivery
// intent created at acceptance; a denial acquires and charges
// nothing. A repeated call with the same client key and payload
// returns the recorded decision with no second charge or row.
func (s *Service) DecideRequest(ctx context.Context, actor auth.Actor, in DecideInput) (Detail, error) {
	if err := in.validate(); err != nil {
		return Detail{}, err
	}
	digest := decisionDigest(in)
	var out Detail
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		deciderID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsApprove, now, s.current)
		if err != nil {
			return err
		}
		prior, err := q.GetRequestDecisionByClient(ctx, storedb.GetRequestDecisionByClientParams{
			DeciderID: deciderID, ClientRequestID: in.ClientRequestID,
		})
		if err == nil {
			if prior.RequestDigest != digest || prior.RequestID != in.ID {
				return ErrDecisionConflict
			}
			r, err := q.GetHouseholdRequest(ctx, in.ID)
			if err != nil {
				return err
			}
			out = withDecision(ctx, q, detailOf(r, 0, ""))
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		r, err := q.GetHouseholdRequest(ctx, in.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		if _, err := q.GetRequestDecision(ctx, in.ID); err == nil {
			return ErrDecisionConflict
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if r.Revision != in.ExpectedRevision {
			return ErrDecisionConflict
		}
		if in.Decision == DecisionApproved {
			if err := EvaluateLimit(ctx, tx, in.ID); err != nil {
				return err
			}
			var intents int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM delivery_intent WHERE request_id = ?`, in.ID).Scan(&intents); err != nil {
				return err
			}
			if intents == 0 {
				return ErrDecisionUnavailable
			}
			if err := ChargeLimit(ctx, tx, in.ID); err != nil {
				return err
			}
		}
		updated, err := q.DecideHouseholdRequest(ctx, storedb.DecideHouseholdRequestParams{
			Status: in.Decision, ReasonCode: in.Decision, UpdatedAt: now.Unix(),
			ID: in.ID, ExpectedRevision: in.ExpectedRevision,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDecisionConflict
		}
		if err != nil {
			return err
		}
		var decisionID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM request_decision`).Scan(&decisionID); err != nil {
			return err
		}
		if _, err := q.InsertRequestDecision(ctx, storedb.InsertRequestDecisionParams{
			ID: decisionID, Revision: 1, RequestID: in.ID, DeciderID: deciderID,
			Decision: in.Decision, Note: in.Note, ClientRequestID: in.ClientRequestID,
			RequestDigest: digest, CreatedAt: now.Unix(),
		}); err != nil {
			return err
		}
		out = detailOf(updated, 0, "")
		out.Decision = in.Decision
		out.DecisionNote = in.Note
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return out, nil
}
