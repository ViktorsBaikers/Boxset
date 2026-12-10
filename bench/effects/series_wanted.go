package main

// The Series Wanted workload harness. It seeds a bounded fixture, calls the
// production Library.Wanted query (never copied SQL), and judges recorded
// sample durations against the inherited 20ms budget. Timing is action
// gated: without BOXSET_SERIES_BENCH=1 the harness refuses eligibility and
// records no timing claim. This file also carries the offline whole-cohort
// fit computation and the producer-side Wanted diagnostic occurrence codec,
// whose bytes the sole retainer consumes unchanged.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	seriesWantedEpisodes   = 150000
	seriesWantedSlots      = 2
	seriesWantedPageLimit  = 50
	seriesWantedBudget     = 20 * time.Millisecond
	seriesWantedSeedChunk  = 5000
	seriesWantedSampleRows = 12 * 50 // keyed combos x samples per cohort
)

// seriesWantedProtocol aliases the single-owner benchprofile protocol digest.
const seriesWantedProtocol = benchprofile.WantedProtocolSHA256

var (
	errSeriesWantedIneligible = errors.New("series wanted: measurement ineligible")
)

// seriesWantedEligible reports whether this process may make a timing claim
// at all. The full ADR0010 reference-profile record judgment happens at
// acquisition time in benchprofile; without the explicit bench gate the
// harness refuses rather than timing casually.
func seriesWantedEligible() bool {
	return os.Getenv("BOXSET_SERIES_BENCH") == "1"
}

type seriesWantedFixtureSpec struct {
	Episodes int
	Slots    int
}

type seriesWantedSample struct {
	Combo      string
	DurationNS int64
	Rows       int
}

