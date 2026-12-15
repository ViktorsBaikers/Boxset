# Boxset on Unraid

Boxset runs on Unraid from the template in `deploy/unraid/boxset.xml`.
The template's `Repository` is pinned by digest
(`ghcr.io/viktorsbaikers/boxset@sha256:…`) to the linux/amd64 image entry
in `deploy/release/assets.json`, so the exact image the publisher
recorded is the image DockerMan pulls — not a floating tag. When
`assets.json` is recaptured, the template digest is updated in the same
change.

## Install

1. Docker tab → Add Container → Template URL, and give DockerMan the
   URL of this template (or copy `deploy/unraid/boxset.xml` into the
   DockerMan templates-user folder on the flash drive).
2. Review the fields below, then Create.

## Fields

| Field | Container target | Default | Notes |
| --- | --- | --- | --- |
| Web UI port | `8484/tcp` | `8484` | Bridge networking. |
| Config path | `/config` | `/mnt/user/appdata/boxset` | Boxset data directory. Must be a local filesystem; network and FUSE mounts are refused at startup. |
| Media path | `/media` | `/mnt/user/media` | Your media library. Configure library folders under this mount in Boxset settings. |
| User ID | `PUID` | `1000` | Numeric ID Boxset drops to after validating the identity environment. |
| Group ID | `PGID` | `1000` | Numeric group ID. |
| Umask | `UMASK` | `022` | One to three octal digits. |
| Timezone | `TZ` | `Etc/UTC` | IANA name. Boxset carries its own zone database. |
| Optional setup token | `BOXSET_SETUP_TOKEN` | *(empty)* | See below. Masked in the UI. |

Two template settings are not fields, by design:

- **Not privileged.** The template sets `Privileged=false`, mounts no
  host paths beyond the two above, and never mounts the Docker socket.
- **Extra Parameters** are fixed to `--pid=host --stop-timeout=40`.
  The host PID namespace is required by Boxset's managed child guardian
  (without it the start refuses with `crash_monitor_unavailable`), and
  the forty-second stop timeout gives the thirty-second application
  drain room to finish before DockerMan kills the container. Leave
  these values as they are.

## First sign-in

The setup token field ships empty. Either leave it empty and retrieve
the generated one-time token from a terminal with

    docker exec -it boxset /boxset setup-token

or set your own token (at least 16 characters) before the first start.
A configured token is consumed once and ignored after the first
administrator exists; clear the field afterwards. The token never
appears in the startup log, an API response, or a child process
environment.

## Health and console

The image is distroless and ships no shell, so DockerMan's web console
cannot open a shell inside the container. Health is the image's own
shell-free check — the binary's `healthcheck` command — which Docker
surfaces as the container health status. WebUI on the Docker tab links
to `http://<server>:8484/`.

## Scope

This template is proven against the shipped XML consumer and a
template-shaped container run on a development host
(`scripts/ops-unraid-proof.sh`). No physical Unraid appliance was used
to qualify it, and no catalogue publication is implied; treat the
first real install as the appliance check.
