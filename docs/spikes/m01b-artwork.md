# M01b artwork: SPIKE-001 instrumentation and closed matrix

Status: authored by SLICE-001, not executed. Nothing here is a capability, resource,
timing or acceptance PASS. The root runs the annex command after the admitted
resource/action gate; a missing case, missing witness or mixed engine is non-success.

## What is instrumented

The worker is the production `boxset artwork-worker` entry, built as a real
`go build -cover` binary from the pinned packages and prepared by
`internal/media.Prepare`, then launched through the existing managed child:

```
CGO_ENABLED=0 go build -cover -covermode=atomic -tags=nodynamic \
  -coverpkg=github.com/gen2brain/avif,github.com/tetratelabs/wazero,./... \
  -o bin/boxset-artwork-covered ./cmd/boxset
```

The matrix passes one owned coverage directory as the worker's second argument.
The worker writes `runtime/coverage` meta and counters itself and refuses the run
with exit 3 if either write fails, so an empty witness cannot be read as a pass.
A `go test -c` test binary is not used: it defers meta emission to exit and would
write an empty directory.

C18 needs an executable interpreter-only domain. On the amd64 proof host that is
the same covered worker built with `GOARCH=386` (a native 32-bit ELF; wazero has
no compiler there), so the matrix reads the worker's ELF target and drives it
directly with a prepared JPEG Work frame and `child.Marker`, without the
guardian. A compiler-architecture worker (amd64/arm64) is `C18 NOT-RUN` and
fails. On an arm host the equivalent route is the arm/v7 worker under
`qemu-arm`, still driven directly with the prepared frame. C01 stays on the
host compiler target.

The matrix converts the counters with `go tool covdata textfmt` and asserts these
pinned source blocks. Coverage names dependencies by import path, so the
predicate matches `github.com/gen2brain/avif/avif_wazero.go` and
`github.com/tetratelabs/wazero/runtime.go` (the module-cache spelling is also
accepted for toolchains that emit it):

| Observation | Pinned source | Required |
| --- | --- | --- |
| avif WASM initialization | `avif0.6.0` `avif_wazero.go` lines 392–420 | entered for Compiler AVIF; zero for H08 |
| wazero Compiler dispatch | `wazero1.12.0` `runtime.go` compiler assignment block starting 158 (the shared condition at 157 runs on both) | positive for Compiler AVIF; zero for H08 |
| wazero interpreter dispatch | `wazero1.12.0` `runtime.go` interpreter assignment block starting 160 | zero for Compiler AVIF; positive for H08 |
| avif initialization on H08 | same avif block | zero, no interpreted AVIF |

The observation is avif's own automatic `wazero.NewRuntimeConfig` dispatch, not a
separate eligibility probe. The worker records its runtime capability witness
once at start on every route -- including the genuine H08 JPEG route -- so one
automatic runtime records the interpreter or compiler branch without
initializing the AVIF package. Foreign, missing, stale or mixed counter metadata
is invalid. The witness is a positive dispatch count, never a package coverage
percentage. `TestEngineWitnessProfile` pins the path and line predicates against real
`go tool covdata textfmt` output for both dispatch directions.

## Annex command

One process per closed case, cwd `.`, inside the existing `--bench` 4 GiB /
no-additional-swap enclosing domain with one preparation and one worker:

```
scripts/dev-run.sh --bench "$CPUSET" --write "$RUN/samples" --timeout 600 -- \
  sh -euc 'env CGO_ENABLED=0 go build -cover -covermode=atomic -tags=nodynamic \
    -coverpkg=github.com/gen2brain/avif,github.com/tetratelabs/wazero,./... \
    -o bin/boxset-artwork-covered ./cmd/boxset; \
    exec env CGO_ENABLED=0 go test -tags=nodynamic -count=1 -timeout=540s -v \
    ./internal/media -run "^TestArtworkCapabilityMatrix$" \
    -args -artwork-worker=bin/boxset-artwork-covered \
    -artwork-case="$1" -artwork-run="$2"' sh "$CASE" "$RUN"
```

`$CASE` is exactly one case id below; `$RUN` is one fresh, owned directory. For
`$CASE=C18` build and name the interpreter-only worker instead; the matrix
reads its ELF target and drives it directly with the prepared JPEG Work frame:

```
scripts/dev-run.sh --bench "$CPUSET" --write "$RUN/samples" --timeout 600 -- \
  sh -euc 'env CGO_ENABLED=0 GOARCH=386 go build -cover -covermode=atomic -tags=nodynamic \
    -coverpkg=github.com/gen2brain/avif,github.com/tetratelabs/wazero,./... \
    -o bin/boxset-artwork-covered-386 ./cmd/boxset; \
    exec env CGO_ENABLED=0 go test -tags=nodynamic -count=1 -timeout=540s -v \
    ./internal/media -run "^TestArtworkCapabilityMatrix$" \
    -args -artwork-worker=bin/boxset-artwork-covered-386 \
    -artwork-case=C18 -artwork-run="$1"' sh "$RUN"
```

