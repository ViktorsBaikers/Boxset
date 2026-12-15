#!/bin/sh
# SLICE-006 Unraid template proof (U28/C06). Host-owned: proves the
# shipped deploy/unraid/boxset.xml against the same assets.json image
# contract (TestUnraid census), then runs the locally built linux/amd64
# image with exactly the command shape the template makes DockerMan
# build (--pid=host --stop-timeout=40, /config and /media mounts,
# PUID/PGID/UMASK/TZ and the optional setup token), exercises first-admin
# setup and an authenticated request, and stops inside the forty-second
# grace. The digest binding itself is proven by the Go consumer against
# deploy/release/assets.json; a locally rebuilt image is never claimed
# to carry that digest. No Unraid appliance is involved or claimed, and
# nothing here publishes assets.json or a catalogue entry.
#
#   sh scripts/ops-unraid-proof.sh                    build + prove
#   sh scripts/ops-unraid-proof.sh --refuse-skipped-cell   offline fixture
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-unraid-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
''|--refuse-skipped-cell) ;;
*) printf 'ops-unraid-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-unraid-proof: usage\n' >&2; exit 2; }
[ -f go.mod ] && [ -f scripts/ops-unraid-proof.sh ] && [ -f deploy/unraid/boxset.xml ] && [ -f deploy/release/assets.json ] || fail not_repo_root

# Census printer shared by the real cells and the offline fixture: a
# cell passes only on exactly one pass with no skip and no fail.
_census_fail=0
census_cell() {
	_p=$(printf '%s\n' "$2" | grep -c "\"Action\":\"pass\".*\"Test\":\"$1\"" || true)
	_s=$(printf '%s\n' "$2" | grep -c "\"Action\":\"skip\".*\"Test\":\"$1\"" || true)
	_f=$(printf '%s\n' "$2" | grep -c "\"Action\":\"fail\".*\"Test\":\"$1\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-UNRAID-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$1"
	else
		printf 'OPS-UNRAID-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$1" "$_s"
		_census_fail=1
	fi
}

if [ "$mode" = --refuse-skipped-cell ]; then
	_pass='{"Action":"run","Test":"X"}
{"Action":"pass","Test":"X"}'
	_skip='{"Action":"run","Test":"X"}
{"Action":"pass","Test":"X"}
{"Action":"skip","Test":"X"}'
	# Feed a synthetic skipped required body through the same census:
	# two cells pass, the third is skipped, so the aggregate refuses.
	_n=0
	for _spec in "TestUnraidSchemaConsumer pass" "TestUnraidEffectiveConfig pass" "TestUnraidRuntimeLifecycle skip"; do
		_name=${_spec% *}
		_kind=${_spec#* }
		_n=$((_n + 1))
		if [ "$_kind" = pass ]; then
			census_cell "$_name" "$(printf '%s\n' "$_pass" | sed "s/\"Test\":\"X\"/\"Test\":\"$_name\"/g")"
		else
			census_cell "$_name" "$(printf '%s\n' "$_skip" | sed "s/\"Test\":\"X\"/\"Test\":\"$_name\"/g")"
		fi
	done
	[ "$_census_fail" = 1 ] || fail refuse_fixture_absent
	printf 'OPS-UNRAID-REFUSED skipped_cell=1 collected=3 ran=3 passed=2 failed=0 skipped=1\n'
	exit 1
fi

for t in go docker sha256sum curl mktemp date od tr sed; do
	command -v "$t" >/dev/null 2>&1 || fail "tool_missing $t"
done
GO=${GO:-go}
T=$(mktemp -d "${TMPDIR:-/tmp}/ops-unraid.XXXXXX") || fail temp_dir_failed
trap 'rm -rf "$T"' EXIT
trap 'exit 1' HUP INT TERM

# Template contract anchors the runtime arm below mirrors. The exact
# digest binding is the Go consumer's job (TestUnraidSchemaConsumer);
# here the shipped grace/privilege/token shapes are refused if absent.
grep -Fq '<Privileged>false</Privileged>' deploy/unraid/boxset.xml || fail template_privileged
grep -Fq '<ExtraParams>--pid=host --stop-timeout=40</ExtraParams>' deploy/unraid/boxset.xml || fail template_extra_params
grep -Fq 'Target="BOXSET_SETUP_TOKEN" Default=""' deploy/unraid/boxset.xml || fail template_token_seeded
grep -Fq 'Target="/media"' deploy/unraid/boxset.xml || fail template_media_mount
if grep -Fq 'docker.sock' deploy/unraid/boxset.xml; then fail template_docker_socket; fi

# The embedded web shell must exist or serve refuses shell_missing; build
# it the release way when bun is available.
if [ ! -f internal/server/dist/200.html ]; then
	command -v bun >/dev/null 2>&1 || fail web_dist_missing
	(cd web && bun run build >/dev/null 2>&1) || fail web_dist_build_failed
fi

# --- build the linux/amd64 static subject with the publisher's flags ---
GOOS=linux GOARCH=amd64 GO111MODULE=on CGO_ENABLED=0 GOTOOLCHAIN=local \
	"$GO" build -trimpath -buildvcs=false -tags=nodynamic -o "$T/boxset-linux-amd64" ./cmd/boxset </dev/null \
	|| fail build_failed_amd64
