# Developing Boxset

Boxset runs on the development server inside containers. The host needs Docker,
Docker Compose and git. The five container targets `make dev`, `make test`,
`make lint`, `make build` and `make bench` run inside the pinned image and need
no host Go, Bun, Node or compiler. The measurement flow around them also needs
host tools; Measurements names each one and its refusal. Every target in
this page runs from the repository root and uses the same pinned image as the
gates, so a result on the host's own toolchain is not a result for this project.

## The public targets

| Target | What it does |
| --- | --- |
| `make dev` | starts the backend with live reload and the Vite dev server in one container |
| `make test` | runs the Go tests, the small race set and the Bun tests |
| `make lint` | runs `go vet`, golangci-lint and the web checks |
| `make build` | builds the embedded SPA and the static production binary into `bin/` |
| `make bench` | runs one closure-v1 acquisition series |
| `make fixtures-record` | records one outbound contract fixture set |

### Live development

```sh
make dev
```

The backend answers on `127.0.0.1:8484` and Vite on `127.0.0.1:5173`. Both binds
are loopback-only. From another machine, forward them over SSH:

```sh
ssh -L 8484:127.0.0.1:8484 -L 5173:127.0.0.1:5173 <dev-host>
```

The concrete equivalent is:

```sh
docker compose -f compose.dev.yaml up --build --renew-anon-volumes
```

The service runs as uid 1000 with a read-only root filesystem. `/config`, the Bun
and Go caches and `web/node_modules` are named volumes; the SPA output is an
anonymous volume copied up from the image and renewed by every `make dev`. The
first start uses the in-image dependency seed, so it does not reach the network.

### Tests, lint and build

```sh
make test
```

This is three pinned invocations, each in its own child: the ordinary, race and
lint children request the 1800 s runner deadline, the bench child requests
3600 s, and every other child keeps the 600 s default.
The ordinary child also passes an inner `-timeout 1770s` to go test, below the
runner ceiling, so Go's default 10 m binary timeout cannot cut the long ordinary
cohort short.
It also passes `-p 1`, so go test runs one package at a time: the internal/child
observer-precedence subtests use 0.30 s wall waits that starve under package
parallelism on the non-reserved host.

```sh
scripts/dev-run.sh --timeout 1800 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -p 1 -timeout 1770s ./...'
scripts/dev-run.sh --timeout 1800 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
scripts/dev-run.sh -- bun --cwd=web run test
```

```sh
make lint
```

```sh
scripts/dev-run.sh --timeout 1800 -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'
```

```sh
make build
```

```sh
docker build -f deploy/dev/Dockerfile --target binary --output type=local,dest=bin .
```

The build does not use a host toolchain or a host shell. `bun` is the only
JavaScript runtime and package manager; never add `node_modules` generated outside
the image and never commit an npm, pnpm or yarn lockfile.

### Fixtures

```sh
make fixtures-record SET=outbound-contract
```

```sh
scripts/dev-run.sh --write 'internal/outbound/testdata/fixtures/outbound-contract' -- env CGO_ENABLED=0 go run ./internal/fixture/record -set 'outbound-contract'
```

Replay is the default in tests; a test that reaches the network fails.

## Measurements

`make bench` runs one acquisition series against prepared inputs. It needs the
owner's reserved CPUs in `CPUSET`, a fresh `RUN` directory, a `MODE` and an
explicit `INPUT_RUN` produced by `prepare`. The recipe refuses a missing or
malformed `INPUT_RUN` before it reaches Docker.

The measurement flow also needs host tools. `prepare` refuses a missing built
SPA shell in `internal/server/dist` with `prepare_shell_unavailable`, missing
`jq` with `prepare_jq_unavailable`, a missing or failing host `go version` with
`prepare_toolchain_unavailable`, and a missing pinned `benchstat` on the host
PATH with `prepare_benchstat_unavailable`; it also needs `BOXSET_CLOSURE_IMAGE`
naming the immutable work image (`prepare_image_unavailable`). A series refuses
missing `jq` with `run_jq_unavailable` before it reaches Docker.

Prepare one input run, then use it for each series:

```sh
inputs="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
sh scripts/bench-compare.sh prepare --first --out "$inputs"
```

Healthy A/A series:

```sh
run="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
make bench CPUSET="$BOXSET_BENCH_CPUSET" RUN="$run" MODE=aa INPUT_RUN="$inputs"
```

Query-slow control series:

```sh
query="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
make bench CPUSET="$BOXSET_BENCH_CPUSET" RUN="$query" MODE=query-slow INPUT_RUN="$inputs"
```

Write-block control series:

```sh
block="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
make bench CPUSET="$BOXSET_BENCH_CPUSET" RUN="$block" MODE=write-block INPUT_RUN="$inputs"
```

The concrete equivalent of the healthy target is:

```sh
sh scripts/bench-compare.sh run --inputs "$inputs" --mode aa --cpuset "$BOXSET_BENCH_CPUSET" --run "$run"
```

The runner also needs `BOXSET_BENCH_CONFIG`: an empty directory on local NVMe ext4
with no trailing slash, dot component or symlink. The owner reserves the CPUs; no
agent changes host scheduling. A series that is not eligible, or that never ran,
is not a passing measurement.

### Execution-only opt-in

