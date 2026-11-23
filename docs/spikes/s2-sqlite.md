# S2 SQLite spike: schema, connection policy and the foreground write series

Status: the canonical schema, the connection policy and the synthetic foreground
write series are implemented and the retained baseline is present. The baseline is
a synthetic store measurement, not a production Library list/search budget. The
production list/search budgets and a hardware power-loss proof are not measured
here and are not claimed.

## Driver and policy constants

`go.mod` pins `modernc.org/sqlite` v1.60.1 behind `database/sql`; migrations run
through `github.com/pressly/goose/v3` v3.28.0. There is one writer connection and
a reader pool of `max(1, min(4, GOMAXPROCS))`.

Every physical connection is given the policy in `internal/store/conn.go`, and each
setting is read back; a differing read-back refuses the connection with
`store: connection policy mismatch` instead of handing out an unchecked one.

| Setting | Value | Meaning |
| --- | --- | --- |
| `foreign_keys` | 1 | enforced on every connection |
| `busy_timeout` | 5000 ms | a writer waits for the current writer |
| `cache_size` | -8192 KiB (8 MiB) | negative means KiB, not pages |
| `mmap_size` | 67108864 bytes (64 MiB) | capped per process address size |
| `journal_size_limit` | 67108864 bytes (64 MiB) | WAL truncation bound |
| `journal_mode` | `wal` | fixed once at bootstrap, read back everywhere |
| `synchronous` | 2 (`FULL`) | accepted ADR 0003 policy |
| `auto_vacuum` | 2 (`INCREMENTAL`) | fixed once at bootstrap |
| `query_only` | 0 writer / 1 reader | the reader pool cannot write |
| `fullfsync`, `checkpoint_fullfsync` | 1 on darwin, 0 elsewhere | enforced on darwin only, recorded everywhere |

The migration runner verifies the SHA-256 of every applied file and refuses an
edited merged migration; a refused file leaves no persistent PRAGMA write behind.
`boxset_schema_hash` records each applied file's digest in the same transaction as
the goose version.

## Retained series

`bench/store/baseline.json` is the retained baseline produced by the foreground
series. Its host facts are linux/amd64, Go 1.27.2, 4 CPUs, `GOMAXPROCS=4`,
`race=false`, swap-in and swap-out pages unchanged at 0, so the run was not raced
and did not swap. It holds five executions; each workload value below is the
median of the five per-execution series, and each series is nearest-rank
percentiles over every measured sample of all five windows.

| Workload | Shape | Commit p50 | Commit p95 | Commit p99 | Read p50 | Read p95 | Read p99 | Wait p50 | Wait p95 | Wait p99 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| churn | titles=16 episodes=50 hot=0 writers=4 readers=4 lifetime=20ms skewed=false warm=1200 rounds=5 probes_per_round=4000 seed=20261019 | 45,137 | 148,221 | 276,051 | 133,159 | 386,367 | 684,341 | 1,189,173 | 4,767,961 | 7,623,859 |
| skew | titles=8 episodes=20 hot=1500 writers=4 readers=4 lifetime=0s skewed=true warm=1200 rounds=5 probes_per_round=4000 seed=20261019 | 46,950 | 190,784 | 307,519 | 157,555 | 800,905 | 1,094,243 | 1,240,852 | 4,791,015 | 7,657,099 |

All values are nanoseconds on the wall clock. "Commit" is the `Commit` call, "read"
runs the three plan queries, and "wait" is a tiny write queued behind the
workload's writers, including a retired connection's reconnect.

The exact queries and plans are in each `Executions[].Workloads[].Plans` entry;
the aggregate `Workloads[].Plans` is null by design. The memory, WAL,
write-amplification, allocation and connection-churn counters are beside the
percentiles. The series is excluded under `-race` with the other timing tests; the
predicate checks stay race-eligible.

## Re-run and judge

The measurement mode writes the baseline file, so it is not a way to re-measure
over the retained evidence. A later run captures `bench/store/compare.json` and
the judge reads both files in the same child, because the runner does not export
the container's work tree:

```sh
scripts/dev-run.sh -- sh -euc 'env CGO_ENABLED=0 BOXSET_STORE_FOREGROUND=compare go test -count=1 ./bench/store -run "^TestForegroundSeries$"; exec env CGO_ENABLED=0 BOXSET_STORE_FOREGROUND=judge go test -count=1 -v ./bench/store -run "^TestForegroundSeries$"'
```

Without `BOXSET_STORE_FOREGROUND` the test skips; a skip is not evidence. A
record-mode run is the only writer of `baseline.json` and belongs to a deliberate
baseline replacement, never to an ordinary check.

## What this does not prove

- It is not a production-library list or search measurement. The real p50/p95/p99
  budgets for those operations remain with the library list/search owner and its
  action-gated measurement.
- It is not a power-loss proof. Process-kill and crash tests establish
  application-crash recovery only; hardware and filesystem flush behaviour is
  separate evidence (ADR 0003, `docs/portability.md`).
- The baseline is one host profile (four CPUs). It does not establish another
  machine, architecture or storage device.

The canonical schema adds STRICT tables, real foreign keys with cascades and
composite keys for the slot/episode ownership rules, stable slot keys, canonical
title membership and the per-title rollup/search projections. The complete
current shape is in `internal/store/migrations/`.
