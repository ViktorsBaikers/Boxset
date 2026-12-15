# Boxset with Docker Compose

Boxset runs from the `compose.yaml` at the root of the repository:

    docker compose up -d

The file's `image` is pinned by digest
(`ghcr.io/viktorsbaikers/boxset@sha256:…`) to the linux/amd64 image
entry in `deploy/release/assets.json`, so the exact image the
publisher recorded is the image Compose pulls — not a floating tag.
When `assets.json` is recaptured, the digest in this file is updated
in the same change. This is the release quick start; `compose.dev.yaml`
is the private development loop and is not a quick start.

## Before the first start

Create the media directory and point `./media` at your media tree (or
replace `./media` in `compose.yaml` with that host path):

    mkdir -p media

Make sure the directory is writable by the user in `PUID`/`PGID` below.
`/config` uses the named `boxset_config` volume, which Compose creates
on first start. It must stay on a local filesystem; network and FUSE
mounts are refused at startup.

## Fields

| Service setting | Value | Notes |
| --- | --- | --- |
| Image | `ghcr.io/viktorsbaikers/boxset@sha256:…` | Digest-pinned to the linux/amd64 entry in `deploy/release/assets.json`. |
| Platform | `linux/amd64` | The pinned image is the amd64 build. |
| Web UI port | `8484:8484` | Published on the host. |
| Config volume | `boxset_config:/config` | Named volume holding the Boxset data directory. |
| Media bind | `./media:/media` | Your media library. Configure library folders under this mount in Boxset settings. |
| `PUID` | `1000` | Numeric user ID Boxset drops to after validating the identity environment. |
| `PGID` | `1000` | Numeric group ID. |
| `UMASK` | `022` | One to three octal digits. |
| `TZ` | `Etc/UTC` | IANA name. Boxset carries its own zone database. |
| `BOXSET_SETUP_TOKEN` | *(empty)* | See below. No secret is embedded in the file. |

Two settings are fixed by design:

- **`pid: host`** is required by Boxset's managed child guardian
  (without it the start refuses with `crash_monitor_unavailable`).
  Accept it knowingly or do not use this file.
- **`stop_grace_period: 40s`** gives the thirty-second application
  drain room to finish before Compose stops the container. Leave it
  as it is.

The service is not privileged and mounts no host paths beyond the media
directory above. It never mounts the Docker socket.

## First sign-in

The setup token ships empty. Either leave it empty and retrieve the
generated one-time token from a terminal with

    docker exec -it boxset /boxset setup-token

or set your own token (at least 16 characters) before the first start.
A configured token is consumed once and ignored after the first
administrator exists; clear it afterwards. The token never appears in
the startup log, an API response, or a child process environment.

## Health and readiness

The image is distroless and ships no shell. `compose.yaml` carries no
healthcheck block: health is the image's own shell-free healthcheck
(`HEALTHCHECK CMD ["/boxset", "healthcheck"]`), which Compose surfaces
as the container health status (`docker compose ps`). That is distinct
from readiness: `GET /ping` answers `X-Boxset-State: ready` once the
installation is ready to serve. The web UI is at
`http://<server>:8484/`.

This file is proven against a strict consumer of the shipped YAML
and a clean-root `docker compose` run on a development host
(`scripts/ops-compose-proof.sh`): fresh disposable config/media roots,
first-admin setup, an authenticated request, a stop inside the grace,
and a restart. No registry publication is performed or implied.
