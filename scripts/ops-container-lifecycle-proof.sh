#!/bin/sh
# SLICE-005 packaged container drain proof (U23/C05). Host-owned: builds
# the three exact distroless target images unchanged from SLICE-004
# (same publisher static flags), exports each as a frozen OCI tar,
# runs the TestContainerLifecycle census with those bytes bound, then
# drains the actual amd64 container: --stop-timeout 40 (grace at least
# forty seconds against the thirty-second application drain), clean
# exit, restart on the same config volume. Nothing here publishes
# assets.json; publication stays with scripts/ops-probe-proof.sh.
#
#   sh scripts/ops-container-lifecycle-proof.sh                  build + prove
#   sh scripts/ops-container-lifecycle-proof.sh --refuse-skipped-cell  offline fixture
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-container-lifecycle-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
''|--refuse-skipped-cell) ;;
*) printf 'ops-container-lifecycle-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-container-lifecycle-proof: usage\n' >&2; exit 2; }
[ -f go.mod ] && [ -f scripts/ops-container-lifecycle-proof.sh ] && [ -f deploy/release/Dockerfile ] || fail not_repo_root

# Census printer shared by the real cells and the offline fixture: a
# cell passes only on exactly one pass with no skip and no fail.
_census_fail=0
census_cell() {
	_p=$(printf '%s\n' "$2" | grep -c "\"Action\":\"pass\".*\"Test\":\"$1\"" || true)
	_s=$(printf '%s\n' "$2" | grep -c "\"Action\":\"skip\".*\"Test\":\"$1\"" || true)
	_f=$(printf '%s\n' "$2" | grep -c "\"Action\":\"fail\".*\"Test\":\"$1\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-CONTAINER-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$1"
	else
		printf 'OPS-CONTAINER-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$1" "$_s"
		_census_fail=1
	fi
}

if [ "$mode" = --refuse-skipped-cell ]; then
	_synth='{"Action":"pass","Test":"TestContainerLifecycleAmd64"}
{"Action":"skip","Test":"TestContainerLifecycleAmd64"}'
	census_cell TestContainerLifecycleAmd64 "$_synth"
	[ "$_census_fail" = 1 ] || fail refuse_fixture_absent
	printf 'OPS-CONTAINER-REFUSED skipped_cell=1 collected=3 ran=1 passed=0 failed=1 skipped=1\n'
	exit 1
fi

for t in go docker sha256sum curl mktemp date od tr; do
	command -v "$t" >/dev/null 2>&1 || fail "tool_missing $t"
done
GO=${GO:-go}
# The frozen ffprobe bytes are bound by hash in the lifecycle test; the
# carrier path is the admitted local file (no fallback download).
PROBE=${BOXSET_FFPROBE_PATH:-/usr/bin/ffprobe}
[ -f "$PROBE" ] || fail probe_bytes_missing
export BOXSET_CONTAINER_FFPROBE=$PROBE

T=$(mktemp -d "${TMPDIR:-/tmp}/ops-container.XXXXXX") || fail temp_dir_failed
trap 'rm -rf "$T"' EXIT
trap 'exit 1' HUP INT TERM

# The embedded web shell must exist or serve refuses shell_missing.
if [ ! -f internal/server/dist/200.html ]; then
	command -v bun >/dev/null 2>&1 || fail web_dist_missing
	(cd web && bun run build >/dev/null 2>&1) || fail web_dist_build_failed
fi

# --- build the three static subjects with the publisher's exact flags ---
build() {
	GOOS=linux GOARCH=$2 GOARM=${3:-} GO111MODULE=on CGO_ENABLED=0 GOTOOLCHAIN=local \
		"$GO" build -trimpath -buildvcs=false -tags=nodynamic -o "$T/boxset-linux-$1" ./cmd/boxset </dev/null \
		|| fail "build_failed $1"
	[ -s "$T/boxset-linux-$1" ] || fail "no_binary $1"
}
build amd64 amd64 ""
build arm64 arm64 ""
build arm-v7 arm 7
cp deploy/release/Dockerfile "$T/Dockerfile" || fail stage_failed
mkdir -p "$T/tars" || fail temp_dir_failed

# --- exact target images: amd64 loaded for the drain arm, OCI tars frozen ---
docker buildx build --load --platform linux/amd64 --target linux-amd64 \
	-t boxset:sl005-amd64 "$T" >/dev/null 2>"$T/build-amd64.log" \
	|| { cat "$T/build-amd64.log" >&2; fail image_build_failed_amd64; }
oci_tar() {
	docker buildx build --platform "linux/$2" --target "linux-$1" \
		--provenance=false --sbom=false --output "type=oci,dest=$T/tars/$1.tar" \
		"$T" >/dev/null 2>"$T/build-$1.log" \
		|| { cat "$T/build-$1.log" >&2; fail "image_tar_failed $1"; }
	[ -s "$T/tars/$1.tar" ] || fail "image_tar_missing $1"
}
oci_tar amd64 amd64
oci_tar arm64 arm64
oci_tar arm-v7 arm/v7
export BOXSET_CONTAINER_IMAGE_DIR=$T/tars

# --- TestContainerLifecycle census (U23 cells) ---
_fail=0
for _cell in TestContainerLifecycleAmd64 TestContainerLifecycleArm64 TestContainerLifecycleArmV7; do
	_json=$("$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	census_cell "$_cell" "$_json"
done
[ "$_fail" = 0 ] && [ "$_census_fail" = 0 ] || fail proof_cells_failed

# --- actual container drain arm (amd64 executes natively) ---
CFG=$T/config
mkdir -p "$CFG" || fail config_dir_failed
TOK=$(od -An -tx1 -N24 /dev/urandom | tr -d ' \n')
[ -n "$TOK" ] || fail token_failed
CTR="boxset-sl005-$$"
cleanup() { docker rm -f "$CTR" >/dev/null 2>&1 || true; }
trap 'cleanup; rm -rf "$T"' EXIT
docker run -d --name "$CTR" --pid=host --stop-timeout 40 \
	-e "BOXSET_SETUP_TOKEN=$TOK" -e PUID=1000 -e PGID=1000 -e UMASK=022 \
	-e TZ=America/New_York -v "$CFG:/config" -p 127.0.0.1::8484 \
	boxset:sl005-amd64 >/dev/null 2>&1 || fail container_start_failed
_mapping=$(docker port "$CTR" 8484/tcp | head -n1) || fail container_port_failed
PORT=${_mapping##*:}
[ -n "$PORT" ] || fail container_port_missing
wait_ping() {
	_i=0
	while [ "$_i" -lt 60 ]; do
		# /ping answers while starting too; readiness is the state header.
		_h=$(curl -s -D - -o /dev/null "http://127.0.0.1:$PORT/ping" 2>/dev/null || true)
		case "$_h" in
		*[Xx]-[Bb]oxset-[Ss]tate:\ ready*) return 0 ;;
		esac
		_i=$((_i + 1)); sleep 1
	done
	return 1
}
wait_ping || fail container_never_ready

# Grace is at least forty seconds; the app drain bound is thirty. A
# clean exit (code 0) inside the grace, before any SIGKILL, is the
# drain contract; a forced kill would surface as a nonzero exit.
_start=$(date +%s)
docker stop -t 40 "$CTR" >/dev/null 2>&1 || fail container_stop_failed
_elapsed=$(( $(date +%s) - _start ))
[ "$_elapsed" -le 40 ] || fail "container_stop_overrun $_elapsed"
_code=$(docker inspect -f '{{.State.ExitCode}}' "$CTR" 2>/dev/null) || fail container_inspect_failed
[ "$_code" = 0 ] || fail "container_exit_code $_code"
printf 'OPS-CONTAINER-DRAIN case=stop40 result=pass elapsed_s=%s exit=0\n' "$_elapsed"

docker start "$CTR" >/dev/null 2>&1 || fail container_restart_failed
# docker reassigns the ephemeral host port on start; resolve it again.
_mapping=$(docker port "$CTR" 8484/tcp | head -n1) || fail container_port_failed
PORT=${_mapping##*:}
[ -n "$PORT" ] || fail container_port_missing
wait_ping || fail container_restart_never_ready
printf 'OPS-CONTAINER-RESTART case=same_config result=pass\n'
printf 'OPS-CONTAINER-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
