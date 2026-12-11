package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func failedObservation(reason string) []client.ItemObservation {
	return []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}, Name: "Dune 2021 1080p",
		SizeBytes: 100, State: client.ItemFailed, Reason: reason,
	}}
}

func TestBlocklistFailedDownload(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(3000, 0) }
	var searched []string
	machine.Search = func(_ context.Context, sourceID int64, query string) error {
		if sourceID != 1 {
			t.Fatalf("search source = %d", sourceID)
		}
		searched = append(searched, query)
		return nil
	}
	machine.Failure = FailurePolicy{ReSearch: true}

	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 1 || len(report.Failures) != 1 {
		t.Fatalf("report = %+v", report)
	}
	failure := report.Failures[0]
	if !failure.Strike || failure.ReSearch != true || !failure.Searched {
		t.Fatalf("failure = %+v", failure)
	}
	if len(searched) != 1 || searched[0] != "Dune" {
		t.Fatalf("searched = %q", searched)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var title, protocol, indexer, reason, origin, state string
		var createdAt int64
		if err := tx.QueryRowContext(ctx, `SELECT title, protocol, indexer, reason, origin, state, created_at
			FROM blocklist WHERE release_key = 'rel-1'`).Scan(&title, &protocol, &indexer, &reason, &origin, &state, &createdAt); err != nil {
			return err
		}
		if title != "Dune" || protocol != "torrent" || indexer != "News" || reason != "stalledDL" ||
			origin != BlocklistNative || state != BlocklistActive || createdAt != 3000 {
			t.Fatalf("strike = %q %q %q %q %q %q %d", title, protocol, indexer, reason, origin, state, createdAt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestBlocklistResearchInlineClaimBlocksRuntime proves the inline send claims
// the durable intent first: a scheduled claim during the send finds no queued
// row, so the one bounded search is not sent twice.
func TestBlocklistResearchInlineClaimBlocksRuntime(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(3500, 0) }
	machine.Failure = FailurePolicy{ReSearch: true}
	var searches, runtimeClaims int
	machine.Search = func(ctx context.Context, sourceID int64, query string) error {
		searches++
		// The runtime sweeps while the inline send is in flight.
		_, claimed, err := f.db.ClaimJob(ctx, store.JobBackground, "runtime", 3500)
		if err != nil {
			return err
		}
		if claimed {
			runtimeClaims++
		}
		return nil
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	failure := report.Failures[0]
	if searches != 1 || runtimeClaims != 0 || !failure.Searched {
		t.Fatalf("searches=%d runtimeClaims=%d failure=%+v", searches, runtimeClaims, failure)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state string
		var attempts int64
		if err := tx.QueryRowContext(ctx, `SELECT state, attempts FROM job WHERE id = ?`, failure.IntentID).
			Scan(&state, &attempts); err != nil {
			return err
		}
		if state != store.JobSucceeded || attempts != 1 {
			t.Fatalf("claimed intent = %s attempts=%d", state, attempts)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBlocklistSkipFlagAndLocalFailures(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(4000, 0) }
	var searches int
	machine.Search = func(context.Context, int64, string) error {
		searches++
		return nil
	}
	machine.Failure = FailurePolicy{ReSearch: true}

	// The owner chose to keep failed downloads: the configured re-search is
	// skipped but the release failure is still recorded.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE client_config SET remove_failed_downloads = 0 WHERE id = 'cinema'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failures) != 1 || report.Failures[0].ReSearch || report.Failures[0].Searched || searches != 0 {
		t.Fatalf("skip report = %+v searches=%d", report.Failures, searches)
	}
	if !report.Failures[0].Strike {
		t.Fatal("a skip flag suppressed the release strike")
	}

	// A local refusal is retained on the item and its outcomes, never as a
	// release strike and never as a re-search.
	local, err := machine.RecordFailure(ctx, "cinema", "item-1", "local_space", FailurePolicy{ReSearch: true})
	if err != nil {
		t.Fatal(err)
	}
	if local.Strike || local.ReSearch || searches != 0 {
		t.Fatalf("local failure = %+v searches=%d", local, searches)
	}
}

func TestBlocklistImportedSourceOnly(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	profile := &HistoryProfileBinding{
		ID: "dictionary-1", Revision: 1, Family: "movie", Representation: "newznab", ContractDigest: "profile-digest",
	}
	input := ImportBlocklistInput{
		Observation: ImportedBlocklistObservation{
			Origin:  ImportedOrigin{Source: "old-instance", SourceID: "row-1"},
			Profile: profile, TitleSourceID: "title-9", Reason: "imported_rejection",
			Facts: ImportedReleaseFacts{Title: "The Matrix", Protocol: "usenet", IndexerName: "Old Indexer"},
		},
		TitleID: new(int64(1)),
		Recheck: func(context.Context, *sql.Tx) error { return nil },
	}
	var first, again int64
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		entry, err := ImportBlocklist(ctx, tx, input)
		if err != nil {
			return err
		}
		first = entry.ID
		if entry.Indexer != "" {
			t.Fatalf("imported row fabricated a configured indexer: %q", entry.Indexer)
		}
		if entry.SourceHeader == "" || entry.ImportedMaterial == "" {
			t.Fatalf("imported row lost its material or profile: %+v", entry)
		}
		againEntry, err := ImportBlocklist(ctx, tx, input)
		if err != nil {
			return err
		}
		again = againEntry.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatalf("replay created a second row: %d then %d", first, again)
	}

	changed := input
	changed.Observation.Facts.IndexerName = "Renamed Indexer"
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := ImportBlocklist(ctx, tx, changed)
		return err
	}); !errors.Is(err, ErrBlocklistConflict) {
		t.Fatalf("changed material replay = %v, want conflict", err)
	}

	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return RemoveBlocklistImported(ctx, tx, first)
	}); err != nil {
		t.Fatal(err)
	}
	// The removed identity stays readable and never reactivates on replay; the
	// ordinary page no longer counts it.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		entry, err := ReadImportedBlocklist(ctx, tx, "12:old-instancerow-1")
		if err != nil {
			return err
		}
		if entry.State != BlocklistRemoved {
			t.Fatalf("removed row state = %q", entry.State)
		}
		replayed, err := ImportBlocklist(ctx, tx, input)
		if err != nil {
			return err
		}
		if replayed.State != BlocklistRemoved {
			t.Fatalf("replay revived row to %q", replayed.State)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		page, total, _, err := ListBlocklist(ctx, tx, 0, 50)
		if err != nil {
			return err
		}
		if total != 0 || len(page) != 0 {
			t.Fatalf("removed imported row stayed in active pages: %+v total=%d", page, total)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBlocklistReSearchIntentResumesAtStart(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(5000, 0) }
	machine.Failure = FailurePolicy{ReSearch: true}
	// No inline searcher: the committed intent is left for the start reconciler.

	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failures) != 1 {
		t.Fatalf("failures = %+v", report.Failures)
	}
	failure := report.Failures[0]
	if !failure.Strike || !failure.ReSearch || failure.Searched || failure.IntentID == 0 {
		t.Fatalf("failure intent = %+v", failure)
	}
	jobID := failure.IntentID
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state, kind string
		if err := tx.QueryRowContext(ctx, `SELECT state, kind FROM job WHERE id = ?`, jobID).Scan(&state, &kind); err != nil {
			return err
		}
		if state != store.JobQueued || kind != KindResearch {
			t.Fatalf("intent row = %s %s", state, kind)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The process dies after the failure commit and before the search.
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, f.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	restarted := NewMachine(db)
	restarted.Now = func() time.Time { return time.Unix(5001, 0) }
	var mu sync.Mutex
	var searched []string
	searchCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(searched)
	}
	restarted.Search = func(_ context.Context, sourceID int64, query string) error {
		if sourceID != 1 || query != "Dune" {
			return ErrFailureInvalid
		}
		mu.Lock()
		searched = append(searched, query)
		mu.Unlock()
		return nil
	}
	runtime, err := jobs.New(db, jobs.Config{
		Now: func() time.Time { return time.Unix(5001, 0) },
		Log: func(string, ...any) {},
	}, []jobs.Handler{ResearchHandler(restarted)})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runtime.Stop(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for searchCount() == 0 && time.Now().Before(deadline) {
		runtime.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if searchCount() != 1 {
		t.Fatalf("start reconciler searches = %d", searchCount())
	}
	// The search returns before the runtime writes the succeeded state, so
	// poll the durable row instead of reading it once.
	var state, reason string
	for {
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT state, coalesce(reason_code, '') FROM job WHERE id = ?`, jobID).Scan(&state, &reason)
		}); err != nil {
			t.Fatal(err)
		}
		if state == store.JobSucceeded && reason == "research_complete" {
			break
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state != store.JobSucceeded || reason != "research_complete" {
		t.Fatalf("completed intent = %s/%s", state, reason)
	}
	if searchCount() != 1 {
		t.Fatalf("start reconciler searches = %d", searchCount())
	}
}

func TestBlocklistSearchFailureSurfaces(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(6000, 0) }
	machine.Failure = FailurePolicy{ReSearch: true}
	machine.Search = func(context.Context, int64, string) error {
		return errors.New("search refused")
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	failure := report.Failures[0]
	if failure.Searched || failure.SearchError != "search_failed" {
		t.Fatalf("search failure = %+v", failure)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state, reason string
		if err := tx.QueryRowContext(ctx, `SELECT state, coalesce(reason_code, '') FROM job WHERE id = ?`, failure.IntentID).Scan(&state, &reason); err != nil {
			return err
		}
		if state != store.JobFailed || reason != "search_failed" {
			t.Fatalf("failed intent = %s/%s", state, reason)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestImportedRemovalIdentity proves only a removed imported row is a current
// policy removal; a native or active row is never treated as one.
func TestImportedRemovalIdentity(t *testing.T) {
	if !ImportedRemovalIdentity(BlocklistEntry{Origin: BlocklistImported, State: BlocklistRemoved}) {
		t.Fatal("a removed imported row was not a removal")
	}
	for _, entry := range []BlocklistEntry{
		{Origin: BlocklistImported, State: BlocklistActive},
		{Origin: BlocklistNative, State: BlocklistRemoved},
	} {
		if ImportedRemovalIdentity(entry) {
			t.Fatalf("row %+v was treated as a current removal", entry)
		}
	}
}

// TestQualifyImportedBlocklist proves the imported qualifier separates usable
// rows from retained-but-unusable and native ones without inventing a match.
func TestQualifyImportedBlocklist(t *testing.T) {
	usable := BlocklistEntry{
		ReleaseKey: "imported:old:1", Title: "The Matrix", Reason: "imported_rejection",
		Protocol: "usenet", Origin: BlocklistImported, State: BlocklistActive,
		ImportedIdentity: "old:1", ImportedMaterial: "material", ImportedResult: "accepted",
		SourceHeader: `{"profile":"dictionary-1"}`,
	}
	cases := []struct {
		name  string
		entry BlocklistEntry
		want  string
	}{
		{"native", BlocklistEntry{Origin: BlocklistNative, State: BlocklistActive}, "native"},
		{"removed", BlocklistEntry{Origin: BlocklistImported, State: BlocklistRemoved}, "removed"},
		{"unknown protocol", BlocklistEntry{Origin: BlocklistImported, State: BlocklistActive, Protocol: "other"}, "unknown"},
		{"unsupported header", BlocklistEntry{Origin: BlocklistImported, State: BlocklistActive, Protocol: "usenet"}, "unsupported"},
		{"usable", usable, "usable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := QualifyImportedBlocklist(tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("qualify = %q, want %q", got, tc.want)
			}
		})
	}
	invalid := usable
	invalid.ImportedMaterial = ""
	if _, err := QualifyImportedBlocklist(invalid); !errors.Is(err, ErrBlocklistInvalid) {
		t.Fatalf("incomplete usable row = %v", err)
	}
}

func TestImportedReplayComparesCompleteClosure(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	input := ImportBlocklistInput{
		Observation: ImportedBlocklistObservation{
			Origin:        ImportedOrigin{Source: "old-instance", SourceID: "row-9"},
			TitleSourceID: "title-9", Reason: "imported_rejection",
			Facts: ImportedReleaseFacts{Title: "The Matrix", Protocol: "usenet"},
		},
		TitleID: new(int64(1)),
		Recheck: func(context.Context, *sql.Tx) error { return nil },
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := ImportBlocklist(ctx, tx, input)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The material is unchanged; only the accepted title relationship changed.
	changed := input
	changed.TitleID = new(int64(2))
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := ImportBlocklist(ctx, tx, changed)
		return err
	}); !errors.Is(err, ErrBlocklistConflict) {
		t.Fatalf("changed title replay = %v, want conflict", err)
	}
}

func TestImportedIdentityIsUnambiguous(t *testing.T) {
	first, err := ImportedBlocklistIdentity(ImportedOrigin{Source: "a:b", SourceID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ImportedBlocklistIdentity(ImportedOrigin{Source: "a", SourceID: "b:c"})
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("distinct source events share identity %q", first)
	}
}

func TestClientFailureIsNotClassifiedLocal(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(7000, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("local_space")})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failures) != 1 || !report.Failures[0].Strike {
		t.Fatalf("a client-reported failure was classified local: %+v", report.Failures)
	}
}

// TestRestoreUntrackedObservationPagesAndSkipsDisabledClients proves the
// restored reconcile reads past one page through a deterministic cursor and
// never offers a disabled client's item to a driver.
func TestRestoreUntrackedObservationPagesAndSkipsDisabledClients(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('paused', 1, 'qbittorrent', 'Paused', 0, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`); err != nil {
			return err
		}
		for sequence := range 60 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_observation
				(client_id, item_id, generation, sequence, state, reason, observed_at)
				VALUES ('cinema', ?, 0, ?, 'completed', '', 10)`, fmt.Sprintf("item-%03d", sequence), sequence); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_observation
			(client_id, item_id, generation, sequence, state, reason, observed_at)
			VALUES ('paused', 'paused-item', 0, 0, 'completed', '', 10)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	var seen []string
	var after int64
	for page := 0; page < 3; page++ {
		observations, cursor, err := machine.EnabledUntrackedObservations(ctx, after, 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(observations) != []int{50, 10, 0}[page] {
			t.Fatalf("page %d = %d observations", page, len(observations))
		}
		for _, observation := range observations {
			if observation.ClientID != "cinema" {
				t.Fatalf("disabled client observation surfaced: %+v", observation)
			}
			seen = append(seen, observation.ItemID)
		}
		if len(observations) > 0 && cursor <= after {
			t.Fatalf("page %d cursor = %d after %d", page, cursor, after)
		}
		after = cursor
	}
	if len(seen) != 60 || seen[0] != "item-000" || seen[59] != "item-059" {
		t.Fatalf("drained observations = %d first=%q last=%q", len(seen), seen[0], seen[len(seen)-1])
	}
}

func TestUntrackedObservationsSurfaceForReview(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO download_observation
			(client_id, item_id, generation, sequence, state, reason, observed_at)
			VALUES ('cinema', 'restored-item', 0, 0, 'completed', 'no_tracked_work', 10)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := machine.UntrackedObservations(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	observations := page.Observations
	if len(observations) != 1 || observations[0].ItemID != "restored-item" ||
		observations[0].ClientID != "cinema" || observations[0].State != client.ItemCompleted {
		t.Fatalf("observations = %+v", observations)
	}
	// A tracked item is not an unknown restored row.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO download_item
			(client_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 'restored-item', 'torrent', '', 0, 'downloading', '', 1, 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err = machine.UntrackedObservations(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Observations) != 0 {
		t.Fatalf("tracked item surfaced as unknown: %+v", page.Observations)
	}
}
