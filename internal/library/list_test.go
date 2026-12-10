package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// listWorld is a small catalogue: two libraries, one title in both, one
// repeated name, both kinds and optional filler movies in the first library.
type listWorld struct {
	t      *testing.T
	db     *store.DB
	lib    *Library
	libs   map[string]LibraryID
	titles map[string]TitleID
}

func newListWorld(t *testing.T, filler int) *listWorld {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	w := &listWorld{t: t, db: db, lib: New(db), libs: map[string]LibraryID{}, titles: map[string]TitleID{}}
	for _, name := range []string{"All", "Even"} {
		id, err := w.lib.AddLibrary(t.Context(), LibrarySpec{Name: name,
			Defaults: LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "p"},
			Template: []TemplateSlot{{Key: "hd", Primary: true}}})
		if err != nil {
			t.Fatalf("AddLibrary %s: %v", name, err)
		}
		w.libs[name] = id
	}
	for _, m := range []struct {
		metadataID, kind, name string
		libraries              []string
	}{
		{"tmdb:101", kindMovie, "Alpha", []string{"All"}},
		{"tmdb:102", kindMovie, "Beta", []string{"All", "Even"}},
		{"tvdb:201", kindSeries, "Alpha", []string{"All"}},
		{"tmdb:103", kindMovie, "Gamma", []string{"Even"}},
		{"tvdb:202", kindSeries, "Delta", []string{"All", "Even"}},
		{"tvdb:203", kindSeries, "Epsilon", []string{"Even"}},
	} {
		w.add(m.metadataID, m.kind, m.name, m.libraries...)
	}
	for i := range filler {
		w.add(fmt.Sprintf("tmdb:%d", 1000+i), kindMovie, fmt.Sprintf("Filler %02d", i), "All")
	}
	return w
}

func (w *listWorld) add(metadataID, kind, name string, libraries ...string) TitleID {
	w.t.Helper()
	for _, library := range libraries {
		if _, err := w.lib.AddMembership(w.t.Context(), MembershipRequest{LibraryID: w.libs[library], MetadataID: metadataID, Kind: kind, Name: name}); err != nil {
			w.t.Fatalf("AddMembership %s to %s: %v", metadataID, library, err)
		}
	}
	var id TitleID
	err := w.db.Read(w.t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(w.t.Context(), `SELECT id FROM title WHERE metadata_id = ?`, metadataID).Scan(&id)
	})
	if err != nil {
		w.t.Fatalf("title %s: %v", metadataID, err)
	}
	w.titles[metadataID] = id
	return id
}

// oracleTitle is one catalogue row with the libraries that hold it.
type oracleTitle struct {
	id         TitleID
	metadataID string
	kind       string
	name       string
	libraries  []LibraryID
}

// listOracle reads the expected catalogue from the base tables with its own
// SQL; it calls nothing of list.go.
func listOracle(t *testing.T, db *store.DB) []oracleTitle {
	t.Helper()
	ctx := t.Context()
	var titles []oracleTitle
	index := map[TitleID]int{}
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, metadata_id, kind, name FROM title ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var o oracleTitle
			if err := rows.Scan(&o.id, &o.metadataID, &o.kind, &o.name); err != nil {
				return err
			}
			index[o.id] = len(titles)
			titles = append(titles, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		links, err := tx.QueryContext(ctx, `SELECT library_id, title_id FROM library_title`)
		if err != nil {
			return err
		}
		defer func() { _ = links.Close() }()
		for links.Next() {
			var library LibraryID
			var id TitleID
			if err := links.Scan(&library, &id); err != nil {
				return err
			}
			if i, ok := index[id]; ok {
				titles[i].libraries = append(titles[i].libraries, library)
			}
		}
		return links.Err()
	})
	if err != nil {
		t.Fatalf("list oracle: %v", err)
	}
	return titles
}

