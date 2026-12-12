// Generated-adjacent closure for the Browse selection/collation storage.
// The collation function itself is hand-maintained: sqlc has no expression for
// a Go collator, and the browse migration calls it by SQL name.

package db

import (
	"context"
	"database/sql/driver"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"modernc.org/sqlite"
)

// boxsetCollationKey is the SQL function the browse migration uses to store
// one language-specific collation key per title. It is registered on the
// process driver before any migration runs, so a fresh schema and a restored
// one produce the same keys. A language outside the installed set collates as
// the root locale; the caller already resolved it to a supported context.
func boxsetCollationKey(language, text string) []byte {
	c := collate.New(languageTag(language))
	var buf collate.Buffer
	return c.Key(&buf, []byte(text))
}

func languageTag(raw string) language.Tag {
	if raw == "" {
		return language.Und
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return language.Und
	}
	return tag
}

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction("boxset_collation_key", 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			language, _ := args[0].(string)
			text, _ := args[1].(string)
			return boxsetCollationKey(language, text), nil
		}); err != nil {
		panic(err)
	}
}

const getLibrarySelection = `-- name: GetLibrarySelection :one
SELECT id, revision, mode, state FROM library_selection WHERE id = ? AND revision = ?
`

type GetLibrarySelectionParams struct {
	ID       int64
	Revision int64
}

func (q *Queries) GetLibrarySelection(ctx context.Context, arg GetLibrarySelectionParams) (LibrarySelection, error) {
	row := q.db.QueryRowContext(ctx, getLibrarySelection, arg.ID, arg.Revision)
	var i LibrarySelection
	err := row.Scan(&i.ID, &i.Revision, &i.Mode, &i.State)
	return i, err
}

const listLibrarySelectionItems = `-- name: ListLibrarySelectionItems :many
SELECT selection_id, selection_revision, ordinal, title_id, slot_id, library_id FROM library_selection_item WHERE selection_id = ? AND selection_revision = ? AND ordinal > ? ORDER BY ordinal LIMIT ?
`

type ListLibrarySelectionItemsParams struct {
	SelectionID       int64
	SelectionRevision int64
	Ordinal           int64
	Limit             int64
}

func (q *Queries) ListLibrarySelectionItems(ctx context.Context, arg ListLibrarySelectionItemsParams) ([]LibrarySelectionItem, error) {
	rows, err := q.db.QueryContext(ctx, listLibrarySelectionItems, arg.SelectionID, arg.SelectionRevision, arg.Ordinal, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []LibrarySelectionItem
	for rows.Next() {
		var i LibrarySelectionItem
		if err := rows.Scan(&i.SelectionID, &i.SelectionRevision, &i.Ordinal, &i.TitleID, &i.SlotID, &i.LibraryID); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
