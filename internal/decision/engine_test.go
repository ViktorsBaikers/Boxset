package decision

import (
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func decisionStore(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "decision.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// releaseObservation is one classification written through the metadata owner.
func releaseObservation(releaseType metadata.ReleaseType, known bool, date string, conflict bool) metadata.MovieReleaseObservation {
	state := metadata.FactKnown
	if conflict {
		state = metadata.FactConflict
	}
	return metadata.MovieReleaseObservation{
		Type:     releaseType,
		Moment:   metadata.ReleaseFact{Type: releaseType, Known: known, Date: date},
		Presence: &metadata.Fact[bool]{State: state, Value: true},
	}
}

// applyMovieRelease writes one accepted observation through the metadata owner
// path, so availability reads the table the production writer fills.
func applyMovieRelease(t *testing.T, db *store.DB, titleID int64, rels ...metadata.MovieReleaseObservation) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.ApplyMovieObservation(t.Context(), tx, metadata.MovieObservation{
			TitleID:                titleID,
			ProviderID:             "603",
			ConfigurationRevision:  1,
			RequestedLanguage:      "en",
			Representation:         "tmdb.movie.v1",
			AccessPartitionDigest:  strings.Repeat("a", 64),
			EndpointRef:            "movie",
			AdmissionRef:           "admission-1",
			InputSHA256:            strings.Repeat("b", 64),
			ObservedAt:             100,
			AcceptedAt:             101,
			EvidenceOwner:          "metadata",
			Source:                 "tmdb",
			ReleaseClassifications: rels,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func seedDecisionMovie(t *testing.T, db *store.DB) (int64, int64) {
	t.Helper()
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
	return titleID, slotID
}

func testReleases() []Release {
	eight := int64(8 * 1024 * 1024 * 1024)
	four := int64(4 * 1024 * 1024 * 1024)
	six := int64(6 * 1024 * 1024 * 1024)
	return []Release{
		{Ref: "ref-1080", Title: "The.Matrix.1999.1080p.BluRay.x264-GRP", Protocol: "usenet", IndexerPriority: 1, Seeders: 10, Peers: 12, AgeDays: 5, SizeBytes: eight},
		{Ref: "ref-720", Title: "The.Matrix.1999.720p.WEB-DL.x264-GRP", Protocol: "torrent", IndexerPriority: 2, Seeders: 200, Peers: 240, AgeDays: 1, SizeBytes: four},
		{Ref: "ref-2160", Title: "The.Matrix.1999.2160p.BluRay.x265-GRP", Protocol: "torrent", IndexerPriority: 3, Seeders: 50, Peers: 80, AgeDays: 2, SizeBytes: six},
		{Ref: "ref-block", Title: "The.Matrix.1999.1080p.BluRay.x264-BLK", Protocol: "usenet", IndexerPriority: 1, Seeders: 5, Peers: 5, AgeDays: 3, SizeBytes: eight},
		{Ref: "ref-unknown", Title: "----", Protocol: "usenet", IndexerPriority: 1, Seeders: 1, Peers: 1, AgeDays: 1, SizeBytes: eight},
	}
}

func TestDecide(t *testing.T) {
	db := decisionStore(t)
	titleID, _ := seedDecisionMovie(t, db)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO blocklist (title_id, release_key, title, protocol, reason, created_at)
			VALUES (?, 'ref-block', 'The Matrix', 'usenet', 'manual', 1)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
	var result Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: testReleases(), MinimumAvailabilityDays: 0})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result.PassID < 1 || len(result.Candidates) != 5 || len(result.Traces) == 0 {
		t.Fatalf("result = %+v", result)
	}
	byRef := map[string]Candidate{}
	for _, c := range result.Candidates {
		byRef[c.Release.Ref] = c
	}
	if c := byRef["ref-block"]; c.Outcome != OutcomeRejected || c.DecisionCode != "blocklisted" {
		t.Fatalf("blocked candidate = %+v", c)
	}
	if c := byRef["ref-unknown"]; c.Outcome != OutcomeReview || c.DecisionCode != "release_parse_failed" {
		t.Fatalf("unknown candidate = %+v", c)
	}
	for _, ref := range []string{"ref-1080", "ref-720", "ref-2160"} {
		if c := byRef[ref]; c.Outcome != OutcomeAccepted || c.Rank == nil {
			t.Fatalf("accepted candidate %s = %+v", ref, c)
		}
	}
	if got := *byRef["ref-2160"].Rank; got != 1 {
		t.Fatalf("2160 rank = %d, want 1", got)
	}
	if got := *byRef["ref-1080"].Rank; got != 2 {
		t.Fatalf("1080 rank = %d, want 2", got)
	}
	if got := *byRef["ref-720"].Rank; got != 3 {
		t.Fatalf("720 rank = %d, want 3", got)
	}
	seen := map[string]bool{}
	for _, trace := range result.Traces {
		seen[trace.SpecType] = true
	}
	for _, spec := range []string{SpecAllowed, SpecBlocklist, SpecAlreadyHave, SpecCutoff, SpecMinimumAvailability, SpecSize} {
		if !seen[spec] {
			t.Fatalf("traces lack spec %s: %+v", spec, result.Traces)
		}
	}
	unparsedCutoff := false
	for _, trace := range result.Traces {
		if trace.Subject != "ref-unknown" || trace.SpecType != SpecCutoff {
			continue
		}
		unparsedCutoff = true
		if trace.Outcome != TraceReview || trace.Code != "cutoff_unknown" {
			t.Fatalf("unparsed cutoff trace = %+v, want review/cutoff_unknown", trace)
		}
	}
	if !unparsedCutoff {
		t.Fatalf("no cutoff trace for the unparsed release: %+v", result.Traces)
	}

	// A second pass over the same set produces the same order.
	var second Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		second, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: testReleases()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	secondByRef := map[string]Candidate{}
	for _, c := range second.Candidates {
		secondByRef[c.Release.Ref] = c
	}
	for ref, c := range byRef {
		if c.Rank == nil {
			continue
		}
		if secondRank := secondByRef[ref].Rank; secondRank == nil || *secondRank != *c.Rank {
			t.Fatalf("second rank %s = %v, want %d", ref, secondRank, *c.Rank)
		}
	}

	var latest MovieDecision
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		latest, err = ReadLatestMovieDecision(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if latest.PassID != second.PassID || len(latest.Candidates) != 5 || len(latest.Traces) == 0 {
		t.Fatalf("latest decision = %+v", latest)
	}
}

func TestDecisionRollback(t *testing.T) {
	db := decisionStore(t)
	titleID, _ := seedDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	releases := testReleases()[:2]
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: releases})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	duplicate := append([]Release(nil), releases...)
	duplicate[1].Ref = duplicate[0].Ref
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: duplicate})
		return err
	}); err == nil {
		t.Fatal("duplicate release_ref was accepted")
	}
	var passes, candidates int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_pass`).Scan(&passes); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_candidate`).Scan(&candidates)
	}); err != nil {
		t.Fatal(err)
	}
	if passes != 1 || candidates != 2 {
		t.Fatalf("failed decision left passes=%d candidates=%d, want 1/2", passes, candidates)
	}
}