// oraclePage applies the contract's filter and order to the oracle.
func oraclePage(titles []oracleTitle, library LibraryID, kind, sort string, desc bool) []oracleTitle {
	if sort == "" {
		sort = sortID
	}
	out := make([]oracleTitle, 0, len(titles))
	for _, o := range titles {
		if library != 0 && !slices.Contains(o.libraries, library) {
			continue
		}
		if kind != "" && o.kind != kind {
			continue
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b oracleTitle) int {
		var c int
		if sort == sortKind {
			c = strings.Compare(a.kind, b.kind)
		}
		if c == 0 {
			c = cmp.Compare(a.id, b.id)
		}
		if desc {
			c = -c
		}
		return c
	})
	return out
}

// walkList reads every page of q and returns the rows and the pages.
func walkList(t *testing.T, l *Library, q ListQuery) ([]ListItem, []ListPage) {
	t.Helper()
	var items []ListItem
	var pages []ListPage
	for {
		if len(pages) > 1000 {
			t.Fatalf("the walk of %+v did not terminate", q)
		}
		page, err := l.List(t.Context(), q)
		if err != nil {
			t.Fatalf("List %+v: %v", q, err)
		}
		pages = append(pages, page)
		items = append(items, page.Items...)
		if page.Next == nil {
			return items, pages
		}
		q.After = page.Next
	}
}

// oracleItems is the expected page as list rows.
func oracleItems(titles []oracleTitle) []ListItem {
	out := make([]ListItem, 0, len(titles))
	for _, o := range titles {
		out = append(out, ListItem{ID: o.id, MetadataID: o.metadataID, Kind: o.kind, Name: o.name})
	}
	return out
}

// requireSameItems fails unless got equals want, row for row.
func requireSameItems(t *testing.T, got, want []ListItem) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("the list returned %v, want %v", got, want)
	}
}

// requireItems fails unless got is exactly want, row for row.
func requireItems(t *testing.T, got []ListItem, want []oracleTitle) {
	t.Helper()
	requireSameItems(t, got, oracleItems(want))
}

func TestMediaListPages(t *testing.T) {
	w := newListWorld(t, 0)
	all := listOracle(t, w.db)
	for _, library := range []LibraryID{0, w.libs["All"], w.libs["Even"], 99} {
		for _, kind := range []string{"", kindMovie, kindSeries} {
			for _, sort := range []string{"", sortID, sortKind} {
				for _, desc := range []bool{false, true} {
					for _, limit := range []int{1, 2, 4} {
						q := ListQuery{Limit: limit, LibraryID: library, Kind: kind, Sort: sort, Desc: desc}
						t.Run(fmt.Sprintf("library=%d kind=%q sort=%q desc=%v limit=%d", library, kind, sort, desc, limit), func(t *testing.T) {
							want := oraclePage(all, library, kind, sort, desc)
							items, pages := walkList(t, w.lib, q)
							requireItems(t, items, want)
							seen := map[TitleID]bool{}
							for _, item := range items {
								if seen[item.ID] {
									t.Fatalf("title %d appears twice", item.ID)
								}
								seen[item.ID] = true
							}
							for i, page := range pages {
								last := i == len(pages)-1
								if page.Items == nil {
									t.Fatalf("page %d has nil Items", i)
								}
								// Every page but the last is exactly full and the last
								// holds the remainder: a read that stops at the limit
								// without the extra sentinel row ends on an empty page.
								switch {
								case len(page.Items) > limit:
									t.Fatalf("page %d holds %d rows, want at most %d", i, len(page.Items), limit)
								case !last && len(page.Items) != limit:
									t.Fatalf("page %d holds %d rows, want exactly %d", i, len(page.Items), limit)
								case last && len(want) > 0 && len(page.Items) == 0:
									t.Fatalf("the last page of %d rows is empty", len(want))
								}
								if page.Total != int64(len(want)) {
									t.Fatalf("page %d Total = %d, want %d", i, page.Total, len(want))
								}
								if page.Changed {
									t.Fatalf("page %d is Changed on an unchanged catalogue", i)
								}
								if last != (page.Next == nil) {
									t.Fatalf("page %d Next = %v on last=%v", i, page.Next, last)
								}
							}
						})
					}
				}
			}
		}
	}
}

