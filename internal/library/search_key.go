package library

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
)

// Query preparation for the normalized term index. One normalized term row
// per title name and per visible alias; a short query is an exact/prefix
// range, a longer query is a literal phrase over the same index.
const qSearchShort = `SELECT title_id FROM title_search_short
	WHERE prefix = ?1 ORDER BY title_id LIMIT ?2`

const qSearchLiteral = `SELECT rowid FROM title_search_fts
	WHERE title_search_fts MATCH ?1 ORDER BY rowid LIMIT ?2`

// ftsPhrase quotes one normalized query as a literal FTS5 phrase.
func ftsPhrase(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

// searchStatement returns the prepared statement and its bound values for one
// already-normalized query.
func searchStatement(term string, limit int) (string, []any) {
	if searchtext.Short(term) {
		return qSearchShort, []any{term, limit}
	}
	return qSearchLiteral, []any{ftsPhrase(term), limit}
}

// searchIDs runs one prepared search query inside the caller's read.
func searchIDs(ctx context.Context, tx *sql.Tx, term string, limit int) ([]TitleID, error) {
	query, args := searchStatement(term, limit)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TitleID
	for rows.Next() {
		var id TitleID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
