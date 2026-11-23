# M00a closure: measured records, unpins and dispositions

This record indexes the measured results, pins and dispositions below to the
repository artifact that owns each one. A number below is either recomputed from a
retained artifact, read from a retained tool result, or a source constant that a
test or the host audit reads back. Nothing here turns a historical run into a
current one, an unbuilt measurement into a result, or a process kill into a
power-loss proof.

The machine audit is `sh scripts/closure-records-test.sh`; it recomputes the parser
percentiles from the retained samples, reads the store baseline and the source
constants, compares both principles copies byte for byte, audits the disposition
and parity tables, resolves every measured-record `closure.*` key to its retained
run under `docs/spikes/data/<run>`, reconciles the limitation section against the
dated audit-entry ledger snapshot, and refuses a planted wrong number, owner,
status or principle.

## Numeric records

Unit `-` marks a name, digest or date. Values are exact strings as published; the
audit normalizes only the source's underscore separators.

| Key | Value | Unit | Owner | Evidence |
| --- | --- | --- | --- | --- |
| parser.p50_ns | 83215 | ns | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.p99_ns | 516380 | ns | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.samples | 52410 | samples | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.rounds | 30 | rounds | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.cases | 1679 | cases | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.items | 1747 | items | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.compile_ns | 21120210 | ns | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.run | bench-20261019T140736Z | - | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.date | 20261019 | - | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| parser.inputs_sha256 | 0f3e5a3c812f4941f68618efc472439bdd79b01601981e862cc3ec18572fd8eb | - | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl |
| store.executions | 5 | executions | M00a | bench/store/baseline.json |
| store.warm_probes | 1200 | probes | M00a | bench/store/foreground_test.go |
| store.rounds | 5 | rounds | M00a | bench/store/foreground_test.go |
| store.probes_per_round | 4000 | probes | M00a | bench/store/foreground_test.go |
| store.seed | 20261019 | - | M00a | bench/store/foreground_test.go |
| store.host_cpus | 4 | CPUs | M00a | bench/store/baseline.json |
| store.host_gomaxprocs | 4 | - | M00a | bench/store/baseline.json |
| store.churn.commit.p50_ns | 45137 | ns | M00a | bench/store/baseline.json |
| store.churn.commit.p95_ns | 148221 | ns | M00a | bench/store/baseline.json |
| store.churn.commit.p99_ns | 276051 | ns | M00a | bench/store/baseline.json |
| store.churn.read.p50_ns | 133159 | ns | M00a | bench/store/baseline.json |
| store.churn.read.p95_ns | 386367 | ns | M00a | bench/store/baseline.json |
| store.churn.read.p99_ns | 684341 | ns | M00a | bench/store/baseline.json |
| store.churn.wait.p50_ns | 1189173 | ns | M00a | bench/store/baseline.json |
| store.churn.wait.p95_ns | 4767961 | ns | M00a | bench/store/baseline.json |
| store.churn.wait.p99_ns | 7623859 | ns | M00a | bench/store/baseline.json |
| store.skew.commit.p50_ns | 46950 | ns | M00a | bench/store/baseline.json |
| store.skew.commit.p95_ns | 190784 | ns | M00a | bench/store/baseline.json |
| store.skew.commit.p99_ns | 307519 | ns | M00a | bench/store/baseline.json |
| store.skew.read.p50_ns | 157555 | ns | M00a | bench/store/baseline.json |
| store.skew.read.p95_ns | 800905 | ns | M00a | bench/store/baseline.json |
| store.skew.read.p99_ns | 1094243 | ns | M00a | bench/store/baseline.json |
| store.skew.wait.p50_ns | 1240852 | ns | M00a | bench/store/baseline.json |
| store.skew.wait.p95_ns | 4791015 | ns | M00a | bench/store/baseline.json |
| store.skew.wait.p99_ns | 7657099 | ns | M00a | bench/store/baseline.json |
| store.churn.shape | titles=16 episodes=50 hot=0 writers=4 readers=4 lifetime=20ms skewed=false warm=1200 rounds=5 probes_per_round=4000 seed=20261019 aggregate=full-sample-nearest-rank | shape | M00a | bench/store/baseline.json |
| store.skew.shape | titles=8 episodes=20 hot=1500 writers=4 readers=4 lifetime=0s skewed=true warm=1200 rounds=5 probes_per_round=4000 seed=20261019 aggregate=full-sample-nearest-rank | shape | M00a | bench/store/baseline.json |
| base.max_bytes | 128 | bytes | M00a | internal/server/base.go |
| base.placeholder | /__boxset_base__ | - | M00a | internal/server/shell.go |
| go.version | 1.27.2 | - | M00a | deploy/dev/Dockerfile |
| go.sha256 | ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fe5 | - | M00a | deploy/dev/Dockerfile |
| bun.version | 1.4.3 | - | M00a | deploy/dev/Dockerfile |
| bun.sha256 | 3e730528d89775f03f87f05c06787c4df4099d0a37f3f252e7b829cb23816e18 | - | M00a | deploy/dev/Dockerfile |
| golangci.version | 2.14.0 | - | M00a | deploy/dev/Dockerfile |
| golangci.sha256 | ab90aeb7b066f92a33415b638a50fe5344bbb75a0d32ad30cc248d88f81032ab | - | M00a | deploy/dev/Dockerfile |
| sqlc.version | 1.31.1 | - | M00a | deploy/dev/Dockerfile |
| sqlc.sha256 | 497ae4fcdfa64c5b0c311ffe4c2bd991e43991e82e5367792ed78bc2dca27354 | - | M00a | deploy/dev/Dockerfile |
| benchstat.version | v0.0.0-20261009192801-be2c69fb417e | - | M00a | deploy/dev/Dockerfile |
| benchstat.sha256 | 42b000aca577aab5c6c125216511bb253deb7f82c111f657386743959bbd8a0a | - | M00a | deploy/dev/Dockerfile |
| benchstat.h1 | IB9P+pA897fozv0n9ldn+jTDNWtEMfbomaXXa4dKr74= | - | M00a | deploy/dev/Dockerfile |
| chrome.version | 156.0.8078.4 | - | M00a | deploy/dev/Dockerfile |
| chrome.sha256 | c3e50596aef52c58f8fda3c6b3411c33d34c88b177b3ed1c2243359fd3b8ba20 | - | M00a | deploy/dev/Dockerfile |
| debian.digest | sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f | - | M00a | deploy/dev/Dockerfile |
| sqlite.module | v1.60.1 | - | M00a | go.mod |
| regexp2.module | v2.8.4 | - | M00a | go.mod |
| goose.module | v3.28.0 | - | M00a | go.mod |
| bun.tools | 8 | tools | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.failed | 0 | tools | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.skipped | 0 | tools | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.component_tests | 2/2 | tests | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.playwright | 5/5 | tests | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.axe_violations | 0 | violations | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.captures | 4 | files | M00a | docs/spikes/s5-bun-toolchain.md |
| bun.date | 2026-10-16 | - | M00a | docs/spikes/s5-bun-toolchain.md |
| closure.list_budget_ns | 20000000 | ns | M00a | bench/effects/closure_protocol.go |
| closure.fts_budget_ns | 10000000 | ns | M00a | bench/effects/closure_protocol.go |
| closure.start_budget_ns | 100000000 | ns | M00a | bench/effects/closure_protocol.go |
| closure.control_hold_ns | 150000000 | ns | M00a | bench/effects/closure_protocol.go |
| closure.executions | 20 | executions | M00a | bench/effects/closure_protocol.go |
| closure.pairs | 10 | pairs | M00a | bench/effects/closure_protocol.go |
| closure.list_cases | 24 | cases | M00a | bench/effects/closure_protocol.go |
| closure.fts_cases | 2 | cases | M00a | bench/effects/closure_protocol.go |
| closure.movies | 10000 | titles | M00a | bench/effects/closure_fixture.go |
| closure.series | 5000 | titles | M00a | bench/effects/closure_fixture.go |
| closure.titles | 15000 | titles | M00a | bench/effects/closure_fixture.go |
| closure.episodes | 150000 | episodes | M00a | bench/effects/closure_fixture.go |
| closure.slot_episodes | 300000 | rows | M00a | bench/effects/closure_fixture.go |
| closure.history | 500000 | rows | M00a | bench/effects/closure_fixture.go |
| closure.releases | 1000 | rows | M00a | bench/effects/closure_fixture.go |
| closure.aliases | 30000 | rows | M00a | bench/effects/closure_fixture.go |
| closure.slots | 30000 | slots | M00a | bench/effects/closure_fixture.go |
| closure.memberships | 22500 | rows | M00a | bench/effects/closure_fixture.go |
| closure.seed_seconds | 480 | seconds | M00a | bench/effects/closure_fixture.go |
| closure.seed_memory_bytes | 2147483648 | bytes | M00a | bench/effects/closure_fixture.go |
| principles.sha256 | f9be518fdf3b98dc3fe073384ad25b2e8c0974446c9ab7b964f7fafde903c2a3 | - | M00a | docs/devrites/principles.md |
| closure.list_p95_ns | 4283611 | ns | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/samples/samples.jsonl |
| closure.fts_p95_ns | 1932116 | ns | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/samples/samples.jsonl |
| closure.start_p95_ns | 23933467 | ns | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/samples/samples.jsonl |
| closure.run | bench-20261120T055043Z | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/samples/samples.jsonl |
| closure.candidate | 98f627f8935937562c76cc97697771426e5b59db63a44a8f20d60c37f2658253 | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/samples/samples.jsonl |
| closure.image_sha256 | sha256:e28ceb60089dd89e8fd2910c855ab4173aba090807146e2375aa9f2fff47aa30 | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/execution-only.json |
| closure.inputs_sha256 | 54455834b9127a17e0a3d9ea2b703bd894bcb11ef61109bc0d556d473c3afcb8 | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/execution-only.json |
| closure.protocol | closure-v1 | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/execution-only.json |
| closure.verdict | CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/judge.log |
| closure.evidence | docs/spikes/data/bench-20261120T055043Z | - | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/execution-only.json |

