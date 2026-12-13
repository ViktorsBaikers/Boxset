package compat_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

type indexerWorld struct {
	db         *store.DB
	run        compat.PersonaTx
	sourceURL  string
	externalID string
}

func (w indexerWorld) tx(ctx context.Context, fn func(*storedb.Queries) error) error {
	return w.db.Write(ctx, func(tx *sql.Tx) error { return fn(storedb.New(tx)) })
}

func newIndexerWorld(t *testing.T) indexerWorld {
	t.Helper()
	db := compatFixture(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, p := range [][2]string{{"movie-1080p", "hd"}, {"movie-4k", "uhd"}} {
			if _, err := tx.ExecContext(t.Context(),
				`INSERT INTO persona (key, slot_key) VALUES (?, ?)`, p[0], p[1]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := indexerWorld{
		db: db, sourceURL: "https://prowlarr.example.test", externalID: "7",
	}
	w.run = w.tx
	return w
}

func (w indexerWorld) push(t *testing.T, fields string, forceSave bool) compat.IndexerSnapshot {
	t.Helper()
	s, err := compat.PushIndexer(t.Context(), w.run, compat.IndexerPush{
		SourceURL: w.sourceURL, ExternalID: w.externalID,
		Fields: json.RawMessage(fields), ForceSave: forceSave,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (w indexerWorld) pull(t *testing.T) compat.IndexerSnapshot {
	t.Helper()
	s, err := compat.PullIndexer(t.Context(), w.run, w.sourceURL, w.externalID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fieldString(t *testing.T, fields json.RawMessage, key string) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(fields, &m); err != nil {
		t.Fatal(err)
	}
	raw, ok := m[key]
	if !ok {
		t.Fatalf("fields missing %q: %s", key, fields)
	}
	return string(raw)
}

func TestCompatAC008IndexerPushPull(t *testing.T) {
	w := newIndexerWorld(t)

	// First push: unknown fields and versioned/schema keys round-trip
	// verbatim; categories recorded.
	first := w.push(t, `{"baseUrl":"https://idx.example.test","categories":[2000,3000],`+
		`"animeCategories":[5070],"schemaVersion":3,"x-custom":{"deep":[1,{"k":"v"}]}}`, false)
	if first.ID <= 0 || first.WireID <= 0 || first.Revision != 1 {
		t.Fatalf("first push = %+v, want id/wire/revision 1", first)
	}
	if !slices.Equal(first.Categories, []int64{2000, 3000}) ||
		!slices.Equal(first.AnimeCategories, []int64{5070}) {
		t.Fatalf("first push categories = %v/%v", first.Categories, first.AnimeCategories)
	}
	if got := fieldString(t, first.Fields, "x-custom"); got != `{"deep":[1,{"k":"v"}]}` {
		t.Fatalf("unknown field round-trip = %s", got)
	}

	// Second push, same sourceURL/id through the other persona's
	// world: one shared identity, categories union, prior unknown
	// fields preserved, new fields land.
	second := w.push(t, `{"baseUrl":"https://idx.example.test","categories":[3000,4000],`+
		`"apiKey":"rotated"}`, false)
	if second.ID != first.ID || second.WireID != first.WireID {
		t.Fatalf("shared identity changed: first %+v second %+v", first, second)
	}
	if second.Revision != 2 {
		t.Fatalf("second push revision = %d, want 2", second.Revision)
	}
	if !slices.Equal(second.Categories, []int64{2000, 3000, 4000}) {
		t.Fatalf("canonical category union = %v, want [2000 3000 4000]", second.Categories)
	}
	if !slices.Equal(second.AnimeCategories, []int64{5070}) {
		t.Fatalf("anime categories dropped: %v", second.AnimeCategories)
	}
	if got := fieldString(t, second.Fields, "x-custom"); got != `{"deep":[1,{"k":"v"}]}` {
		t.Fatalf("unknown field dropped on second push: %s", got)
	}
	if got := fieldString(t, second.Fields, "apiKey"); got != `"rotated"` {
		t.Fatalf("pushed field missing: %s", got)
	}

	// Native pull deduplicates against push: repeated pulls return
	// the same row/revision and create no second poller row.
	for i := range 3 {
		got := w.pull(t)
		if got.ID != first.ID || got.WireID != first.WireID || got.Revision != 2 {
			t.Fatalf("repeat pull %d = %+v, want shared row rev 2", i, got)
		}
	}
	var rows int
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT count(*) FROM compat_indexer WHERE source_url = ? AND external_id = ?`,
			w.sourceURL, w.externalID).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("compat_indexer rows for identity = %d, want exactly 1 (no duplicate poller)", rows)
	}

	// Identical re-push without forceSave is a no-op; forceSave
	// writes and bumps the revision even when unchanged.
	noop := w.push(t, `{"baseUrl":"https://idx.example.test","categories":[2000,3000,4000],`+
		`"animeCategories":[5070],"schemaVersion":3,"x-custom":{"deep":[1,{"k":"v"}]},`+
		`"apiKey":"rotated"}`, false)
	if noop.Revision != 2 {
		t.Fatalf("identical push revision = %d, want unchanged 2", noop.Revision)
	}
	forced := w.push(t, `{"baseUrl":"https://idx.example.test","categories":[2000,3000,4000],`+
		`"animeCategories":[5070],"schemaVersion":3,"x-custom":{"deep":[1,{"k":"v"}]},`+
		`"apiKey":"rotated"}`, true)
	if forced.Revision != 3 || forced.ID != first.ID {
		t.Fatalf("forceSave push = %+v, want rev 3 same id", forced)
	}

	// A different external id is a different shared identity.
	other, err := compat.PushIndexer(t.Context(), w.run, compat.IndexerPush{
		SourceURL: w.sourceURL, ExternalID: "8",
		Fields: json.RawMessage(`{"baseUrl":"https://other.example.test"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == first.ID || other.WireID == first.WireID {
		t.Fatalf("distinct identity reused row: %+v vs %+v", other, first)
	}

	// Persona GET view: resolved persona exposes the shared snapshot
	// with its slot key; unknown persona/indexer refuse.
	view, err := compat.PersonaIndexerView(t.Context(), w.run, "movie-4k", w.sourceURL, w.externalID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Persona != "movie-4k" || view.SlotKey != "uhd" ||
		view.Indexer.ID != first.ID || view.Indexer.WireID != first.WireID ||
		!slices.Equal(view.Indexer.Categories, []int64{2000, 3000, 4000}) {
		t.Fatalf("persona view = %+v", view)
	}
	if _, err := compat.PersonaIndexerView(t.Context(), w.run, "nope", w.sourceURL, w.externalID); !errors.Is(err, compat.ErrPersonaUnknown) {
		t.Fatalf("unknown persona view err = %v, want persona-unknown", err)
	}
	if _, err := compat.PullIndexer(t.Context(), w.run, w.sourceURL, "absent"); !errors.Is(err, compat.ErrIndexerUnknown) {
		t.Fatalf("unknown pull err = %v, want indexer-unknown", err)
	}

	// Persona DELETE drops only that persona's membership: seed a
	// membership for each persona, delete one, and the shared row
	// plus the other persona's membership survive intact.
	for _, persona := range []string{"movie-4k", "movie-1080p"} {
		if err := w.run(t.Context(), func(q *storedb.Queries) error {
			_, err := q.UpsertCompatIndexerMembership(t.Context(), storedb.UpsertCompatIndexerMembershipParams{
				PersonaKey: persona, IndexerID: first.ID, CreatedAt: 1,
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	membershipCount := func(persona string) int {
		var n int
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(),
				`SELECT count(*) FROM compat_indexer_membership WHERE persona_key = ? AND indexer_id = ?`,
				persona, first.ID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if membershipCount("movie-4k") != 1 || membershipCount("movie-1080p") != 1 {
		t.Fatalf("seeded memberships = 4k:%d 1080p:%d, want 1/1",
			membershipCount("movie-4k"), membershipCount("movie-1080p"))
	}
	if err := compat.DeleteIndexerMembership(t.Context(), w.run, "movie-4k", w.sourceURL, w.externalID); err != nil {
		t.Fatal(err)
	}
	if got := membershipCount("movie-4k"); got != 0 {
		t.Fatalf("deleted persona memberships = %d, want 0", got)
	}
	if got := membershipCount("movie-1080p"); got != 1 {
		t.Fatalf("surviving persona memberships = %d, want 1", got)
	}
	if got := w.pull(t); got.ID != first.ID || got.Revision != 3 {
		t.Fatalf("persona delete damaged shared indexer: %+v", got)
	}
	// Repeat delete is a no-op; unknown persona/indexer refuse.
	if err := compat.DeleteIndexerMembership(t.Context(), w.run, "movie-4k", w.sourceURL, w.externalID); err != nil {
		t.Fatalf("repeat delete err = %v, want nil", err)
	}
	if err := compat.DeleteIndexerMembership(t.Context(), w.run, "nope", w.sourceURL, w.externalID); !errors.Is(err, compat.ErrPersonaUnknown) {
		t.Fatalf("unknown persona delete err = %v, want persona-unknown", err)
	}
	if err := compat.DeleteIndexerMembership(t.Context(), w.run, "movie-1080p", w.sourceURL, "absent"); !errors.Is(err, compat.ErrIndexerUnknown) {
		t.Fatalf("unknown indexer delete err = %v, want indexer-unknown", err)
	}

	// Invalid pushes refuse and create nothing.
	for _, bad := range []compat.IndexerPush{
		{SourceURL: "", ExternalID: "9", Fields: json.RawMessage(`{}`)},
		{SourceURL: w.sourceURL, ExternalID: "", Fields: json.RawMessage(`{}`)},
		{SourceURL: w.sourceURL, ExternalID: "9", Fields: json.RawMessage(`[1,2]`)},
		{SourceURL: w.sourceURL, ExternalID: "9", Fields: json.RawMessage(`{"categories":["x"]}`)},
	} {
		if _, err := compat.PushIndexer(t.Context(), w.run, bad); !errors.Is(err, compat.ErrIndexerInvalid) {
			t.Fatalf("invalid push %+v err = %v, want indexer-invalid", bad, err)
		}
	}
	if _, err := compat.PullIndexer(t.Context(), w.run, w.sourceURL, "9"); !errors.Is(err, compat.ErrIndexerUnknown) {
		t.Fatalf("invalid push created a row: err = %v", err)
	}
}

func TestCompatIndexerWireRefusalAfterAuth(t *testing.T) {
	w := newIndexerWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	// Evidenced blocker: the finite manifest carries no indexer
	// record (HZN-001 open), so no indexer DTO/status may be guessed.
	for _, rec := range svc.Records() {
		if strings.Contains(rec.Path, "indexer") {
			t.Fatalf("manifest unexpectedly carries an indexer record: %+v", rec)
		}
	}
	records := svc.Resolve("GET", "/api/v3/system/status")
	_, raw := issue(t, w.db, "owner", "admin")
	a, err := verify(t, w.db, raw)
	if err != nil {
		t.Fatal(err)
	}
	var refusal error
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		refusal = svc.IndexerWireRefusal(t.Context(), q, a, records)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001)", refusal)
	}
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := compat.RevokeCompatKey(t.Context(), storedb.New(tx), raw, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		refusal = svc.IndexerWireRefusal(t.Context(), q, a, records)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked authority refusal = %v, want invalid key", refusal)
	}
}