// TestFileEvaluation proves each file quality path reaches its recorded
// outcome, code and trace, and that the same outcome is persisted.
func TestFileEvaluation(t *testing.T) {
	cases := []struct {
		name     string
		profile  string
		quality  string
		outcome  Outcome
		code     string
		fileID   int64
		wantErr  bool
		traceOut Outcome
	}{
		{name: "accept", profile: "any", quality: "bluray-1080p", outcome: TraceAccept, code: "file_quality_allowed", traceOut: TraceAccept},
		{name: "normalized webdl", profile: "any", quality: "webdl-1080p", outcome: TraceAccept, code: "file_quality_allowed", traceOut: TraceAccept},
		{name: "not in profile", profile: "any", quality: "cam", outcome: TraceReject, code: "file_quality_not_in_profile", traceOut: TraceReject},
		{name: "not allowed", profile: "HD-1080p", quality: "bluray-720p", outcome: TraceReject, code: "file_quality_not_allowed", traceOut: TraceReject},
		{name: "unknown quality", profile: "any", quality: "", outcome: TraceReview, code: "file_quality_unknown", traceOut: TraceReview},
		{name: "missing file", profile: "any", fileID: 9999, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := decisionStore(t)
			titleID, slotID := seedBareDecisionMovie(t, db)
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(t.Context(), `UPDATE slot SET profile = ? WHERE id = ?`, tc.profile, slotID); err != nil {
					return err
				}
				if tc.fileID != 0 {
					return nil
				}
				res, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
					VALUES (?, 'movies', 'The Matrix.mkv', 10, ?)`, slotID, tc.quality)
				if err != nil {
					return err
				}
				tc.fileID, err = res.LastInsertId()
				return err
			}); err != nil {
				t.Fatal(err)
			}
			parser, err := parse.NewParser(parse.Options{})
			if err != nil {
				t.Fatal(err)
			}
			engine := NewEngine(parser, nil)
			var result FileResult
			writeErr := db.Write(t.Context(), func(tx *sql.Tx) error {
				var err error
				result, err = engine.EvaluateFile(t.Context(), tx, FileRequest{TitleID: titleID, FileID: tc.fileID})
				return err
			})
			if tc.wantErr {
				if writeErr == nil {
					t.Fatalf("missing file was evaluated: %+v", result)
				}
				if err := db.Read(t.Context(), func(tx *sql.Tx) error {
					for _, table := range []string{"decision_pass", "decision_file_evaluation", "decision_trace"} {
						var got int
						if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&got); err != nil {
							return err
						}
						if got != 0 {
							t.Fatalf("%s = %d after a refused file, want 0", table, got)
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				return
			}
			if writeErr != nil {
				t.Fatal(writeErr)
			}
			if result.PassID < 1 || result.Outcome != tc.outcome || result.Code != tc.code {
				t.Fatalf("file evaluation = %+v, want %s/%s", result, tc.outcome, tc.code)
			}
			if len(result.Traces) != 1 {
				t.Fatalf("file traces = %+v, want one", result.Traces)
			}
			trace := result.Traces[0]
			if trace.Ordinal != 1 || trace.SpecType != SpecFile || trace.Subject != strconv.FormatInt(tc.fileID, 10) ||
				trace.Outcome != tc.traceOut || trace.Code != tc.code {
				t.Fatalf("file trace = %+v, want ordinal 1 %s/%s/%s for file %d", trace, SpecFile, tc.traceOut, tc.code, tc.fileID)
			}
			var outcome, code string
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT outcome, code FROM decision_file_evaluation WHERE pass_id = ?`, result.PassID).Scan(&outcome, &code)
			}); err != nil {
				t.Fatal(err)
			}
			if outcome != string(tc.outcome) || code != tc.code {
				t.Fatalf("persisted evaluation = %q/%q, want %s/%s", outcome, code, tc.outcome, tc.code)
			}
			var storedOrdinal int64
			var storedSpec, storedOutcome, storedCode, storedDetail string
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT t.ordinal, t.spec_type, t.outcome, t.code, t.detail
					FROM decision_trace t JOIN decision_file_evaluation e ON e.pass_id = t.pass_id AND e.id = t.evaluation_id
					WHERE t.pass_id = ? ORDER BY t.ordinal`, result.PassID).
					Scan(&storedOrdinal, &storedSpec, &storedOutcome, &storedCode, &storedDetail)
			}); err != nil {
				t.Fatal(err)
			}
			if storedOrdinal != trace.Ordinal || storedSpec != trace.SpecType || storedOutcome != string(trace.Outcome) ||
				storedCode != trace.Code || storedDetail != trace.Detail {
				t.Fatalf("persisted file trace = %d/%s/%s/%s/%s, want %+v",
					storedOrdinal, storedSpec, storedOutcome, storedCode, storedDetail, trace)
			}
		})
	}
}

func seedBareDecisionMovie(t *testing.T, db *store.DB) (int64, int64) {
	t.Helper()
	titleID := seedMovie(t, db)
	var slotID int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM slot WHERE title_id = ?`, titleID).Scan(&slotID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE slot SET profile = 'any' WHERE id = ?`, slotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return titleID, slotID
}

func availabilityRelease() Release {
	return Release{Ref: "ref-available", Title: "The.Matrix.1999.1080p.BluRay.x264-GRP",
		Protocol: "usenet", IndexerPriority: 1, Seeders: 10, Peers: 12, AgeDays: 2,
		SizeBytes: 8 * 1024 * 1024 * 1024}
}

func decisionAt(t *testing.T) (*store.DB, int64, *Engine) {
	t.Helper()
	db := decisionStore(t)
	titleID, _ := seedBareDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return db, titleID, NewEngine(parser, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
}

// conflictingObservation marks one secondary release fact as an explicit
// conflict, with the moment and the other facts still known.
func conflictingObservation(field string) metadata.MovieReleaseObservation {
	obs := releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false)
	switch field {
	case "status":
		obs.Status = &metadata.Fact[string]{State: metadata.FactConflict, Value: "released"}
	case "premiere":
		obs.Premiere = &metadata.Fact[bool]{State: metadata.FactConflict, Value: true}
	case "finale":
		obs.Finale = &metadata.Fact[bool]{State: metadata.FactConflict, Value: true}
	}
	return obs
}

func minimumTrace(t *testing.T, traces []Trace) Trace {
	t.Helper()
	for _, trace := range traces {
		if trace.SpecType == SpecMinimumAvailability {
			return trace
		}
	}
	t.Fatalf("no minimum availability trace: %+v", traces)
	return Trace{}
}

// TestAvailabilityFromAppliedEvents writes through the metadata owner path and
// reads its applied release-event row, never a hand-inserted movie_release.
func TestAvailabilityFromAppliedEvents(t *testing.T) {
	cases := []struct {
		name      string
		rels      []metadata.MovieReleaseObservation
		days      int64
		outcome   Outcome
		code      string
		trace     Outcome
		traceCode string
	}{
		{
			name: "met", rels: []metadata.MovieReleaseObservation{
				releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false),
			}, outcome: OutcomeAccepted, code: "accepted", trace: TraceAccept, traceCode: "minimum_availability_met",
		},
		{
			name: "unmet", rels: []metadata.MovieReleaseObservation{
				releaseObservation(metadata.ReleaseDigital, true, "2025-12-31", false),
			}, days: 10, outcome: OutcomeRejected, code: "minimum_availability_unmet", trace: TraceReject,
		},
		{
			name: "unknown", rels: []metadata.MovieReleaseObservation{
				releaseObservation(metadata.ReleaseDigital, false, "", false),
			}, outcome: OutcomeReview, code: "minimum_availability_unknown", trace: TraceReview,
		},
		{
			name: "partial unknown", rels: []metadata.MovieReleaseObservation{
				releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false),
				releaseObservation(metadata.ReleasePhysical, false, "", false),
			}, outcome: OutcomeReview, code: "minimum_availability_unknown", trace: TraceReview,
		},
		{
			name: "conflict", rels: []metadata.MovieReleaseObservation{
				releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", true),
			}, outcome: OutcomeReview, code: "minimum_availability_conflict", trace: TraceReview,
		},
		{
			name: "status conflict", rels: []metadata.MovieReleaseObservation{
				conflictingObservation("status"),
			}, outcome: OutcomeReview, code: "minimum_availability_conflict", trace: TraceReview,
		},
		{
			name: "premiere conflict", rels: []metadata.MovieReleaseObservation{
				conflictingObservation("premiere"),
			}, outcome: OutcomeReview, code: "minimum_availability_conflict", trace: TraceReview,
		},
		{
			name: "finale conflict", rels: []metadata.MovieReleaseObservation{
				conflictingObservation("finale"),
			}, outcome: OutcomeReview, code: "minimum_availability_conflict", trace: TraceReview,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, titleID, engine := decisionAt(t)
			applyMovieRelease(t, db, titleID, tc.rels...)
			var result Result
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				var err error
				result, err = engine.Decide(t.Context(), tx, DecideRequest{
					TitleID: titleID, Releases: []Release{availabilityRelease()}, MinimumAvailabilityDays: tc.days,
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			candidate := result.Candidates[0]
			if candidate.Outcome != tc.outcome || candidate.DecisionCode != tc.code {
				t.Fatalf("candidate = %+v, want %s/%s", candidate, tc.outcome, tc.code)
			}
			wantTraceCode := tc.traceCode
			if wantTraceCode == "" {
				wantTraceCode = tc.code
			}
			trace := minimumTrace(t, result.Traces)
			if trace.Outcome != tc.trace || trace.Code != wantTraceCode {
				t.Fatalf("availability trace = %+v, want %s/%s", trace, tc.trace, wantTraceCode)
			}
		})
	}
}

// TestMalformedFactReview proves a stored fact state that is not the expected
// known, unknown or unobserved value is treated as a conflict, so availability
// cannot pass on unknown evidence.
func TestMalformedFactReview(t *testing.T) {
	cases := []struct {
		name   string
		fact   string
		review bool
	}{
		{"literal null", `null`, true},
		{"empty object", `{}`, true},
		{"null state", `{"state":null}`, true},
		{"numeric state", `{"state":123}`, true},
		{"unknown state", `{"state":"bogus"}`, true},
		{"unobserved state", `{"state":"unobserved"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, titleID, engine := decisionAt(t)
			applyMovieRelease(t, db, titleID, releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false))
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE metadata_movie_release_event SET presence_fact = ?`, tc.fact)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			var result Result
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				var err error
				result, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: []Release{availabilityRelease()}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			candidate := result.Candidates[0]
			trace := minimumTrace(t, result.Traces)
			if tc.review {
				if candidate.Outcome != OutcomeReview || candidate.DecisionCode != "minimum_availability_conflict" {
					t.Fatalf("candidate = %+v, want review/conflict", candidate)
				}
				if trace.Outcome != TraceReview || trace.Code != "minimum_availability_conflict" {
					t.Fatalf("availability trace = %+v, want review/conflict", trace)
				}
				return
			}
			if candidate.Outcome != OutcomeAccepted || trace.Outcome != TraceAccept || trace.Code != "minimum_availability_met" {
				t.Fatalf("candidate/trace = %+v/%+v, want accepted/met", candidate, trace)
			}
		})
	}
}

// TestMinimumAvailabilityBound refuses a threshold outside the stored range,
// including the MaxInt64 value that would overflow the calendar.
func TestMinimumAvailabilityBound(t *testing.T) {
	db, titleID, engine := decisionAt(t)
	for _, days := range []int64{-1, math.MaxInt64} {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: []Release{availabilityRelease()}, MinimumAvailabilityDays: days})
			return err
		}); err == nil {
			t.Fatalf("minimum availability %d was accepted", days)
		}
	}
}

// TestEmptyReleasePassReview proves a pass over no releases records review and
// does not replace the prior why with an empty accepted pass.
func TestEmptyReleasePassReview(t *testing.T) {
	db, titleID, engine := decisionAt(t)
	applyMovieRelease(t, db, titleID, releaseObservation(metadata.ReleaseDigital, true, "2020-01-01", false))
	var first Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		first, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: []Release{availabilityRelease()}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var empty Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		empty, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if empty.Outcome != OutcomeReview || len(empty.Candidates) != 0 || len(empty.Traces) != 0 {
		t.Fatalf("empty pass = %+v, want review with no candidates", empty)
	}
	var stored string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT kind FROM decision_pass WHERE id = ?`, empty.PassID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored != "release" {
		t.Fatalf("empty pass kind = %q, want release", stored)
	}
	if first.PassID == empty.PassID {
		t.Fatal("empty pass reused the prior pass")
	}
}

