# Packaged probe and release subjects

`deploy/release/assets.json` is the release subject manifest. Its schema
is defined once by the original C11 contract; this page records what the
current manifest claims, how it is published, and what it deliberately
does not claim yet.

## Publishing

`scripts/ops-probe-proof.sh` is the sole publisher of `assets.json`:

```sh
sh scripts/ops-probe-proof.sh --publish-only
```

Before building anything, the script verifies the seven literal C11
known-answer vectors and the probe pin from
`internal/server/testdata/ops-probe-targets.json`. Those pins are never
derived from publisher output. The eight static subjects are then rebuilt
with `CGO_ENABLED=0 -tags=nodynamic -trimpath -buildvcs=false` and hashed
from the exact shipped bytes. The probe subject is the exact file at the
carrier path; any digest mismatch refuses before publication, and a
missing file blocks the probe claim instead of falling back to another
tool.

Publication is checked, never unchecked. When `assets.json` already
exists, the caller must pass `BOXSET_EXPECTED_PRIOR_SHA256` equal to its
current digest; the digest is rechecked immediately before the
same-directory rename. A failure before publication retains the prior
valid manifest. Re-running the publisher over unchanged input reproduces
the identical manifest digest.

## What the current manifest claims

Nine subjects:

| Kind | Targets | Evidence |
| --- | --- | --- |
| `boxset` | linux/amd64, linux/arm64, linux/arm/v7, windows/amd64, windows/arm64, darwin/amd64, freebsd/amd64, freebsd/arm64 | `CGO_ENABLED=0`, `nodynamic`, static format per target |
| `ffprobe` | linux/amd64 | Pinned Debian build `7.1.5-0+deb13u1`, SHA-256 verified against `internal/identify/ffprobe.pin` and the carrier |

Every entry carries its licence, licence files, configure flags and
maintenance/capability/admission evidence references. Race binaries are
never release subjects.

## Probe behaviour (K02)

The packaged probe runs only behind the exact admission in
`internal/identify` (DEC-016): an absolute executable path whose bytes
hash to the pin, plus source, licence, maintenance evidence and the
linux target. Refusals happen before any process starts. Inspection
receives a verified regular file as the inherited stdin descriptor
(`/dev/fd/0`); ffprobe never gets a pathname it could reopen, so there
is no secondary open of the material, no network protocol URL and no
pipe-only input. Playlist and concat disguises are refused from the
bounded prefix before the child runs, as are symlinks and non-regular
inputs. A legitimate seek-dependent format (an MP4 whose moov atom sits
at the end of the file) inspects correctly through the descriptor.

Managed-tree completion is proved through the existing child runner:
completion is reported only for the matching attempt after the actual
tree ends — never on leader exit or pipe EOF. Detached, double-fork,
held-tree and owner-death variants are covered by the child runner's
own fixtures (`TestManagedDescendantFixture`, `TestChildOwnerDeath`).

## What is not claimed yet

Absence blocks a claim; it is never filled with a substitute:

- **Per-target bundled probe for arm64/armv7 and other targets.** No
  admitted bundled static probe build exists for those targets yet, so
  no `ffprobe` subject is claimed for them. The current linux/amd64
  probe is the admitted Debian build, not yet the minimal static LGPL
  build the release criteria name; until that exact asset exists per
  target, those targets' media-inspection capability stays unclaimed.
- **Base and tool subjects.** No exact distroless/static base or tool
  admission has been recorded yet, so the manifest contains no `base`
  or `tool` entries. The image slice introduces them under its own
  claim with this same publisher.
- **Image subjects.** No `image` entries exist until actual target
  images are built and their six-digest closure captured.

## Verification

```sh
CGO_ENABLED=0 go test -count=1 -v ./internal/server -run TestPackageProbe
sh scripts/ops-probe-proof.sh --check-vectors
scripts/dev-run.sh -- sh scripts/ops-probe-proof.sh --refuse-skipped-cell
```

The third command must refuse the synthetic skipped cell. The probe
proof cells (`TestPackageProbeAmd64`, `TestPackageProbeArm64`,
`TestPackageProbeArmV7`) rebuild their target subject and compare its
digest with the manifest; the amd64 cell additionally exercises the
real pinned probe and the managed tree.
