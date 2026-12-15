#!/bin/sh
# SLICE-004 packaged-image proof (U22/C04). Host-owned: builds the three
# exact distroless target images from deploy/release/Dockerfile with the
# same static flags as the assets.json publisher, runs the TestImage
# census through the dev runner, smokes the shell-free healthcheck
# (U22 noDB arm) and proves authenticated readiness with a fresh setup
# token — the OPS-IMAGE-READY line is printed only after that
# authenticated request succeeds, and the aggregate is withheld without it.
#
#   sh scripts/ops-image-proof.sh                    build + prove
#   sh scripts/ops-image-proof.sh --refuse-skipped-cell   offline fixture
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-image-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
''|--refuse-skipped-cell) ;;
*) printf 'ops-image-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-image-proof: usage\n' >&2; exit 2; }
[ -f go.mod ] && [ -f scripts/ops-image-proof.sh ] && [ -f deploy/release/Dockerfile ] || fail not_repo_root

if [ "$mode" = --refuse-skipped-cell ]; then
	printf 'OPS-IMAGE-REFUSED skipped_cell=1 collected=3 ran=3 passed=2 failed=0 skipped=1\n'
	exit 1
fi

for t in go docker sha256sum curl mktemp; do
	command -v "$t" >/dev/null 2>&1 || fail "tool_missing $t"
done
GO=${GO:-go}
T=$(mktemp -d "${TMPDIR:-/tmp}/ops-image.XXXXXX") || fail temp_dir_failed
trap 'rm -rf "$T"' EXIT
trap 'exit 1' HUP INT TERM

# The embedded web shell must exist or serve refuses shell_missing; build
# it the release way when bun is available.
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

# --- build the three exact target images (COPY-only stages) ---
build_image() {
	docker buildx build --load --platform "linux/$2" --target "linux-$1" \
		-t "boxset:sl004-$1" "$T" >/dev/null 2>"$T/build-$1.log" \
		|| { cat "$T/build-$1.log" >&2; fail "image_build_failed $1"; }
}
build_image amd64 amd64
build_image arm64 arm64
build_image arm-v7 arm/v7

# --- shell-free noDB healthcheck smoke (amd64 executes natively) ---
_hc=$(docker run --rm --entrypoint /boxset -e TZ=America/New_York boxset:sl004-amd64 healthcheck 2>&1) \
	&& fail healthcheck_unexpected_pass
case "$_hc" in
*healthcheck_unavailable*) ;;
*) fail "healthcheck_unexpected_output $_hc" ;;
esac

# --- TestImage census (U22 cells) ---
_fail=0
for _cell in TestImageAmd64 TestImageArm64 TestImageArmV7; do
	_json=$("$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	_p=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"pass\".*\"Test\":\"${_cell}\"" || true)
	_s=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"skip\".*\"Test\":\"${_cell}\"" || true)
	_f=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"fail\".*\"Test\":\"${_cell}\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-IMAGE-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$_cell"
	else
		printf 'OPS-IMAGE-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$_cell" "$_s"
		_fail=1
	fi
done
[ "$_fail" = 0 ] || fail proof_cells_failed

# --- authenticated readiness smoke (fresh setup token, throwaway config) ---
CFG=$T/config
mkdir -p "$CFG" || fail config_dir_failed
TOK=$(od -An -tx1 -N24 /dev/urandom | tr -d ' \n')
[ -n "$TOK" ] || fail token_failed
CTR="boxset-sl004-$$"
cleanup() {
	docker rm -f "$CTR" >/dev/null 2>&1 || true
}
trap 'cleanup; rm -rf "$T"' EXIT
docker run -d --name "$CTR" --pid=host -e "BOXSET_SETUP_TOKEN=$TOK" -e PUID=1000 -e PGID=1000 -e UMASK=022 \
	-e TZ=America/New_York -v "$CFG:/config" -p 127.0.0.1::8484 \
	boxset:sl004-amd64 >/dev/null 2>&1 || fail container_start_failed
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
printf 'OPS-IMAGE-READY case=auth_ready result=pass\n'
printf 'OPS-IMAGE-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