// TestEmptyReleasePassKeepsLatestWhy proves an empty release pass never
// replaces the prior why read after reopen.
func TestEmptyReleasePassKeepsLatestWhy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decision.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID, _ := seedDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
	var first Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		first, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: testReleases()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var latest MovieDecision
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		latest, err = ReadLatestMovieDecision(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if latest.PassID != first.PassID || len(latest.Candidates) != len(first.Candidates) {
		t.Fatalf("latest = %+v, want prior pass %d with %d candidates", latest, first.PassID, len(first.Candidates))
	}
	for _, candidate := range first.Candidates {
		if candidate.Rank == nil {
			continue
		}
		found := false
		for _, stored := range latest.Candidates {
			if stored.ReleaseRef != candidate.Release.Ref {
				continue
			}
			found = true
			if stored.Rank == nil || *stored.Rank != *candidate.Rank {
				t.Fatalf("latest rank %s = %v, want %d", stored.ReleaseRef, stored.Rank, *candidate.Rank)
			}
		}
		if !found {
			t.Fatalf("latest why lost %s", candidate.Release.Ref)
		}
	}
}

// TestRank proves the recorded comparator order and the deterministic
// release_ref tie-break, independent of the input permutation.
func TestRank(t *testing.T) {
	max := int64(20000)
	prof := profile.Profile{Items: []profile.Item{{Quality: "bluray-1080p", Position: 13, Allowed: true}},
		SizeMinMiB: 500, SizeMaxMiB: &max}
	base := Release{Ref: "ref-a", Protocol: "usenet", IndexerPriority: 1, Seeders: 10, Peers: 12,
		AgeDays: 5, SizeBytes: 8 * 1024 * 1024 * 1024}
	accepted := func(releases ...Release) []Candidate {
		out := make([]Candidate, 0, len(releases))
		for _, release := range releases {
			out = append(out, Candidate{Release: release, Outcome: OutcomeAccepted, QualityIndex: 13})
		}
		return out
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)

	cases := []struct {
		name string
		a, b Release
		best string
	}{
		{"protocol", base, func() Release { r := base; r.Ref = "ref-b"; r.Protocol = "torrent"; return r }(), "ref-a"},
		{"indexer priority", base, func() Release { r := base; r.Ref = "ref-b"; r.IndexerPriority = 2; return r }(), "ref-a"},
		{"seeders", base, func() Release { r := base; r.Ref = "ref-b"; r.Seeders = 5; return r }(), "ref-a"},
		{"peers", base, func() Release { r := base; r.Ref = "ref-b"; r.Peers = 5; return r }(), "ref-a"},
		{"age", base, func() Release { r := base; r.Ref = "ref-b"; r.AgeDays = 20; return r }(), "ref-a"},
		{"size closeness", base, func() Release { r := base; r.Ref = "ref-b"; r.SizeBytes = 18 * 1024 * 1024 * 1024; return r }(), "ref-a"},
		{"release_ref tie-break", base, func() Release { r := base; r.Ref = "ref-b"; return r }(), "ref-a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first := engine.Rank(accepted(tc.a, tc.b), prof)
			second := engine.Rank(accepted(tc.b, tc.a), prof)
			ranks := map[string]int64{}
			for _, candidate := range first {
				if candidate.Rank != nil {
					ranks[candidate.Release.Ref] = *candidate.Rank
				}
			}
			if ranks[tc.best] != 1 || ranks["ref-b"] != 2 {
				t.Fatalf("ranks = %v, want %s first", ranks, tc.best)
			}
			for _, candidate := range second {
				if candidate.Rank == nil || *candidate.Rank != ranks[candidate.Release.Ref] {
					t.Fatalf("permuted rank for %s = %v, want %d", candidate.Release.Ref, candidate.Rank, ranks[candidate.Release.Ref])
				}
			}
		})
	}
}

