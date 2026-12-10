#!/bin/sh
# Movie retained-proof entry. Repository root only. Fixed modes:
#   sh scripts/movie-proof.sh bootstrap
#   sh scripts/movie-proof.sh check-journey <32lowerhex-run-id>
#   sh scripts/movie-proof.sh check-loop    <32lowerhex-run-id>
#   sh scripts/movie-proof.sh run            (separately authorized MP-RUN only)
# bootstrap reuses the containerized host-redact build/export pattern (never
# host Go/Bun) and exports the codec-built entry fixture. Reads never build,
# bootstrap or touch Docker. "run" refuses here: MP-RUN is root-gated after
# MP-HOST/MP-ENTRY/MP-CHILD/P010/P-WIRE and fresh resource/legal/image
# admission; fixture success is mechanics only, never runtime authority.
set -u
set -f
LC_ALL=C
export LC_ALL

mode=${1:-}
case "$mode" in
bootstrap | check-journey | check-loop | run) ;;
*)
	printf 'usage: scripts/movie-proof.sh bootstrap|check-journey ID|check-loop ID|run\n' >&2
	exit 2
	;;
esac

# Repository root is the caller's cwd; no other roots are accepted.
[ -f go.mod ] && [ -f scripts/movie-proof.sh ] && [ -f deploy/dev/Dockerfile ] || {
	printf 'movie-proof: not_repository_root\n' >&2
	exit 2
}
ROOT=$(pwd -P)
HOSTDIR=$ROOT/docs/spikes/movie-proof/.host
HELPER=$HOSTDIR/redact
MANIFEST=$HOSTDIR/manifest.json

valid_id() {
	case "$1" in
	[!0-9a-f]* | *[!0-9a-f]* | '') return 1 ;;
	esac
	[ "${#1}" = 32 ]
}

verify_export() {
	[ -f "$HELPER" ] && [ -x "$HELPER" ] && [ -f "$MANIFEST" ] || {
		printf 'movie-proof: missing_export\n' >&2
		exit 2
	}
	have=$(sha256sum "$HELPER" | cut -d' ' -f1)
	want=$(sed -n 's/.*"helper_sha256":"\([0-9a-f]*\)".*/\1/p' "$MANIFEST")
	[ -n "$want" ] && [ "$have" = "$want" ] || {
		printf 'movie-proof: stale_manifest\n' >&2
		exit 2
	}
	shell_want=$(sed -n 's/.*"shell_sha256":"\([0-9a-f]*\)".*/\1/p' "$MANIFEST")
	shell_have=$(sha256sum "$ROOT/scripts/movie-proof.sh" | cut -d' ' -f1)
	[ -n "$shell_want" ] && [ "$shell_have" = "$shell_want" ] || {
		printf 'movie-proof: stale_manifest\n' >&2
		exit 2
	}
	codec_want=$(sed -n 's/.*"codec_sha256":"\([0-9a-f]*\)".*/\1/p' "$MANIFEST")
	codec_have=$(sha256sum "$ROOT/internal/movieproof/contract.go" | cut -d' ' -f1)
	[ -n "$codec_want" ] && [ "$codec_have" = "$codec_want" ] || {
		printf 'movie-proof: stale_manifest\n' >&2
		exit 2
	}
	BOXSET_MOVIEPROOF_HELPER_SHA256=$want
	BOXSET_MOVIEPROOF_SOURCE_SHA256=$codec_want
	export BOXSET_MOVIEPROOF_HELPER_SHA256 BOXSET_MOVIEPROOF_SOURCE_SHA256
}

