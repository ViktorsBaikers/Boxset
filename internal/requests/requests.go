// Package requests is the first real private request flow: a named
// member without library:manage selects a public source-qualified
// title, the canonical title/slot is enrolled under request-only
// authority in the same transaction, and the member's own canonical
// version need links to one household request whose status and
// reason only its linked members (and admins) can read. Create mints
// the request and its one logical delivery intent; Join attaches the
// joiner's own separate need to the same open request without a
// second intent. Every acceptance is replayable by client RequestId
// before any new id is allocated.
package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/delivery"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Status and reason words of the first request flow.
const (
	StatusRequested        = "requested"
	StatusAwaitingApproval = "awaiting_approval"
	ReasonAwaitingAdmin    = "awaiting_admin_review"
	LinkedCreated          = "created"
	LinkedJoined           = "joined"
	StatusApproved         = "approved"
	StatusDenied           = "denied"
	StatusCancelled        = "cancelled"
	ReasonCancelled        = "cancelled_by_requester"
)

var (
	ErrRequestNotFound = errors.New("request_not_found")
	ErrNoCandidate     = errors.New("request_no_candidate")
	ErrRequestConflict = errors.New("request_conflict")
	ErrAlreadyExists   = errors.New("request_already_exists")
)

// Service is the request domain over one store.
type Service struct {
	db      *store.DB
	current auth.CurrentAuthority
	now     func() time.Time
}

// New returns a Service rechecking actors against current.
func New(db *store.DB, current auth.CurrentAuthority) *Service {
	return &Service{db: db, current: current, now: time.Now}
}

// CreateInput is one member's public selection plus its client key.
// Scope, when any field is set, is the exact demand and supersedes
// the legacy ScopeText; with no scope fields ScopeText is required.
type CreateInput struct {
	RequestID string
	Selection library.RequestSelection
	ScopeText string
	Scope     Scope
}

// Detail is one request as its linked member reads it.
type Detail struct {
	ID           int64
	Revision     int64
	TitleID      int64
	SlotID       int64
	Status       string
	Reason       string
	ScopeText    string
	Scope        Scope
	NeedID       int64
	Linked       string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Standing     Standing
	Decision     string
	DecisionNote string
}

func acceptDigest(userID int64, op string, in CreateInput, effective string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s", userID, op, in.RequestID,
		in.Selection.MetadataID, in.Selection.Kind, in.Selection.Name, in.Selection.SlotKey, effective)
	return hex.EncodeToString(h.Sum(nil))
}

func detailOf(r storedb.HouseholdRequest, needID int64, linked string) Detail {
	sc, _ := parseScope(r.ScopeText)
	d := Detail{
		ID: r.ID, Revision: r.Revision, TitleID: r.TitleID, SlotID: r.SlotID,
		Status: r.Status, Reason: r.Reason, ScopeText: r.ScopeText, Scope: sc,
		NeedID: needID, Linked: linked, CreatedAt: time.Unix(r.CreatedAt, 0).UTC(),
		UpdatedAt: time.Unix(r.UpdatedAt, 0).UTC(),
	}
	d.Standing = standingOf(d)
	if r.Status == StatusApproved || r.Status == StatusDenied {
		d.Decision = r.Status
	}
	return d
}

// withDecision overlays the immutable decision row, when one
// exists, onto a detail derived from the request row alone.
func withDecision(ctx context.Context, q *storedb.Queries, d Detail) Detail {
	dec, err := q.GetRequestDecision(ctx, d.ID)
	if err != nil {
		return d
	}
	d.Decision = dec.Decision
	d.DecisionNote = dec.Note
	d.Standing = standingOf(d)
	return d
}

func userIDOf(ctx context.Context, actor auth.Actor, q *storedb.Queries, right string, now time.Time, current auth.CurrentAuthority) (int64, string, error) {
	p, err := actor.Recheck(ctx, q, right, now, current)
	if err != nil {
		return 0, "", err
	}
	subj, err := auth.PersistentSubjectFor(p)
	if err != nil {
		return 0, "", err
	}
	if subj.Kind != auth.SubjectUser {
		return 0, "", auth.ErrForbidden
	}
	return subj.UserID, p.Key(), nil
}

