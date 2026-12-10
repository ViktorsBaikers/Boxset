package library

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestLibraryQueryFeasibility is SPIKE-001's bounded, deterministic fixture:
// ten thousand titles across the mandatory scripts, one primary slot each. It
// proves the stored key order, the filtered count, the keyset continuation and
// the query plan before a schema or exposure claim, without timing credit.
func TestLibraryQueryFeasibility(t *testing.T) {
	if testing.Short() {
		t.Skip("the 10k-title feasibility fixture is not a short-test case")
	}
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	l := New(db)
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO library
			(name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES ('All', 1, 'en', 'en', 'HD-1080p')`)
		if err != nil {
			return err
		}
		libraryID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		scripts := []string{"アメリア", "서울", "北京", "Ялта", "America"}
		for i := range 10000 {
			name := fmt.Sprintf("Title %05d", i)
			if i < 10 {
				name = fmt.Sprintf("%s %02d", scripts[i%len(scripts)], i)
			}
			res, err := tx.ExecContext(t.Context(),
				`INSERT INTO title (metadata_id, kind, name) VALUES (?, 'movie', ?)`, fmt.Sprintf("tmdb:%d", i+1), name)
			if err != nil {
				return err
			}
			titleID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot
				(title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (?, 'movie', 'Movie', 'HD-1080p', 1, 'local', 1, 'en', 'en')`, titleID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_title (library_id, title_id) VALUES (?, ?)`, libraryID, titleID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, language := range []string{"en", "ja", "ko", "zh", "ru", "und"} {
		first, err := l.Browse(t.Context(), BrowseQuery{Language: language, Limit: 500})
		if err != nil {
			t.Fatalf("Browse %s: %v", language, err)
		}
		if first.Total != 10000 || len(first.Items) == 0 || len(first.Items) > 500 || first.ResolvedLanguage != language {
			t.Fatalf("%s first page: total=%d rows=%d language=%q", language, first.Total, len(first.Items), first.ResolvedLanguage)
		}
		if first.Next == nil {
			t.Fatalf("%s first page has no continuation", language)
		}
		second, err := l.Browse(t.Context(), BrowseQuery{Language: language, Limit: 500, After: first.Next})
		if err != nil {
			t.Fatalf("%s second page: %v", language, err)
		}
		if len(second.Items) == 0 || len(second.Items) > 500 {
			t.Fatalf("%s second page holds %d rows, want 1-500", language, len(second.Items))
		}
		seen := map[TitleID]bool{}
		for _, item := range first.Items {
			seen[item.ID] = true
		}
		for _, item := range second.Items {
			if seen[item.ID] {
				t.Fatalf("%s second page repeats title %d", language, item.ID)
			}
		}
	}

	// Cancellation before any partial page reaches the caller.
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	if _, err := l.Browse(ctx, BrowseQuery{Language: "en"}); err == nil {
		t.Fatal("a cancelled read returned a page")
	}

	// The production count and page statements use the stored key index and
	// never fall back to a TEMP B-TREE sort. These are the exact constants the
	// read executes, including both directions and both seek shapes.
	q := browseQuery{limit: 50, language: "en", sort: browseSortTitle}
	qDesc := q
	qDesc.desc = true
	for _, tc := range []struct {
		name      string
		query     string
		args      []any
		wantIndex bool
	}{
		{"total", qBrowseTotal, []any{"en", int64(0), ""}, false},
		{"page asc", browsePageSQL(q, false), []any{"en", int64(0), "", int64(51)}, true},
		{"page desc", browsePageSQL(qDesc, false), []any{"en", int64(0), "", int64(51)}, true},
		{"seek asc", browsePageSQL(q, true), []any{"en", int64(0), "", []byte("key"), int64(1), int64(0), int64(51)}, true},
		{"seek desc", browsePageSQL(qDesc, true), []any{"en", int64(0), "", []byte("key"), int64(1), int64(0), int64(51)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := explain(t, db, tc.query, tc.args...)
			found := false
			for _, line := range plan {
				if strings.Contains(line, "title_collation_page") {
					found = true
				}
				if strings.Contains(line, "TEMP B-TREE") {
					t.Fatalf("plan uses a temporary sort: %v", plan)
				}
			}
			if tc.wantIndex && !found {
				t.Fatalf("collation page plan = %v", plan)
			}
		})
	}
}

// explain returns the production statement's plan details.
func explain(t *testing.T, db *store.DB, query string, args ...any) []string {
	t.Helper()
	var plan []string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				return err
			}
			plan = append(plan, detail)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(plan) == 0 {
		t.Fatal("no query plan")
	}
	return plan
}