// seedSeriesWantedFixture inserts the deterministic fixture in bounded
// chunks and returns the logical population digest over the generated
// episode tuples. Coverage receipts are committed through the same tables
// the production coverage writer verifies.
func seedSeriesWantedFixture(ctx context.Context, db *store.DB, spec seriesWantedFixtureSpec) (string, error) {
	if spec.Episodes < 1 || spec.Slots < 1 || spec.Slots > 2 {
		return "", fmt.Errorf("series wanted: bad fixture spec %+v", spec)
	}
	setup := []string{
		`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:999', 'series', 'Bench Show')`,
		`INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			VALUES (1, 1, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`,
		`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`,
	}
	if spec.Slots == 2 {
		setup = append(setup, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (11, 1, 'uhd', 'UHD', 'UHD-2160p', 0, 'local', 1, 'en', 'en')`)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range setup {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	h := sha256.New()
	for start := 1; start <= spec.Episodes; start += seriesWantedSeedChunk {
		end := min(start+seriesWantedSeedChunk-1, spec.Episodes)
		err := db.Write(ctx, func(tx *sql.Tx) error {
			epStmt, err := tx.PrepareContext(ctx, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date)
				VALUES (?, 1, ?, ?, ?, ?, ?, ?)`)
			if err != nil {
				return err
			}
			defer func() { _ = epStmt.Close() }()
			seStmt, err := tx.PrepareContext(ctx, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
				VALUES (?, ?, 1, ?, 1, 'missing', 0, ?)`)
			if err != nil {
				return err
			}
			defer func() { _ = seStmt.Close() }()
			partStmt, err := tx.PrepareContext(ctx, `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
				VALUES (?, 1, ?, 1, 'video', '{}')`)
			if err != nil {
				return err
			}
			defer func() { _ = partStmt.Close() }()
			reqStmt, err := tx.PrepareContext(ctx, `INSERT INTO episode_requirement (episode_id, title_id, mapping_revision, knowledge, revision)
				VALUES (?, 1, 1, 'known', 1)`)
			if err != nil {
				return err
			}
			defer func() { _ = reqStmt.Close() }()
			for id := start; id <= end; id++ {
				season := 1 + (id-1)/500
				number := (id-1)%500 + 1
				var utc, date any
				var precision string
				switch id % 3 {
				case 0:
					precision = "instant"
					utc = int64(1700000000 - id)
				case 1:
					precision = "instant"
					utc = int64(1700000000 + id)
				default:
					precision = "date"
					date = "2023-06-15"
				}
				if _, err := fmt.Fprintf(h, "%d,%d,%d,%s\n", id, season, number, precision); err != nil {
					return err
				}
				if _, err := epStmt.ExecContext(ctx, id, id, season, number, utc, precision, date); err != nil {
					return err
				}
				for _, slotID := range []int64{10, 11}[:spec.Slots] {
					if _, err := seStmt.ExecContext(ctx, slotID, id, id, utc); err != nil {
						return err
					}
				}
				if _, err := partStmt.ExecContext(ctx, id, id); err != nil {
					return err
				}
				if _, err := reqStmt.ExecContext(ctx, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	// Verified coverage for every third episode on slot 10, committed
	// through production coverage links in bounded batches.
	links := make([]library.CoverageLink, 0, 1000)
	flush := func() error {
		if len(links) == 0 {
			return nil
		}
		err := db.Write(ctx, func(tx *sql.Tx) error {
			return library.CommitCoverageLinks(ctx, tx, links)
		})
		links = links[:0]
		return err
	}
	for id := 3; id <= spec.Episodes; id += 3 {
		fileID := int64(1000000 + id)
		ref, err := seedSeriesWantedReceipt(ctx, db, fileID, 10, fmt.Sprintf("media/bench-%d.mkv", id))
		if err != nil {
			return "", err
		}
		links = append(links, library.CoverageLink{
			TitleID: 1, SlotID: 10, EpisodeID: int64(id), PartID: int64(id), FileID: fileID,
			SelectionID: 7000 + fileID, SelectionRevision: 1, SelectedFileID: fileID,
			PublicationReceiptRef: ref, SelectionMemberRef: fmt.Sprintf("%d:1:%d", 7000+fileID, fileID), MappingRevision: 1,
		})
		if len(links) >= 1000 {
			if err := flush(); err != nil {
				return "", err
			}
		}
	}
	if err := flush(); err != nil {
		return "", err
	}
	for _, slotID := range []int64{10, 11}[:spec.Slots] {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return library.SyncSeriesWantedProjection(ctx, tx, 1, slotID, 1700000000, "UTC")
		}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func seedSeriesWantedReceipt(ctx context.Context, db *store.DB, fileID, slotID int64, path string) (string, error) {
	evidence := fmt.Sprintf("%064x", fileID)
	var ref string
	err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes, quality, edition, release_group)
			VALUES (?, ?, 'media', ?, 1000, 'bluray-1080p', '', 'BENCH')`, fileID, slotID, path); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (?, 1, 'import', 'committed', 0, 'media', 'in/a.mkv', 'media', ?, 1, 1)`, fileID, path)
		if err != nil {
			return err
		}
		opID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO fileplace_publication_receipt
			(operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode,
			 bytes_read, bytes_written, sha256, state, verified_at, committed_at)
			VALUES (?, 'import', ?, 'media', 'in/a.mkv', 'media', ?, 'copy', 1000, 1000, ?, 'verified', 1, 1)`,
			opID, fileID, path, evidence)
		if err != nil {
			return err
		}
		receiptID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		ref = fmt.Sprintf("%d", receiptID)
		_, err = tx.ExecContext(ctx, `INSERT INTO library_publication_link (receipt_id, operation_id, file_id, selection_id, selection_revision, selected_file_id, evidence_sha256, committed_at)
			VALUES (?, ?, ?, ?, 1, ?, ?, 1)`, receiptID, opID, fileID, 7000+fileID, fileID, evidence)
		return err
	})
	return ref, err
}