// TestMediaListNullableTitle proves an unavailable provider identity or name is
// a typed state on the row: no scan error, and no empty string that reads as a
// real value. The healthy control keeps both projections present.
func TestMediaListNullableTitle(t *testing.T) {
	w := newListWorld(t, 0)
	healthy, err := w.lib.List(t.Context(), ListQuery{Kind: kindMovie})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(healthy.Items) == 0 {
		t.Fatal("the healthy control has no rows")
	}
	for _, item := range healthy.Items {
		if item.MetadataUnavailable || item.NameUnavailable || item.MetadataID == "" || item.Name == "" {
			t.Fatalf("healthy item = %+v, want both projections present", item)
		}
	}
	var nullID TitleID
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(),
			`INSERT INTO title (metadata_id, kind, name, identity_state) VALUES (NULL, 'movie', NULL, 'unresolved')`)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		nullID = TitleID(id)
		return err
	}); err != nil {
		t.Fatalf("insert a title without provider identity or name: %v", err)
	}
	page, err := w.lib.List(t.Context(), ListQuery{Kind: kindMovie})
	if err != nil {
		t.Fatalf("List with a NULL title: %v", err)
	}
	var got *ListItem
	for i := range page.Items {
		if page.Items[i].ID == nullID {
			got = &page.Items[i]
		}
	}
	if got == nil {
		t.Fatalf("the NULL title %d is absent from the page", nullID)
	}
	if !got.MetadataUnavailable || !got.NameUnavailable || got.MetadataID != "" || got.Name != "" {
		t.Fatalf("NULL title item = %+v, want both projections explicitly unavailable", *got)
	}
}

func TestMediaListLimit(t *testing.T) {
	w := newListWorld(t, 54) // 60 titles
	ctx := t.Context()
	first, err := w.lib.List(ctx, ListQuery{})
	if err != nil {
		t.Fatalf("List with the zero limit: %v", err)
	}
	if len(first.Items) != listDefaultLimit || first.Total != 60 || first.Next == nil {
		t.Fatalf("the zero limit returned %d of %d rows, Next %v; want %d of 60 with a next page",
			len(first.Items), first.Total, first.Next, listDefaultLimit)
	}
	rest, err := w.lib.List(ctx, ListQuery{After: first.Next})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(rest.Items) != 10 || rest.Next != nil {
		t.Fatalf("the second page holds %d rows, Next %v; want 10 and no next page", len(rest.Items), rest.Next)
	}
	if all, err := w.lib.List(ctx, ListQuery{Limit: listMaxLimit}); err != nil || len(all.Items) != 60 || all.Next != nil {
		t.Fatalf("the largest limit returned %d rows (err %v), want all 60", len(all.Items), err)
	}
	for _, limit := range []int{-1, listMaxLimit + 1} {
		page, err := w.lib.List(ctx, ListQuery{Limit: limit})
		if !errors.Is(err, ErrInvalidInput) || len(page.Items) != 0 || page.Next != nil || page.Total != 0 {
			t.Fatalf("limit %d = %+v, %v; want ErrInvalidInput and no page", limit, page, err)
		}
	}
}

func TestMediaListValidation(t *testing.T) {
	w := newListWorld(t, 0)
	for _, q := range []ListQuery{
		{LibraryID: -1},
		{Kind: "person"},
		{Sort: "name"},
		{Sort: "ID"},
	} {
		page, err := w.lib.List(t.Context(), q)
		if !errors.Is(err, ErrInvalidInput) || page.Items != nil || page.Total != 0 || page.Next != nil || page.CollectionRevision != 0 {
			t.Fatalf("List %+v = %+v, %v; want ErrInvalidInput and no page", q, page, err)
		}
	}
}