## What each family means

- **Parser.** `docs/spikes/s1-parser.md` records the historical AC-021-LATENCY
  result for candidate digest prefix `0d51cdce` on 2026-10-19, published as
  `bench-20261019T140736Z`. The table's p50 and p99 are recomputed from the 30
  retained `ns` rounds; 52,410 is 30 x 1,747. It is a dated historical result, not
  a fresh assembled pass of the current tree.
- **Store.** `bench/store/baseline.json` is the retained median of five executions
  of the synthetic foreground series on linux/amd64, Go 1.27.2, four CPUs, no race
  and no swap. It is not a production Library list/search measurement; those
  budgets remain with their owning measurement and its action gate.
- **Base.** The runtime base is implemented, not measured. `maxBaseLen` is 128
  bytes and the build placeholder is `/__boxset_base__`; `docs/spikes/s3-base.md`
  records the accepted and refused forms and the tests that assert them.
- **Tool pins.** The development image pins every direct tool by exact version and
  SHA-256 (the benchstat module also by normalized h1). A host editor may mirror
  them for convenience; only the image pins are recorded here.
- **Bun.** EVID-002 on 2026-10-16 ran all eight web tools on Bun 1.4.3 in the
  `work` image: component tests 2/2, Playwright 5/5, zero axe violations, the
  generated-message compile, four validators and four captures.
