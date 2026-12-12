package library

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// seedFilterWorld seeds four movies through the canonical add owner, then writes
// file/release/tag facts through their owning tables.

type BrowseItemSeed struct {
	TitleID TitleID
	SlotID  int64
}

func seedFilterWorld(t *testing.T) (*Library, LibraryID, []BrowseItemSeed) {
	t.Helper()
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	// Profile rows created so name order inverts id order: ZZZ gets the lower
	// id, AAA the higher. A sort by profile id and a sort by profile name
	// disagree, which is the point.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, name := range []string{"ZZZ-profile", "AAA-profile"} {
			if _, err := tx.ExecContext(t.Context(),
				`INSERT INTO profile (name, cutoff, size_min_mib, revision, created_at, updated_at) VALUES (?, 'bluray-1080p', 0, 1, 0, 0)`, name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type spec struct {
		tmdb     int64
		title    string
		year     *int
		profile  string
		mon      bool
		released string
	}
	y1999, y2001, y2020 := 1999, 2001, 2020
	specs := []spec{
		{601, "Alpha Movie", &y2001, "ZZZ-profile", true, "announced"},
		{602, "Beta Movie", &y1999, "AAA-profile", false, "released"},
		{603, "Gamma Movie", nil, "HD-1080p", true, "in_cinemas"},
		{604, "Delta Movie", &y2020, "HD-1080p", true, "released"},
	}
	var seeds []BrowseItemSeed
	for _, s := range specs {
		detail, err := l.AddMovie(t.Context(), AddMovieRequest{
			LibraryID: lib, Profile: s.profile, Monitored: s.mon,
			Facts: metadata.MovieFacts{TMDBID: s.tmdb, Title: s.title, Year: s.year},
		})
		if err != nil {
			t.Fatalf("AddMovie %s: %v", s.title, err)
		}
		seeds = append(seeds, BrowseItemSeed{TitleID: TitleID(detail.ID), SlotID: int64(detail.SlotID)})
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE movie_policy SET minimum_availability = ? WHERE title_id = ?`, s.released, detail.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// File facts on Alpha only; a cinema release date on Beta only.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(),
			`INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality, release_group)
			 VALUES (?, 'movies', 'Alpha Movie/alpha.mkv', 5000, 'bluray-1080p', 'GROUPA')`, seeds[0].SlotID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `UPDATE slot SET size_bytes = 5000 WHERE id = ?`, seeds[0].SlotID); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(),
			`INSERT INTO movie_release (title_id, release_type, moment, release_date) VALUES (?, 'cinema', 'known', '2020-05-01')`, seeds[1].TitleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Tag rows also invert id vs name order: ZZZ-tag created first.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var zzzID, aaaID int64
		for _, name := range []string{"ZZZ-tag", "AAA-tag"} {
			res, err := tx.ExecContext(t.Context(), `INSERT INTO tag (name, created_at) VALUES (?, 1)`, name)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if name == "ZZZ-tag" {
				zzzID = id
			} else {
				aaaID = id
			}
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (?, ?, 1)`, seeds[0].TitleID, zzzID); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (?, ?, 1)`, seeds[1].TitleID, aaaID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return l, lib, seeds
}

func browseFilter(t *testing.T, l *Library, lib LibraryID, filter, sort string, desc bool) []TitleID {
	t.Helper()
	page, err := l.Browse(t.Context(), BrowseQuery{
		LibraryID: lib, Language: "en", Filter: filter, Sort: sort, Desc: desc, Limit: 500,
	})
	if err != nil {
		t.Fatalf("Browse filter=%q sort=%q: %v", filter, sort, err)
	}
	ids := make([]TitleID, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	if int(page.Total) != len(ids) {
		t.Fatalf("total %d != %d rows for filter=%q", page.Total, len(ids), filter)
	}
	return ids
}

func pred(property, operator, value string) string {
	return fmt.Sprintf(`{"predicates":[{"property":%q,"operator":%q,"value":%s}]}`, property, operator, value)
}

func TestLibraryFilterMatrix(t *testing.T) {
	if len(MovieFilterProperties) != 33 || len(filterProperties) != 33 {
		t.Fatalf("properties = %d/%d, want 33", len(MovieFilterProperties), len(filterProperties))
	}
	if len(MovieSorts) != 26 || len(browseSorts) != 26 {
		t.Fatalf("sorts = %d/%d, want 26", len(MovieSorts), len(browseSorts))
	}
	for _, p := range MovieFilterProperties {
		if _, ok := filterProperties[p]; !ok {
			t.Fatalf("property %q missing from registry", p)
		}
	}
	for _, s := range MovieSorts {
		if _, ok := browseSorts[s]; !ok {
			t.Fatalf("sort %q missing from registry", s)
		}
	}
}

func TestLibraryFilter(t *testing.T) {
	l, lib, seeds := seedFilterWorld(t)
	alpha, beta, gamma, delta := seeds[0].TitleID, seeds[1].TitleID, seeds[2].TitleID, seeds[3].TitleID

	cases := []struct {
		name   string
		filter string
		want   []TitleID
	}{
		{"year gte", pred("year", "gte", "2000"), []TitleID{alpha, delta}},
		{"year unknown excluded by neq", pred("year", "neq", "2001"), []TitleID{beta, delta}},
		{"monitored is false", pred("monitored", "is", "false"), []TitleID{beta}},
		{"title contains", pred("title", "contains", `"Movie"`), []TitleID{alpha, beta, gamma, delta}},
		{"title starts-with", pred("title", "starts-with", `"Alpha"`), []TitleID{alpha}},
		{"profile equal", pred("quality-profile", "equal", `"AAA-profile"`), []TitleID{beta}},
		{"minimum-availability is", pred("minimum-availability", "is", `"released"`), []TitleID{beta, delta}},
		{"minimum-availability is-not", pred("minimum-availability", "is-not", `"released"`), []TitleID{alpha, gamma}},
		{"size gt zero is the filed movie", pred("size", "gt", "0"), []TitleID{alpha}},
		{"release-groups contains", pred("release-groups", "contains", `"GROUPA"`), []TitleID{alpha}},
		{"file-qualities contains", pred("file-qualities", "contains", `"bluray-1080p"`), []TitleID{alpha}},
		{"cinemas before", pred("cinemas", "before", `"2021-01-01"`), []TitleID{beta}},
		{"path contains", pred("path", "contains", `"Alpha"`), []TitleID{alpha}},
		{"tags contains keeps id semantics", pred("tags", "contains", "2"), nil}, // placeholder replaced below
		{"unknown rating stays unknown", pred("tmdb-rating", "gte", "0"), nil},
		{"unknown rating negation stays unknown", pred("tmdb-rating", "neq", "5"), nil},
		{"unknown genres stays unknown", pred("genres", "does-not-contain", `"Drama"`), nil},
		{"unknown bool stays unknown", pred("considered-available", "is", "true"), nil},
	}
	// Tag ids: ZZZ-tag was created first (lowest id). Resolve Alpha's tag id.
	var alphaTagID int64
	if err := l.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT tag_id FROM library_tag WHERE title_id = ?`, alpha).Scan(&alphaTagID)
	}); err != nil {
		t.Fatal(err)
	}
	for i := range cases {
		if cases[i].name == "tags contains keeps id semantics" {
			cases[i].want = []TitleID{alpha}
			cases[i].filter = pred("tags", "contains", fmt.Sprint(alphaTagID))
		}
		if cases[i].name == "tags does-not-contain includes known-empty" {
			cases[i].want = []TitleID{beta, gamma, delta}
		}
	}
	cases = append(cases, struct {
		name   string
		filter string
		want   []TitleID
	}{"tags does-not-contain includes known-empty", pred("tags", "does-not-contain", fmt.Sprint(alphaTagID)), []TitleID{beta, gamma, delta}})

	for _, tc := range cases {
		got := browseFilter(t, l, lib, tc.filter, "title", false)
		wantSet := map[TitleID]bool{}
		for _, id := range tc.want {
			wantSet[id] = true
		}
		if len(got) != len(wantSet) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		for _, id := range got {
			if !wantSet[id] {
				t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	}

	invalid := []string{
		pred("nope", "eq", "1"),
		pred("monitored", "eq", "true"),
		pred("year", "contains", `"x"`),
		pred("tmdb-rating", "gte", "11"),
		pred("rotten-tomatoes-rating", "gte", "101"),
		pred("cinemas", "before", `"May 2020"`),
		pred("minimum-availability", "is", `"bogus"`),
		pred("tags", "contains", `"ZZZ-tag"`), // tag filters take ids, not names
		`{"predicates":[]}`,
		`{"predicates":[` + strings.Repeat(pred("year", "eq", "2000")[18:len(pred("year", "eq", "2000"))-2]+",", 65) + `{"property":"year","operator":"eq","value":2000}]}`,
		strings.Repeat("x", 16385),
	}
	for _, f := range invalid {
		if _, err := l.Browse(t.Context(), BrowseQuery{LibraryID: lib, Language: "en", Filter: f}); err == nil {
			t.Fatalf("filter %q accepted, want invalid", f[:min(60, len(f))])
		}
	}
}

func TestLibrarySort(t *testing.T) {
	l, lib, seeds := seedFilterWorld(t)
	alpha, beta, gamma, delta := seeds[0].TitleID, seeds[1].TitleID, seeds[2].TitleID, seeds[3].TitleID

	assertOrder := func(sort string, desc bool, want []TitleID) {
		t.Helper()
		got := browseFilter(t, l, lib, "", sort, desc)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("sort %s desc=%v: got %v want %v", sort, desc, got, want)
		}
	}

	// Unknown year (Gamma) is last in both directions.
	assertOrder("year", false, []TitleID{beta, alpha, delta, gamma})
	assertOrder("year", true, []TitleID{delta, alpha, beta, gamma})
	// Profile sort uses names: AAA-profile (Beta) before ZZZ-profile (Alpha),
	// although ZZZ-profile has the lower profile id.
	assertOrder("quality-profile", false, []TitleID{beta, gamma, delta, alpha})
	// Tag sort uses names: AAA-tag (Beta) before ZZZ-tag (Alpha); untagged
	// known-empty vectors sort after both by empty string? No: empty vector
	// is the smallest, so Gamma/Delta (known empty) lead, then Beta, Alpha.
	assertOrder("tags", false, []TitleID{gamma, delta, beta, alpha})
	// Monitored asc: unmonitored first.
	assertOrder("monitored", false, []TitleID{beta, alpha, gamma, delta})
	// Added asc follows enrollment order.
	assertOrder("added", false, []TitleID{alpha, beta, gamma, delta})
	// Unknown sort keys keep canonical id order (all unknown for studio).
	assertOrder("studio", false, []TitleID{alpha, beta, gamma, delta})
	assertOrder("studio", true, []TitleID{delta, gamma, beta, alpha})

	// A keyset walk over a sort with an unknown tail terminates without
	// repeating a row, including across the null boundary.
	var walked []TitleID
	var after *BrowseCursor
	for range 10 {
		page, err := l.Browse(t.Context(), BrowseQuery{
			LibraryID: lib, Language: "en", Sort: "year", Limit: 1, After: after,
		})
		if err != nil {
			t.Fatalf("year walk: %v", err)
		}
		for _, item := range page.Items {
			walked = append(walked, item.ID)
		}
		if page.Next == nil {
			break
		}
		after = page.Next
	}
	if fmt.Sprint(walked) != fmt.Sprint([]TitleID{beta, alpha, delta, gamma}) {
		t.Fatalf("year walk = %v", walked)
	}

	// A cursor issued under one sort is invalid under another.
	first, err := l.Browse(t.Context(), BrowseQuery{LibraryID: lib, Language: "en", Sort: "year", Limit: 1})
	if err != nil || first.Next == nil {
		t.Fatalf("first year page: %v next=%v", err, first.Next != nil)
	}
	if _, err := l.Browse(t.Context(), BrowseQuery{
		LibraryID: lib, Language: "en", Sort: "title", Limit: 1, After: first.Next,
	}); err == nil {
		t.Fatal("year cursor accepted under title sort")
	}
	// A filtered cursor is invalid without the filter.
	filtered, err := l.Browse(t.Context(), BrowseQuery{
		LibraryID: lib, Language: "en", Sort: "year", Limit: 1,
		Filter: pred("monitored", "is", "true"),
	})
	if err != nil || filtered.Next == nil {
		t.Fatalf("filtered page: %v", err)
	}
	if _, err := l.Browse(t.Context(), BrowseQuery{
		LibraryID: lib, Language: "en", Sort: "year", Limit: 1, After: filtered.Next,
	}); err == nil {
		t.Fatal("filtered cursor accepted without the filter")
	}
}