`BOXSET_BENCH_EXECUTION_ONLY=1` is the owner-declared execution-only opt-in
(DEC-RESUME-1117-RELAX-HZN002). It admits one measured series on the current
non-reserved host and records every number explicitly as
non-reserved-window/not-budget-valid. It is bench-only: exactly `1` opts in,
unset or empty keeps the default reserved-window refusal byte-for-byte, and any
other value, or a set value without `--bench`, refuses before Docker with
`dev-run: bench_invalid side=execution_only`, exit 125. The opt-in never passes
a budget gate, never establishes a baseline, and the ordinary judge and
`establish` refuse a declared run with `CLOSURE-BENCH-INVALID
reason=execution_only_run`; only the judge's own `-execution-only` mode
verifies it.

A declared bench run emits
`dev-run: bench_mode execution-only window=non-reserved budget_valid=false`
and publishes `RUN/execution-only.json`, the fixed-key declaration
`{"declaration":"execution-only","window":"non-reserved","budget_valid":false,"run","image","inputs","protocol":"closure-v1"}`,
beside the three stage records through the same leafless publication seam.

`prepare --first` refuses `prepare_benchstat_unavailable` unless the pinned benchstat
is on the host PATH, and `prepare_image_unavailable` unless `BOXSET_CLOSURE_IMAGE`
names the immutable work image. The retained series used `/home/brooke/go/bin` and
`sha256:e28ceb60089dd89e8fd2910c855ab4173aba090807146e2375aa9f2fff47aa30`:

```sh
export PATH="/home/brooke/go/bin:$PATH"
export BOXSET_CLOSURE_IMAGE=sha256:e28ceb60089dd89e8fd2910c855ab4173aba090807146e2375aa9f2fff47aa30
inputs="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
sh scripts/bench-compare.sh prepare --first --out "$inputs"
export BOXSET_CLOSURE_INPUTS_SHA256="$(sha256sum "$inputs/inputs.json" | cut -d' ' -f1)"
```

The prerequisites are the same as any series: the pinned image, the owner's
`BOXSET_BENCH_CPUSET`, `BOXSET_BENCH_CONFIG` on local NVMe ext4, a prepared
`INPUT_RUN`, and the retained READY digest exported as
`BOXSET_CLOSURE_INPUTS_SHA256`. All Go/Bun/benchstat/build-info execution stays
inside the pinned image; there is no host-runtime alternative. Declare the
opt-in for the bench step only:

```sh
export BOXSET_BENCH_EXECUTION_ONLY=1
run="docs/spikes/data/bench-$(date -u +%Y%m%dT%H%M%SZ)"
make bench CPUSET="$BOXSET_BENCH_CPUSET" RUN="$run" MODE=aa INPUT_RUN="$inputs"
```

`scripts/closure-commands-test.sh --acquire` scopes the declaration for you:
it holds the exported value at entry, runs every non-bench step with it unset
(the six dev-run.sh-backed steps would refuse it), and hands the exact declared
value to `make bench` alone. It never synthesizes the opt-in when the
declaration is absent and never coerces a non-1 value.

Verify a declared healthy series with the execution-only judge (the control
series use `-expect-control query-slow` / `-expect-control write-block` with
their own run):

```sh
unset BOXSET_BENCH_EXECUTION_ONLY
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; env CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -o /tmp/closure-judge ./bench/effects; exec /tmp/closure-judge -closure-judge "$1" -query-run "$2" -block-run "$3" -execution-only' sh "$run" "$query" "$block"
```

The expected marker is
`CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false`
(`kind=query-slow` / `kind=write-block` for the controls). Budget-valid
measurement still requires the owner's reserved window; `establish` remains the
sole baseline publisher for that future path and needs `BOXSET_CLOSURE_IMAGE`
pinned to the immutable image id:

```sh
sh scripts/bench-compare.sh establish --inputs "$inputs" --healthy "$run" --query "$query" --block "$block"
```

## Profile and current-authority slice

Migration `00012_profile.sql` adds the canonical quality profile rows, the
credential revision on `session` and `api_key`, the fourth key scope
(`indexer-admin`) and the `auth_current_config` singleton. The singleton has no
placeholder row: the server validates the effective configuration, reconciles
it in one writer, commits, and only then publishes the immutable snapshot the
route guard reads.

Run the slice's own proofs from the repository root:

```sh
scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -v ./internal/profile/ ./internal/auth/ ./internal/store/ ./internal/install/ ./internal/events/ ./internal/api/ ./internal/server/ -run 'TestProfile|TestContentRights|TestActorRecheck|TestRevalidate|TestServedKey|TestEffects|TestEventCurrentAuthority|TestCurrentAuthorityRevisionSources'
scripts/dev-run.sh -- bun --cwd=web run check:api
scripts/dev-run.sh -- bun --cwd=web run test -- src/lib/settings/settings.svelte.test.ts
```

A profile's name is immutable. Its editable facts are the ordered quality rows,
the cutoff quality and the size bounds; custom-format scores are stored at zero
and stay inert at this milestone. The session response and the event hello carry
the same `permissionKey` and `exactAuthority` projection; neither is a second
policy or a credential.

## Reading a failure

Every runner refusal names its reason and writes the child's bounded output. Start
with the reason code, then the last lines of the runner output. A nonzero exit
never publishes records; a failed run is diagnosed offline and is never repaired by
editing a record. The same rule applies to `bench/store` and the parser judge: a
record is data, not a file to rewrite.
