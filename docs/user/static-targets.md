# Static release targets and timezone behaviour

Boxset ships one static binary per supported platform. Every release binary
is built with `CGO_ENABLED=0` and the `nodynamic` tag, so it carries its Go
runtime and links no C library. A race-test binary is a different artifact:
it is built with CGO enabled for the race detector and is never a release
subject, never an image input, and never runtime or performance evidence
for a static target.

## The eight targets

`scripts/build-targets.sh` builds `./cmd/boxset` for exactly these eight
targets and checks each result:

| GOOS | GOARCH | Extra |
| --- | --- | --- |
| linux | amd64 | |
| linux | arm64 | |
| linux | arm | `GOARM=7` |
| windows | amd64 | |
| windows | arm64 | |
| darwin | amd64 | |
| freebsd | amd64 | |
| freebsd | arm64 | |

For each binary the script requires a non-empty file, the executable format
magic of its platform (ELF, PE `MZ`, or 64-bit Mach-O), and build
information recording `CGO_ENABLED=0` and the `nodynamic` tag. It prints
`BUILD-TARGETS-PASS targets=8 cgo=0` only when all eight pass:

```sh
scripts/dev-run.sh -- sh scripts/build-targets.sh
```

That is a compile proof only. It runs nothing. Runtime evidence is separate
and stays separate: `scripts/smoke-targets.sh` runs the linux/arm64 and
linux/arm/v7 binaries under user-mode QEMU (emulated, no performance
claim), linux/amd64 runs natively in the development container, and the
windows, darwin and freebsd targets have no runtime proof in this
repository. A format or CGO check on a cross-compiled binary never upgrades
compile evidence into runtime evidence. The per-target record is
`docs/portability.md`.

## Timezones in a static binary

A static binary in a minimal container has no system zone database to read,
so the command imports `time/tzdata` (`cmd/boxset/main.go`). That embeds
the IANA zone database in the binary itself: an installation can name a
zone through `TZ` (for example `TZ=Europe/Berlin`) and daily schedules keep
their wall clock in that zone even where no zoneinfo files exist. An empty
or unloadable `TZ` falls back to UTC rather than guessing a zone
(`installZone` in `internal/server/effects.go`).

Daily rules follow the zone's own transitions: a wall clock the zone skips
in spring runs at the first instant after the gap, and a wall clock the
zone repeats in autumn runs at the earlier of the two instants. Interval
rules are plain elapsed durations and do not drift with the wall clock.

Two different proofs cover this, and neither substitutes for the other:

- `TestOpsStaticTimezone` (`internal/server/static_timezone_test.go`, six
  zone/DST cases run as subtests) proves the in-process scheduler
  mathematics: zone loading from `TZ`, the UTC fallbacks, and daily
  occurrences across the New York, Berlin and Cairo transitions. The test
  file deliberately does not import `time/tzdata`.
- Whether the shipped binary actually carries the embedded zone database
  is proven against the built artifact in the packaged-image runtime arm,
  where a container without zoneinfo files must still resolve the named
  zone. A passing in-process test alone does not prove the embedding, and
  a linked symbol alone does not prove scheduler behaviour.
