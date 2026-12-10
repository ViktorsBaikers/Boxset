# M01a movie decision cost proof

This note records the two production commands that measure and judge the movie
decision pass. Acquisition and judgement are separate steps. Only the judge
decides cost acceptance.

## Acquisition

Run from the repository root on the development host:

```sh
scripts/dev-run.sh --bench "$CPUSET" --bench-data "$RUN/work" --write "$RUN/samples" -- sh -euc 'CGO_ENABLED=0 go build -trimpath -o /tmp/movie-cost ./bench/movie; exec /tmp/movie-cost -out "$1"' sh "$RUN/samples/samples.jsonl"
```

`$RUN` is one fresh `docs/spikes/data/bench-<UTC>` directory. `$CPUSET` names
the reserved physical cores. The `-out` value is the samples file itself; the
run name comes from the `bench-<UTC>` directory two levels above it, and the
measured database lives under the admitted `/bench-data` mount. The samples
record the runtime Go version and the `CGO_ENABLED` and `-race` build settings;
the judge refuses a recorded header that is not a non-race `CGO_ENABLED=0` Go
build. The acquisition writes bounded raw samples and
correctness observations only. It never prints a cost verdict.

The host runner observes `before.json`, `during.json` and `after.json` while the
child runs. It publishes all three records and the samples directory only after
the child stops. A failed or absent publication is not a reason to reacquire.
The acquisition image and the judge image may differ.

## Judge

After complete host publication, run:

```sh
scripts/dev-run.sh -- sh -euc 'CGO_ENABLED=0 go build -trimpath -o /tmp/movie-cost ./bench/movie; exec /tmp/movie-cost -judge "$1"' sh "$RUN"
```

The judge reads the retained run through the immutable image, decodes the three
V2 records, applies `benchprofile.CheckDataEligibility`, and reads the bounded
samples. It cannot acquire, repair or measure. It rejects a mutable,
unmanifested, truncated, stale or partial run as INVALID. It rejects a run whose
samples or records do not match the original capture input identity, or whose
current production source, harness, schema or fixture bytes changed. Only a
complete eligible run that meets the recorded budget prints `MOVIE-COST-PASS`.

The judge has no authority to infer acceptance from the acquisition output.

## Retained movie-loop proof entry

`scripts/movie-proof.sh` is the fixed host entry (repository root only):
`bootstrap` exports the compiled `deploy/dev/redact` helper and the
codec-built fixture to `docs/spikes/movie-proof/.host/` through the
containerized host-redact build (never host Go/Bun); `check-journey <id>`
and `check-loop <id>` dispatch the same helper's read-only retained readers
(`movie check-journey|check-loop <root> <32lowerhex-id>`) over
`internal/movieproof`, the sole codec: closed 9-component timing
(start/end/duration/domain/phase/outcome/assistance/receipt), 5 fixed host
phases, 9 active-setup gaps, immutable actual/fixture origin in
identity+terminal, and distinct AC-022/AC-023 verdicts. Fixture origin
refuses (`fixture_origin`, no GATE); relabelled, partial, torn or
mode-mismatched retained sets refuse untouched. A reader GATE proves
custody-trusted form and hash-binding only (0600/0700 same-owner custody,
manifest-bound hashes), NOT execution provenance: a fully synthetic
coherent set passes the form checks by design (the test fixture proves
this) and must never be cited as MP-RUN or original-loop evidence. A
supervisor-held signature is future MP-RUN work. `run` refuses
(`admission_required`): MP-RUN (real isolated qBit at the pinned
`internal/proof/qbit.image` reference, admitted ffprobe/K02/H09, fresh
resource/legal authority) executes only under separate root authorization
after MP-HOST/MP-ENTRY/MP-CHILD/P010/P-WIRE. No child Docker socket, mount
or public port is introduced by these entries.

Wave-1 admission (DW SLICE-010 producer): `run` now performs real
admission verification before its terminal `admission_required` refusal —
pinned qBit image digest present, and the K02 ffprobe probe-check over
`testdata/import/movie.mp4`. `probe-check` (top-level helper dispatch)
rejects playlist signatures over the whole input before exec (case-insensitive
`#EXTM3U`/`<mpd` anywhere, `ffconcat` prefix; post-exec `dash`/`hls`/
`concat`/`sdp` denylist as defense in depth), verifies
`internal/proof/ffprobe.pin` (strict 3-line path/version/sha256, capped read)
and the pinned asset's sha256 and exact version over its one open fd, then
probes over an inherited seekable input fd (`/dev/fd/4`, empirically the form
ffprobe accepts under `-protocol_whitelist file`; `fd:3` requires the
non-file `fd` protocol) with the asset itself exec'd via `/dev/fd/3`,
minimal env, own process group, 30s kill-group timeout and 64 KiB
output cap. Tokens: `playlist_rejected`, `ffprobe_pin_missing`,
`ffprobe_pin_malformed`, `ffprobe_asset_missing`, `ffprobe_asset_mismatch`,
`invalid_media`, and `movieproof probe ok format=<token>` on success. The
stub fixture yields `invalid_media` from a verified asset (admission
evidence in `run`, printed as `admission_ok`), never a probe-ok claim.
Supervisor lifecycle, the real loop, and any MP-RUN/GATE claim remain
wave-2 / root authorization.