No ordinary test, `make test`, `--bench` encode outside this annex, or 16 Mpx
encode is part of this slice's writer-safe checks.

## Closed case inventory

| Case | Input/fault | Discriminating observation |
| --- | --- | --- |
| C01 | JPEG 500×750, three fresh sequential 200/400 pairs | Compiler witness, correct outputs; C01 measures the parent-observed start→Reply window of each pair, from the child start to the intact Reply, and any window over one second or a granted reservation breach records `D26-REVISIT` and fails the case |
| C02 | alpha PNG 500×750 | parent alpha preparation and correct worker output |
| C03 | animated GIF 500×750 | first-image behavior, no animation expansion |
| C04 | PNG 4000×4000 | 16 Mpx positive control after reservation |
| C05 | PNG 8192×1 | admitted boundary source and checked recipe allocation |
| C06 | PNG 1×8192 | refused by the recipe bound before staging exists |
| C07 | valid padded PNG exactly 10 MiB | encoded cap reaches decode |
| C08 | same PNG 10 MiB + 1 | `image_too_large`, zero preparation |
| C09 | header side 8193 | pre-pixel dimension refusal |
| C10 | 4000×4001 | pre-decode area refusal |
| C11 | truncated JPEG | structured `image_malformed`, no successful output |
| C12 | GIF frame outside the logical screen | standard decoder refusal, no partial success |
| C13 | globally registered sentinel decoder | zero sentinel callbacks |
| C14 | AVIF `ftyp` with the encoder linked | `image_malformed` `stage=format` at the format-admission boundary, zero AVIF callbacks, no worker launch |
| C15 | short prepared frame | finite `protocol_invalid`, no Reply |
| C16 | trailing prepared bytes | refused, no Reply |
| C17 | unwritable output root (cap/ENOSPC class) | error, no Reply; a root runner fails the case as NOT-RUN because permissions are bypassed |
| C18 | genuine Compiler unavailability | covered interpreter-only worker (`GOARCH=386` native, or arm/v7 under qemu-arm) driven directly with a prepared JPEG Work frame: real H08 JPEG widths, interpreter dispatch positive, compiler dispatch zero, zero avif runtime initialization; a compiler-architecture worker fails as NOT-RUN and is never sufficient |
| C19 | reservation above remaining capacity | refused before decode/launch; a valid-fit control progresses |
| C20 | missing, mixed or stale coverage observation | invalid; two metas, a foreign counter build, or a counter written before the run is refused, so no promoted AVIF or fabricated estimate |
| C21a | parent death before launch | durable intent reconciles as released; one new attempt is admitted |
| C21b | parent death in the launched window after the child start and before the first Work byte | the helper's durable `launch-reached` marker proves the window; restart refuses overlap; staging without a Reply and the persisted reservation are retained |
| C21c | parent death after Reply before the matching completion commit | Reply cannot release or publish; redispatch refused; full staging and reservation retained |
| C21d | parent death after the matching completion commit before stage removal | durable complete record reconciles; the next attempt is admitted |
| C22 | foreign completion, absent leader, uncertain survivor | next admission refused with `attempt_uncertain` |
| C23 | initial stdin idle | worker itself exits after 30 s, not a parent timeout, with exit 0 |
| C24 | established matching old completion | joined I/O plus durable ownership release permit exactly one replacement |
| C25 | Work header codec outside AVIF/JPEG | finite `protocol_invalid`, no Reply, no plane read |

C01 carries three observations. C01 is the parent-observed start→Reply window:
it measures from the child start to the intact Reply, not an encode-only span.
AC-008's encode-only trigger stays a reserved-domain question; C01 does not
answer it. C01 also measures the memory admission control; the 6x-throttled
blank >300 ms trigger is prospective T12 acquisition, not covered here. C21
variants and every other case require an independent record; ignored,
zero-match or skipped cases do not pass. Positive controls (C01–C07, C24) must
actually prepare and encode; negative controls alone cannot complete the spike.

## Expected outcome vocabulary

- `SPIKE-SUFFICIENT`: every case observed, the Compiler witness present for AVIF,
  zero avif initialization on H08, all death windows and restart refusal recorded.
- `SPIKE-UNPROVEN` / `SPIKE-INCAPABLE`: exact missing case or contradictory witness.
- `D26-REVISIT`: an actual pair time or resource trigger recorded, not a pass.
- `SPIKE-NOT-RUN`: any case that did not execute; it is never complete, and C18 on
  a compiler target fails rather than printing it.

None of these outcomes is produced by this slice. The root runs the annex after
the admitted resource/action prerequisites and records the result in feature
evidence.

