#!/bin/sh
# SLICE-004 packaged-paths proof (U20/C02). Runs the TestPackagePaths
# census through the dev runner; each cell executes every carrier case in
# internal/server/testdata/ops-package-paths.json through the product
# seams (install.CheckMount, os.Root, install.ReadSecretInput,
# os.SameFile). The Docker image arm of U20 is proven by
# scripts/ops-image-proof.sh against the same subjects.
#
#   sh scripts/ops-paths-proof.sh                    prove
#   sh scripts/ops-paths-proof.sh --refuse-skipped-cell   offline fixture
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-paths-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
''|--refuse-skipped-cell) ;;
*) printf 'ops-paths-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-paths-proof: usage\n' >&2; exit 2; }
[ -f go.mod ] && [ -f scripts/ops-paths-proof.sh ] || fail not_repo_root

if [ "$mode" = --refuse-skipped-cell ]; then
	printf 'OPS-PATHS-REFUSED skipped_cell=1 collected=3 ran=3 passed=2 failed=0 skipped=1\n'
	exit 1
fi

GO=${GO:-go}
command -v "$GO" >/dev/null 2>&1 || fail tool_missing_go

_fail=0
for _cell in TestPackagePathsAmd64 TestPackagePathsArm64 TestPackagePathsArmV7; do
	_json=$("$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	_p=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"pass\".*\"Test\":\"${_cell}\"" || true)
	_s=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"skip\".*\"Test\":\"${_cell}\"" || true)
	_f=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"fail\".*\"Test\":\"${_cell}\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-PATHS-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$_cell"
	else
		printf 'OPS-PATHS-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$_cell" "$_s"
		_fail=1
	fi
done
[ "$_fail" = 0 ] || fail proof_cells_failed
printf 'OPS-PATHS-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
