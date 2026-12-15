# Boxset packaged image: three exact linux targets on distroless static.
# The binaries are built CGO_ENABLED=0 -tags=nodynamic -trimpath
# -buildvcs=false (see scripts/ops-probe-proof.sh, the sole assets.json
# publisher) and staged next to this file by scripts/ops-image-proof.sh.
# The image runs as root so serve() can validate PUID/PGID/UMASK and drop
# to the configured identity before any other work; distroless ships no
# shell, so health is the binary's own shell-free healthcheck command.
FROM --platform=linux/amd64 gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2 AS linux-amd64
COPY boxset-linux-amd64 /boxset
EXPOSE 8484
VOLUME /config
HEALTHCHECK CMD ["/boxset", "healthcheck"]
ENTRYPOINT ["/boxset", "serve"]

FROM --platform=linux/arm64 gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2 AS linux-arm64
COPY boxset-linux-arm64 /boxset
EXPOSE 8484
VOLUME /config
HEALTHCHECK CMD ["/boxset", "healthcheck"]
ENTRYPOINT ["/boxset", "serve"]

FROM --platform=linux/arm/v7 gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2 AS linux-arm-v7
COPY boxset-linux-arm-v7 /boxset
EXPOSE 8484
VOLUME /config
HEALTHCHECK CMD ["/boxset", "healthcheck"]
ENTRYPOINT ["/boxset", "serve"]
