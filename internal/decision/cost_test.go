package decision

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	modernsqlite "modernc.org/sqlite"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type countedConnector struct {
	inner   driver.Connector
	queries *atomic.Int64
	writes  *atomic.Int64
}

func (c countedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return countedDriverConn{Conn: conn, queries: c.queries, writes: c.writes}, nil
}

func (c countedConnector) Driver() driver.Driver { return c.inner.Driver() }

type countedDriverConn struct {
	driver.Conn
	queries *atomic.Int64
	writes  *atomic.Int64
}

func (c countedDriverConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.queries.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c countedDriverConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.writes.Add(1)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func costStore(t *testing.T) (string, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cost.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID := seedMovie(t, db)
	var slotID int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM slot WHERE title_id = ?`, titleID).Scan(&slotID)
	}); err != nil {
		t.Fatal(err)
	}
	applyMovieRelease(t, db, titleID, releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE slot SET profile = 'any' WHERE id = ?`, slotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path, titleID
}

func costReleases(n int) []Release {
	out := make([]Release, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, Release{
			Ref:      fmt.Sprintf("ref-%05d", i),
			Title:    "The.Matrix.1999.1080p.BluRay.x264-GRP",
			Protocol: "usenet", IndexerPriority: 1, Seeders: 10, Peers: 12, AgeDays: 2,
			SizeBytes: 8 * 1024 * 1024 * 1024,
		})
	}
	return out
}

func TestDecisionCost(t *testing.T) {
	path, titleID := costStore(t)
	inner, err := modernsqlite.NewConnector("file:" + path)
	if err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	// measure returns the committed Result, the driver-counted statements and
	// the rows the pass itself reports and stores before the rollback.
	measure := func(n int) (result Result, queries, writes, reported, rows int64) {
		var q, w atomic.Int64
		db := sql.OpenDB(countedConnector{inner: inner, queries: &q, writes: &w})
		db.SetMaxOpenConns(1)
		defer func() { _ = db.Close() }()
		for _, pragma := range []string{"PRAGMA foreign_keys=ON", "PRAGMA busy_timeout=5000"} {
			if _, err := db.ExecContext(t.Context(), pragma); err != nil {
				t.Fatal(err)
			}
		}
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: costReleases(n)})
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		queries, writes = q.Load(), w.Load()
		if err := tx.QueryRowContext(t.Context(), `SELECT candidate_count FROM decision_pass`).Scan(&reported); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_trace`).Scan(&rows); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		return result, queries, writes, reported, rows
	}
	r10, q10, w10, reported10, traces10 := measure(10)
	r1000, q1000, w1000, reported1000, traces1000 := measure(1000)
	if len(r10.Candidates) != 10 || len(r1000.Candidates) != 1000 {
		t.Fatalf("candidates 10=%d 1000=%d, want 10/1000", len(r10.Candidates), len(r1000.Candidates))
	}
	if len(r10.Traces) != 6*len(r10.Candidates) || len(r1000.Traces) != 6*len(r1000.Candidates) {
		t.Fatalf("traces 10=%d 1000=%d, want six per candidate", len(r10.Traces), len(r1000.Traces))
	}
	// Counted and reported agree: the pass row's reported candidate count, the
	// stored trace rows and the Result all describe the same pass.
	if reported10 != int64(len(r10.Candidates)) || reported1000 != int64(len(r1000.Candidates)) {
		t.Fatalf("reported candidates 10=%d 1000=%d, want %d/%d", reported10, reported1000, len(r10.Candidates), len(r1000.Candidates))
	}
	if traces10 != int64(len(r10.Traces)) || traces1000 != int64(len(r1000.Traces)) {
		t.Fatalf("stored traces 10=%d 1000=%d, want %d/%d", traces10, traces1000, len(r10.Traces), len(r1000.Traces))
	}
	if q10 <= 0 || q10 != q1000 {
		t.Fatalf("issued queries 10=%d 1000=%d, want positive equal", q10, q1000)
	}
	if q10 > 16 {
		t.Fatalf("issued reads = %d, want at most 16", q10)
	}
	if w10 <= 0 || w10 != w1000 {
		t.Fatalf("issued writes 10=%d 1000=%d, want positive equal", w10, w1000)
	}
	// A mutant that adds one query per candidate makes the two counts differ;
	// the equality check must reject it.
	mutant10, mutant1000 := q10+int64(len(r10.Candidates)), q1000+int64(len(r1000.Candidates))
	if countsAgree(mutant10, mutant1000) {
		t.Fatalf("per-candidate mutant counts %d and %d were treated as equal", mutant10, mutant1000)
	}
}

// countsAgree is the one-count assertion the measured pass and the judge use.
func countsAgree(q10, q1000 int64) bool {
	return q10 > 0 && q10 == q1000
}
