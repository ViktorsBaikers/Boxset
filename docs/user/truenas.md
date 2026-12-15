# Boxset on TrueNAS

Boxset runs on TrueNAS from the custom-app compose file in
`deploy/truenas/boxset.yaml`. The file's `image` is pinned by digest
(`ghcr.io/viktorsbaikers/boxset@sha256:…`) to the linux/amd64 image
entry in `deploy/release/assets.json`, so the exact image the publisher
recorded is the image TrueNAS pulls — not a floating tag. When
`assets.json` is recaptured, the digest in this file is updated in the
same change.

The shape follows the TrueNAS catalogue application protocol
(`truenas/apps`, verified against the `uptime-kuma` 1.2.32 app and its
library version 2.3.22): a digest-pinned image with an explicit
`linux/amd64` platform, a shell-free healthcheck, and a
`stop_grace_period`. This file is installed through the TrueNAS
custom-app compose path; it is not a TrueNAS catalogue entry, and no
catalogue publication is implied.

## Install

1. In the TrueNAS web UI, open Apps and choose the custom-app / Docker
   Compose install path.
2. Paste the contents of `deploy/truenas/boxset.yaml`, replacing the
   `/mnt/media` bind placeholder (see below) with the host path of your
   media dataset.
3. Review the fields below, then install.

## Fields

| Service setting | Value | Notes |
| --- | --- | --- |
| Image | `ghcr.io/viktorsbaikers/boxset@sha256:…` | Digest-pinned to the linux/amd64 entry in `deploy/release/assets.json`. |
| Platform | `linux/amd64` | The pinned image is the amd64 build. |
| Web UI port | `8484:8484` | Published on the host. |
| Config volume | `boxset_config:/config` | Named volume holding the Boxset data directory. It must stay on a local filesystem; network and FUSE mounts are refused at startup. |
| Media bind | `/mnt/media:/media` | Placeholder: replace `/mnt/media` with your media dataset's host path (for example `/mnt/<pool>/media`) before installing. Configure library folders under this mount in Boxset settings. |
| `PUID` | `1000` | Numeric user ID Boxset drops to after validating the identity environment. |
| `PGID` | `1000` | Numeric group ID. |
| `UMASK` | `022` | One to three octal digits. |
| `TZ` | `Etc/UTC` | IANA name. Boxset carries its own zone database. |
| `BOXSET_SETUP_TOKEN` | *(empty)* | See below. No secret is embedded in the file. |

Two settings are fixed by design:

- **`pid: host`** is required by Boxset's managed child guardian
  (without it the start refuses with `crash_monitor_unavailable`).
  TrueNAS surfaces host-PID use as an app risk; accept it knowingly or
  do not install this app.
- **`stop_grace_period: 40s`** gives the thirty-second application
  drain room to finish before TrueNAS stops the container. Leave it
  as it is.

The service is not privileged and mounts no host paths beyond the media
dataset above. It never mounts the Docker socket.

## First sign-in

The setup token ships empty. Either leave it empty and retrieve the
generated one-time token from a terminal with

    docker exec -it boxset /boxset setup-token

or set your own token (at least 16 characters) before the first start.
A configured token is consumed once and ignored after the first
administrator exists; clear it afterwards. The token never appears in
the startup log, an API response, or a child process environment.

## Health

The image is distroless and ships no shell. Health is the image's own
shell-free check — the binary's `healthcheck` command — repeated in the
compose `healthcheck` block (30s interval, 5s timeout, 5 retries, 15s
start period), which TrueNAS and Docker surface as the container health
status. The web UI is at `http://<server>:8484/`.

## Scope

This app file is proven against a strict consumer of the shipped YAML
and a compose-shaped container run on a development host
(`scripts/ops-truenas-proof.sh`). No physical TrueNAS appliance was
used to qualify it, and no catalogue publication is implied; treat the
first real install as the appliance check.