// requireCursorInvalid fails unless err is the fixed cursor_invalid error.
func requireCursorInvalid(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "cursor_invalid") {
		t.Fatalf("err = %v, want ErrInvalidInput with cursor_invalid", err)
	}
}

func TestMediaListCursorErrors(t *testing.T) {
	w := newListWorld(t, 0)
	ctx := t.Context()
	first, err := w.lib.List(ctx, ListQuery{Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if first.Next == nil {
		t.Fatal("fixture: the first page has no next page")
	}
	// A malformed or zero cursor is invalid, never stale.
	for _, cursor := range []*ListCursor{{}, {token: "not base64!"}, {token: "W10"}} {
		page, err := w.lib.List(ctx, ListQuery{Limit: 2, After: cursor})
		requireCursorInvalid(t, err)
		if page.Items != nil || page.Total != 0 || page.Next != nil || page.CollectionRevision != 0 {
			t.Fatalf("a malformed cursor returned a page: %+v", page)
		}
	}
	// A cursor belongs to the normalized query it was issued for.
	for _, q := range []ListQuery{
		{Limit: 3},
		{Kind: kindMovie, Limit: 2},
		{LibraryID: w.libs["Even"], Limit: 2},
		{Sort: sortKind, Limit: 2},
		{Desc: true, Limit: 2},
	} {
		_, err := w.lib.List(ctx, ListQuery{Limit: q.Limit, LibraryID: q.LibraryID, Kind: q.Kind, Sort: q.Sort, Desc: q.Desc, After: first.Next})
		requireCursorInvalid(t, err)
	}
	// The key and id of a cursor are bounded schema values.
	good := cursorOf(t, first.Next)
	for _, bad := range []listCursor{
		{},
		func() listCursor { c := good; c.ID = 0; return c }(),
		func() listCursor { c := good; c.ID = -1; return c }(),
		func() listCursor { c := good; c.Key = kindMovie; return c }(),
	} {
		_, err := w.lib.List(ctx, ListQuery{Limit: 2, After: encodeListCursor(bad)})
		requireCursorInvalid(t, err)
	}
	// A cursor of another installation, epoch, schema or contract is stale.
	for _, c := range []struct {
		reason string
		edit   func(*listCursor)
	}{
		{"installation", func(c *listCursor) { c.InstallID = "000000000000" }},
		{"restore_epoch", func(c *listCursor) { c.RestoreEpoch++ }},
		{"schema_version", func(c *listCursor) { c.SchemaVersion++ }},
		{"cursor_version", func(c *listCursor) { c.V++ }},
		{"projection_version", func(c *listCursor) { c.Projection++ }},
	} {
		cur := good
		c.edit(&cur)
		_, err := w.lib.List(ctx, ListQuery{Limit: 2, After: encodeListCursor(cur)})
		var stale ListCursorStale
		if !errors.As(err, &stale) || stale.Reason != c.reason {
			t.Fatalf("cursor of another %s = %v, want ListCursorStale with reason %q", c.reason, err, c.reason)
		}
	}
	// Replaying a cursor is the same page: a cursor grants nothing and is not
	// consumed.
	one, err := w.lib.List(ctx, ListQuery{Limit: 2, After: first.Next})
	if err != nil {
		t.Fatalf("continuation: %v", err)
	}
	two, err := w.lib.List(ctx, ListQuery{Limit: 2, After: first.Next})
	if err != nil {
		t.Fatalf("replayed continuation: %v", err)
	}
	requireSameItems(t, one.Items, oracleItems(oraclePage(listOracle(t, w.db), 0, "", sortID, false)[2:4]))
	requireSameItems(t, two.Items, one.Items)
}

// cursorOf decodes the page's opaque cursor so a test can change one field.
func cursorOf(t *testing.T, c *ListCursor) listCursor {
	t.Helper()
	got, err := c.decode()
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	return got
}

// continuationRows is the oracle rows a page anchored at anchor returns: the
// rows after it, up to limit.
func continuationRows(t *testing.T, w *listWorld, anchor TitleID, limit int) []oracleTitle {
	t.Helper()
	all := oraclePage(listOracle(t, w.db), 0, "", sortID, false)
	for i, o := range all {
		if o.id == anchor {
			return all[i+1 : min(i+1+limit, len(all))]
		}
	}
	t.Fatalf("anchor %d is not in the oracle", anchor)
	return nil
}

func TestMediaListChangeHint(t *testing.T) {
	w := newListWorld(t, 0)
	ctx := t.Context()
	anchor := w.titles["tmdb:103"]
	first, err := w.lib.List(ctx, ListQuery{Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	second, err := w.lib.List(ctx, ListQuery{Limit: 2, After: first.Next})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if first.Changed || second.Changed {
		t.Fatalf("Changed on an unchanged catalogue: first %v second %v", first.Changed, second.Changed)
	}
	// The page reports the persisted media-list revision, not zero and not the
	// users counter: the fixture's two counters differ, so either wrong value
	// reddens.
	revision := mediaListRevision(t, w.db)
	if users := int64(queryInt(t, w.db, `SELECT revision FROM collection_revision WHERE name = ?`, "users")); revision <= users {
		t.Fatalf("fixture: media-list revision %d does not exceed the users revision %d", revision, users)
	}
	if first.CollectionRevision != revision || second.CollectionRevision != revision {
		t.Fatalf("page revisions = %d, %d, want the persisted media-list %d",
			first.CollectionRevision, second.CollectionRevision, revision)
	}

	// A change behind the cursor does not restart the walk: the cursor's page
	// is read again, Changed reports it, and no row is repeated.
	if err := w.lib.RenameTitle(ctx, w.titles["tmdb:101"], "Alpha Renamed"); err != nil {
		t.Fatalf("RenameTitle: %v", err)
	}
	after, err := w.lib.List(ctx, ListQuery{Limit: 2, After: second.Next})
	if err != nil {
		t.Fatalf("third page: %v", err)
	}
	if !after.Changed {
		t.Fatal("a renamed title did not set Changed")
	}
	if got, want := after.CollectionRevision, mediaListRevision(t, w.db); got != want || got <= revision {
		t.Fatalf("the page revision after a committed rename = %d, want the advanced persisted %d (was %d)", got, want, revision)
	}
	requireItems(t, after.Items, continuationRows(t, w, anchor, 2))

	// A title added ahead of the cursor appears on continuation; one deleted
	// ahead disappears, and one deleted behind never comes back.
	w.add("tmdb:999", kindMovie, "Zulu", "All")
	ahead, err := w.lib.List(ctx, ListQuery{Limit: 2, After: second.Next})
	if err != nil {
		t.Fatalf("continuation after an insert: %v", err)
	}
	if !ahead.Changed {
		t.Fatal("an inserted title did not set Changed")
	}
	requireItems(t, ahead.Items, continuationRows(t, w, anchor, 2))
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM title WHERE id = ?`, int64(w.titles["tvdb:201"]))
		return err
	}); err != nil {
		t.Fatalf("delete a title behind the cursor: %v", err)
	}
	behind, err := w.lib.List(ctx, ListQuery{Limit: 2, After: second.Next})
	if err != nil {
		t.Fatalf("continuation after a delete behind: %v", err)
	}
	requireSameItems(t, behind.Items, ahead.Items)
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM title WHERE id = ?`, int64(w.titles["tvdb:203"]))
		return err
	}); err != nil {
		t.Fatalf("delete a title ahead of the cursor: %v", err)
	}
	deleted, err := w.lib.List(ctx, ListQuery{Limit: 2, After: second.Next})
	if err != nil {
		t.Fatalf("continuation after a delete ahead: %v", err)
	}
	requireItems(t, deleted.Items, continuationRows(t, w, anchor, 2))
	if deleted.Next != nil {
		t.Fatal("the continuation after a delete ahead has a next page, want the last one")
	}
	// A full refresh is the whole catalogue as it stands now.
	items, _ := walkList(t, w.lib, ListQuery{Limit: 2})
	requireItems(t, items, oraclePage(listOracle(t, w.db), 0, "", sortID, false))
}

func TestMediaListEmptyPageIsTerminal(t *testing.T) {
	w := newListWorld(t, 0)
	page, err := w.lib.List(t.Context(), ListQuery{LibraryID: 99})
	if err != nil {
		t.Fatalf("List of a missing library: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 || page.Total != 0 || page.Next != nil || page.Changed {
		t.Fatalf("the missing library returned %+v, want an empty terminal page", page)
	}
}

func TestMediaListFailedReadReturnsNoPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		w := newListWorld(t, 0)
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		page, err := w.lib.List(canceled, ListQuery{})
		if !errors.Is(err, context.Canceled) || page.Items != nil || page.Total != 0 || page.Next != nil || page.CollectionRevision != 0 {
			t.Fatalf("a canceled List = %+v, %v; want context.Canceled and no page", page, err)
		}
		expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		page, err = w.lib.List(expired, ListQuery{})
		if !errors.Is(err, context.DeadlineExceeded) || page.Items != nil || page.Total != 0 || page.Next != nil || page.CollectionRevision != 0 {
			t.Fatalf("a List past its deadline = %+v, %v; want DeadlineExceeded and no page", page, err)
		}
		// A closed store fails the read itself, before any statement runs: List
		// returns that error unchanged and no part of a page. This is not the scan
		// or close path; the control is the same store read after the same Close.
		if err := w.db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		closed := w.db.Read(t.Context(), func(*sql.Tx) error { return nil })
		if closed == nil {
			t.Fatal("fixture: a store read after Close succeeded")
		}
		page, err = w.lib.List(t.Context(), ListQuery{})
		if err != closed || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("List on a closed store = %v, want the store's read error %v", err, closed)
		}
		if page.Items != nil || page.Total != 0 || page.Next != nil || page.CollectionRevision != 0 || page.Changed {
			t.Fatalf("a closed store returned a page: %+v", page)
		}
		if elapsed := time.Since(started); elapsed != 0 {
			t.Fatalf("failed List reads paid %s of query delay, want none", elapsed)
		}
	})
}