- **Closure.** The closure-v1 protocol, judge and accepted population are
  implemented, so their constants are source facts. No budget-eligible closure-v1
  series is retained in this repository. The retained owner-declared execution-only
  series (DEC-RESUME-1117-RELAX-HZN002) is non-reserved-window/not-budget-valid;
  the measurement disposition is `execution-only-not-budget-valid` with its owner
  and reason below. For that series,
  the record adds exactly ten measured keys: `closure.list_p95_ns`,
  `closure.fts_p95_ns` and `closure.start_p95_ns` are the nearest-rank p95
  (ceil(95*N/100)-1 on the sorted values, the judge's own rule) over the pooled
  raw samples of the retained run — list case ids below 24, fts case ids 24 and
  above, and job `start_ns` respectively; `closure.run` names the run leaf;
  `closure.candidate` is the head binary sha256 both aa arms carry in the wire
  header; `closure.image_sha256`, `closure.inputs_sha256` and `closure.protocol`
  bind the runner's `execution-only.json` declaration to the same wire header
  fields; `closure.verdict` is the retained execution-only judge marker
  `CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false` in
  `docs/spikes/data/<run>/judge.log`; and `closure.evidence` names the retained
  run directory. Every measured number is non-reserved-window/not-budget-valid:
  execution-only evidence supplies no baseline, no establishment and no budget
  verdict, and the disposition becomes `execution-only-not-budget-valid` only
  after that judged verification; `measured-synthetic` remains reserved for a
  future budget-valid judged PASS.

## Dispositions

A status is one of `implemented`, `measured-historical`, `measured-synthetic`,
`execution-only-not-budget-valid`, `identical`, `not-run`, `unproven` or
`not-proven`. `not-run`, `unproven` and `not-proven` rows state `reason=` and
never render as a pass.

| Key | Status | Owner | Evidence | Basis |
| --- | --- | --- | --- | --- |
| parser.latency | measured-historical | M00a | docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl | 2026-10-19 candidate 0d51cdce; not a fresh assembled pass of the current tree |
| store.foreground | measured-synthetic | M00a | bench/store/baseline.json | four-CPU synthetic foreground surrogate; production list/search budgets remain action-gated |
| base.url | implemented | M00a | internal/server/base.go | root and /media rewrite; a bad base is refused before listen |
| bun.toolchain | measured-historical | M00a | docs/spikes/s5-bun-toolchain.md | Bun 1.4.3 on 2026-10-16, EVID-002 |
| tools.pins | implemented | M00a | deploy/dev/Dockerfile | exact version and SHA-256/digest; benchstat h1 checked in the image |
| closure.budgets | implemented | M00a | bench/effects/closure_protocol.go | protocol, population and judge implemented |
| closure.measurement | execution-only-not-budget-valid | root (action-gated) | docs/spikes/data/bench-20261120T055043Z/execution-only.json | non-reserved-window/not-budget-valid execution-only series (DEC-RESUME-1117-RELAX-HZN002); no baseline, establishment or budget verdict |
| restore.minimal | implemented | M00a | cmd/boxset/restore_integration_test.go | restore, journal resume, key import and secret reenter |
| access.handoff | unproven | M01b | docs/adr/0012-admission-probe-child-and-retention-boundaries.md | reason=a successful leader exit, process group, missing PID or parent-death signal alone does not prove descendant quiescence |
| durability.power-loss | not-proven | none (hardware) | docs/portability.md | reason=process kill and application-crash tests are not power-loss proof; no hardware certification is claimed |
| principles.identity | identical | M00a | docs/devrites/principles.md | both copies compare byte for byte; no principle was edited |
| dev.commands | implemented | M00a | Makefile | the public targets and their concrete equivalents |
| user.examples | implemented | M00a | docs/user/first-access-recovery.md | the exact copied commands run in `TestClosureUserExamples` |

## Closure limitation: pending measurement gates

At audit entry 2026-11-20T07:56:50Z, 17 of 18 ledger rows were met; AC-042 was pending.
The audit-entry unmet gates were AC-042; no unmet gate is described as never passes.
The snapshot source is the exported immutable ledger
`.devrites/work/boxset-m00a-closure/references/audit-entry-ledger-20261120T075650Z.md`
(sha256 a8548d3fe217e6ee7f06fb72bb594169f6bb90cc90deb03c816aa0fd9abca7c0, audit entry
2026-11-20T07:56:50Z); `BOXSET_CLOSURE_AUDIT_LEDGER` names this exported snapshot at the
final audit. The four `-R2` gates are met on this candidate: AC-004-R2 (the five-target
command consumer with a prepared bundle), AC-038-R2 (healthy aa measurement series),
AC-039-R2 (query-slow control) and AC-039-BULK-R2 (write-block control). Their
historical ABANDON rows stay in the archived ledger as records, not passes.
`CLOSURE-COMMANDS-PASS` was produced by the retained AC-004-R2 transcript.

The retained owner-authorized series (DEC-RESUME-1117-RELAX-HZN002) is: prepare
bench-20261120T055010Z (READY e382c372d1a8577c33f477239e2cdb569992a64fda97b4101c05da7575bb4c4b,
ORIGIN 43da0ee6b83e7de4b4ae0fa3e246552d); aa run bench-20261120T055043Z with
command-proof.json receipt sha256:d4b6b27d49ddab46d6c66b0d3854244fe7f53d1861f9e5a446499be057b538a7
and judge.log; query-slow bench-20261120T055044Z and write-block bench-20261120T055045Z,
each with judge.log; work image sha256:e28ceb60089dd89e8fd2910c855ab4173aba090807146e2375aa9f2fff47aa30;
header inputs 54455834b9127a17e0a3d9ea2b703bd894bcb11ef61109bc0d556d473c3afcb8; protocol
closure-v1. The judges printed `CLOSURE-EXECUTION-PASS mode=aa`,
`CLOSURE-EXECUTION-PASS kind=query-slow` and `CLOSURE-EXECUTION-PASS kind=write-block`,
all `window=non-reserved budget_valid=false`.

Every recorded number is non-reserved-window/not-budget-valid. The absolute budgets
(list-50 p95≤20 ms, FTS p95≤10 ms, job-start≤100 ms) and the relative regression
predicates are NOT-RUN; no baseline, establishment or budget verdict is claimed from
execution-only evidence. ADR 0010/0013 reference-profile validity remains the standard
for any future budget claim.

Manual and staging alias sets are capped at 128 per set (`maxAliasesPerSet` in
`internal/library/search.go`), so the per-row document rebuild cost is bounded.
The byte ceiling is derived, not measured: an alias contributes at most 128 B
plus its 1 B U+0001 separator to the document, so one full set adds at most
16,512 B; each per-row rebuild rewrites the growing document, about 1 MiB
cumulative over one full set and about 2 MiB worst case across the manual and
active sets of one title.
`title_search_doc_generation_au` is one set-based statement inside the activation
writer transaction, bounded by the generation's title span; its writer-hold
before/after measurement is `cannot_verify` until a reserved-window budget series
exists (budgets NOT-RUN per DEC-RESUME-1117-RELAX-HZN002).

The audit reconciles this section against root's dated immutable audit-entry ledger
snapshot when `BOXSET_CLOSURE_AUDIT_LEDGER` names it, and against the live ledger
otherwise. The audit's own gate AC-042 is pending at audit entry; the final 18/18
accounting belongs to root's post-edit native status and transcript, never to this
audit.

## Host observation diagnostics

Failed host observations print `dev-run: bench_obs stage=... branch=...` at
each reached failure leaf; healthy observations print no failure line. Branches
use fixed map components, never paths, CPU lists, task names or environment
values. Overlap branches add the same validated, once-read `allowed`, `runnable`,
`seen` and `sibling` counts used by the predicate.
Live sampler diagnostics reach the acquisition log on a separate descriptor;
raw helper stderr stays suppressed. The runner keeps its original failure status,
and `emit_identities` forwards each available diagnostic once.

Overlap precedence is `foreign_runnable`, then `foreign_allowed`, then
`sibling_runnable`. The retained event keeps the existing combined
`BD-AFFINITY` row and carries that branch as its reason. An unparseable mounted
device tuple prints `mounted_identity_shape` and retains that reason on the
existing `BD-MOUNTS:<stage>:work:proc_stat:mounted_identity:identity` row;
`identity` remains the event check.

Offline branch fixtures and alias/missing-line mutants run under
`sh scripts/dev-run-test.sh --classifier-self-check`. Real helper validation of
the overlap reasons and malformed mount tuple runs under
`sh scripts/dev-run-test.sh --bench-retention-self-check`. These diagnostics
change neither eligibility nor budgets and establish no measurement result.


## What is deliberately not claimed

- No fresh parser, access or store timing is published here. The parser
  number is historical; the store number is a synthetic surrogate; the closure
  series is retained execution-only, non-reserved-window/not-budget-valid.
- No execution-only evidence is budget-valid. The declared opt-in
  (DEC-RESUME-1117-RELAX-HZN002) records execution on the current non-reserved
  host as non-reserved-window/not-budget-valid; it establishes no baseline,
  passes no budget gate, and the budget claims remain NOT-RUN.
- No power-loss durability is claimed from a process kill, a crash test or a
  journal test. ADR 0003 and `docs/portability.md` own that distinction.
- The access handoff remains unproven. ADR 0012 assigns the artwork-worker
  parent-death and restart proof to M01b before its effects are enabled, and the
  notification-script and package/service lifetime extensions to M10 and M15.
- Windows restore, key import and secret reenter are compiled and refused or
  documented where applicable; their runtime is `NOT-RUN` and not claimed.

## Reproduction

```sh
sh scripts/closure-records-test.sh
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -v -tags=integration ./cmd/boxset -run "^TestClosureUserExamples$"'
```

The first command also runs the second, audits the numeric, disposition, parity and
spike tables, reconciles the limitation section, and injects twenty-four planted
controls: a wrong number, a missing parity owner, a stale unproven status, a
principle mismatch, a deleted numeric row, a truncated pin, a repointed pin
evidence path, a changed owner, traversal evidence, a mutated spike line,
repointed disposition evidence, a fabricated measured number, missing measured
evidence, an unmeasured status, audit self-credit, perturbed declaration image,
inputs and protocol bindings (one control each), unequal candidate arms, a
removed judge verdict marker, empty candidate arms, two case-id renumbers across
the list/fts split, and a reordered samples file that must stay accepted.
Disposable fixtures prove the ten-key measured-record schema, the
17-met/AC-042-pending first completion and the failed-measurement snapshot
branch. It prints `CLOSURE-RECORDS-PASS` only when every check and all
twenty-four controls passed.
