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

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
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

// ErrCursorInvalid is the one error of a malformed or query-mismatched cursor.
var ErrCursorInvalid = fmt.Errorf("%w: cursor_invalid", ErrInvalidInput)

var errCursorInvalid = ErrCursorInvalid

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

// BrowseCursor is the opaque continuation of one language-ordered page. It
// binds the normalized query, the snapshot and the last emitted
// (collation key, id) pair; a token this package did not write is invalid.
type BrowseCursor struct{ token string }

// BrowseCursorFromToken wraps an opaque continuation for Browse. The token is
// validated by Browse; nothing of it is trusted before then.
func BrowseCursorFromToken(token string) *BrowseCursor { return &BrowseCursor{token: token} }

// Token returns the opaque continuation a page carries. Its bytes are only
// meaningful to Browse of the same query and projection.
func (c *BrowseCursor) Token() string {
	if c == nil {
		return ""
	}
	return c.token
}

// browseContract and browseProjectionVersion are the cursor contract and the
// page projection version. A cursor of another version is stale.
const (
	browseContract          = 1
	browseProjectionVersion = 1
)

type browseCursor struct {
	V                  int    `json:"v"`
	Projection         int    `json:"projection"`
	Query              string `json:"query"`
	InstallID          string `json:"installId"`
	RestoreEpoch       int64  `json:"restoreEpoch"`
	SchemaVersion      int64  `json:"schemaVersion"`
	CollectionRevision int64  `json:"collectionRevision"`
	Key                string `json:"key"`
	ID                 int64  `json:"id"`
	Missing            int    `json:"missing"`
}

// browseQuery is BrowseQuery after normalization.
type browseQuery struct {
	limit     int
	libraryID LibraryID
	kind      string
	language  string
	sort      string
	desc      bool
	term      string
}

const qBrowseFrom = `
	FROM title t
	JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
	JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
	JOIN title_collation c ON c.title_id = t.id AND c.language = ?1
	WHERE t.kind = 'movie'
	  AND (?2 = 0 OR EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ?2 AND lt.title_id = t.id))
	  AND (?3 = '' OR t.kind = ?3)`

// qBrowseFromSearch is the same source with the one normalized search term
// joined in before the page is ordered.
const qBrowseFromSearch = `
	FROM title t
	JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
	JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
	JOIN title_collation c ON c.title_id = t.id AND c.language = ?
	JOIN (%s) m ON m.title_id = t.id
	WHERE t.kind = 'movie'
	  AND (? = 0 OR EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = t.id))
	  AND (? = '' OR t.kind = ?)`

// qBrowseSearchSource selects the matching canonical title ids for one
// normalized term. The caller binds the short prefix range or the literal
// phrase form.
const qBrowseSearchSource = `SELECT title_id FROM title_search_short WHERE prefix = ?`

const qBrowseSearchSourceLiteral = `SELECT rowid AS title_id FROM title_search_fts
	WHERE title_search_fts MATCH ?`

const qBrowseTotal = `SELECT count(*)` + qBrowseFrom

const qBrowsePageSelect = `SELECT t.id, t.metadata_id, t.kind, t.name, t.name_unavailable_reason, t.revision,
	s.id, s.profile, s.monitored, COALESCE(s.media_state, 'missing'), COALESCE(s.size_bytes, 0),
	r.spine, r.spine_full, r.spine_omitted, c.sort_key, c.desc_key, c.name_missing`

// browseFromSearch returns the search-aware source and its bound values in
// placeholder order: language, search term(s), library id twice, kind twice.
func browseFromSearch(q browseQuery) (string, []any) {
	var source string
	var search []any
	if searchtext.Short(q.term) {
		source = qBrowseSearchSource
		search = []any{q.term}
	} else {
		source = qBrowseSearchSourceLiteral
		search = []any{ftsPhrase(q.term)}
	}
	args := []any{q.language}
	args = append(args, search...)
	args = append(args, int64(q.libraryID), int64(q.libraryID), q.kind, q.kind)
	return fmt.Sprintf(qBrowseFromSearch, source), args
}