[ -s "$T/boxset-linux-amd64" ] || fail no_binary_amd64
cp deploy/release/Dockerfile "$T/Dockerfile" || fail stage_failed
cp deploy/release/assets.json "$T/assets.json" || fail stage_failed

# --- build the exact linux/amd64 image (COPY-only stage) ---
docker buildx build --load --platform linux/amd64 --target linux-amd64 \
	-t boxset:sl006-amd64 "$T" >/dev/null 2>"$T/build-amd64.log" \
	|| { cat "$T/build-amd64.log" >&2; fail image_build_failed_amd64; }

# --- shell-free noDB healthcheck smoke (amd64 executes natively) ---
_hc=$(docker run --rm --entrypoint /boxset -e TZ=Etc/UTC boxset:sl006-amd64 healthcheck 2>&1) \
	&& fail healthcheck_unexpected_pass
case "$_hc" in
*healthcheck_unavailable*) ;;
*) fail "healthcheck_unexpected_output $_hc" ;;
esac

# --- TestUnraid census (U28 cells) ---
_fail=0
for _cell in TestUnraidSchemaConsumer TestUnraidEffectiveConfig TestUnraidRuntimeLifecycle; do
	_json=$("$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	census_cell "$_cell" "$_json"
done
[ "$_fail" = 0 ] && [ "$_census_fail" = 0 ] || fail proof_cells_failed

# --- template-shaped runtime arm (fresh token, throwaway mounts) ---
CFG=$T/config
MED=$T/media
mkdir -p "$CFG" "$MED" || fail mount_dir_failed
TOK=$(od -An -tx1 -N24 /dev/urandom | tr -d ' \n')
[ -n "$TOK" ] || fail token_failed
CTR="boxset-sl006-$$"
cleanup() {
	docker rm -f "$CTR" >/dev/null 2>&1 || true
}
trap 'cleanup; rm -rf "$T"' EXIT
docker run -d --name "$CTR" --pid=host --stop-timeout=40 \
	-e "BOXSET_SETUP_TOKEN=$TOK" -e PUID=1000 -e PGID=1000 -e UMASK=022 \
	-e TZ=Etc/UTC -v "$CFG:/config" -v "$MED:/media" -p 127.0.0.1::8484 \
	boxset:sl006-amd64 >/dev/null 2>&1 || fail container_start_failed
_mapping=$(docker port "$CTR" 8484/tcp | head -n1) || fail container_port_failed
PORT=${_mapping##*:}
[ -n "$PORT" ] || fail container_port_missing
_i=0
until curl -fsS "http://127.0.0.1:$PORT/ping" >/dev/null 2>&1; do
	_i=$((_i + 1))
	[ "$_i" -lt 60 ] || fail ping_timeout
	sleep 1
done
_i=0
_code=000
while [ "$_i" -lt 15 ]; do
	_code=$(curl -s -o "$T/setup.json" -w '%{http_code}' -c "$T/cookies.txt" \
		-H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
		-d '{"username":"admin","password":"correct horse battery staple 42"}' \
		"http://127.0.0.1:$PORT/api/v1/setup") || _code=000
	[ "$_code" = 201 ] && break
	_i=$((_i + 1))
	sleep 1
done
[ "$_code" = 201 ] || fail "setup_first_admin_http_$_code"
_code=$(curl -s -o "$T/login.json" -w '%{http_code}' -c "$T/cookies.txt" -b "$T/cookies.txt" \
	-H 'Content-Type: application/json' \
	-d '{"username":"admin","password":"correct horse battery staple 42"}' \
	"http://127.0.0.1:$PORT/api/v1/session") || fail login_request_failed
case "$_code" in 200|201|204) ;; *) fail "login_http_$_code" ;; esac
_i=0
_code=000
while [ "$_i" -lt 15 ]; do
	_code=$(curl -s -o "$T/home.json" -w '%{http_code}' -b "$T/cookies.txt" \
		"http://127.0.0.1:$PORT/api/v1/libraries") || _code=000
	[ "$_code" = 200 ] && break
	_i=$((_i + 1))
	sleep 1
done
[ "$_code" = 200 ] || fail "authenticated_libraries_http_$_code"
printf 'OPS-UNRAID-READY case=auth_ready result=pass\n'

# Grace is forty seconds; the app drain bound is thirty. A clean exit
# (code 0) inside the grace, before any SIGKILL, is the drain contract;
# a forced kill would surface as a nonzero exit.
_start=$(date +%s)
docker stop -t 40 "$CTR" >/dev/null 2>&1 || fail container_stop_failed
_elapsed=$(( $(date +%s) - _start ))
[ "$_elapsed" -le 40 ] || fail "container_stop_overrun $_elapsed"
_code=$(docker inspect -f '{{.State.ExitCode}}' "$CTR" 2>/dev/null) || fail container_inspect_failed
[ "$_code" = 0 ] || fail "container_exit_code $_code"
printf 'OPS-UNRAID-DRAIN case=stop40 result=pass elapsed_s=%s exit=0\n' "$_elapsed"
printf 'OPS-UNRAID-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
