#!/bin/sh
# SLICE-008 root Compose quick-start proof (U34/C08). Host-owned:
# proves the shipped root compose.yaml against the same assets.json
# image contract (TestComposeQuickstart census), then runs a real
# docker compose up on fresh disposable config/media roots with the
# exact shipped shape (digest-pinned image proven by the Go consumer;
# a locally rebuilt image is substituted only at runtime through a
# compose override and is never claimed to carry that digest),
# exercises readiness (the /ping X-Boxset-State header) as distinct
# from image health (the container health status), first-admin setup
# with the setup token, an authenticated request, a compose stop
# inside the forty-second grace with a clean exit, and a restart on
# the same roots. Cleanup removes only the compose project and roots
# this run created. No registry publication is performed or implied.
#
#   sh scripts/ops-compose-proof.sh                    build + prove
#   sh scripts/ops-compose-proof.sh --refuse-skipped-cell   offline fixture
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-compose-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
''|--refuse-skipped-cell) ;;
*) printf 'ops-compose-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-compose-proof: usage\n' >&2; exit 2; }
[ -f go.mod ] && [ -f scripts/ops-compose-proof.sh ] && [ -f compose.yaml ] && [ -f deploy/release/assets.json ] || fail not_repo_root

# Census printer shared by the real cells and the offline fixture: a
# cell passes only on exactly one pass with no skip and no fail.
_census_fail=0
census_cell() {
	_p=$(printf '%s\n' "$2" | grep -c "\"Action\":\"pass\".*\"Test\":\"$1\"" || true)
	_s=$(printf '%s\n' "$2" | grep -c "\"Action\":\"skip\".*\"Test\":\"$1\"" || true)
	_f=$(printf '%s\n' "$2" | grep -c "\"Action\":\"fail\".*\"Test\":\"$1\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-COMPOSE-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$1"
	else
		printf 'OPS-COMPOSE-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$1" "$_s"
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
	for _spec in "TestComposeQuickstartSchemaConsumer pass" "TestComposeQuickstartEffectiveConfig pass" "TestComposeQuickstartRuntimeLifecycle skip"; do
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
	printf 'OPS-COMPOSE-REFUSED skipped_cell=1 collected=3 ran=3 passed=2 failed=0 skipped=1\n'
	exit 1
fi

for t in go docker sha256sum curl mktemp date od tr sed; do
	command -v "$t" >/dev/null 2>&1 || fail "tool_missing $t"
done
docker compose version >/dev/null 2>&1 || fail compose_plugin_missing
GO=${GO:-go}
ROOT=$PWD
T=$(mktemp -d "${TMPDIR:-/tmp}/ops-compose.XXXXXX") || fail temp_dir_failed
PROJ="boxset008$$"
CTR="boxset-sl008-$$"
WORK=$T/work
CFG=$T/config
MED=$T/media
compose_cmd() {
	docker compose -p "$PROJ" --project-directory "$WORK" \
		-f "$ROOT/compose.yaml" -f "$WORK/override.yaml" "$@"
}
cleanup() {
	compose_cmd down --remove-orphans >/dev/null 2>&1 || true
	# Remove only the roots this run created under its own temp dir.
	case "$T" in
	"${TMPDIR:-/tmp}"/ops-compose.*) rm -rf "$T" ;;
	esac
}
trap 'cleanup' EXIT
trap 'exit 1' HUP INT TERM

# Compose contract anchors the runtime arm below mirrors. The exact
# digest binding is the Go consumer's job
# (TestComposeQuickstartSchemaConsumer); here the shipped
# pid/grace/token/media/no-healthcheck-block shapes are refused if
# absent.
grep -Fq 'pid: host' compose.yaml || fail compose_pid_not_host
grep -Fq 'stop_grace_period: 40s' compose.yaml || fail compose_grace_not_40s
grep -Fq -- '- BOXSET_SETUP_TOKEN=' compose.yaml || fail compose_token_seeded
grep -Fq -- '- ./media:/media' compose.yaml || fail compose_media_mount
if grep -Fq 'docker.sock' compose.yaml; then fail compose_docker_socket; fi
if grep -Fq 'healthcheck:' compose.yaml; then fail compose_healthcheck_block; fi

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
	-t boxset:sl008-amd64 "$T" >/dev/null 2>"$T/build-amd64.log" \
	|| { cat "$T/build-amd64.log" >&2; fail image_build_failed_amd64; }

# --- shell-free noDB healthcheck smoke (amd64 executes natively) ---
_hc=$(docker run --rm --entrypoint /boxset -e TZ=Etc/UTC boxset:sl008-amd64 healthcheck 2>&1) \
	&& fail healthcheck_unexpected_pass
case "$_hc" in
*healthcheck_unavailable*) ;;
*) fail "healthcheck_unexpected_output $_hc" ;;
esac