// runSeriesWantedSamples calls the production Wanted query across the
// declared filter/order/direction combos. It is the only sampling path;
// a timing claim additionally requires seriesWantedEligible.
func runSeriesWantedSamples(ctx context.Context, lib *library.Library, slotID int64) ([]seriesWantedSample, error) {
	type combo struct {
		name  string
		query library.WantedQuery
	}
	yes, no := true, false
	combos := []combo{
		{"episode-asc", library.WantedQuery{Sort: "episode", Direction: "asc"}},
		{"episode-desc", library.WantedQuery{Sort: "episode", Direction: "desc"}},
		{"air-asc", library.WantedQuery{Sort: "air", Direction: "asc"}},
		{"air-desc", library.WantedQuery{Sort: "air", Direction: "desc"}},
		{"remaining", library.WantedQuery{Remaining: &yes}},
		{"available", library.WantedQuery{Available: &yes}},
		{"desired", library.WantedQuery{Desired: &yes}},
		{"not-available", library.WantedQuery{Available: &no}},
		{"season-1", library.WantedQuery{Season: new(1)}},
		{"season-300", library.WantedQuery{Season: new(300)}},
		{"cutoff-unknown", library.WantedQuery{Cutoff: "unknown"}},
		{"plain", library.WantedQuery{}},
	}
	var samples []seriesWantedSample
	for _, c := range combos {
		q := c.query
		q.TitleID, q.SlotID, q.Limit = 1, slotID, seriesWantedPageLimit
		q.EvaluatedAt, q.EvaluationZone = 1700000000, "UTC"
		start := time.Now()
		page, err := lib.Wanted(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("series wanted %s: %w", c.name, err)
		}
		samples = append(samples, seriesWantedSample{Combo: c.name, DurationNS: time.Since(start).Nanoseconds(), Rows: len(page.Items)})
	}
	return samples, nil
}