case "$mode" in
bootstrap)
	[ $# = 1 ] || exit 2
	command -v docker >/dev/null 2>&1 || { printf 'movie-proof: docker_missing\n' >&2; exit 2; }
	TMPD=$(mktemp -d) || exit 2
	trap 'rm -rf "$TMPD"' EXIT HUP INT TERM
	mkdir -m 0700 "$TMPD/bin" || exit 2
	timeout 600 docker build --file deploy/dev/Dockerfile --target host-redact \
		--output "type=local,dest=$TMPD/bin" . >/dev/null 2>&1 || {
		printf 'movie-proof: bootstrap_failed\n' >&2; exit 2; }
	[ -f "$TMPD/bin/redact" ] || { printf 'movie-proof: bootstrap_failed\n' >&2; exit 2; }
	mkdir -m 0700 -p "$HOSTDIR" || exit 2
	chmod 0700 "$HOSTDIR" || exit 2
	HTMP=$(mktemp "$HOSTDIR/.helper.tmp.XXXXXX") || exit 2
	cp "$TMPD/bin/redact" "$HTMP" || exit 2
	chmod 0700 "$HTMP" || exit 2
	mv "$HTMP" "$HELPER" || exit 2
	h=$(sha256sum "$HELPER" | cut -d' ' -f1)
	s=$(sha256sum "$ROOT/scripts/movie-proof.sh" | cut -d' ' -f1)
	c=$(sha256sum "$ROOT/internal/movieproof/contract.go" | cut -d' ' -f1)
	MTMP=$(mktemp "$HOSTDIR/.manifest.tmp.XXXXXX") || exit 2
	printf '{"helper_sha256":"%s","shell_sha256":"%s","codec_sha256":"%s","dispatch":"movieproof.v1"}\n' "$h" "$s" "$c" >"$MTMP" || exit 2
	chmod 0600 "$MTMP" || exit 2
	mv "$MTMP" "$MANIFEST" || exit 2
	mkdir -m 0700 -p "$HOSTDIR/entry-fixture" || exit 2
	timeout 30 "$HELPER" movie export-fixture "$HOSTDIR/entry-fixture" >/dev/null || {
		printf 'movie-proof: bootstrap_failed\n' >&2; exit 2; }
	printf 'movie-proof: bootstrap_ok\n'
	;;
check-journey | check-loop)
	[ $# = 2 ] && valid_id "$2" || { printf 'movie-proof: usage\n' >&2; exit 2; }
	verify_export
	exec timeout 30 "$HELPER" movie "$mode" "$ROOT" "$2"
	;;
run)
	[ $# = 1 ] || exit 2
	verify_export
	admission_refused() {
		printf 'movie-proof: admission_refused %s\n' "$1" >&2
		exec timeout 30 "$HELPER" movie run
	}
	image_ref=$(cat "$ROOT/internal/proof/qbit.image" 2>/dev/null) || admission_refused image_missing
	want_digest=${image_ref##*@sha256:}
	[ "$want_digest" != "$image_ref" ] && [ -n "$want_digest" ] || admission_refused image_missing
	command -v docker >/dev/null 2>&1 || admission_refused image_missing
	image_id=$(docker image inspect --format '{{.Id}}' "$image_ref" 2>/dev/null) || admission_refused image_missing
	[ "$image_id" = "sha256:$want_digest" ] || admission_refused image_missing
	probe_out=$(timeout 30 "$HELPER" probe-check "$ROOT/testdata/import/movie.mp4" 2>&1)
	case "$probe_out" in
	*"probe ok format="*) ;;
	*invalid_media*) ;;
	*playlist_rejected*) admission_refused playlist_rejected ;;
	*ffprobe_pin_missing*) admission_refused ffprobe_pin_missing ;;
	*ffprobe_pin_malformed*) admission_refused ffprobe_pin_malformed ;;
	*ffprobe_asset_missing*) admission_refused ffprobe_asset_missing ;;
	*ffprobe_asset_mismatch*) admission_refused ffprobe_asset_mismatch ;;
	*probe_path_rejected*) admission_refused probe_path_rejected ;;
	*) admission_refused probe_failed ;;
	esac
	printf 'movie-proof: admission_ok\n'
	exec timeout 30 "$HELPER" movie run
	;;
esac