# --- TestComposeQuickstart census (U34 cells) ---
_fail=0
for _cell in TestComposeQuickstartSchemaConsumer TestComposeQuickstartEffectiveConfig TestComposeQuickstartRuntimeLifecycle; do
	_json=$("$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	census_cell "$_cell" "$_json"
done
[ "$_fail" = 0 ] && [ "$_census_fail" = 0 ] || fail proof_cells_failed

# --- clean-root compose arm (fresh owned roots, shipped shape) ---
mkdir -p "$WORK" "$CFG" "$MED" || fail mount_dir_failed
TOK=$(od -An -tx1 -N24 /dev/urandom | tr -d ' \n')
[ -n "$TOK" ] || fail token_failed
# Runtime-only substitutions through a compose override: the locally
# built image (the digest binding is proven by the Go consumer), an
# ephemeral loopback port, this run's disposable roots, a unique
# container name, and this run's setup token. Every other shipped
# value (platform, pid, grace, PUID/PGID/UMASK/TZ defaults) passes
# through from compose.yaml unchanged. !override replaces rather
# than appends the ports/volumes lists.
{
	printf 'services:\n'
	printf '  boxset:\n'
	printf '    image: boxset:sl008-amd64\n'
	printf '    container_name: %s\n' "$CTR"
	printf '    ports: !override ["127.0.0.1::8484"]\n'
	printf '    volumes: !override ["%s:/config", "%s:/media"]\n' "$CFG" "$MED"
	printf '    environment:\n'
	printf '      - BOXSET_SETUP_TOKEN=%s\n' "$TOK"
} > "$WORK/override.yaml" || fail override_write_failed
compose_cmd config >/dev/null 2>"$T/compose-config.log" \
	|| { cat "$T/compose-config.log" >&2; fail compose_config_failed; }
compose_cmd up -d >/dev/null 2>"$T/compose-up.log" \
	|| { cat "$T/compose-up.log" >&2; fail container_start_failed; }

resolve_port() {
	_mapping=$(compose_cmd port boxset 8484 2>/dev/null | head -n1) || return 1
	PORT=${_mapping##*:}
	[ -n "$PORT" ]
}
resolve_port || fail container_port_missing

# Readiness is the /ping state header; it answers while starting too,
# so only the ready value counts.
wait_ready() {
	_i=0
	while [ "$_i" -lt 60 ]; do
		_h=$(curl -s -D - -o /dev/null "http://127.0.0.1:$PORT/ping" 2>/dev/null || true)
		case "$_h" in
		*[Xx]-[Bb]oxset-[Ss]tate:\ ready*) return 0 ;;
		esac
		_i=$((_i + 1)); sleep 1
	done
	return 1
}
wait_ready || fail container_never_ready
printf 'OPS-COMPOSE-READY case=header_ready result=pass\n'

# Health is distinct from readiness: the image HEALTHCHECK (no
# healthcheck block in compose.yaml) drives the container health
# status, which must reach healthy on its own clock.
_i=0
_health=
while [ "$_i" -lt 120 ]; do
	_health=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$CTR" 2>/dev/null || true)
	[ "$_health" = healthy ] && break
	_i=$((_i + 1)); sleep 1
done
[ "$_health" = healthy ] || fail "container_health $_health"
printf 'OPS-COMPOSE-HEALTH case=image_healthcheck result=pass\n'

# The shipped identity/timezone environment reached the container.
_env=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$CTR" 2>/dev/null) \
	|| fail container_env_failed
case "$_env" in *PUID=1000*) ;; *) fail container_env_puid ;; esac
case "$_env" in *PGID=1000*) ;; *) fail container_env_pgid ;; esac
case "$_env" in *UMASK=022*) ;; *) fail container_env_umask ;; esac
case "$_env" in *TZ=Etc/UTC*) ;; *) fail container_env_tz ;; esac

setup_and_libraries() {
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
		_code=$(curl -s -o "$T/libraries.json" -w '%{http_code}' -b "$T/cookies.txt" \
			"http://127.0.0.1:$PORT/api/v1/libraries") || _code=000
		[ "$_code" = 200 ] && break
		_i=$((_i + 1))
		sleep 1
	done
	[ "$_code" = 200 ] || fail "authenticated_libraries_http_$_code"
}
setup_and_libraries
printf 'OPS-COMPOSE-AUTH case=first_admin_libraries result=pass\n'

# Grace is forty seconds (the shipped stop_grace_period); the app
# drain bound is thirty. A clean exit (code 0) inside the grace,
# before any SIGKILL, is the drain contract; a forced kill would
# surface as a nonzero exit.
_start=$(date +%s)
compose_cmd stop >/dev/null 2>&1 || fail container_stop_failed
_elapsed=$(( $(date +%s) - _start ))
[ "$_elapsed" -le 40 ] || fail "container_stop_overrun $_elapsed"
_code=$(docker inspect -f '{{.State.ExitCode}}' "$CTR" 2>/dev/null) || fail container_inspect_failed
[ "$_code" = 0 ] || fail "container_exit_code $_code"
printf 'OPS-COMPOSE-DRAIN case=stop40 result=pass elapsed_s=%s exit=0\n' "$_elapsed"

compose_cmd up -d >/dev/null 2>"$T/compose-restart.log" \
	|| { cat "$T/compose-restart.log" >&2; fail container_restart_failed; }
resolve_port || fail container_port_missing
wait_ready || fail container_restart_never_ready
_code=$(curl -s -o "$T/login2.json" -w '%{http_code}' -c "$T/cookies.txt" -b "$T/cookies.txt" \
	-H 'Content-Type: application/json' \
	-d '{"username":"admin","password":"correct horse battery staple 42"}' \
	"http://127.0.0.1:$PORT/api/v1/session") || fail relogin_request_failed
case "$_code" in 200|201|204) ;; *) fail "relogin_http_$_code" ;; esac
_code=$(curl -s -o "$T/libraries2.json" -w '%{http_code}' -b "$T/cookies.txt" \
	"http://127.0.0.1:$PORT/api/v1/libraries") || fail relogin_libraries_failed
[ "$_code" = 200 ] || fail "restart_authenticated_libraries_http_$_code"
printf 'OPS-COMPOSE-RESTART case=same_roots result=pass\n'
printf 'OPS-COMPOSE-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