func seriesWantedPercentile(sorted []int64, pct float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(pct * float64(len(sorted)))
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// seriesWantedJudge decides the budget gate over recorded durations. No
// samples or an over-budget p95 fails; nothing here relaxes the threshold.
func seriesWantedJudge(samples []seriesWantedSample) (p95 time.Duration, pass bool) {
	if len(samples) == 0 {
		return 0, false
	}
	durations := make([]int64, len(samples))
	for i, s := range samples {
		durations[i] = s.DurationNS
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p95 = time.Duration(seriesWantedPercentile(durations, 0.95))
	return p95, p95 <= seriesWantedBudget
}

// seriesWantedControlSamples builds deterministic offline control durations:
// a slowed production query breaches, a bypassed control that delays an
// unrelated seam does not. The real benchqueryslow build seam stays in the
// production Wanted call for the action-gated measurement.
func seriesWantedControlSamples(mode string) []seriesWantedSample {
	d := int64(time.Millisecond)
	if mode == "slow" {
		d = int64(25 * time.Millisecond)
	}
	out := make([]seriesWantedSample, 20)
	for i := range out {
		out[i] = seriesWantedSample{Combo: mode, DurationNS: d, Rows: seriesWantedPageLimit}
	}
	return out
}

// ---- whole-cohort fit ----------------------------------------------------

const (
	fitIdentityCap     = 8192
	fitChildCap        = 8192
	fitEventCap        = 2048
	fitJournalEvents   = 256
	fitJournalCap      = 262144
	fitTerminalCap     = 16384
	fitCleanupCap      = 64
	fitSamplesCap      = 32 << 20
	fitReachableEvents = 65 // one primary plus every cleanup materialization
)

type seriesWantedFit struct {
	IdentityBytes         int64
	ChildBytes            int64
	EventBytes            int64
	TerminalBytes         int64
	JournalReachableBytes int64
	JournalFullCapBytes   int64
	SamplesBytes          int64
	IdentityFit           bool
	ChildFit              bool
	EventFit              bool
	TerminalFit           bool
	JournalReachableFit   bool
	JournalFullCapFit     bool
	SamplesFit            bool
	Verdict               string
}

func fitIdentityBytes() int64 {
	id := map[string]any{
		"schema": 1, "run": "bench-20261210T101501Z", "attempt": strings.Repeat("a", 32),
		"image": "sha256:" + strings.Repeat("a", 64), "inputs": strings.Repeat("b", 64),
		"protocol": seriesWantedProtocol, "fixture": strings.Repeat("d", 64), "build": strings.Repeat("e", 64),
	}
	b, _ := json.Marshal(id)
	return int64(len(b))
}

func fitWorstSourceBytes() []byte {
	source := map[string]any{
		"failure": map[string]any{
			"boundary_id": "BC-WANTED:execution:query:admit:current_authority:denied",
			"stage":       "execution", "resource": "query", "emitter": "admit",
			"predicate": "current_authority", "check": "denied", "reason": strings.Repeat("r", 64),
		},
		"family": "publication", "outcome": "interrupted", "status": strings.Repeat("s", 64),
		"observation": 10000000, "operation": 10000000, "completed": 10000000,
		"original_exit": "unavailable", "producer_exit": "unavailable", "sink_exit": "unavailable",
	}
	b, _ := json.Marshal(source)
	return b
}

func fitWorstRelationBytes() []byte {
	maxID := "9223372036854775807"
	relation := map[string]any{
		"kind": "coverage_link", "result_state": "retained", "result_sha256": strings.Repeat("b", 64),
		"title_id": maxID, "slot_id": maxID, "episode_id": maxID, "part_id": maxID, "file_id": maxID,
		"publication_receipt_id": maxID, "publication_receipt_sha256": strings.Repeat("c", 64),
		"selected_file_id": maxID, "selection_id": maxID, "selection_revision": maxID, "mapping_revision": maxID,
	}
	b, _ := json.Marshal(relation)
	return b
}

func fitWorstResultBytes() []byte {
	// The inline result view at its largest legal scalar widths.
	view := map[string]any{
		"schema": 1, "representation": "inline", "attempt_id": strings.Repeat("a", 32),
		"exit": 255, "exit_known": true, "timed_out": false, "timeout_known": true, "completion": "tree_quiescent",
	}
	b, _ := json.Marshal(view)
	return b
}

func fitWorstOccurrenceBytes() []byte {
	occ := map[string]any{
		"source_order":  256,
		"source":        json.RawMessage(fitWorstSourceBytes()),
		"relation":      json.RawMessage(fitWorstRelationBytes()),
		"source_result": json.RawMessage(fitWorstResultBytes()),
	}
	b, _ := json.Marshal(occ)
	return b
}

func fitWorstEventBytes() []byte {
	event := map[string]any{
		"schema": 1, "attempt": strings.Repeat("a", 32), "seq": 256,
		"boundary_id": "BC-WANTED:execution:query:admit:current_authority:denied",
		"stage":       "execution", "resource": "query", "emitter": "admit",
		"predicate": "current_authority", "check": "denied",
		"family": "publication", "outcome": "interrupted",
		"original_exit": "unavailable", "producer_exit": "unavailable", "sink_exit": "unavailable",
		"observation": 10000000, "operation": 10000000, "completed": 10000000,
		"reason":          strings.Repeat("r", 64),
		"original_source": json.RawMessage(fitWorstOccurrenceBytes()),
	}
	b, _ := json.Marshal(event)
	return b
}

// seriesWantedFitReport computes the worst-failure-prefix fit with exact
// encoded lengths. The reachable cohort is one primary failure plus every
// cleanup materialization (65 events) in a single journal, because source
// failure closes admission to new effects in this sequential harness. The
// full-cap prefix (256 worst-size events in one journal) is computed
// separately and honestly: it exceeds the journal byte cap, so the verdict
// is FIT-REACHABLE-ONLY, never a truncated-cohort FIT.
func fitWorstFailureBytes() []byte {
	failure := map[string]any{
		"boundary_id": "BC-WANTED:execution:query:admit:current_authority:denied",
		"stage":       "execution", "resource": "query", "emitter": "admit",
		"predicate": "current_authority", "check": "denied", "reason": strings.Repeat("r", 64),
	}
	b, _ := json.Marshal(failure)
	return b
}

func fitWorstDiagnosticBytes() []byte {
	diagnostic := map[string]any{
		"schema": 1, "attempt": strings.Repeat("a", 32), "run": "bench-20261210T101501Z",
		"image": "sha256:" + strings.Repeat("a", 64), "inputs": strings.Repeat("b", 64),
		"protocol": seriesWantedProtocol, "fixture": strings.Repeat("d", 64), "build": strings.Repeat("e", 64),
		"state": "failed", "stage": "during_final", "operation": 10000000, "completed": 10000000,
		"child_exit": "unavailable", "failure": json.RawMessage(fitWorstFailureBytes()),
		"original_sources": []json.RawMessage{fitWorstOccurrenceBytes()}, "source_primary": 256,
	}
	b, _ := json.Marshal(diagnostic)
	return b
}

func fitWorstTerminalBytes() []byte {
	refs := make([]json.RawMessage, fitCleanupCap)
	for i := range refs {
		refs[i] = json.RawMessage(`{"attempt":"` + strings.Repeat("a", 32) + `","seq":256}`)
	}
	terminal := map[string]any{
		"schema": 1, "attempt": strings.Repeat("a", 32), "generation": 10000000,
		"state": "interrupted", "primary": json.RawMessage(fitWorstEventBytes()), "cleanup": refs,
		"last_stage": "during_final", "last_operation": 10000000, "child_exit": "unavailable",
		"artifact_state": "incomplete", "work_state": "private_retained", "published": false, "event_count": 256,
	}
	b, _ := json.Marshal(terminal)
	return b
}

func fitWorstSampleRowBytes() []byte {
	row := seriesWantedSample{Combo: "cutoff-unknown", DurationNS: 9223372036854775807, Rows: 50}
	b, _ := json.Marshal(row)
	return b
}

func seriesWantedFitReport() seriesWantedFit {
	identity := fitIdentityBytes()
	child := int64(len(fitWorstDiagnosticBytes()))
	event := int64(len(fitWorstEventBytes()))
	terminal := int64(len(fitWorstTerminalBytes()))
	reachable := int64(fitReachableEvents) * (event + 1)
	fullCap := int64(fitJournalEvents) * (event + 1)
	samples := int64(seriesWantedSampleRows) * int64(len(fitWorstSampleRowBytes()))
	fit := seriesWantedFit{
		IdentityBytes: identity, ChildBytes: child, EventBytes: event, TerminalBytes: terminal,
		JournalReachableBytes: reachable, JournalFullCapBytes: fullCap, SamplesBytes: samples,
		IdentityFit: identity <= fitIdentityCap, ChildFit: child <= fitChildCap,
		EventFit: event <= fitEventCap, TerminalFit: terminal <= fitTerminalCap,
		JournalReachableFit: reachable <= fitJournalCap, JournalFullCapFit: fullCap <= fitJournalCap,
		SamplesFit: samples <= fitSamplesCap,
	}
	switch {
	case fit.IdentityFit && fit.ChildFit && fit.EventFit && fit.TerminalFit && fit.JournalReachableFit && fit.JournalFullCapFit && fit.SamplesFit:
		fit.Verdict = "FIT"
	case fit.IdentityFit && fit.ChildFit && fit.EventFit && fit.TerminalFit && fit.JournalReachableFit && fit.SamplesFit:
		fit.Verdict = "FIT-REACHABLE-ONLY"
	default:
		fit.Verdict = "UNFIT"
	}
	return fit
}

// runSeriesWantedBudget is the T08 entry point. Ineligible processes return
// errSeriesWantedIneligible with no timing claim; eligible processes seed
// the exact-scale fixture and sample the production query.
func runSeriesWantedBudget(ctx context.Context, db *store.DB, lib *library.Library) ([]seriesWantedSample, string, error) {
	if !seriesWantedEligible() {
		return nil, "", errSeriesWantedIneligible
	}
	digest, err := seedSeriesWantedFixture(ctx, db, seriesWantedFixtureSpec{Episodes: seriesWantedEpisodes, Slots: seriesWantedSlots})
	if err != nil {
		return nil, "", err
	}
	_ = digest
	samples, err := runSeriesWantedSamples(ctx, lib, 10)
	if err != nil {
		return nil, digest, err
	}
	return samples, digest, nil
}

// ---- producer-side Wanted diagnostic occurrence --------------------------
//
// Encoding and strict decoding live in benchprofile (single owner); the
// aliases below keep producer call sites short without duplicating structs.

type seriesWantedFailure = benchprofile.WantedFailure
type seriesWantedSource = benchprofile.WantedSourceRecord
type seriesWantedResult = benchprofile.WantedSourceResult
type seriesWantedRelation = benchprofile.WantedRelation
type seriesWantedOccurrence = benchprofile.WantedSourceOccurrence

func decodeSeriesWantedOccurrence(data []byte, protocol, attempt string) (seriesWantedOccurrence, error) {
	return benchprofile.DecodeWantedOccurrence(data, protocol, attempt)
}

// seriesWantedSnapshotRelation builds the wanted_snapshot relation from one
// actual production Wanted page.
func seriesWantedSnapshotRelation(page library.WantedPage, resultDigest string) seriesWantedRelation {
	if len(page.Items) == 0 {
		return seriesWantedRelation{}
	}
	first := page.Items[0]
	version := uint32(page.ProjectionVersion)
	return seriesWantedRelation{
		Kind: "wanted_snapshot", ResultState: "retained", ResultSHA256: resultDigest,
		TitleID: fmt.Sprintf("%d", first.TitleID), SlotID: fmt.Sprintf("%d", first.SlotID),
		AuthorityRevision:  fmt.Sprintf("%d", page.AuthorityRevision),
		CollectionRevision: fmt.Sprintf("%d", page.CollectionRevision),
		CoverageRevision:   fmt.Sprintf("%d", page.CoverageRevision),
		MappingRevision:    fmt.Sprintf("%d", page.MappingRevision),
		ScopeRevision:      fmt.Sprintf("%d", page.ScopeRevision),
		ProjectionVersion:  &version, QuerySHA256: page.QueryFingerprint,
	}
}

// runSeriesWantedBudgetCLI is the operator entry point wired in main. Without
// the bench gate it refuses before touching any store and records no timing
// claim; eligible runs seed the exact fixture and judge the samples.
func runSeriesWantedBudgetCLI(stdout, stderr io.Writer, dbPath string) int {
	if !seriesWantedEligible() {
		say(stderr, "series-wanted: ineligible (BOXSET_SERIES_BENCH=1 required), no timing claim\n")
		return exitUsage
	}
	if dbPath == "" {
		say(stderr, "series-wanted: -series-wanted-db is required for an eligible run\n")
		return exitUsage
	}
	ctx := context.Background()
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		say(stderr, "series-wanted: store open failed\n")
		return exitFail
	}
	defer func() { _ = db.Close() }()
	samples, digest, err := runSeriesWantedBudget(ctx, db, library.New(db))
	if err != nil {
		say(stderr, "series-wanted: budget run failed\n")
		return exitFail
	}
	p95, pass := seriesWantedJudge(samples)
	say(stdout, "SERIES-WANTED-BUDGET digest=%s samples=%d p95=%s pass=%v\n", digest, len(samples), p95, pass)
	if !pass {
		return exitFail
	}
	return exitPass
}
