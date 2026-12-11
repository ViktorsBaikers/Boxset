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
supervisor-held signature is future MP-RUN work. `run` first performs
wave-1/wave-2a admission (below), then the wave-2a fixture supervisor
lifecycle: disposable scratch runner + CONTROL-ONLY child
(`internal/proof` `TestMovieProofChildControl`, challenge/sequence
frames) + qBit companion in the runner namespace, fixture-origin
publication (`supervisor_ok origin=fixture`, readers still refuse
GATE). `BOXSET_MOVIEPROOF_ACTUAL=1` (exact value only, inside the same
separate MP-RUN authorization) instead selects actual-origin publication
(`supervisor_ok origin=actual`); every other value leaves fixture origin,
and setting it never substitutes for that authorization. The actual-origin
loop (real child journey vs live server+qBit)
is wave-2b under separate MP-RUN authorization; no child Docker socket,
public port or host mount is introduced (the proof binary is baked into
the scratch-derived runner image).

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
Wave-2a supervisor (fixture origin): after `admission_ok`, `run` builds
the `internal/proof` integration binary via the `proof-export` Docker
stage (exported to `.host/movie-proof.test`, mode 0755 for the uid-1000
runner) and invokes `movie run <root>` behind
`BOXSET_MOVIEPROOF_ADMITTED=1` (without it the helper still prints
`admission_required`, exit 9 — wave-1 refusals unchanged). The helper
creates exclusive evidence `docs/spikes/movie-proof/<32hex>` (0700, held
flock, `identity.json` fixture + empty journal synced before any Docker
effect), starts the scratch-derived runner image (binary PID1 hold
`BOXSET_PROOF_HOLD=1` at `/movie-proof.test`, network none, user
1000:1000, cap-drop ALL, no-new-privileges, log-driver none, no mounts,
`/tmp/inbox` baked into the image), drives the
control child over `docker exec` newline-JSON frames
(`readiness`/`checkpoint`/`payload` receipt/`final`, challenge +
monotonic seq, wrong challenge or replay exits nonzero with no ack),
creates the qBit companion in the runner namespace with a staged
PBKDF2 config, login-readiness polls, bridges a strict-parsed canonical
archive's synthetic payload, cleans the companion up by API shutdown
BEFORE the final ack, joins the child, stops/removes both containers by
exact ID with absence checks, and publishes the retained set. Success
prints `movie-proof: supervisor_ok origin=fixture` (never a GATE token);
failure prints `supervisor_failed <emit-id>`, preserves the primary
journal record, and publishes a failed fixture terminal. Readers refuse
GATE on fixture origin. Empirical facts and deviations are recorded in
`docs/operations.md` (staged-config entrypoint, colon-separated
PBKDF2, `curl` present so readiness/shutdown use exec curl rather than
a probe binary; runner PID1 is the hold-mode binary and the control
child is an exec session, so the supervisor stops the runner only after
the final ack instead of a self-join). Wave-2b remains: the real child
journey against a live server+qBit loop under fresh MP-RUN
authorization for actual origin. No MP-RUN/actual-loop/GATE claim.
Accepted residual: the single-use disposable challenge travels in
`docker exec -e BOXSET_PROOF_CHALLENGE=...` argv, visible to same-owner
host process listing for the container's lifetime. Accepted for
wave-2a (same-owner dev host, disposable containers, sealed evidence);
no code change — wave-2b should revisit if the threat model widens.
