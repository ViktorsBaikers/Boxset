# SPIKE-001: Library query, collation and page feasibility

Owner: `internal/library/query_feasibility_test.go` (Browse SLICE-001).
Command:

```sh
scripts/dev-run.sh --timeout 600 -- env CGO_ENABLED=0 go test -count=1 -timeout=480s -v ./internal/library -run '^TestLibraryQueryFeasibility$'
```

## Fixture

One deterministic store, built in one write transaction:

- 10,000 canonical movie titles; every title has one primary `movie` slot and
  one library membership;
- the first ten names carry the mandatory scripts: Japanese, Korean, Chinese,
  Russian and Latin;
- the rest are fixed `Title 00000`… names.

The fixture is created through the schema triggers, so it exercises the same
key writes production uses (`title_collation` on insert and `name` update).

## What it proves

- **Order**: for `en`, `ja`, `ko`, `zh`, `ru` and `und`, the first page reports
  the full `total=10000` and the same stored key order; a continuation page
  never repeats a row.
- **Resolution**: `und` stays the declared root context instead of drifting to
  the language parser's guessed base.
- **Bounds**: a 500-row request returns a non-empty page no larger than 500;
  the 128 KiB payload target may end the page earlier and still leaves a valid
  continuation.
- **Plan**: `EXPLAIN QUERY PLAN` for the ordered key read names
  `title_collation_page`, so the page is an index walk, not a full scan with a
  client-side sort.
- **Cancellation**: an expired context returns an error, never a partial page.

No latency figure is a PASS here. Timing credit belongs to the later numeric
budget acquisition and the ADR 0010 reference profile.

## Failure handling

A failed order, count, continuation or plan check repairs the query/schema
design; it never truncates the controls or drops a mandatory script. The test
is not a substitute for the browser page or the API consumer proof, and it
does not claim the later filter/search/selection breadth.

## Scope change: B12/B13 selectors

This slice does not author `TestLibraryBudgetAcquisition` or
`TestLibraryProofRetention`. Numeric acquisition (B12) needs the admitted
reference profile and the later budget/judge owner; retention (B13) needs the
complete 26-leaf emitter map. Neither selector is implemented here, and this is
the recorded scope change: they remain named obligations of their owning later
slices, not empty pass placeholders. The page-bound proofs cover boundaries and
continuation only, not a numeric latency PASS.

## SLICE-004: incremental batch consistency

Owner: `internal/library/batch_test.go`, `internal/library/oracle_test.go`
(search oracle), `internal/library/crash_test.go` (batch scenario) and
`internal/server/library_projection_test.go` (HTTP reader). The rollup
oracle recomputes from `slot`/`title`/`slot_episode` with its own Go; the
search oracle recomputes from `title`/`title_alias` (manual set plus the
active generation) and never reads the term index.

Commands (worktree, `CGO_ENABLED=0`):

```sh
go test -count=1 -timeout 300s -v ./internal/library -run 'TestLibraryBatch|TestSearchOracleMatchesAfterBatchWrites|TestKilledBatchWriterLeavesNoPartialRows|TestSeriesScopeMembershipBatchCoalescesRollup'
go test -count=1 -timeout 300s ./internal/server -run 'TestLibraryProjection'
BOXSET_ORACLE_SEED=42 go test -count=1 -timeout 300s ./internal/library -run 'TestRandomizedMutationsMatchOracle'
```

Measured in the captured run recorded here (deterministic seeds, S2 and
scope fixtures; frame counts are that run's snapshot, not budget claims):

- AddEpisodes batch of 120 episodes into the two slots of one series:
  37 WAL frames, each slot's rollup revision moved exactly 1, episodes and
  missing each +120 per slot; replaying the identical batch wrote 0 frames
  and moved no revision. Post-batch digests are logged by the test
  (`slot 6 … Episodes:125 … Revision:3`, `slot 7 … Episodes:125 …
  Revision:2`).
- SetEpisodeAir fan-out to two slots: 10 WAL frames, revision +1 per slot;
  replaying the same air wrote 0 frames.
- One Write closure changing two series slots and a movie slot: oracle
  equal inside the open transaction and after commit, exact per-slot
  counts and one revision move each; every other title's rollup
  byte-identical. Killing that writer mid-transaction leaves base rows and
  rollups unchanged and oracle-equal after reopen; replay lands all three
  writes, each with its exact expected revision delta and counts.
- One `setSlotEpisodes` call carrying three marks for one slot and one for
  its sibling: 3 WAL frames in the captured run, revision +1 per affected
  slot (not per mark), oracle equal inside the open transaction and after
  commit, every other title untouched; replaying the identical batch wrote
  0 frames and moved no revision.
- Membership batch (series scope): applying a preset that monitors three
  episodes of one slot in one transaction writes the rows together and
  moves that slot's rollup revision exactly once (12 WAL frames in the
  captured run); the sibling slot is untouched, and replaying the same
  changes through the batch writer writes 0 frames.
- Search oracle agrees with `Search` after enroll, rename, alias-set,
  staging, generation activation and delete steps, checked after every
  step; staging aliases stay invisible until activation.
- HTTP reader (`GET /api/v1/library/titles`) and `Rollups` agree on spine,
  counts and size after each real write and after a no-op replay.

The zero-churn probes are sensitive because each is paired with a real
change in the same test that must write frames and move revisions; a blind
probe fails those positive controls.