func testMediaListBenchQueryControl(t *testing.T) {
	t.Helper()
	for _, terminal := range []bool{false, true} {
		for _, event := range []string{"snapshot", "cancel", "deadline"} {
			t.Run(fmt.Sprintf("List terminal=%t %s", terminal, event), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					w := newListWorld(t, 0)
					ctx, cancel := context.WithCancel(t.Context())
					if event == "deadline" {
						cancel()
						ctx, cancel = context.WithTimeout(t.Context(), 10*time.Millisecond)
					}
					defer cancel()
					q := ListQuery{Limit: 1, LibraryID: w.libs["All"]}
					want := []ListItem{{ID: w.titles["tmdb:101"], MetadataID: "tmdb:101", Kind: kindMovie, Name: "Alpha"}}
					if terminal {
						q.Limit, q.Sort, q.Desc = 10, sortKind, true
						want = []ListItem{
							{ID: w.titles["tvdb:202"], MetadataID: "tvdb:202", Kind: kindSeries, Name: "Delta"},
							{ID: w.titles["tvdb:201"], MetadataID: "tvdb:201", Kind: kindSeries, Name: "Alpha"},
							{ID: w.titles["tmdb:102"], MetadataID: "tmdb:102", Kind: kindMovie, Name: "Beta"},
							{ID: w.titles["tmdb:101"], MetadataID: "tmdb:101", Kind: kindMovie, Name: "Alpha"},
						}
					}
					revision := mediaListRevision(t, w.db)
					type answer struct {
						page ListPage
						err  error
					}
					done := make(chan answer, 1)
					go func() {
						page, err := w.lib.List(ctx, q)
						done <- answer{page, err}
					}()
					synctest.Wait()
					select {
					case got := <-done:
						t.Fatalf("List returned before its post-read wait: %+v", got)
					default:
					}
					if stats := w.db.Stats(); stats.Reader.InUse != 0 || stats.Writer.InUse != 0 {
						t.Fatalf("List delay holds store resources: reader=%d writer=%d", stats.Reader.InUse, stats.Writer.InUse)
					}
					if err := w.lib.RenameTitle(t.Context(), w.titles["tmdb:101"], "Changed"); err != nil {
						t.Fatal(err)
					}
					w.add("tvdb:204", kindSeries, "New Series", "All")
					if mediaListRevision(t, w.db) <= revision {
						t.Fatal("fixture mutation did not commit while List waited")
					}
					var wantErr error
					switch event {
					case "snapshot":
						time.Sleep(24 * time.Millisecond)
						synctest.Wait()
						select {
						case got := <-done:
							t.Fatalf("List returned before 25ms: %+v", got)
						default:
						}
						time.Sleep(time.Millisecond)
					case "cancel":
						cancel()
						wantErr = context.Canceled
					case "deadline":
						time.Sleep(10 * time.Millisecond)
						wantErr = context.DeadlineExceeded
					}
					synctest.Wait()
					select {
					case got := <-done:
						if wantErr != nil {
							if got.err != wantErr || got.page.Items != nil || got.page.Total != 0 || got.page.Next != nil || got.page.CollectionRevision != 0 || got.page.Changed {
								t.Fatalf("List during-wait %s = %+v, %v; want zero page, %v", event, got.page, got.err, wantErr)
							}
							return
						}
						if got.err != nil || !slices.Equal(got.page.Items, want) || got.page.Total != 4 || got.page.CollectionRevision != revision || got.page.Changed || (got.page.Next == nil) != terminal {
							t.Fatalf("List captured page = %+v, %v; want items=%+v total=4 revision=%d changed=false terminal=%t", got.page, got.err, want, revision, terminal)
						}
						if !terminal {
							cursor, err := got.page.Next.decode()
							if err != nil || cursor.ID != int64(w.titles["tmdb:101"]) || cursor.CollectionRevision != revision || cursor.Key != "" {
								t.Fatalf("List captured cursor = %+v, %v; want first title at revision %d", cursor, err, revision)
							}
						}
					default:
						t.Fatalf("List still waiting after %s event", event)
					}
				})
			})
		}
	}
}

