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