func loadOwnDetail(ctx context.Context, q *storedb.Queries, requestID, userID int64) (Detail, error) {
	r, err := q.GetHouseholdRequest(ctx, requestID)
	if err != nil {
		return Detail{}, err
	}
	link, err := q.GetRequestLinkForUser(ctx, storedb.GetRequestLinkForUserParams{RequestID: requestID, UserID: userID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if r.Status == StatusCancelled && r.CreatedBy == userID {
				return withDecision(ctx, q, detailOf(r, 0, "")), nil
			}
			return Detail{}, ErrRequestNotFound
		}
		return Detail{}, err
	}
	return withDecision(ctx, q, detailOf(r, link.NeedID, link.Linked)), nil
}

func (s *Service) accept(ctx context.Context, actor auth.Actor, in CreateInput, op string) (Detail, error) {
	if len(in.RequestID) == 0 || len(in.RequestID) > 128 {
		return Detail{}, errors.New("request_invalid")
	}
	scope, err := in.Scope.normalize(in.Selection.Kind)
	if err != nil {
		return Detail{}, err
	}
	effective, err := canonicalText(in.Selection.Kind, scope, in.ScopeText)
	if err != nil {
		return Detail{}, err
	}
	digest := ""
	var result Detail
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsWriteOwn, now, s.current)
		if err != nil {
			return err
		}
		digest = acceptDigest(userID, op, in, effective)
		inst, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		prior, err := q.FindHouseholdOperation(ctx, storedb.FindHouseholdOperationParams{
			InstallationRef: inst.InstallID, SubjectUserID: userID, OperationCode: op, RequestID: in.RequestID,
		})
		if err == nil {
			if prior.PayloadDigest != digest || !prior.ResultID.Valid {
				return ErrRequestConflict
			}
			result, err = loadOwnDetail(ctx, q, prior.ResultID.Int64, userID)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		ident, err := library.ResolveRequestIdentityTx(ctx, tx, in.Selection)
		if err != nil {
			return err
		}
		var req storedb.HouseholdRequest
		linked := LinkedCreated
		if op == "request_join" {
			linked = LinkedJoined
			open, err := q.FindOpenRequestForSlot(ctx, int64(ident.SlotID))
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoCandidate
			}
			if err != nil {
				return err
			}
			req = open
			if open.ScopeText != effective {
				return ErrScopeConflict
			}
		} else {
			if _, err := q.FindOpenRequestForSlot(ctx, int64(ident.SlotID)); err == nil {
				return ErrAlreadyExists
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			var rid int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM household_request`).Scan(&rid); err != nil {
				return err
			}
			req, err = q.InsertHouseholdRequest(ctx, storedb.InsertHouseholdRequestParams{
				ID: rid, Revision: 1, TitleID: int64(ident.TitleID), SlotID: int64(ident.SlotID),
				Status: StatusRequested, Reason: ReasonAwaitingAdmin, ScopeText: effective,
				CreatedBy: userID, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
			})
			if err != nil {
				return err
			}
		}
		// The member's own canonical need: a fresh row per member, so a
		// joiner retains a separate need/source/link of their own.
		var needID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM version_need`).Scan(&needID); err != nil {
			return err
		}
		sourceRef := fmt.Sprintf("request:%d:user:%d", req.ID, userID)
		editionState, editionValue := "any", sql.NullString{}
		if scope.Edition != "" {
			editionState, editionValue = "exact", sql.NullString{String: scope.Edition, Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_need (id, revision, slot_id, title_id, target_set_id, target_set_revision, state, quality_policy_id, quality_revision, edition_state, edition_value, source_kind, source_reference, source_revision) VALUES (?,1,?,?,?,?,'active',1,1,?,?, 'accepted_request',?,1)`,
			needID, int64(ident.SlotID), int64(ident.TitleID), needID, needID, editionState, editionValue, sourceRef); err != nil {
			return err
		}
		if _, err := q.InsertRequestNeedLink(ctx, storedb.InsertRequestNeedLinkParams{
			RequestID: req.ID, NeedID: needID, UserID: userID, Linked: linked, CreatedAt: now.Unix(),
		}); err != nil {
			return err
		}
		if op == "request_create" && scope.Season != nil && scope.Episode == nil {
			if _, err := q.InsertRequestExpansionCursor(ctx, storedb.InsertRequestExpansionCursorParams{
				RequestID: req.ID, Revision: 1, PinnedSeason: int64(*scope.Season),
				CursorEpisodeID: 0, SpentCalls: 0, UpdatedAt: now.Unix(),
			}); err != nil {
				return err
			}
		}
		var opID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM household_operation`).Scan(&opID); err != nil {
			return err
		}
		if _, err := q.InsertHouseholdOperation(ctx, storedb.InsertHouseholdOperationParams{
			ID: opID, Revision: 1, InstallationRef: inst.InstallID, SubjectKind: "user",
			SubjectUserID: sql.NullInt64{Int64: userID, Valid: true},
			OperationCode: op, ResourceNamespace: "household_request", ResourceID: req.ID,
			RequestID: in.RequestID, PayloadDigest: digest, State: "completed",
			ResultNamespace: sql.NullString{String: "household_request", Valid: true},
			ResultID:        sql.NullInt64{Int64: req.ID, Valid: true},
			ResultRevision:  sql.NullInt64{Int64: req.Revision, Valid: true},
			ResultDigest:    sql.NullString{String: digest, Valid: true},
			CreatedAt:       now.Unix(),
		}); err != nil {
			return err
		}
		if op == "request_create" {
			if _, err := delivery.AcceptLogical(ctx, tx, req.ID, opID, now); err != nil {
				return err
			}
		}
		result = detailOf(req, needID, linked)
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return result, nil
}

// Create mints a new request (and its one logical intent) for the
// selection, or replays the original acceptance.
func (s *Service) Create(ctx context.Context, actor auth.Actor, in CreateInput) (Detail, error) {
	return s.accept(ctx, actor, in, "request_create")
}

// Join attaches the caller's own need to the open request the
// selection resolves to; without a candidate it fails closed.
func (s *Service) Join(ctx context.Context, actor auth.Actor, in CreateInput) (Detail, error) {
	return s.accept(ctx, actor, in, "request_join")
}

// Get returns one request only to a linked member or an admin.
func (s *Service) Get(ctx context.Context, actor auth.Actor, id int64) (Detail, error) {
	var result Detail
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		r, err := q.GetHouseholdRequest(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		link, err := q.GetRequestLinkForUser(ctx, storedb.GetRequestLinkForUserParams{RequestID: id, UserID: userID})
		if err == nil {
			result = withDecision(ctx, q, detailOf(r, link.NeedID, link.Linked))
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if r.Status == StatusCancelled && r.CreatedBy == userID {
			result = withDecision(ctx, q, detailOf(r, 0, ""))
			return nil
		}
		var role string
		if err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role); err != nil {
			return err
		}
		if role != "admin" {
			return ErrRequestNotFound
		}
		result = withDecision(ctx, q, detailOf(r, 0, ""))
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return result, nil
}

// List returns the caller's own requests, newest first.
func (s *Service) List(ctx context.Context, actor auth.Actor, limit int64) ([]Detail, error) {
	if limit < 1 || limit > 500 {
		limit = 50
	}
	var out []Detail
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		rows, err := q.ListHouseholdRequestsForUser(ctx, storedb.ListHouseholdRequestsForUserParams{UserID: userID, Limit: limit})
		if err != nil {
			return err
		}
		for _, r := range rows {
			link, err := q.GetRequestLinkForUser(ctx, storedb.GetRequestLinkForUserParams{RequestID: r.ID, UserID: userID})
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if r.Status == StatusCancelled && r.CreatedBy == userID {
					out = append(out, withDecision(ctx, q, detailOf(r, 0, "")))
				}
				continue
			}
			out = append(out, withDecision(ctx, q, detailOf(r, link.NeedID, link.Linked)))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
