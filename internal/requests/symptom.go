package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Symptom words. A report is unresolved until an explicit resolve;
// identification names the copy and changes nothing else.
const (
	SymptomUnresolved = "unresolved"
	SymptomResolved   = "resolved"

	SymptomReported   = "reported"
	SymptomIdentified = "identified"
	SymptomResolvedOp = "resolved"
	SymptomReopened   = "reopened"
)

var (
	ErrSymptomNotFound = errors.New("request_symptom_not_found")
	ErrSymptomConflict = errors.New("request_symptom_conflict")
	ErrSymptomInvalid  = errors.New("request_symptom_invalid")
)

// Symptom is one private wrong-copy report as its reporter (or an
// admin) reads it. IdentifiedFileID is zero while the affected copy
// is unknown; nothing here names a replacement or a loss.
type Symptom struct {
	ID               int64
	Revision         int64
	TitleID          int64
	SlotID           int64
	RequestID        int64
	ReporterID       int64
	Status           string
	IdentifiedFileID int64
	Note             string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// UnknownVersion reports whether no copy has been identified yet.
func (s Symptom) UnknownVersion() bool { return s.IdentifiedFileID == 0 }

// SymptomHistoryEntry is one immutable transition of a symptom.
type SymptomHistoryEntry struct {
	ID               int64
	SymptomID        int64
	Revision         int64
	ActorID          int64
	Action           string
	FromStatus       string
	ToStatus         string
	IdentifiedFileID int64
	Note             string
	CreatedAt        time.Time
}

// ReportSymptomInput files one report. TitleID names the canonical
// title; RequestID, when set, links the symptom to the caller's own
// request for that title (title and slot then come from the request).
type ReportSymptomInput struct {
	ClientRequestID string
	TitleID         int64
	RequestID       int64
	Note            string
}

// SymptomTransitionInput is one explicit identify/resolve/reopen:
// the revision the caller read and the client key that makes a
// lost-response retry converge on the recorded transition.
type SymptomTransitionInput struct {
	ID               int64
	ExpectedRevision int64
	FileID           int64 // identify only
	ClientRequestID  string
}

func symptomNoteValid(note string) bool {
	if len(note) == 0 || len(note) > 500 {
		return false
	}
	for _, r := range note {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func symptomDigest(parts ...any) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%v\x00", p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

const symptomCols = `id, revision, title_id, slot_id, request_id, reporter_id, status, identified_file_id, note, created_at, updated_at`

func scanSymptom(row interface{ Scan(...any) error }) (Symptom, error) {
	var s Symptom
	var slot, req, file sql.NullInt64
	var created, updated int64
	err := row.Scan(&s.ID, &s.Revision, &s.TitleID, &slot, &req, &s.ReporterID,
		&s.Status, &file, &s.Note, &created, &updated)
	if slot.Valid {
		s.SlotID = slot.Int64
	}
	if req.Valid {
		s.RequestID = req.Int64
	}
	if file.Valid {
		s.IdentifiedFileID = file.Int64
	}
	s.CreatedAt = time.Unix(created, 0).UTC()
	s.UpdatedAt = time.Unix(updated, 0).UTC()
	return s, err
}

func loadSymptom(ctx context.Context, tx *sql.Tx, id int64) (Symptom, error) {
	return scanSymptom(tx.QueryRowContext(ctx,
		`SELECT `+symptomCols+` FROM request_symptom WHERE id = ?`, id))
}

func insertSymptomHistory(ctx context.Context, tx *sql.Tx, symptomID, revision, actorID int64,
	action, fromStatus, toStatus string, fileID sql.NullInt64, clientKey, digest string, now time.Time) error {
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM request_symptom_history`).Scan(&id); err != nil {
		return err
	}
	var from sql.NullString
	if fromStatus != "" {
		from = sql.NullString{String: fromStatus, Valid: true}
	}
	var ck, dg sql.NullString
	if clientKey != "" {
		ck = sql.NullString{String: clientKey, Valid: true}
		dg = sql.NullString{String: digest, Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO request_symptom_history
			(id, revision, symptom_id, actor_id, action, from_status, to_status, identified_file_id, note, client_request_id, request_digest, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)`,
		id, revision, symptomID, actorID, action, from, toStatus, fileID, ck, dg, now.Unix())
	return err
}

func symptomRole(ctx context.Context, tx *sql.Tx, userID int64) (string, error) {
	var role string
	err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role)
	return role, err
}

func isAdmin(ctx context.Context, tx *sql.Tx, userID int64) (bool, error) {
	role, err := symptomRole(ctx, tx, userID)
	return role == "admin", err
}

// visibleSymptom loads a symptom only for its reporter or an admin;
// anyone else gets ErrSymptomNotFound, exactly as a foreign request.
func visibleSymptom(ctx context.Context, tx *sql.Tx, id, userID int64) (Symptom, error) {
	s, err := loadSymptom(ctx, tx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Symptom{}, ErrSymptomNotFound
		}
		return Symptom{}, err
	}
	if s.ReporterID == userID {
		return s, nil
	}
	admin, err := isAdmin(ctx, tx, userID)
	if err != nil {
		return Symptom{}, err
	}
	if !admin {
		return Symptom{}, ErrSymptomNotFound
	}
	return s, nil
}