// Browse returns one language-ordered page of canonical titles from one read
// snapshot. The order is the stored collation key of the resolved language and
// then the canonical id; the rows, count and revision come from the same read.
// A row that would cross the payload target ends the page without being
// returned. Any failure returns no page.
func (l *Library) Browse(ctx context.Context, in BrowseQuery) (BrowsePage, error) {
	ctx, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()
	q, err := in.normalize()
	if err != nil {
		return BrowsePage{}, err
	}
	fingerprint := q.fingerprint()
	var after browseCursor
	var afterKey []byte
	if in.After != nil {
		if after, err = in.After.decode(); err != nil {
			return BrowsePage{}, err
		}
		if after.V < 1 || after.Projection < 1 {
			return BrowsePage{}, errCursorInvalid
		}
		if after.V != browseContract {
			return BrowsePage{}, ListCursorStale{Reason: "cursor_version"}
		}
		if after.Projection != browseProjectionVersion {
			return BrowsePage{}, ListCursorStale{Reason: "projection_version"}
		}
		if after.Query != fingerprint {
			return BrowsePage{}, errCursorInvalid
		}
		if after.ID < 1 {
			return BrowsePage{}, errCursorInvalid
		}
		if after.Missing != 0 && after.Missing != 1 {
			return BrowsePage{}, errCursorInvalid
		}
		afterKey, err = base64.RawURLEncoding.DecodeString(after.Key)
		if err != nil || afterKey == nil {
			return BrowsePage{}, errCursorInvalid
		}
	}
	var page BrowsePage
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
		if q.term == "" {
			if err := tx.QueryRowContext(ctx, qBrowseTotal, q.language, int64(q.libraryID), q.kind).Scan(&total); err != nil {
				return err
			}
		} else {
			from, args := browseFromSearch(q)
			if err := tx.QueryRowContext(ctx, `SELECT count(*)`+from, args...).Scan(&total); err != nil {
				return err
			}
		}
		items, keys, more, err := browseRows(ctx, tx, q, after, afterKey, in.After != nil)
		if err != nil {
			return err
		}
		page = BrowsePage{
			Items: items, Total: total, CollectionRevision: revision,
			Changed:           in.After != nil && after.CollectionRevision != revision,
			ProjectionVersion: browseProjectionVersion, QueryFingerprint: fingerprint,
			ResolvedLanguage: q.language,
		}
		if more && len(items) > 0 {
			last := len(items) - 1
			page.Next = encodeBrowseCursor(browseCursor{
				V: browseContract, Projection: browseProjectionVersion, Query: fingerprint,
				InstallID: installID, RestoreEpoch: epoch, SchemaVersion: store.SchemaVersion,
				CollectionRevision: revision,
				Key:                base64.RawURLEncoding.EncodeToString(keys[last]),
				ID:                 int64(items[last].ID),
				Missing:            b2i(items[last].NameUnavailable),
			})
		}
		return nil
	})
	if err != nil {
		return BrowsePage{}, err
	}
	if d, ok := any(l).(interface{ benchQueryDelay(context.Context) error }); ok {
		if err := d.benchQueryDelay(ctx); err != nil {
			return BrowsePage{}, err
		}
	}
	return page, nil
}

// normalize validates the query before any SQL and fills in the defaults.
func (in BrowseQuery) normalize() (browseQuery, error) {
	q := browseQuery{limit: in.Limit, libraryID: in.LibraryID, kind: in.Kind, sort: in.Sort, desc: in.Desc}
	if q.limit == 0 {
		q.limit = browseDefaultLimit
	}
	if q.limit < 1 || q.limit > browseMaxLimit {
		return browseQuery{}, invalid("limit", fmt.Sprintf("must be 0-%d", browseMaxLimit))
	}
	if q.libraryID < 0 {
		return browseQuery{}, invalid("library_id", "must not be negative")
	}
	if q.kind != "" && q.kind != kindMovie {
		return browseQuery{}, invalid("kind", `must be "movie" while the series projection is deferred`)
	}
	switch q.sort {
	case "":
		q.sort = browseSortTitle
	case browseSortTitle:
	default:
		return browseQuery{}, invalid("sort", `must be "title"`)
	}
	term, err := searchtext.NormalizeQuery(in.Q)
	if in.Q == "" {
		term, err = "", nil
	}
	if err != nil {
		return browseQuery{}, invalid("q", "must be 1-128 bytes of searchable text")
	}
	q.term = term
	language, err := resolveLanguage(in.Language)
	if err != nil {
		return browseQuery{}, err
	}
	q.language = language
	return q, nil
}

