package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// WorkClassification is one job row's household provenance, read from the
// durable row itself: a row is household-private when its kind is a
// request.* kind or its params stamp the household request it serves under
// requestId. Household producers must stamp that param before enqueue;
// without it a request.* row still classifies private, and a private row
// whose requestId resolves to no link fails closed for members (see
// ListVisibleJobs). Rows with neither mark are generic system work.
type WorkClassification struct {
	Marked    bool
	RequestID int64
}

// ClassifyWork is the one provenance classifier for job rows and job
// frames. It mirrors the SQL predicate in ListVisibleJobs exactly: kind
// prefix request. or a requestId param marks the row, whatever the value.
func ClassifyWork(kind string, params map[string]string) WorkClassification {
	c := WorkClassification{Marked: strings.HasPrefix(kind, "request.")}
	if raw, ok := params["requestId"]; ok {
		c.Marked = true
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			c.RequestID = id
		}
	}
	return c
}

// ListVisibleJobs is the jobs read model under household provenance: the
// predicate runs in SQL before the state filter, the page bound and the
// cursor, so a foreign private row never shapes a member's count, page or
// cursor. A row is visible to an admin always, to a linked member when its
// requestId names a request the member is linked to, and to any status
// reader when it carries no household mark. An actor with no persistent
// user subject (bypass, unconfirmed) degrades to generic rows only.
// Private rows that are visible — own or admin — have their reason
// parameters stripped: state and the reason word stay, indexer, path and
// request detail never leave. One read carries the identity the page uses,
// so cursor installation and epoch match the rows.
func (s *Service) ListVisibleJobs(ctx context.Context, actor auth.Actor, q jobs.Query) (jobs.Page, error) {
	limit := q.Limit
	if limit < 1 {
		limit = 50
	}
	var page jobs.Page
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		qq := storedb.New(tx)
		userID, isAdmin := int64(0), false
		uid, _, uerr := userIDOf(ctx, actor, qq, auth.RightStatusRead, s.now().UTC(), s.current)
		switch {
		case uerr == nil:
			userID = uid
			var role string
			if err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role); err != nil {
				return err
			}
			isAdmin = role == "admin"
		case errors.Is(uerr, auth.ErrForbidden), errors.Is(uerr, auth.ErrSessionInvalid):
			// No persistent subject: generic rows only, never an error
			// that would hide safe system work.
		default:
			return uerr
		}
		installation, err := qq.GetInstallation(ctx)
		if err != nil {
			return err
		}
		after := q.AfterID
		if after == 0 {
			after = math.MaxInt64
		}
		adminFlag := int64(0)
		if isAdmin {
			adminFlag = 1
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT j.id, j.kind, j.class, j.lane, j.params, j.state,
			       j.reason_code, j.reason_params, j.attempts, j.max_attempts,
			       j.due_at, j.created_at, j.updated_at, j.revision
			FROM job AS j
			WHERE j.id < ?1 AND (?4 = '' OR j.state = ?4)
			  AND (
			    ?3 = 1
			    OR (j.kind NOT LIKE 'request.%' AND json_extract(j.params, '$.requestId') IS NULL)
			    OR EXISTS (
			      SELECT 1 FROM request_need_link AS l
			      WHERE l.user_id = ?2
			        AND l.request_id = CAST(json_extract(j.params, '$.requestId') AS INTEGER)
			    )
			  )
			ORDER BY j.id DESC
			LIMIT ?5`, after, userID, adminFlag, q.State, int64(limit)+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		page = jobs.Page{
			Items:        make([]jobs.Job, 0, limit),
			InstallID:    installation.InstallID,
			RestoreEpoch: installation.RestoreEpoch,
		}
		seen := 0
		for rows.Next() {
			var row storedb.Job
			if err := rows.Scan(&row.ID, &row.Kind, &row.Class, &row.Lane, &row.Params, &row.State,
				&row.ReasonCode, &row.ReasonParams, &row.Attempts, &row.MaxAttempts,
				&row.DueAt, &row.CreatedAt, &row.UpdatedAt, &row.Revision); err != nil {
				return err
			}
			seen++
			if seen > limit {
				page.More = true
				break
			}
			job, err := visibleJobOf(row)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, job)
		}
		return rows.Err()
	})
	if err != nil {
		return jobs.Page{}, err
	}
	return page, nil
}

// visibleJobOf is the wire read-model form of one stored row, with private
// reason parameters stripped before the row leaves the service.
func visibleJobOf(row storedb.Job) (jobs.Job, error) {
	job := jobs.Job{
		ID: row.ID, Kind: row.Kind, Class: row.Class, Lane: row.Lane,
		State: row.State, ReasonCode: row.ReasonCode.String,
		Attempts: int(row.Attempts), MaxAttempts: int(row.MaxAttempts),
		DueAt: row.DueAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		Revision: row.Revision,
	}
	var params map[string]string
	if row.Params != "" {
		if err := json.Unmarshal([]byte(row.Params), &params); err != nil {
			return jobs.Job{}, err
		}
	}
	if ClassifyWork(row.Kind, params).Marked {
		return job, nil
	}
	if row.ReasonParams.Valid {
		if err := json.Unmarshal([]byte(row.ReasonParams.String), &job.ReasonParams); err != nil {
			return jobs.Job{}, err
		}
	}
	return job, nil
}
