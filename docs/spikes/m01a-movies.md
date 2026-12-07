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