// TestLibraryBrowseMoviesOnly rejects the deferred series projection instead of
// fabricating a missing/0 row and a movie route from a series title.
func TestLibraryBrowseMoviesOnly(t *testing.T) {
	w := newListWorld(t, 0)
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Kind: "series"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("series browse = %v, want invalid input", err)
	}
	page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if item.Kind != kindMovie {
			t.Fatalf("page holds a %s row: %+v", item.Kind, item)
		}
	}
}

// TestLibraryBrowseCursorBindings table-tests every snapshot dimension a cursor
// binds: each mismatch is stale except a changed collection, which only marks
// the page Changed and continues the keyset walk.
func TestLibraryBrowseCursorBindings(t *testing.T) {
	w := newListWorld(t, 3)
	first, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 1})
	if err != nil || first.Next == nil {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	base, err := first.Next.decode()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*browseCursor)
		stale  bool
	}{
		{"installation", func(c *browseCursor) { c.InstallID = "other" }, true},
		{"restore epoch", func(c *browseCursor) { c.RestoreEpoch++ }, true},
		{"schema version", func(c *browseCursor) { c.SchemaVersion++ }, true},
		{"projection", func(c *browseCursor) { c.Projection++ }, true},
		{"collection revision", func(c *browseCursor) { c.CollectionRevision++ }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor := base
			tc.mutate(&cursor)
			page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 1, After: encodeBrowseCursor(cursor)})
			if tc.stale {
				if !errors.As(err, new(ListCursorStale)) {
					t.Fatalf("%s mismatch = %v, want stale", tc.name, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("collection change = %v", err)
			}
			if !page.Changed {
				t.Fatalf("a changed collection revision did not set Changed: %+v", page)
			}
		})
	}
	// A real collection change after the first page is a hint, not a restart.
	if _, err := w.lib.AddMembership(t.Context(), MembershipRequest{
		LibraryID: w.libs["All"], MetadataID: "tmdb:9001", Kind: kindMovie, Name: "Zeta",
	}); err != nil {
		t.Fatal(err)
	}
	page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 1, After: first.Next})
	if err != nil {
		t.Fatalf("continuation after a new title: %v", err)
	}
	if !page.Changed {
		t.Fatal("the continuation did not report a changed collection")
	}
}