// TestDecideRejectPaths proves every recorded rejection spec reaches its final
// outcome, type, code and ordered trace.
func TestDecideRejectPaths(t *testing.T) {
	base := availabilityRelease()
	base.Title = "The.Matrix.1999.1080p.BluRay.x264-GRP"
	base.SizeBytes = 8 * 1024 * 1024 * 1024
	cases := []struct {
		name         string
		release      Release
		profile      string
		fileQuality  string
		blocklist    bool
		days         int64
		eventDate    string
		outcome      Outcome
		decisionType string
		code         string
		traceSpec    string
		traceOutcome Outcome
		traceCode    string
	}{
		{name: "already have", release: base, profile: "HD-1080p", fileQuality: "bluray-1080p",
			outcome: OutcomeRejected, decisionType: SpecAlreadyHave, code: "already_have",
			traceSpec: SpecAlreadyHave, traceOutcome: TraceReject, traceCode: "already_have"},
		{name: "already have webdl", release: func() Release {
			r := base
			r.Title = "The.Matrix.1999.1080p.WEB-DL.x264-GRP"
			return r
		}(), profile: "HD-1080p", fileQuality: "webdl-1080p",
			outcome: OutcomeRejected, decisionType: SpecAlreadyHave, code: "already_have",
			traceSpec: SpecAlreadyHave, traceOutcome: TraceReject, traceCode: "already_have"},
		{name: "cutoff only", release: func() Release { r := base; r.Title = "The.Matrix.1999.2160p.BluRay.x265-GRP"; return r }(),
			profile: "HD-1080p", fileQuality: "bluray-1080p",
			outcome: OutcomeRejected, decisionType: SpecCutoff, code: "cutoff_met",
			traceSpec: SpecCutoff, traceOutcome: TraceReject, traceCode: "cutoff_met"},
		{name: "quality not in profile", release: func() Release { r := base; r.Title = "The.Matrix.1999.CAM.x264-GRP"; return r }(),
			profile: "HD-1080p", outcome: OutcomeRejected, decisionType: SpecAllowed, code: "quality_not_in_profile",
			traceSpec: SpecAllowed, traceOutcome: TraceReject, traceCode: "quality_not_in_profile"},
		{name: "quality not allowed", release: func() Release { r := base; r.Title = "The.Matrix.1999.720p.WEB-DL.x264-GRP"; return r }(),
			profile: "HD-1080p", outcome: OutcomeRejected, decisionType: SpecAllowed, code: "quality_not_allowed",
			traceSpec: SpecAllowed, traceOutcome: TraceReject, traceCode: "quality_not_allowed"},
		{name: "size below", release: func() Release { r := base; r.SizeBytes = 100 * 1024 * 1024; return r }(),
			profile: "HD-1080p", outcome: OutcomeRejected, decisionType: SpecSize, code: "size_below_min",
			traceSpec: SpecSize, traceOutcome: TraceReject, traceCode: "size_below_min"},
		{name: "size above", release: func() Release { r := base; r.SizeBytes = 30 * 1024 * 1024 * 1024; return r }(),
			profile: "HD-1080p", outcome: OutcomeRejected, decisionType: SpecSize, code: "size_above_max",
			traceSpec: SpecSize, traceOutcome: TraceReject, traceCode: "size_above_max"},
		{name: "blocklist", release: base, profile: "HD-1080p", blocklist: true,
			outcome: OutcomeRejected, decisionType: SpecBlocklist, code: "blocklisted",
			traceSpec: SpecBlocklist, traceOutcome: TraceReject, traceCode: "blocklisted"},
		{name: "minimum availability unmet", release: base, profile: "any", days: 10,
			eventDate: "2025-12-31", outcome: OutcomeRejected, decisionType: SpecMinimumAvailability,
			code: "minimum_availability_unmet", traceSpec: SpecMinimumAvailability,
			traceOutcome: TraceReject, traceCode: "minimum_availability_unmet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := decisionStore(t)
			titleID, slotID := seedBareDecisionMovie(t, db)
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE slot SET profile = ? WHERE id = ?`, tc.profile, slotID)
				if err != nil {
					return err
				}
				if tc.fileQuality != "" {
					if _, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
						VALUES (?, 'movies', 'The Matrix.mkv', 10, ?)`, slotID, tc.fileQuality); err != nil {
						return err
					}
				}
				if tc.blocklist {
					_, err := tx.ExecContext(t.Context(), `INSERT INTO blocklist (title_id, release_key, title, protocol, reason, created_at)
						VALUES (?, ?, 'The Matrix', 'usenet', 'manual', 1)`, titleID, tc.release.Ref)
					return err
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			date := tc.eventDate
			if date == "" {
				date = "2020-01-01"
			}
			applyMovieRelease(t, db, titleID, releaseObservation(metadata.ReleaseDigital, true, date, false))
			parser, err := parse.NewParser(parse.Options{})
			if err != nil {
				t.Fatal(err)
			}
			engine := NewEngine(parser, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
			var result Result
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				var err error
				result, err = engine.Decide(t.Context(), tx, DecideRequest{
					TitleID: titleID, Releases: []Release{tc.release}, MinimumAvailabilityDays: tc.days,
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			candidate := result.Candidates[0]
			if candidate.Outcome != tc.outcome || candidate.DecisionType != tc.decisionType || candidate.DecisionCode != tc.code {
				t.Fatalf("candidate = %+v, want %s/%s/%s", candidate, tc.outcome, tc.decisionType, tc.code)
			}
			seen := map[string]bool{}
			for _, trace := range result.Traces {
				if trace.SpecType == "" || trace.Outcome == "" || trace.Code == "" {
					t.Fatalf("empty trace field: %+v", trace)
				}
				seen[trace.SpecType] = true
			}
			for _, spec := range []string{SpecAllowed, SpecBlocklist, SpecAlreadyHave, SpecCutoff, SpecMinimumAvailability, SpecSize} {
				if !seen[spec] {
					t.Fatalf("traces lack %s: %+v", spec, result.Traces)
				}
			}
			for _, trace := range result.Traces {
				if trace.SpecType == tc.traceSpec {
					if trace.Outcome != tc.traceOutcome || trace.Code != tc.traceCode {
						t.Fatalf("%s trace = %+v, want %s/%s", tc.traceSpec, trace, tc.traceOutcome, tc.traceCode)
					}
					return
				}
			}
			t.Fatalf("no %s trace: %+v", tc.traceSpec, result.Traces)
		})
	}
}

// TestDecisionRollbackAfterWrites injects a failure after the pass, candidates,
// and traces wrote, then reopens and proves no partial row and unchanged ranks.
func TestDecisionRollbackAfterWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decision.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID, _ := seedDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	releases := testReleases()[:2]
	var first Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		first, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: releases})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	releases[0].Seeders = 99
	releases[1].Seeders = 1
	injected := errors.New("injected after decision writes")
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: releases}); err != nil {
			return err
		}
		return injected
	}); !errors.Is(err, injected) {
		t.Fatalf("failed decision = %v, want the injected error", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		for table, want := range map[string]int{"decision_pass": 1, "decision_candidate": 2} {
			var got int
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&got); err != nil {
				return err
			}
			if got != want {
				t.Fatalf("%s = %d, want %d after rollback", table, got, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var latest MovieDecision
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		latest, err = ReadLatestMovieDecision(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range first.Candidates {
		if candidate.Rank == nil {
			continue
		}
		for _, stored := range latest.Candidates {
			if stored.ReleaseRef == candidate.Release.Ref {
				if stored.Rank == nil || *stored.Rank != *candidate.Rank {
					t.Fatalf("stored rank %s = %v, want %d", stored.ReleaseRef, stored.Rank, *candidate.Rank)
				}
			}
		}
	}
}

// TestDecisionReopenRanks reopens the store and reads the same rank order.
func TestDecisionReopenRanks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decision.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID, _ := seedDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	var first Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		first, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: testReleases()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var latest MovieDecision
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		latest, err = ReadLatestMovieDecision(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range first.Candidates {
		if candidate.Rank == nil {
			continue
		}
		found := false
		for _, stored := range latest.Candidates {
			if stored.ReleaseRef == candidate.Release.Ref {
				found = true
				if stored.Rank == nil || *stored.Rank != *candidate.Rank {
					t.Fatalf("reopened rank %s = %v, want %d", stored.ReleaseRef, stored.Rank, *candidate.Rank)
				}
			}
		}
		if !found {
			t.Fatalf("reopened decision lost %s", candidate.Release.Ref)
		}
	}
}

// TestLatestReleaseSkipsFileEvaluation proves a later file pass never hides the
// release candidates.
func TestLatestReleaseSkipsFileEvaluation(t *testing.T) {
	db := decisionStore(t)
	titleID, slotID := seedDecisionMovie(t, db)
	var fileID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'The Matrix.mkv', 10, 'bluray-1080p')`, slotID)
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	var release Result
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		release, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: []Release{availabilityRelease()}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := engine.EvaluateFile(t.Context(), tx, FileRequest{TitleID: titleID, FileID: fileID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var latest MovieDecision
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		latest, err = ReadLatestMovieDecision(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if latest.PassID != release.PassID || latest.Kind != "release" || len(latest.Candidates) == 0 {
		t.Fatalf("latest = %+v, want release pass %d with candidates", latest, release.PassID)
	}
}

// TestFileEvaluationRollback injects a failure after the file evaluation writes
// and proves the reopen holds no partial row.
func TestFileEvaluationRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decision.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID, slotID := seedDecisionMovie(t, db)
	var fileID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'The Matrix.mkv', 10, '')`, slotID)
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, nil)
	injected := errors.New("injected after file writes")
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := engine.EvaluateFile(t.Context(), tx, FileRequest{TitleID: titleID, FileID: fileID}); err != nil {
			return err
		}
		return injected
	}); !errors.Is(err, injected) {
		t.Fatalf("failed file evaluation = %v, want the injected error", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		for _, table := range []string{"decision_pass", "decision_file_evaluation", "decision_trace"} {
			var got int
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&got); err != nil {
				return err
			}
			if got != 0 {
				t.Fatalf("%s = %d after rollback, want 0", table, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