func (q browseQuery) fingerprint() string {
	b, _ := json.Marshal([]any{q.limit, int64(q.libraryID), q.kind, q.language, q.sort, q.desc, q.term, searchtext.Recipe})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (c *BrowseCursor) decode() (browseCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(c.token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return browseCursor{}, errCursorInvalid
	}
	var out browseCursor
	if err := json.Unmarshal(b, &out); err != nil {
		return browseCursor{}, errCursorInvalid
	}
	return out, nil
}

func encodeBrowseCursor(c browseCursor) *BrowseCursor {
	b, _ := json.Marshal(c)
	return &BrowseCursor{token: base64.RawURLEncoding.EncodeToString(b)}
}

// browsePageSQL is the production page statement for one normalized query. It
// is the only statement the page reads execute, so a plan proof can EXPLAIN
// the exact text instead of a hand-written lookalike.
func browsePageSQL(q browseQuery, paging bool) string {
	if q.desc {
		seek := ""
		if paging {
			seek = " AND (c.desc_key < ?4 OR (c.desc_key = ?4 AND c.title_id < ?5))"
		}
		limit := 4
		if paging {
			limit = 7
		}
		return qBrowsePageSelect + qBrowseFrom + seek +
			` ORDER BY c.desc_key DESC, c.title_id DESC LIMIT ?` + fmt.Sprint(limit)
	}
	seek := ""
	if paging {
		seek = " AND (c.name_missing > ?6 OR (c.name_missing = ?6 AND (c.sort_key > ?4 OR (c.sort_key = ?4 AND c.title_id > ?5))))"
	}
	limit := 4
	if paging {
		limit = 7
	}
	return qBrowsePageSelect + qBrowseFrom + seek +
		` ORDER BY c.name_missing ASC, c.sort_key ASC, c.title_id ASC LIMIT ?` + fmt.Sprint(limit)
}

func browseCursorKey(q browseQuery, ascending, descending []byte) []byte {
	if q.desc {
		return descending
	}
	return ascending
}

// browseSearchPageSQL is the one page statement for a searched browse query.
// Placeholders are unnumbered and bound in the order the fragment reads.
func browseSearchPageSQL(q browseQuery, after browseCursor, afterKey []byte, paging bool) (string, []any) {
	from, args := browseFromSearch(q)
	query := qBrowsePageSelect + from
	if q.desc {
		if paging {
			query += ` AND (c.desc_key < ? OR (c.desc_key = ? AND c.title_id < ?))`
			args = append(args, afterKey, afterKey, after.ID)
		}
		query += ` ORDER BY c.desc_key DESC, c.title_id DESC LIMIT ?`
		args = append(args, int64(q.limit+1))
		return query, args
	}
	if paging {
		query += ` AND (c.name_missing > ? OR (c.name_missing = ? AND (c.sort_key > ? OR (c.sort_key = ? AND c.title_id > ?))))`
		args = append(args, int64(after.Missing), int64(after.Missing), afterKey, afterKey, after.ID)
	}
	query += ` ORDER BY c.name_missing ASC, c.sort_key ASC, c.title_id ASC LIMIT ?`
	args = append(args, int64(q.limit+1))
	return query, args
}

// browseRows reads at most limit+1 rows and stops before the payload target.
// keys keeps one entry per emitted row, so the cursor binds the last row served.
func browseRows(ctx context.Context, tx *sql.Tx, q browseQuery, after browseCursor, afterKey []byte, paging bool) ([]BrowseItem, [][]byte, bool, error) {
	var args []any
	var query string
	if q.term != "" {
		query, args = browseSearchPageSQL(q, after, afterKey, paging)
	} else {
		args = []any{q.language, int64(q.libraryID), q.kind}
		if paging {
			args = append(args, afterKey, after.ID, int64(after.Missing))
		}
		args = append(args, int64(q.limit+1))
		query = browsePageSQL(q, paging)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]BrowseItem, 0, q.limit+1)
	keys := make([][]byte, 0, q.limit+1)
	bytes := 2 // the JSON array brackets
	more := false
	for rows.Next() {
		var it BrowseItem
		var metadataID, name sql.NullString
		var reason string
		var slotID SlotID
		var monitored int64
		var spine string
		var full, omitted, nameMissing int64
		var key, descKey []byte
		if err := rows.Scan(&it.ID, &metadataID, &it.Kind, &name, &reason, &it.Revision,
			&slotID, &it.Profile, &monitored, &it.MediaState, &it.SizeBytes,
			&spine, &full, &omitted, &key, &descKey, &nameMissing); err != nil {
			return nil, nil, false, err
		}
		if len(items) == q.limit {
			// The sentinel row proves another page follows; it is never returned.
			more = true
			break
		}
		it.SlotID = slotID
		it.Monitored = monitored != 0
		it.Spine = browseSpine(slotID, it.Kind, spine, full, omitted)
		if metadataID.Valid {
			it.MetadataID = metadataID.String
		} else {
			it.MetadataUnavailable = true
		}
		if name.Valid {
			it.Name = name.String
		} else {
			it.NameUnavailable = true
			it.NameUnavailableReason = reason
			if it.NameUnavailableReason == "" {
				it.NameUnavailableReason = "source_unavailable"
			}
		}
		itemBytes, err := json.Marshal(it)
		if err != nil {
			return nil, nil, false, err
		}
		if len(itemBytes) > browseHardBytes {
			return nil, nil, false, ErrPageTooLarge
		}
		if len(items) > 0 && bytes+len(itemBytes)+1 > browseTargetBytes {
			more = true
			break
		}
		bytes += len(itemBytes) + 1
		items = append(items, it)
		keys = append(keys, append([]byte(nil), browseCursorKey(q, key, descKey)...))
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, err
	}
	return items, keys, more, nil
}
