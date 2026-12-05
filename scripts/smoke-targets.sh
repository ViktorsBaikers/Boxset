#!/bin/sh
# Emulated ARM runtime smoke of the production command. Run inside the admitted
# container, from the repository root, through the runner:
#   scripts/dev-run.sh -- sh -eu 'sh scripts/smoke-targets.sh'
#
# For linux/arm64 and linux/arm/v7 (GOARM=7), with CGO_ENABLED=0:
#   1. builds the real ./cmd/boxset binary and executes `boxset version` under
#      the container's user-mode QEMU interpreter (qemu-aarch64, qemu-arm), so a
#      wrong-architecture or unloadable binary fails. The full server is not
#      started: a `serve` start under user-mode QEMU on this host exits with
#      `crash_monitor_unavailable: child: child_job_unavailable ptracer_clear`
#      because the managed child's ptracer containment is not available under
#      emulation. That is an emulation limit, not a product failure; production
#      serve is proven by its own native tests;
#   2. cross-compiles the test binary of ./internal/install and runs
#      TestJPEGRoundTrip (the standard library image/jpeg round trip, the artwork
#      fallback where no wazero compiler exists) under the same interpreter;
#   3. on linux/arm/v7 cross-compiles ./internal/media and runs
#      TestArtworkH08JPEG, which drives the real worker JPEG path at 200/400
#      poster widths, under the same interpreter.
# The compiler AVIF witness is SPIKE-001 C01, not this smoke; on linux/arm64 the
# PASS line records that distinction so a relabelled codec cannot pass here.
# Each binary must be an ELF for exactly its architecture. A missing
# interpreter, a build, execution or test failure, a SKIP, or a wrong binary
# fails the run. Emulated timing means nothing: no ARM performance claim is made.
#
# Prints, per target, SMOKE-TARGET-PASS target=<target> mode=qemu exec=ok jpeg=ok,
# with worker=jpeg added on linux/arm/v7 and compiler_witness=spike-c01 on
# linux/arm64.
set -u
LC_ALL=C
export LC_ALL

fail() {
	printf 'smoke-targets: %s\n' "$1" >&2
	exit 1
}

[ $# -eq 0 ] || fail usage
{ [ -f go.mod ] && [ -d cmd/boxset ] && [ -d internal/install ]; } || fail not_repo_root
for _t in go od grep mktemp tr rm; do
	command -v "$_t" >/dev/null 2>&1 || fail "tool_missing $_t"
done

T=$(mktemp -d "${TMPDIR:-/tmp}/smoke-targets.XXXXXX") || fail temp_dir_failed
{ [ -d "$T" ] && [ ! -L "$T" ] && [ -O "$T" ]; } || fail temp_dir_failed
cleanup() {
	if [ -d "$T" ] && [ ! -L "$T" ] && [ -O "$T" ]; then rm -rf "$T"; fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# GOARCH, QEMU interpreter suffix, ELF e_machine, target label.
TARGETS='arm64 aarch64 183 linux/arm64
arm arm 40 linux/arm/v7'

# is_elf BINARY MACHINE: an ELF whose e_machine is MACHINE.
is_elf() {
	[ "$(od -An -tx1 -N4 "$1" | tr -d ' \n')" = 7f454c46 ] || return 1
	set -- "$1" "$2" $(od -An -tu1 -j18 -N2 "$1")
	[ "${3:-}" = "$2" ] && [ "${4:-}" = 0 ]
}

passed=0
while read -r goarch qemu machine label; do
	command -v "qemu-$qemu" >/dev/null 2>&1 || fail "interpreter_missing qemu-$qemu"

	bin=$T/boxset.$goarch
	GOOS=linux GOARCH=$goarch GOARM=7 CGO_ENABLED=0 go build -trimpath -tags=nodynamic -o "$bin" ./cmd/boxset </dev/null || fail "build_failed $label"
	is_elf "$bin" "$machine" || fail "wrong_binary $label boxset"
	vout=$T/version.$goarch
	"qemu-$qemu" "$bin" version >"$vout" 2>&1 </dev/null || fail "exec_failed $label: $(tr -cd '[:print:]\n' <"$vout" | tr '\n' ' ')"
	grep -q '^boxset ' "$vout" || fail "version_failed $label"

	tb=$T/install.$goarch.test
	GOOS=linux GOARCH=$goarch GOARM=7 CGO_ENABLED=0 go test -tags=nodynamic -c -o "$tb" ./internal/install </dev/null || fail "test_build_failed $label"
	is_elf "$tb" "$machine" || fail "wrong_binary $label install.test"

	out=$T/jpeg.$goarch
	(cd internal/install && "qemu-$qemu" "$tb" -test.run '^TestJPEGRoundTrip$' -test.v -test.count=1 -test.timeout=300s) >"$out" 2>&1 </dev/null || fail "jpeg_run_failed $label"
	if grep -Eq '^[[:space:]]*(--- (FAIL|SKIP)|FAIL|SKIP)|no tests to run' "$out"; then fail "jpeg_failed_or_skipped $label"; fi
	grep -q '^--- PASS: TestJPEGRoundTrip ' "$out" || fail "jpeg_not_passed $label"

	if [ "$goarch" = arm ]; then
		mw=$T/media.$goarch.test
		GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go test -tags=nodynamic -c -o "$mw" ./internal/media </dev/null || fail "worker_build_failed $label"
		is_elf "$mw" "$machine" || fail "wrong_binary $label media.test"
		wout=$T/worker.$goarch
		(cd internal/media && "qemu-$qemu" "$mw" -test.run '^TestArtworkH08JPEG$' -test.v -test.count=1 -test.timeout=300s) >"$wout" 2>&1 </dev/null || fail "worker_run_failed $label"
		if grep -Eq '^[[:space:]]*(--- (FAIL|SKIP)|FAIL|SKIP)|no tests to run' "$wout"; then fail "worker_failed_or_skipped $label"; fi
		grep -q '^--- PASS: TestArtworkH08JPEG ' "$wout" || fail "worker_not_passed $label"
		printf 'SMOKE-TARGET-PASS target=%s mode=qemu exec=ok jpeg=ok worker=jpeg\n' "$label"
	else
		printf 'SMOKE-TARGET-PASS target=%s mode=qemu exec=ok jpeg=ok compiler_witness=spike-c01\n' "$label"
	fi
	passed=$((passed + 1))
done <<EOF
$TARGETS
EOF
[ "$passed" = 2 ] || fail "target_count $passed"
