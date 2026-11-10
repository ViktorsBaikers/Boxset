# Developing Boxset

Boxset runs on the development server inside containers. The host needs Docker,
Docker Compose and git; it never needs Go, Bun, Node or a compiler. Every target in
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

This is three pinned invocations, each in its own child so every one fits the
runner deadline:

```sh
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 ./...'
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
scripts/dev-run.sh -- bun --cwd=web run test
```

```sh
make lint
```

```sh
scripts/dev-run.sh -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'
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

## Reading a failure

Every runner refusal names its reason and writes the child's bounded output. Start
with the reason code, then the last lines of the runner output. A nonzero exit
never publishes records; a failed run is diagnosed offline and is never repaired by
editing a record. The same rule applies to `bench/store` and the parser judge: a
record is data, not a file to rewrite.
