package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// The list contract and the projection a cursor was issued under. A cursor of
// another version is stale, not invalid: the caller restarts the list.
const (
	listContract   = 1
	listProjection = 1

	listDefaultLimit = 50
	listMaxLimit     = 500

	// listDeadline bounds one List call, store admission included.
	listDeadline = 5 * time.Second

	sortID   = "id"
	sortKind = "kind"
)

// errCursorInvalid is the one error of a malformed or query-mismatched cursor.
var errCursorInvalid = fmt.Errorf("%w: cursor_invalid", ErrInvalidInput)

// qListWhere is the filter of every page query: a library selects its titles by
// membership existence, never by a join that multiplies a row, and kind is the
// canonical title kind.
const qListWhere = `
	FROM title t
	WHERE (?1 = 0 OR EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ?1 AND lt.title_id = t.id))
	  AND (?2 = '' OR t.kind = ?2)`

// The page queries, one per supported sort, direction and page shape. A first
// page reads in order from the start; a continuation binds the last key of the
// previous page, so it seeks instead of scanning, never an offset.
const (
	qListTotal        = `SELECT count(*) FROM title t WHERE (?1 = '' OR t.kind = ?1)`
	qListTotalLibrary = `SELECT count(*) FROM library_title lt JOIN title t ON t.id = lt.title_id
		WHERE lt.library_id = ?1 AND (?2 = '' OR t.kind = ?2)`
	qListID = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		ORDER BY t.id LIMIT ?3`
	qListIDDesc = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		ORDER BY t.id DESC LIMIT ?3`
	qListIDAfter = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		AND t.id > ?3 ORDER BY t.id LIMIT ?4`
	qListIDAfterDesc = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		AND t.id < ?3 ORDER BY t.id DESC LIMIT ?4`
	qListKind = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		ORDER BY t.kind COLLATE BINARY, t.id LIMIT ?3`
	qListKindDesc = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		ORDER BY t.kind COLLATE BINARY DESC, t.id DESC LIMIT ?3`
	qListKindAfter = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		AND (t.kind, t.id) > (?3, ?4) ORDER BY t.kind COLLATE BINARY, t.id LIMIT ?5`
	qListKindAfterDesc = `SELECT t.id, t.metadata_id, t.kind, t.name` + qListWhere + `
		AND (t.kind, t.id) < (?3, ?4) ORDER BY t.kind COLLATE BINARY DESC, t.id DESC LIMIT ?5`
)

// listQuery is ListQuery after normalization: the values the SQL binds and the
// cursor binds.
type listQuery struct {
	limit     int
	libraryID LibraryID
	kind      string
	sort      string
	desc      bool
}

// listCursor is the encoded continuation: the contract and projection it was
// issued under, the normalized query, the snapshot identity and the last key/id.
type listCursor struct {
	V                  int    `json:"v"`
	Projection         int    `json:"projection"`
	Query              string `json:"query"`
	InstallID          string `json:"installId"`
	RestoreEpoch       int64  `json:"restoreEpoch"`
	SchemaVersion      int64  `json:"schemaVersion"`
	CollectionRevision int64  `json:"collectionRevision"`
	Key                string `json:"key"`
	ID                 int64  `json:"id"`
}

// List returns one page of canonical titles from one read snapshot: the
// installation identity, the collection revision, the total of the current
// filter and at most Limit rows. A cursor continues the keyset walk of the
// snapshot it was issued from; a newer collection revision only sets Changed.
// Any failure returns no page.
func (l *Library) List(ctx context.Context, in ListQuery) (ListPage, error) {
	ctx, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()
	q, err := in.normalize()
	if err != nil {
		return ListPage{}, err
	}
	fingerprint := q.fingerprint()
	var after listCursor
	if in.After != nil {
		if after, err = in.After.decode(); err != nil {
			return ListPage{}, err
		}
		if after.V < 1 || after.Projection < 1 {
			// No cursor this package wrote carries a zero version.
			return ListPage{}, errCursorInvalid
		}
		if after.V != listContract {
			return ListPage{}, ListCursorStale{Reason: "cursor_version"}
		}
		if after.Projection != listProjection {
			return ListPage{}, ListCursorStale{Reason: "projection_version"}
		}
		if after.Query != fingerprint {
			return ListPage{}, errCursorInvalid
		}
		if after.ID < 1 || (q.sort == sortKind) != isKind(after.Key) {
			return ListPage{}, errCursorInvalid
		}
	}
	var page ListPage
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var installID string
		var epoch int64
		if err := tx.QueryRowContext(ctx, `SELECT install_id, restore_epoch FROM installation WHERE id = 1`).Scan(&installID, &epoch); err != nil {
			return err
		}
		if in.After != nil {
			switch {
			case after.InstallID != installID:
				return ListCursorStale{Reason: "installation"}
			case after.RestoreEpoch != epoch:
				return ListCursorStale{Reason: "restore_epoch"}
			case after.SchemaVersion != store.SchemaVersion:
				return ListCursorStale{Reason: "schema_version"}
			}
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision); err != nil {
			return err
		}
		var total int64
		var totalRow *sql.Row
		if q.libraryID == 0 {
			totalRow = tx.QueryRowContext(ctx, qListTotal, q.kind)
		} else {
			totalRow = tx.QueryRowContext(ctx, qListTotalLibrary, int64(q.libraryID), q.kind)
		}
		if err := totalRow.Scan(&total); err != nil {
			return err
		}
		items, err := listRows(ctx, tx, q, after, in.After != nil)
		if err != nil {
			return err
		}
		page = ListPage{Items: items, Total: total, CollectionRevision: revision,
			Changed: in.After != nil && after.CollectionRevision != revision}
		if len(items) <= q.limit {
			return nil
		}
		// The extra row only proves another page follows; it is never returned.
		page.Items = items[:q.limit]
		last := page.Items[q.limit-1]
		key := ""
		if q.sort == sortKind {
			key = last.Kind
		}
		page.Next = encodeListCursor(listCursor{
			V: listContract, Projection: listProjection, Query: fingerprint,
			InstallID: installID, RestoreEpoch: epoch, SchemaVersion: store.SchemaVersion,
			CollectionRevision: revision, Key: key, ID: int64(last.ID),
		})
		return nil
	})
	if err != nil {
		return ListPage{}, err
	}
	// The query control seam: a benchqueryslow build declares this method on
	// *Library; an ordinary build declares none and pays one interface check.
	if d, ok := any(l).(interface{ benchQueryDelay(context.Context) error }); ok {
		if err := d.benchQueryDelay(ctx); err != nil {
			return ListPage{}, err
		}
	}
	return page, nil
}

// normalize validates the query before any SQL and fills in the defaults.
func (in ListQuery) normalize() (listQuery, error) {
	q := listQuery{limit: in.Limit, libraryID: in.LibraryID, kind: in.Kind, sort: in.Sort, desc: in.Desc}
	if q.limit == 0 {
		q.limit = listDefaultLimit
	}
	if q.limit < 1 || q.limit > listMaxLimit {
		return listQuery{}, invalid("limit", fmt.Sprintf("must be 0-%d", listMaxLimit))
	}
	if q.libraryID < 0 {
		return listQuery{}, invalid("library_id", "must not be negative")
	}
	if q.kind != "" {
		if err := checkKind(q.kind); err != nil {
			return listQuery{}, err
		}
	}
	switch q.sort {
	case "":
		q.sort = sortID
	case sortID, sortKind:
	default:
		return listQuery{}, invalid("sort", `must be "id" or "kind"`)
	}
	return q, nil
}

// fingerprint names the normalized query a cursor belongs to.
func (q listQuery) fingerprint() string {
	b, _ := json.Marshal([]any{q.limit, int64(q.libraryID), q.kind, q.sort, q.desc})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isKind reports whether s is one of the two schema kinds.
func isKind(s string) bool { return s == kindMovie || s == kindSeries }

// decode reads the opaque cursor. A token this package did not write is
// invalid, never stale: nothing of it is trusted.
func (c *ListCursor) decode() (listCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(c.token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return listCursor{}, errCursorInvalid
	}
	var out listCursor
	if err := json.Unmarshal(b, &out); err != nil {
		return listCursor{}, errCursorInvalid
	}
	return out, nil
}

func encodeListCursor(c listCursor) *ListCursor {
	b, _ := json.Marshal(c)
	return &ListCursor{token: base64.RawURLEncoding.EncodeToString(b)}
}

// listRows reads at most limit+1 rows, so the caller can tell whether another
// page follows. Only a fixed statement and bound values reach SQL.
func listRows(ctx context.Context, tx *sql.Tx, q listQuery, after listCursor, paging bool) ([]ListItem, error) {
	limit := int64(q.limit + 1)
	library := int64(q.libraryID)
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case q.sort == sortID && !q.desc && !paging:
		rows, err = tx.QueryContext(ctx, qListID, library, q.kind, limit)
	case q.sort == sortID && !q.desc:
		rows, err = tx.QueryContext(ctx, qListIDAfter, library, q.kind, after.ID, limit)
	case q.sort == sortID && !paging:
		rows, err = tx.QueryContext(ctx, qListIDDesc, library, q.kind, limit)
	case q.sort == sortID:
		rows, err = tx.QueryContext(ctx, qListIDAfterDesc, library, q.kind, after.ID, limit)
	case !q.desc && !paging:
		rows, err = tx.QueryContext(ctx, qListKind, library, q.kind, limit)
	case !q.desc:
		rows, err = tx.QueryContext(ctx, qListKindAfter, library, q.kind, after.Key, after.ID, limit)
	case !paging:
		rows, err = tx.QueryContext(ctx, qListKindDesc, library, q.kind, limit)
	default:
		rows, err = tx.QueryContext(ctx, qListKindAfterDesc, library, q.kind, after.Key, after.ID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]ListItem, 0, q.limit+1)
	for rows.Next() {
		var it ListItem
		var metadataID, name sql.NullString
		if err := rows.Scan(&it.ID, &metadataID, &it.Kind, &name); err != nil {
			return nil, err
		}
		if metadataID.Valid {
			it.MetadataID = metadataID.String
		} else {
			it.MetadataUnavailable = true
		}
		if name.Valid {
			it.Name = name.String
		} else {
			it.NameUnavailable = true
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
