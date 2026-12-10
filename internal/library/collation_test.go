package library

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// browseOracle is one catalogue row as the independent order expects it.
type browseOracle struct {
	id      TitleID
	name    string
	missing bool
}

// browseOracleRows reads the base title rows and the libraries that hold them,
// never the collation table or the browse query.
func browseOracleRows(t *testing.T, w *listWorld, library LibraryID) []browseOracle {
	t.Helper()
	var out []browseOracle
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT t.id, t.name IS NULL, coalesce(t.name, '')
			FROM title t
			WHERE t.kind = 'movie'
			  AND (? = 0 OR EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = t.id))
			ORDER BY t.id`, int64(library), int64(library))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var row browseOracle
			if err := rows.Scan(&row.id, &row.missing, &row.name); err != nil {
				return err
			}
			out = append(out, row)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("browse oracle: %v", err)
	}
	return out
}

// browseOracleOrder sorts with the installed collator directly, then the id,
// so the production stored key is checked against an independent comparison.
func browseOracleOrder(t *testing.T, rows []browseOracle, lang string, desc bool) []browseOracle {
	t.Helper()
	tag, err := language.Parse(lang)
	if err != nil {
		t.Fatalf("language %q: %v", lang, err)
	}
	c := collate.New(tag)
	out := slices.Clone(rows)
	slices.SortFunc(out, func(a, b browseOracle) int {
		if a.missing != b.missing {
			if a.missing {
				return 1
			}
			return -1
		}
		n := c.CompareString(a.name, b.name)
		if n == 0 {
			n = int(a.id - b.id)
		}
		if desc {
			return -n
		}
		return n
	})
	return out
}

func walkBrowse(t *testing.T, l *Library, q BrowseQuery) []BrowseItem {
	t.Helper()
	var items []BrowseItem
	pages := 0
	for {
		pages++
		if pages > 1000 {
			t.Fatalf("the browse walk of %+v did not terminate", q)
		}
		page, err := l.Browse(t.Context(), q)
		if err != nil {
			t.Fatalf("Browse %+v: %v", q, err)
		}
		items = append(items, page.Items...)
		if page.Next == nil {
			return items
		}
		q.After = page.Next
	}
}

func TestLibraryCollationOrder(t *testing.T) {
	w := newListWorld(t, 0)
	w.add("tmdb:301", kindMovie, "アメリア", "All")
	w.add("tmdb:302", kindMovie, "America", "All")
	w.add("tmdb:303", kindMovie, "Ялта", "All")
	w.add("tmdb:304", kindMovie, "北京", "All")
	w.add("tmdb:305", kindMovie, "서울", "All")
	w.add("tmdb:306", kindMovie, "Ärger", "All")
	w.add("tmdb:307", kindMovie, "Zebra", "All")
	for _, tc := range []struct {
		language string
		desc     bool
	}{
		{"en", false}, {"en", true}, {"ja", false}, {"ko", false}, {"zh", false}, {"ru", false}, {"und", false},
	} {
		t.Run(fmt.Sprintf("%s desc=%v", tc.language, tc.desc), func(t *testing.T) {
			rows := browseOracleRows(t, w, 0)
			want := browseOracleOrder(t, rows, tc.language, tc.desc)
			items := walkBrowse(t, w.lib, BrowseQuery{Language: tc.language, Desc: tc.desc, Limit: 3})
			if len(items) != len(want) {
				t.Fatalf("browse returned %d rows, want %d", len(items), len(want))
			}
			for i := range want {
				if items[i].ID != want[i].id {
					t.Fatalf("row %d id = %d, want %d (order %v)", i, items[i].ID, want[i].id, want)
				}
			}
			seen := map[TitleID]bool{}
			for _, item := range items {
				if seen[item.ID] {
					t.Fatalf("title %d appears twice", item.ID)
				}
				seen[item.ID] = true
			}
		})
	}
	// A language outside the installed set still has one deterministic order.
	root := walkBrowse(t, w.lib, BrowseQuery{Language: "", Limit: 4})
	outside := walkBrowse(t, w.lib, BrowseQuery{Language: "sv", Limit: 4})
	if len(root) != len(outside) {
		t.Fatalf("unknown language returned %d rows, want %d", len(outside), len(root))
	}
	for i := range root {
		if root[i].ID != outside[i].ID {
			t.Fatalf("unknown language order differs at %d", i)
		}
	}
}

func TestLibraryBrowseCountsAndIdentity(t *testing.T) {
	w := newListWorld(t, 0)
	all := browseOracleRows(t, w, 0)
	allLibrary := browseOracleRows(t, w, w.libs["All"])
	even := browseOracleRows(t, w, w.libs["Even"])
	for _, tc := range []struct {
		library LibraryID
		want    []browseOracle
	}{{0, all}, {w.libs["All"], allLibrary}, {w.libs["Even"], even}, {99, nil}} {
		page, err := w.lib.Browse(t.Context(), BrowseQuery{LibraryID: tc.library, Language: "en"})
		if err != nil {
			t.Fatalf("Browse library=%d: %v", tc.library, err)
		}
		if page.Total != int64(len(tc.want)) {
			t.Fatalf("library=%d total = %d, want %d", tc.library, page.Total, len(tc.want))
		}
		if page.Items == nil {
			t.Fatalf("library=%d has nil Items", tc.library)
		}
		if int64(len(page.Items)) != page.Total && page.Total <= 50 {
			t.Fatalf("library=%d returned %d rows for total %d", tc.library, len(page.Items), page.Total)
		}
	}
}

func TestLibraryBrowsePages(t *testing.T) {
	w := newListWorld(t, 7)
	all := browseOracleRows(t, w, 0)
	for _, limit := range []int{1, 2, 4, 50} {
		q := BrowseQuery{Language: "en", Limit: limit}
		var items []BrowseItem
		pageCount := 0
		for {
			pageCount++
			if pageCount > 1000 {
				t.Fatalf("limit=%d walk did not terminate", limit)
			}
			page, err := w.lib.Browse(t.Context(), q)
			if err != nil {
				t.Fatalf("Browse limit=%d: %v", limit, err)
			}
			if page.Total != int64(len(all)) {
				t.Fatalf("limit=%d page %d total = %d, want %d", limit, pageCount, page.Total, len(all))
			}
			if page.CollectionRevision < 1 {
				t.Fatalf("limit=%d has no collection revision", limit)
			}
			if len(page.Items) > limit {
				t.Fatalf("limit=%d page %d holds %d rows", limit, pageCount, len(page.Items))
			}
			items = append(items, page.Items...)
			if page.Next == nil {
				break
			}
			q.After = page.Next
		}
		if len(items) != len(all) {
			t.Fatalf("limit=%d walked %d rows, want %d", limit, len(items), len(all))
		}
		want := browseOracleOrder(t, all, "en", false)
		for i := range want {
			if items[i].ID != want[i].id {
				t.Fatalf("limit=%d row %d id = %d, want %d", limit, i, items[i].ID, want[i].id)
			}
		}
	}
}

func TestLibraryBrowsePrivacyAndSpine(t *testing.T) {
	w := newListWorld(t, 0)
	hidden := w.titles["tmdb:101"]
	unnamed := w.titles["tmdb:102"]
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(),
			`UPDATE title SET name = NULL, name_unavailable_reason = 'rights_unavailable' WHERE id = ?`, int64(hidden)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(),
			`UPDATE title SET metadata_id = NULL, identity_state = 'unresolved' WHERE id = ?`, int64(unnamed)); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(),
			`UPDATE title_rollup SET spine = 'F', spine_full = 1, spine_omitted = 0 WHERE title_id = ?`, int64(hidden))
		return err
	}); err != nil {
		t.Fatalf("seed withheld projections and spine: %v", err)
	}
	page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 20})
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	byID := map[TitleID]BrowseItem{}
	for _, item := range page.Items {
		byID[item.ID] = item
	}
	row := byID[hidden]
	if !row.NameUnavailable || row.Name != "" || row.NameUnavailableReason != "rights_unavailable" {
		t.Fatalf("withheld name row = %+v", row)
	}
	if row.MetadataID == "" || row.MetadataUnavailable {
		t.Fatalf("withheld name lost the independent identity: %+v", row)
	}
	if len(row.Spine.Marks) != 1 || row.Spine.FullCount != 1 || row.Spine.OmittedCount != 0 {
		t.Fatalf("spine = %+v", row.Spine)
	}
	if row.Spine.Marks[0].State != "on_disk" {
		t.Fatalf("spine state = %q", row.Spine.Marks[0].State)
	}
	if row.Spine.Marks[0].ID != fmt.Sprintf("slot:%d", row.SlotID) {
		t.Fatalf("spine mark id = %q, want the canonical slot id", row.Spine.Marks[0].ID)
	}
	row = byID[unnamed]
	if !row.MetadataUnavailable || row.MetadataID != "" {
		t.Fatalf("withheld identity row = %+v", row)
	}
	if row.Name == "" {
		t.Fatalf("independent name was withheld with the identity: %+v", row)
	}
}

func TestLibraryBrowseCursorContract(t *testing.T) {
	w := newListWorld(t, 3)
	first, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 1})
	if err != nil || first.Next == nil {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "ja", Limit: 1, After: first.Next}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a cursor of another language = %v, want invalid input", err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Limit: 1, After: &BrowseCursor{token: strings.Repeat("x", 10)}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a malformed cursor = %v, want invalid input", err)
	}
}
