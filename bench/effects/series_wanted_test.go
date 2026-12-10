package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func newSeriesWantedBenchDB(t *testing.T) (*store.DB, *library.Library) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "bench-wanted.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, library.New(db)
}

// TestSeriesWantedBudget proves the offline harness contract: eligibility
// refusal with no timing claim when ineligible, production Wanted sampling
// over a small bounded fixture, deterministic slowdown/bypass judge
// discrimination, and the whole-cohort fit arithmetic. The exact-scale
// timing measurement itself stays action-gated.
func TestSeriesWantedBudget(t *testing.T) {
	t.Setenv("BOXSET_SERIES_BENCH", "")
	if seriesWantedEligible() {
		t.Fatal("eligible without the bench gate")
	}
	db, lib := newSeriesWantedBenchDB(t)
	samples, _, err := runSeriesWantedBudget(t.Context(), db, lib)
	if !errors.Is(err, errSeriesWantedIneligible) || len(samples) != 0 {
		t.Fatalf("ineligible run = %v, %d samples; want refusal with no timing claim", err, len(samples))
	}
	// Small bounded fixture through the production seeder and query.
	digest, err := seedSeriesWantedFixture(t.Context(), db, seriesWantedFixtureSpec{Episodes: 60, Slots: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 64 {
		t.Fatalf("population digest = %q", digest)
	}
	page, err := lib.Wanted(t.Context(), library.WantedQuery{TitleID: 1, SlotID: 10, Limit: 50, EvaluatedAt: 1700000000, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 60 || len(page.Items) != 50 || page.NextCursor == nil {
		t.Fatalf("page = %d items, total %d, cursor %v; want 50/60/cursor", len(page.Items), page.Total, page.NextCursor != nil)
	}
	got, err := runSeriesWantedSamples(t.Context(), lib, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 12 {
		t.Fatalf("samples = %d, want the 12 declared combos", len(got))
	}
	for _, s := range got {
		if s.Rows > 50 {
			t.Fatalf("combo %s returned %d rows over the page limit", s.Combo, s.Rows)
		}
	}
	// Deterministic discrimination: slowed production samples breach,
	// bypassed-control samples (delay elsewhere) do not, empty never passes.
	if _, pass := seriesWantedJudge(seriesWantedControlSamples("slow")); pass {
		t.Fatal("slow control passed the judge")
	}
	if _, pass := seriesWantedJudge(seriesWantedControlSamples("bypass")); !pass {
		t.Fatal("bypass control breached the judge")
	}
	if _, pass := seriesWantedJudge(nil); pass {
		t.Fatal("empty samples passed the judge")
	}
	// Whole-cohort fit: exact encoded lengths against every cap.
	fit := seriesWantedFitReport()
	if !fit.IdentityFit || !fit.ChildFit || !fit.EventFit || !fit.TerminalFit || !fit.JournalReachableFit || !fit.SamplesFit {
		t.Fatalf("reachable cohort does not fit: %+v", fit)
	}
	// Independent literal encodings (built here from literal field sets, not
	// via the production fit builders) must match the reported exact bytes.
	wantEvent, wantChild, wantTerminal, wantIdentity, wantSamples := worstLiteralLengths()
	if fit.EventBytes != wantEvent || fit.ChildBytes != wantChild || fit.TerminalBytes != wantTerminal || fit.IdentityBytes != wantIdentity {
		t.Fatalf("fit bytes = identity %d child %d event %d terminal %d, want literal %d/%d/%d/%d",
			fit.IdentityBytes, fit.ChildBytes, fit.EventBytes, fit.TerminalBytes, wantIdentity, wantChild, wantEvent, wantTerminal)
	}
	if fit.SamplesBytes != wantSamples {
		t.Fatalf("samples bytes = %d, want literal %d", fit.SamplesBytes, wantSamples)
	}
	if fit.JournalFullCapFit {
		t.Fatalf("full 256-event worst prefix unexpectedly fits the journal cap: %+v", fit)
	}
	if fit.Verdict != "FIT-REACHABLE-ONLY" {
		t.Fatalf("verdict = %q, want FIT-REACHABLE-ONLY (full-cap prefix honest gap)", fit.Verdict)
	}
	if fit.JournalReachableBytes != int64(fitReachableEvents)*(fit.EventBytes+1) ||
		fit.JournalFullCapBytes != int64(fitJournalEvents)*(fit.EventBytes+1) {
		t.Fatalf("journal arithmetic drifted: %+v", fit)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// TestSeriesWantedRetention proves the producer-side occurrence bytes: an
// actual production Wanted page becomes the wanted_snapshot relation of a
// canonical source occurrence that strict-decodes under the held Wanted
// protocol, refuses under a base protocol, and refuses legal-ID swaps.
// The sole-retainer event/terminal flow is proven in deploy/dev/redact.
func TestSeriesWantedRetention(t *testing.T) {
	db, lib := newSeriesWantedBenchDB(t)
	if _, err := seedSeriesWantedFixture(t.Context(), db, seriesWantedFixtureSpec{Episodes: 12, Slots: 2}); err != nil {
		t.Fatal(err)
	}
	// A scope policy so the snapshot revisions are all positive IDs.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO series_scope_policy
			(title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
			VALUES (1, 10, 1, 'all', 1, '{"kind":"none"}', 'enabled', NULL)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := lib.Wanted(t.Context(), library.WantedQuery{TitleID: 1, SlotID: 10, Limit: 5, EvaluatedAt: 1700000000, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 {
		t.Fatal("empty production page")
	}
	resultDigest := sha256.Sum256(mustJSON(page.Items))
	relation := seriesWantedSnapshotRelation(page, hex.EncodeToString(resultDigest[:]))
	attempt := strings.Repeat("a", 32)
	source := seriesWantedSource{
		Failure: seriesWantedFailure{
			BoundaryID: "BC-WANTED:execution:coverage:validate:receipt:identity",
			Stage:      "execution", Resource: "coverage", Emitter: "validate",
			Predicate: "receipt", Check: "identity", Reason: "coverage_receipt_refused",
		},
		Family: "child", Outcome: "failed", Status: "coverage_receipt_refused",
		Observation: 1, Operation: 1, Completed: 1,
		OriginalExit: json.RawMessage(`"unavailable"`), ProducerExit: json.RawMessage(`"unavailable"`),
		SinkExit: json.RawMessage(`"unavailable"`),
	}
	result := seriesWantedResult{Schema: 1, Representation: "inline", AttemptID: attempt, Exit: 7, ExitKnown: true, TimeoutKnown: true, Completion: "tree_quiescent"}
	occ := seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(source), Relation: mustJSON(relation), SourceResult: mustJSON(result)}
	raw := mustJSON(occ)
	decoded, err := decodeSeriesWantedOccurrence(raw, seriesWantedProtocol, attempt)
	if err != nil {
		t.Fatalf("producer occurrence refused: %v", err)
	}
	// Canonical bytes survive a decode/re-encode round trip byte-for-byte.
	if rebuilt := mustJSON(decoded); string(rebuilt) != string(raw) {
		t.Fatalf("occurrence bytes drifted:\n got %s\nwant %s", rebuilt, raw)
	}
	// Base protocol refuses the relation; Wanted protocol refuses its absence.
	if _, err := decodeSeriesWantedOccurrence(raw, strings.Repeat("c", 64), attempt); err == nil {
		t.Fatal("relation accepted under base protocol")
	}
	noRel := seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(source)}
	if _, err := decodeSeriesWantedOccurrence(mustJSON(noRel), seriesWantedProtocol, attempt); err == nil {
		t.Fatal("missing relation accepted under wanted protocol")
	}
	// Collision mutants: boundary/component swap and check swap refuse.
	swapped := source
	swapped.Failure.BoundaryID = "BC-WANTED:execution:coverage:validate:member:identity"
	badOcc := seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(swapped), Relation: mustJSON(relation), SourceResult: mustJSON(result)}
	if _, err := decodeSeriesWantedOccurrence(mustJSON(badOcc), seriesWantedProtocol, attempt); err == nil {
		t.Fatal("boundary/component swap accepted")
	}
	checkSwapped := source
	checkSwapped.Failure.Check = "status"
	badOcc = seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(checkSwapped), Relation: mustJSON(relation), SourceResult: mustJSON(result)}
	if _, err := decodeSeriesWantedOccurrence(mustJSON(badOcc), seriesWantedProtocol, attempt); err == nil {
		t.Fatal("check swap accepted")
	}
	// Foreign inline result refuses.
	foreign := result
	foreign.AttemptID = strings.Repeat("b", 32)
	badOcc = seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(source), Relation: mustJSON(relation), SourceResult: mustJSON(foreign)}
	if _, err := decodeSeriesWantedOccurrence(mustJSON(badOcc), seriesWantedProtocol, attempt); err == nil {
		t.Fatal("foreign inline result accepted")
	}
	// Every arm decodes under the held protocol.
	arms := map[string]seriesWantedRelation{
		"acquisition":      {Kind: "acquisition", ResultState: "unavailable"},
		"wanted_addressed": {Kind: "wanted_addressed", ResultState: "unavailable", TitleID: "1", SlotID: "10", QueryState: "retained", QuerySHA256: strings.Repeat("d", 64)},
		"coverage_link": {Kind: "coverage_link", ResultState: "unavailable", TitleID: "1", SlotID: "10", EpisodeID: "3", PartID: "3",
			FileID: "1000003", PublicationReceiptID: "9001", PublicationReceiptSHA256: strings.Repeat("c", 64),
			SelectedFileID: "1000003", SelectionID: "77", SelectionRevision: "1", MappingRevision: "1"},
	}
	for name, rel := range arms {
		o := seriesWantedOccurrence{SourceOrder: 1, Source: mustJSON(source), Relation: mustJSON(rel)}
		if _, err := decodeSeriesWantedOccurrence(mustJSON(o), seriesWantedProtocol, attempt); err != nil {
			t.Fatalf("arm %s refused: %v", name, err)
		}
	}
}

// worstLiteralLengths independently encodes the worst-case artifacts from
// literal field sets (no production fit builder is called) and returns
// their exact byte lengths: event, diagnostic child, terminal, identity,
// samples.
func worstLiteralLengths() (event, child, terminal, identity, samples int64) {
	a32, a64, b64, c64, d64, e64 := strings.Repeat("a", 32), strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64), strings.Repeat("e", 64)
	r64, s64 := strings.Repeat("r", 64), strings.Repeat("s", 64)
	boundary := "BC-WANTED:execution:query:admit:current_authority:denied"
	maxID := "9223372036854775807"
	identityStr := fmt.Sprintf(`{"schema":1,"run":"bench-20261210T101501Z","attempt":"%s","image":"sha256:%s","inputs":"%s","protocol":"%s","fixture":"%s","build":"%s"}`, a32, a64, b64, seriesWantedProtocol, d64, e64)
	failure := fmt.Sprintf(`{"boundary_id":"%s","stage":"execution","resource":"query","emitter":"admit","predicate":"current_authority","check":"denied","reason":"%s"}`, boundary, r64)
	source := fmt.Sprintf(`{"failure":%s,"family":"publication","outcome":"interrupted","status":"%s","observation":10000000,"operation":10000000,"completed":10000000,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}`, failure, s64)
	relation := fmt.Sprintf(`{"kind":"coverage_link","result_state":"retained","result_sha256":"%s","title_id":"%s","slot_id":"%s","episode_id":"%s","part_id":"%s","file_id":"%s","publication_receipt_id":"%s","publication_receipt_sha256":"%s","selected_file_id":"%s","selection_id":"%s","selection_revision":"%s","mapping_revision":"%s"}`, b64, maxID, maxID, maxID, maxID, maxID, maxID, c64, maxID, maxID, maxID, maxID)
	resultView := fmt.Sprintf(`{"schema":1,"representation":"inline","attempt_id":"%s","exit":255,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"tree_quiescent"}`, a32)
	occ := fmt.Sprintf(`{"source_order":256,"source":%s,"relation":%s,"source_result":%s}`, source, relation, resultView)
	eventStr := fmt.Sprintf(`{"schema":1,"attempt":"%s","seq":256,"boundary_id":"%s","stage":"execution","resource":"query","emitter":"admit","predicate":"current_authority","check":"denied","family":"publication","outcome":"interrupted","original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable","observation":10000000,"operation":10000000,"completed":10000000,"reason":"%s","original_source":%s}`, a32, boundary, r64, occ)
	diag := fmt.Sprintf(`{"schema":1,"attempt":"%s","run":"bench-20261210T101501Z","image":"sha256:%s","inputs":"%s","protocol":"%s","fixture":"%s","build":"%s","state":"failed","stage":"during_final","operation":10000000,"completed":10000000,"child_exit":"unavailable","failure":%s,"original_sources":[%s],"source_primary":256}`, a32, a64, b64, seriesWantedProtocol, d64, e64, failure, occ)
	refs := make([]string, fitCleanupCap)
	for i := range refs {
		refs[i] = fmt.Sprintf(`{"attempt":"%s","seq":256}`, a32)
	}
	terminalStr := fmt.Sprintf(`{"schema":1,"attempt":"%s","generation":10000000,"state":"interrupted","primary":%s,"cleanup":[%s],"last_stage":"during_final","last_operation":10000000,"child_exit":"unavailable","artifact_state":"incomplete","work_state":"private_retained","published":false,"event_count":256}`, a32, eventStr, strings.Join(refs, ","))
	sampleRow := `{"Combo":"cutoff-unknown","DurationNS":9223372036854775807,"Rows":50}`
	return int64(len(eventStr)), int64(len(diag)), int64(len(terminalStr)), int64(len(identityStr)), int64(seriesWantedSampleRows) * int64(len(sampleRow))
}

// TestSeriesWantedBudgetCLIRefusal smokes the operator dispatch: without
// the bench gate the CLI refuses before touching any store.
func TestSeriesWantedBudgetCLIRefusal(t *testing.T) {
	t.Setenv("BOXSET_SERIES_BENCH", "")
	dbPath := filepath.Join(t.TempDir(), "wanted-cli.db")
	var out, errb strings.Builder
	code := run([]string{"-series-wanted-budget", "-series-wanted-db", dbPath}, &out, &errb)
	if code != exitUsage {
		t.Fatalf("CLI refusal code = %d, want %d (stderr %q)", code, exitUsage, errb.String())
	}
	if !strings.Contains(errb.String(), "ineligible") {
		t.Fatalf("CLI refusal stderr = %q, want ineligible", errb.String())
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("refusal touched the store path (stat err %v)", err)
	}
}
