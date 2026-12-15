# Container image

Boxset ships one static binary per Linux target — amd64, arm64 and arm/v7 —
on a distroless static base (no shell, no package manager). The image
definition is `deploy/release/Dockerfile`; subject digests live in
`deploy/release/assets.json`, published only by `scripts/ops-probe-proof.sh`.

## Identity (PUID / PGID / UMASK)

The container starts as root. On `serve` — and only there — Boxset first
validates the identity environment completely, then drops supplementary
groups, group and user, and sets the umask before any data directory, store
or child work begins:

- `PUID` / `PGID`: decimal digits only, no sign or leading zeros, 0–65534.
  Default `1000`/`1000`.
- `UMASK`: one to three octal digits (e.g. `022`, `027`). Default `022`.

Invalid values refuse the start with `identity_invalid` before anything is
created. A non-root process whose effective ids do not already match
PUID/PGID refuses too; there is no recursive permission repair of existing
files. Every other command (`version`, `healthcheck`, `api-key`, `restore`,
`backup create`, …) ignores PUID/PGID/UMASK entirely. On non-Linux platforms
an explicit PUID/PGID/UMASK refuses the start rather than being ignored.

## Health vs readiness

The image health check runs the binary's own `healthcheck` command: it
reads the last recorded lifecycle state without opening the store or taking
the data-directory lock, so it stays shell-free and cannot certify
readiness. Readiness is separate: after a fresh authenticated setup, the
API answers authenticated requests (the image proof exercises first-admin
setup with `BOXSET_SETUP_TOKEN` and an authenticated home request).
Set `TZ` to an IANA name (e.g. `America/New_York`); the binary carries its
own zone database, so no zoneinfo files are needed in the image.

## Quick start

    docker run -d --name boxset -e PUID=1000 -e PGID=1000 -e UMASK=022 \
      -e TZ=Europe/London -v boxset-config:/config -v /media:/media \
      -p 8484:8484 boxset:local

The config volume must be a local filesystem (network/FUSE mounts are
refused at startup). Fetch the one-time setup token with
`docker exec boxset /boxset setup-token`.

> The managed child guardian (crash monitor, artwork workers) needs host
> PID-namespace relations under `ptrace_scope`: run with `--pid=host`.
> Without it the start refuses with `crash_monitor_unavailable`.