// TestLibraryBrowseNullNamePagination walks a boundary where the withheld name
// sorts after every named row in both directions.
func TestLibraryBrowseNullNamePagination(t *testing.T) {
	w := newListWorld(t, 60)
	hidden := w.titles["tmdb:101"]
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET name = NULL WHERE id = ?`, int64(hidden))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, desc := range []bool{false, true} {
		t.Run(fmt.Sprintf("desc=%v", desc), func(t *testing.T) {
			all := browseOracleRows(t, w, 0)
			want := browseOracleOrder(t, all, "en", desc)
			items := walkBrowse(t, w.lib, BrowseQuery{Language: "en", Limit: 10, Desc: desc})
			if len(items) != len(want) {
				t.Fatalf("walked %d rows, want %d", len(items), len(want))
			}
			for i := range want {
				if items[i].ID != want[i].id {
					t.Fatalf("row %d id = %d, want %d", i, items[i].ID, want[i].id)
				}
			}
			if desc {
				if items[len(items)-1].ID != hidden || !items[len(items)-1].NameUnavailable {
					t.Fatalf("descending tail = %+v, want the withheld row", items[len(items)-1])
				}
			} else if items[len(items)-1].ID != hidden || !items[len(items)-1].NameUnavailable {
				t.Fatalf("ascending tail = %+v, want the withheld row", items[len(items)-1])
			}
		})
	}
}

// TestLibraryBrowsePayloadTarget crosses the 128 KiB target with long but
// legal names, returns fewer than the limit, and leaves a real continuation.
func TestLibraryBrowsePayloadTarget(t *testing.T) {
	w := newListWorld(t, 300)
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(),
			`UPDATE title SET name = printf('%0256d', id) WHERE kind = 'movie'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 || len(page.Items) >= 300 {
		t.Fatalf("payload page holds %d rows, want a bounded prefix", len(page.Items))
	}
	if page.Next == nil {
		t.Fatal("a payload-bounded page has no continuation")
	}
	body, err := json.Marshal(page.Items)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > browseTargetBytes {
		t.Fatalf("domain page bytes = %d, target %d", len(body), browseTargetBytes)
	}
}
func TestLibraryPageBounds(t *testing.T) {
	w := newListWorld(t, 0)
	all := browseOracleRows(t, w, 0)
	exact, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: int(len(all))})
	if err != nil {
		t.Fatalf("exact page: %v", err)
	}
	if exact.Next != nil {
		t.Fatalf("an exact final page has a continuation")
	}
	more, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: int(len(all)) - 1})
	if err != nil || more.Next == nil {
		t.Fatalf("a short final page = %+v, %v", more, err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: browseMaxLimit + 1}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("limit above the maximum = %v", err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Sort: "kind"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("an unsupported sort = %v", err)
	}
	cursor, err := more.Next.decode()
	if err != nil {
		t.Fatal(err)
	}
	cursor.Projection = browseProjectionVersion + 1
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: int(len(all)) - 1, After: encodeBrowseCursor(cursor)}); !errors.As(err, new(ListCursorStale)) {
		t.Fatalf("a cursor of another projection = %v", err)
	}
}