// ReportSymptom files one private unresolved symptom. It grants no
// copy identification, replacement or loss authority, and starts no
// grab, removal or disposal. With a linked request, the caller must
// be a linked member (or an admin): a foreign request id answers
// ErrSymptomNotFound. A repeated client key with the same payload
// returns the original report; a changed payload conflicts.
func (s *Service) ReportSymptom(ctx context.Context, actor auth.Actor, in ReportSymptomInput) (Symptom, error) {
	if !symptomNoteValid(in.Note) || len(in.ClientRequestID) == 0 || len(in.ClientRequestID) > 128 || in.TitleID < 1 {
		return Symptom{}, ErrSymptomInvalid
	}
	digest := symptomDigest("report", in.TitleID, in.RequestID, in.Note)
	var out Symptom
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsWriteOwn, now, s.current)
		if err != nil {
			return err
		}
		var priorDigest string
		derr := tx.QueryRowContext(ctx,
			`SELECT request_digest FROM request_symptom WHERE reporter_id = ? AND client_request_id = ?`,
			userID, in.ClientRequestID).Scan(&priorDigest)
		if derr == nil {
			if priorDigest != digest {
				return ErrSymptomConflict
			}
			var priorID int64
			if qerr := tx.QueryRowContext(ctx,
				`SELECT id FROM request_symptom WHERE reporter_id = ? AND client_request_id = ?`,
				userID, in.ClientRequestID).Scan(&priorID); qerr != nil {
				return qerr
			}
			out, err = loadSymptom(ctx, tx, priorID)
			return err
		}
		if !errors.Is(derr, sql.ErrNoRows) {
			return derr
		}
		var titleID, slotID int64
		var slot sql.NullInt64
		if in.RequestID > 0 {
			req, err := q.GetHouseholdRequest(ctx, in.RequestID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return ErrSymptomNotFound
				}
				return err
			}
			if req.TitleID != in.TitleID {
				return ErrSymptomInvalid
			}
			titleID, slotID = req.TitleID, req.SlotID
			slot = sql.NullInt64{Int64: slotID, Valid: true}
			if req.CreatedBy != userID {
				var n int
				if err := tx.QueryRowContext(ctx,
					`SELECT count(*) FROM request_need_link WHERE request_id = ? AND user_id = ?`,
					in.RequestID, userID).Scan(&n); err != nil {
					return err
				}
				if n == 0 {
					admin, err := isAdmin(ctx, tx, userID)
					if err != nil {
						return err
					}
					if !admin {
						return ErrSymptomNotFound
					}
				}
			}
		} else {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM title WHERE id = ?`, in.TitleID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return ErrSymptomNotFound
			}
			titleID = in.TitleID
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM request_symptom`).Scan(&id); err != nil {
			return err
		}
		var reqID sql.NullInt64
		if in.RequestID > 0 {
			reqID = sql.NullInt64{Int64: in.RequestID, Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO request_symptom
				(id, revision, title_id, slot_id, request_id, reporter_id, status, identified_file_id, note, client_request_id, request_digest, created_at, updated_at)
			VALUES (?, 1, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?)`,
			id, titleID, slot, reqID, userID, SymptomUnresolved, in.Note, in.ClientRequestID, digest, now.Unix(), now.Unix()); err != nil {
			return err
		}
		if err := insertSymptomHistory(ctx, tx, id, 1, userID, SymptomReported, "", SymptomUnresolved,
			sql.NullInt64{}, in.ClientRequestID, digest, now); err != nil {
			return err
		}
		out, err = loadSymptom(ctx, tx, id)
		return err
	})
	if err != nil {
		return Symptom{}, err
	}
	return out, nil
}

// GetSymptom returns one symptom only to its reporter or an admin.
func (s *Service) GetSymptom(ctx context.Context, actor auth.Actor, id int64) (Symptom, error) {
	var out Symptom
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		out, err = visibleSymptom(ctx, tx, id, userID)
		return err
	})
	if err != nil {
		return Symptom{}, err
	}
	return out, nil
}

// ListSymptoms returns the caller's own symptoms, newest first; an
// admin lists every symptom so identified evidence can be filed.
func (s *Service) ListSymptoms(ctx context.Context, actor auth.Actor, limit int64) ([]Symptom, error) {
	if limit < 1 || limit > 500 {
		limit = 50
	}
	var out []Symptom
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		admin, err := isAdmin(ctx, tx, userID)
		if err != nil {
			return err
		}
		var query string
		var args []any
		if admin {
			query = `SELECT ` + symptomCols + ` FROM request_symptom ORDER BY id DESC LIMIT ?`
			args = []any{limit}
		} else {
			query = `SELECT ` + symptomCols + ` FROM request_symptom WHERE reporter_id = ? ORDER BY id DESC LIMIT ?`
			args = []any{userID, limit}
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			sym, err := scanSymptom(rows)
			if err != nil {
				return err
			}
			out = append(out, sym)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SymptomHistory returns the immutable transition history, only to
// the reporter or an admin.
func (s *Service) SymptomHistory(ctx context.Context, actor auth.Actor, id int64) ([]SymptomHistoryEntry, error) {
	var out []SymptomHistoryEntry
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		if _, err := visibleSymptom(ctx, tx, id, userID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT id, symptom_id, revision, actor_id, action,
				COALESCE(from_status,''), to_status, identified_file_id, note, created_at
			FROM request_symptom_history WHERE symptom_id = ? ORDER BY id`, id)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var e SymptomHistoryEntry
			var file sql.NullInt64
			var created int64
			if err := rows.Scan(&e.ID, &e.SymptomID, &e.Revision, &e.ActorID, &e.Action,
				&e.FromStatus, &e.ToStatus, &file, &e.Note, &created); err != nil {
				return err
			}
			if file.Valid {
				e.IdentifiedFileID = file.Int64
			}
			e.CreatedAt = time.Unix(created, 0).UTC()
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (in SymptomTransitionInput) valid() bool {
	return in.ID >= 1 && in.ExpectedRevision >= 1 &&
		len(in.ClientRequestID) >= 1 && len(in.ClientRequestID) <= 128
}

// transition is the shared CAS core. Replay by client key returns
// the current symptom row without a second transition.
func (s *Service) transition(ctx context.Context, actor auth.Actor, in SymptomTransitionInput,
	action, right string, adminOnly bool) (Symptom, error) {
	if !in.valid() {
		return Symptom{}, ErrSymptomInvalid
	}
	digest := symptomDigest(action, in.ID, in.ExpectedRevision, in.FileID)
	var out Symptom
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		userID, _, err := userIDOf(ctx, actor, q, right, now, s.current)
		if err != nil {
			return err
		}
		var priorSymptom int64
		var priorDigest string
		perr := tx.QueryRowContext(ctx, `
			SELECT symptom_id, request_digest FROM request_symptom_history
			WHERE actor_id = ? AND client_request_id = ? AND action = ?`,
			userID, in.ClientRequestID, action).Scan(&priorSymptom, &priorDigest)
		if perr == nil {
			if priorSymptom != in.ID || priorDigest != digest {
				return ErrSymptomConflict
			}
			out, err = visibleSymptom(ctx, tx, in.ID, userID)
			return err
		}
		if !errors.Is(perr, sql.ErrNoRows) {
			return perr
		}
		cur, err := visibleSymptom(ctx, tx, in.ID, userID)
		if err != nil {
			return err
		}
		if adminOnly {
			admin, err := isAdmin(ctx, tx, userID)
			if err != nil {
				return err
			}
			if !admin {
				return auth.ErrForbidden
			}
		}
		if cur.Revision != in.ExpectedRevision {
			return ErrSymptomConflict
		}
		var fileVal sql.NullInt64
		switch action {
		case SymptomIdentified:
			if in.FileID < 1 || cur.Status != SymptomUnresolved {
				return ErrSymptomConflict
			}
			var fileSlot int64
			if err := tx.QueryRowContext(ctx, `
				SELECT f.slot_id FROM file f WHERE f.id = ?`, in.FileID).Scan(&fileSlot); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return ErrSymptomInvalid
				}
				return err
			}
			if cur.SlotID != 0 && fileSlot != cur.SlotID {
				return ErrSymptomInvalid
			}
			if cur.SlotID == 0 {
				var fileTitle int64
				if err := tx.QueryRowContext(ctx, `
					SELECT s.title_id FROM file f JOIN slot s ON s.id = f.slot_id WHERE f.id = ?`,
					in.FileID).Scan(&fileTitle); err != nil {
					return err
				}
				if fileTitle != cur.TitleID {
					return ErrSymptomInvalid
				}
			}
			fileVal = sql.NullInt64{Int64: in.FileID, Valid: true}
			res, err := tx.ExecContext(ctx, `
				UPDATE request_symptom SET identified_file_id = ?, revision = revision + 1, updated_at = ?
				WHERE id = ? AND revision = ? AND status = ?`,
				in.FileID, now.Unix(), in.ID, in.ExpectedRevision, SymptomUnresolved)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrSymptomConflict
			}
		case SymptomResolvedOp:
			if cur.Status != SymptomUnresolved {
				return ErrSymptomConflict
			}
			res, err := tx.ExecContext(ctx, `
				UPDATE request_symptom SET status = ?, revision = revision + 1, updated_at = ?
				WHERE id = ? AND revision = ? AND status = ?`,
				SymptomResolved, now.Unix(), in.ID, in.ExpectedRevision, SymptomUnresolved)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrSymptomConflict
			}
		case SymptomReopened:
			if cur.Status != SymptomResolved {
				return ErrSymptomConflict
			}
			res, err := tx.ExecContext(ctx, `
				UPDATE request_symptom SET status = ?, revision = revision + 1, updated_at = ?
				WHERE id = ? AND revision = ? AND status = ?`,
				SymptomUnresolved, now.Unix(), in.ID, in.ExpectedRevision, SymptomResolved)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrSymptomConflict
			}
		}
		updated, err := loadSymptom(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		if err := insertSymptomHistory(ctx, tx, in.ID, updated.Revision, userID, action,
			cur.Status, updated.Status, fileVal, in.ClientRequestID, digest, now); err != nil {
			return err
		}
		out = updated
		return nil
	})
	if err != nil {
		return Symptom{}, err
	}
	return out, nil
}

// IdentifySymptom records, as a separate fact, which actual file the
// symptom concerns. Admin-only (library:manage). Identification is
// not a disposal, replacement or loss grant and never resolves.
func (s *Service) IdentifySymptom(ctx context.Context, actor auth.Actor, in SymptomTransitionInput) (Symptom, error) {
	return s.transition(ctx, actor, in, SymptomIdentified, auth.RightLibraryManage, true)
}

// ResolveSymptom closes a symptom only by this explicit call from
// its reporter or an admin. Publication, cancellation, replacement
// or absence never resolve it.
func (s *Service) ResolveSymptom(ctx context.Context, actor auth.Actor, in SymptomTransitionInput) (Symptom, error) {
	return s.transition(ctx, actor, in, SymptomResolvedOp, auth.RightRequestsWriteOwn, false)
}

// ReopenSymptom returns a resolved symptom to unresolved under its
// reporter or an admin, preserving the whole history and the
// identified-copy fact.
func (s *Service) ReopenSymptom(ctx context.Context, actor auth.Actor, in SymptomTransitionInput) (Symptom, error) {
	return s.transition(ctx, actor, in, SymptomReopened, auth.RightRequestsWriteOwn, false)
}
