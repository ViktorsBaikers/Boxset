#!/bin/sh
# Exercises the five accepted development commands from AC-004 -- make test,
# make lint, make build, make bench and make fixtures-record -- together with
# their documented concrete equivalents, in the pinned private environment:
#   sh scripts/closure-commands-test.sh
#
# The host-only controls first prove that each recipe is exactly its documented
# concrete command, that the bench recipe accepts only validated
# MODE/CPUSET/RUN/INPUT_RUN values and refuses a missing or hostile one before
# the helper (and therefore Docker) is reached, that the frozen Bun install is
# the only one, and that no Node/npm/pnpm/yarn lockfile exists. Then the actual
# targets run: test (ordinary CGO_ENABLED=0, the small native CGO_ENABLED=1 race
# set over ./internal/... ./cmd/... ./deploy/dev/redact/..., and the Bun tests,
# each in its own pinned invocation so every one fits the runner deadline), lint
# (explicit CGO_ENABLED=0 over the whole tree), build (the static production binary),
# fixtures-record and the offline replay. The race-excluded large ingest
# tests are proved by compiling both selections and comparing their test lists.
#
# The bench consumer is the evidence annex's exact initially-unexported
# INPUT_RUN sequence. It needs the already authorized healthy acquisition:
# PREPARED_INPUT_RUN is a successful prepare output (nonempty inputs.json and
# real samples/head.bin), RUN is a fresh docs/spikes/data/bench-<UTC> directory,
# CPUSET is the owner's reserved cpuset and BOXSET_BENCH_CONFIG the read-only
# host configuration. Without them the bench branch is NOT-RUN, never success,
# and nothing is run: this script then exits 2 before any Docker work.
#
# Verdicts, printed once as the last token line:
#   CLOSURE-COMMANDS-PASS     exit 0  every host control and every target ran green
#   CLOSURE-COMMANDS-FAIL     exit 1  a host control or a target failed
#   CLOSURE-COMMANDS-PARTIAL  exit 1  a target failed, so the bench measurement was
#                                     skipped rather than paying for a full series
#   CLOSURE-COMMANDS-NOT-RUN  exit 2  the bench prerequisite is absent; nothing was
#                                     measured and nothing after the host phase ran
#
# A failed host control is a FAIL, never a NOT-RUN. The fault-injection hook
# CLOSURE_COMMANDS_TEST_FAULT=control|target forces the FAIL and PARTIAL paths
# without Docker, and each normal run re-pins both through child invocations.
set -eu
LC_ALL=C
export LC_ALL

fail() {
	printf 'closure-commands-test: %s\n' "$1" >&2
	exit 2
}

REPO=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
[ "$(pwd -P)" = "$REPO" ] || fail run_from_repository_root
{ [ -f Makefile ] && [ -f go.mod ] && [ -d scripts ]; } || fail not_repository_root
for _t in make sh sha256sum cmp od grep awk jq; do
	command -v "$_t" >/dev/null 2>&1 || fail "tool_missing $_t"
done

TMP=$(mktemp -d "${TMPDIR:-/tmp}/closure-commands-test.XXXXXX") || fail temp_dir_failed
{ [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; } || fail temp_dir_failed
EXISTING_RUN=
trap 'if [ -n "$EXISTING_RUN" ]; then rmdir -- "$EXISTING_RUN" 2>/dev/null || :; fi; if [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; then rm -rf "$TMP"; fi' EXIT
trap 'exit 1' HUP INT TERM

CONTROLS=0
FAILED=0
PACKAGES=0
CANARY=$TMP/injected

pass() {
	CONTROLS=$((CONTROLS + 1))
	printf 'ok: %s\n' "$1"
}

fail_control() {
	CONTROLS=$((CONTROLS + 1))
	FAILED=$((FAILED + 1))
	printf 'FAIL: %s: %s\n' "$1" "$2"
}

# fail_verdict and partial_verdict are the two failure verdicts, shared by the
# normal flow and the fault-injection probes so both paths run the same gate.
fail_verdict() {
	printf 'CLOSURE-COMMANDS-FAIL failed=%s controls=%s\n' "$FAILED" "$CONTROLS" >&2
	exit 1
}

partial_verdict() {
	printf 'CLOSURE-COMMANDS-PARTIAL bench=skipped failed=%s controls=%s\n' "$FAILED" "$CONTROLS" >&2
	exit 1
}

# recipe TARGET: the recipe lines of TARGET exactly as make reads them.
recipe() {
	awk -v target="$1:" '
		$0 == target { found = 1; next }
		found && substr($0, 1, 1) == "\t" { print substr($0, 2); next }
		found { exit }
	' Makefile
}

# emit_identities NAME LOG: the pinned runner's own identity line(s) for one
# target, so the P8 evidence column quotes what actually ran rather than a
# presumed image.
emit_identities() {
	awk -v name="$1" '/^dev-run: /{print "evidence: " name " " $0}' "$2"
}

# ---- recipes are their documented concrete commands ----------------------

cat >"$TMP/want-test" <<'EOF'
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 ./...'
scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
scripts/dev-run.sh -- bun --cwd=web run test
EOF
cat >"$TMP/want-lint" <<'EOF'
scripts/dev-run.sh -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'
EOF
cat >"$TMP/want-build" <<'EOF'
docker build -f deploy/dev/Dockerfile --target binary --output type=local,dest=bin .
EOF
cat >"$TMP/want-fixtures-record" <<'EOF'
scripts/dev-run.sh --write 'internal/outbound/testdata/fixtures/$(SET)' -- env CGO_ENABLED=0 go run ./internal/fixture/record -set '$(SET)'
EOF

for _target in test lint build fixtures-record; do
	recipe "$_target" >"$TMP/got-$_target"
	if cmp -s "$TMP/want-$_target" "$TMP/got-$_target"; then
		pass "make $_target is the documented concrete command"
	else
		fail_control "make $_target" "recipe differs from the documented concrete command"
	fi
done

# ---- bench: exact helper argv and validation before Docker ---------------

recipe bench >"$TMP/bench-recipe"
BENCH_TAIL='exec sh scripts/bench-compare.sh run --inputs "$$INPUT_RUN" --mode "$$MODE" --cpuset "$$CPUSET" --run "$$RUN"'
case $(cat "$TMP/bench-recipe") in
"@sh -eu -c "*"$BENCH_TAIL""'")
	pass "make bench ends in the documented run argv" ;;
*)
	fail_control "make bench" "no 'sh -eu -c' recipe ending in the documented run argv" ;;
esac
if grep -Eq 'scripts/bench-compare\.sh (prepare|establish|rehearse)|--env-file|env_file|DOCKERHUB|(^|[[:space:];&|])git[[:space:]]' "$TMP/bench-recipe"; then
	fail_control "make bench command surface" "a prepare/establish/rehearse, environment or Git write is reachable"
else
	pass "make bench only runs the healthy series (no prepare/establish/rehearse or Git write)"
fi
if grep -Eq 'env_file|--env-file|DOCKERHUB' Makefile; then
	fail_control "Makefile environment surface" "blanket environment or DOCKERHUB propagation"
else
	pass "Makefile propagates no blanket environment or DOCKERHUB_* value"
fi
if grep -Eq '0\.0\.0\.0|--publish' Makefile; then
	fail_control "Makefile public ports" "a public port mapping"
else
	pass "Makefile publishes no public port"
fi
if grep -qF 'case $${MODE:-} in aa|compare|query-slow|write-block' "$TMP/bench-recipe" &&
	grep -qF 'case $${CPUSET:-} in' "$TMP/bench-recipe" &&
	grep -qF 'case $${RUN:-} in docs/spikes/data/bench-' "$TMP/bench-recipe" &&
	grep -qF 'case $${INPUT_RUN:-} in docs/spikes/data/bench-' "$TMP/bench-recipe" &&
	grep -qF 'bench: CPUSET must be digits, commas and ranges' "$TMP/bench-recipe" &&
	grep -qF 'bench: RUN must be a fresh docs/spikes/data/bench-<UTC> directory' "$TMP/bench-recipe" &&
	grep -qF 'bench: RUN already exists' "$TMP/bench-recipe" &&
	grep -qF 'bench: INPUT_RUN must be a prepared docs/spikes/data/bench-<UTC> directory' "$TMP/bench-recipe" &&
	grep -qF 'bench: INPUT_RUN has no inputs.json' "$TMP/bench-recipe"; then
	pass "make bench validates MODE, CPUSET, the RUN prefix, the INPUT_RUN prefix and its manifest"
else
	fail_control "make bench validation grammar" "a required validation case or its message is missing"
fi

# bench_refuses NAME EXPECTED ARGS...: make bench with ARGS must refuse with
# EXPECTED at the named validation (exit 2, no helper, no injected file) with
# INPUT_RUN unexported. The expected text is what proves the refusal came from
# the intended check instead of an earlier, broader one.
bench_refuses() {
	_name=$1
	_expect=$2
	shift 2
	_status=0
	(
		unset INPUT_RUN MODE CPUSET RUN
		make bench "$@"
	) >"$TMP/mutant.out" 2>"$TMP/mutant.err" || _status=$?
	case $_status in
	2) ;;
	*)
		fail_control "$_name" "exit $_status, want 2"
		return 0
		;;
	esac
	if ! grep -qF "bench: $_expect" "$TMP/mutant.err"; then
		fail_control "$_name" "refusal does not name '$_expect'"
		return 0
	fi
	if grep -q 'bench-compare:' "$TMP/mutant.err"; then
		fail_control "$_name" "reached scripts/bench-compare.sh"
		return 0
	fi
	if [ -e "$CANARY" ]; then
		fail_control "$_name" "a value was executed by the shell"
		return 0
	fi
	pass "$_name"
}

FRESH_RUN=docs/spikes/data/bench-19990101T000000Z
PREPARED_LOOKING=docs/spikes/data/bench-19990101T000003Z
BARE_RUN=bench-19990101T000004Z

MODE_TEXT='MODE must be aa, compare, query-slow or write-block'
CPUSET_TEXT='CPUSET must be digits, commas and ranges'
RUN_TEXT='RUN must be a fresh docs/spikes/data/bench-<UTC> directory'
RUN_EXISTS='RUN already exists'
INPUT_REQUIRED='INPUT_RUN is required; pass the prepared docs/spikes/data/bench-<UTC> output'
INPUT_PREFIX='INPUT_RUN must be a prepared docs/spikes/data/bench-<UTC> directory'
INPUT_MISSING='INPUT_RUN has no inputs.json'

bench_refuses "bench refuses a missing MODE" "$MODE_TEXT" CPUSET=0 RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses an unknown MODE" "$MODE_TEXT" MODE="aa;printf x >'$CANARY'" CPUSET=0 RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a missing CPUSET" "$CPUSET_TEXT" MODE=aa RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a malformed CPUSET" "$CPUSET_TEXT" MODE=aa CPUSET="0 1;printf x >'$CANARY'" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a dangling CPUSET range" "$CPUSET_TEXT" MODE=aa CPUSET="0-" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses an empty CPUSET range item" "$CPUSET_TEXT" MODE=aa CPUSET="1,,2" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a reversed CPUSET range" "$CPUSET_TEXT" MODE=aa CPUSET="3-1" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a zero-padded CPUSET core" "$CPUSET_TEXT" MODE=aa CPUSET="01" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a zero-padded CPUSET range" "$CPUSET_TEXT" MODE=aa CPUSET="01-3" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a multi-hyphen CPUSET range" "$CPUSET_TEXT" MODE=aa CPUSET="0-3-5" RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a missing RUN" "$RUN_TEXT" MODE=aa CPUSET=0 INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a RUN outside docs/spikes/data" "$RUN_TEXT" MODE=aa CPUSET=0 RUN="bench-19990101T000000Z" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a malformed RUN" "$RUN_TEXT" MODE=aa CPUSET=0 RUN="docs/spikes/data/bench-2026T000000Z" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a RUN value carrying a command" "$RUN_TEXT" MODE=aa CPUSET=0 RUN="bench-19990101T000000Z';printf x >'$CANARY';'" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "bench refuses a missing INPUT_RUN" "$INPUT_REQUIRED" MODE=aa CPUSET=0 RUN="$FRESH_RUN"
bench_refuses "bench refuses an INPUT_RUN outside docs/spikes/data" "$INPUT_PREFIX" MODE=aa CPUSET=0 RUN="$FRESH_RUN" INPUT_RUN="bench-19990101T000003Z"
bench_refuses "bench refuses an INPUT_RUN carrying a command" "$INPUT_PREFIX" MODE=aa CPUSET=0 RUN="$FRESH_RUN" INPUT_RUN="docs/spikes/data/bench-19990101T000003Z';printf x >'$CANARY';'"
bench_refuses "bench refuses an INPUT_RUN without inputs.json" "$INPUT_MISSING" MODE=aa CPUSET=0 RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"

# The distinct existing-RUN refusal, on a directory this probe creates and the
# EXIT trap removes.
EXISTING_RUN=docs/spikes/data/bench-19990101T000001Z
if [ -e "$EXISTING_RUN" ]; then
	fail_control "bench refuses an existing RUN" "$EXISTING_RUN already exists; remove it"
elif mkdir -- "$EXISTING_RUN"; then
	bench_refuses "bench refuses an existing RUN" "$RUN_EXISTS" MODE=aa CPUSET=0 RUN="$EXISTING_RUN" INPUT_RUN="$PREPARED_LOOKING"
	rmdir -- "$EXISTING_RUN"
	EXISTING_RUN=
else
	fail_control "bench refuses an existing RUN" "cannot create $EXISTING_RUN"
fi

# Positive probes: a value that satisfies a grammar reaches the next check, so no
# refusal above can come from an over-broad or unreachable pattern. The fresh RUN
# is a fixed far-past timestamp, so no probe depends on today's date or a leftover.
bench_refuses "mode aa reaches the RUN validation" "$RUN_TEXT" MODE=aa CPUSET=0 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "mode compare reaches the RUN validation" "$RUN_TEXT" MODE=compare CPUSET=0 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "mode query-slow reaches the RUN validation" "$RUN_TEXT" MODE=query-slow CPUSET=0 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "mode write-block reaches the RUN validation" "$RUN_TEXT" MODE=write-block CPUSET=0 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "a range CPUSET reaches the RUN validation" "$RUN_TEXT" MODE=aa CPUSET=0-3,8 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "a single-core CPUSET reaches the RUN validation" "$RUN_TEXT" MODE=aa CPUSET=0 RUN="$BARE_RUN" INPUT_RUN="$PREPARED_LOOKING"
bench_refuses "a prefixed fresh RUN reaches the INPUT_RUN validation" "$INPUT_REQUIRED" MODE=aa CPUSET=0 RUN="$FRESH_RUN"
bench_refuses "mode, range cpuset and prefixed RUN reach the file validation" "$INPUT_MISSING" MODE=aa CPUSET=0-3 RUN="$FRESH_RUN" INPUT_RUN="$PREPARED_LOOKING"

# ---- frozen installs and lockfiles ---------------------------------------

[ -s web/bun.lock ] && pass "web/bun.lock is present" || fail_control "frozen Bun install" "web/bun.lock is missing"
_lock_count=$(grep -c 'bun install' deploy/dev/Dockerfile || :)
if [ "$_lock_count" = 2 ] &&
	grep -q 'bun install --frozen-lockfile' deploy/dev/Dockerfile &&
	grep -q 'bun install --lockfile-only' deploy/dev/Dockerfile; then
	pass "the work image installs the frozen Bun lock; only the bootstrap lock stage regenerates"
else
	fail_control "frozen Bun install" "the Dockerfile does not install from the frozen lock"
fi
if grep -Eq '(npm|pnpm|yarn) (install|ci)' deploy/dev/Dockerfile; then
	fail_control "frozen Bun install" "an alternate package manager install"
else
	pass "the image installs with Bun only"
fi
_other_locks=$(find . \( -path ./.git -o -path ./.pi -o -path ./.scratch -o -name node_modules \) -prune -o \( -name package-lock.json -o -name npm-shrinkwrap.json -o -name pnpm-lock.yaml -o -name yarn.lock \) -print)
if [ -n "$_other_locks" ]; then
	fail_control "no alternate lockfile" "$_other_locks"
else
	pass "no Node/npm/pnpm/yarn lockfile exists"
fi
if grep -q 'CGO_ENABLED=0 go build -trimpath -o /tmp/boxset ./cmd/boxset' deploy/dev/Dockerfile &&
	grep -q '^FROM scratch AS binary$' deploy/dev/Dockerfile; then
	pass "the production binary stage builds CGO_ENABLED=0 -trimpath and exports only /boxset"
else
	fail_control "static production build" "the binary stage is not the pinned static build"
fi

# ---- bench prerequisites: NOT-RUN before Docker --------------------------

NOTRUN=
if [ -z "${PREPARED_INPUT_RUN:-}" ]; then
	NOTRUN=PREPARED_INPUT_RUN
elif [ -z "${CPUSET:-}" ]; then
	NOTRUN=CPUSET
elif [ -z "${RUN:-}" ]; then
	NOTRUN=RUN
elif [ -z "${BOXSET_BENCH_CONFIG:-}" ]; then
	NOTRUN=BOXSET_BENCH_CONFIG
elif [ ! -s "$PREPARED_INPUT_RUN/inputs.json" ]; then
	NOTRUN=prepared_manifest
elif [ ! -x "$PREPARED_INPUT_RUN/samples/head.bin" ]; then
	NOTRUN=prepared_binary
elif [ -e "$RUN" ]; then
	NOTRUN=run_exists
fi
# ---- fault injection: both failure gates pinned without Docker -----------
# CLOSURE_COMMANDS_TEST_FAULT=control fails a host control (the FAIL gate);
# =target records a target failure after the FAIL gate (the PARTIAL gate).
# Normal runs leave it unset and re-pin both through child invocations.
FAULT=${CLOSURE_COMMANDS_TEST_FAULT:-}
case $FAULT in
"") ;;
control)
	fail_control "fault injection" "CLOSURE_COMMANDS_TEST_FAULT=control"
	;;
target) ;; # after the FAIL gate, so it exercises the PARTIAL gate
*)
	fail "fault_unknown $FAULT"
	;;
esac

# A failed host control is a failure, never a NOT-RUN: NOT-RUN is only the
# missing bench prerequisite below.
if [ "$FAILED" -ne 0 ]; then
	fail_verdict
fi
if [ "$FAULT" = target ]; then
	fail_control "fault injection" "CLOSURE_COMMANDS_TEST_FAULT=target"
	partial_verdict
fi

# fault_self_check VALUE EXPECTED: one child invocation must end exit 1 with
# EXPECTED as its verdict marker. Children inherit the hook, so they skip this.
fault_self_check() {
	_status=0
	CLOSURE_COMMANDS_TEST_FAULT=$1 sh "$0" >"$TMP/fault-$1.out" 2>&1 || _status=$?
	case $_status in
	1) ;;
	*)
		fail_control "fault injection $1" "exit $_status, want 1"
		return 0
		;;
	esac
	if ! grep -q "^$2 " "$TMP/fault-$1.out"; then
		fail_control "fault injection $1" "no '$2' verdict marker"
		return 0
	fi
	pass "fault injection $1 ends in $2 with exit 1"
}
if [ -z "$FAULT" ]; then
	fault_self_check control CLOSURE-COMMANDS-FAIL
	fault_self_check target CLOSURE-COMMANDS-PARTIAL
fi

if [ -n "$NOTRUN" ]; then
	printf 'CLOSURE-COMMANDS-NOT-RUN bench=%s\n' "$NOTRUN"
	exit 2
fi

# ---- the actual targets in the pinned private environment ----------------

_status=0
make test >"$TMP/test.log" 2>&1 || _status=$?
emit_identities make-test "$TMP/test.log"
if [ "$_status" != 0 ]; then
	fail_control "make test" "exit $_status: $(awk 'END { print }' "$TMP/test.log")"
else
	PACKAGES=$(grep -c '^ok[[:space:]]' "$TMP/test.log" || :)
	_invocations=$(grep -cE '^dev-run: image=sha256:[0-9a-f]+ inputs=[0-9a-f]+ timeout=[0-9]+s container=boxset-dev-run-[[:alnum:]]+ log=none$' "$TMP/test.log" || :)
	_bun=$(awk '{ gsub(/\033\[[0-9;]*m/, "") } /^ *Tests[[:space:]]+[0-9]+ passed/ { print; exit }' "$TMP/test.log" || :)
	if [ "${PACKAGES:-0}" -lt 1 ]; then
		fail_control "make test" "no package reported ok"
	elif grep -q '^FAIL' "$TMP/test.log"; then
		fail_control "make test" "a package or test failed"
	elif [ -z "$_bun" ]; then
		fail_control "make test" "no Bun test summary"
	elif [ "${_invocations:-0}" != 3 ]; then
		fail_control "make test" "the pinned private runner ran ${_invocations:-0} invocations, want 3"
	else
		pass "make test ran $PACKAGES packages in 3 pinned invocations and $(printf '%s' "$_bun" | awk '{ print $2 }') Bun tests: ordinary, native race over ./internal/... ./cmd/... ./deploy/dev/redact/..., Bun"
	fi
fi

_status=0
make lint >"$TMP/lint.log" 2>&1 || _status=$?
emit_identities make-lint "$TMP/lint.log"
if [ "$_status" != 0 ]; then
	fail_control "make lint" "exit $_status: $(awk 'END { print }' "$TMP/lint.log")"
elif ! grep -Eq '^dev-run: image=sha256:[0-9a-f]+ inputs=' "$TMP/lint.log"; then
	fail_control "make lint" "the pinned private runner did not run it"
else
	pass "make lint ran with explicit CGO_ENABLED=0"
fi

_status=0
make build >"$TMP/build.log" 2>&1 || _status=$?
if [ "$_status" != 0 ]; then
	fail_control "make build" "exit $_status"
elif [ ! -s bin/boxset ]; then
	fail_control "make build" "no exported bin/boxset"
elif [ "$(od -An -tx1 -N4 bin/boxset | tr -d ' \n')" != 7f454c46 ]; then
	fail_control "make build" "bin/boxset is not an ELF binary"
elif ! grep -aq 'CGO_ENABLED=0' bin/boxset; then
	fail_control "make build" "bin/boxset does not record CGO_ENABLED=0"
elif grep -aq 'CGO_ENABLED=1' bin/boxset; then
	fail_control "make build" "bin/boxset records CGO_ENABLED=1"
else
	pass "make build exported a static CGO_ENABLED=0 production binary"
fi

if scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -list '.*' ./internal/ingest ./internal/parse >"$TMP/list-ordinary" 2>&1 &&
	scripts/dev-run.sh -- env CGO_ENABLED=1 go test -race -count=1 -list '.*' ./internal/ingest ./internal/parse >"$TMP/list-race" 2>&1; then
	_ordinary=$(grep -c '^Test' "$TMP/list-ordinary" || :)
	_race=$(grep -c '^Test' "$TMP/list-race" || :)
	if ! grep -qx 'TestInputLimits' "$TMP/list-ordinary" ||
		! grep -qx 'TestInputLimitsLarge' "$TMP/list-ordinary" ||
		! grep -qx 'TestBodyGzipBomb' "$TMP/list-ordinary" ||
		! grep -qx 'TestRejectHeapBounded' "$TMP/list-ordinary" ||
		! grep -qx 'TestSharedParserIsConcurrencySafe' "$TMP/list-ordinary"; then
		fail_control "ordinary selection" "the ordinary run does not build every retained test"
	elif ! grep -qx 'TestInputLimits' "$TMP/list-race"; then
		fail_control "small ingest selection" "the race run does not build TestInputLimits"
	elif grep -Eqx 'TestInputLimitsLarge|TestBodyGzipBomb|TestRejectHeapBounded|TestSharedParserIsConcurrencySafe' "$TMP/list-race"; then
		fail_control "race exclusion" "a whole-limit or wall-clock test is built for the race run"
	elif [ "${_race:-0}" -ge "${_ordinary:-0}" ]; then
		fail_control "race exclusion" "race selected $_race of $_ordinary tests"
	else
		pass "selection is $_race of $_ordinary tests over ingest and parse: whole-limit and wall-clock bodies stay ordinary-only"
	fi
else
	fail_control "selection" "a selection list did not build"
fi

cp internal/outbound/testdata/fixtures/outbound-contract/exchanges.json "$TMP/exchanges.before"
_status=0
make fixtures-record SET=outbound-contract >"$TMP/record.log" 2>&1 || _status=$?
emit_identities make-fixtures-record "$TMP/record.log"
if [ "$_status" != 0 ]; then
	fail_control "make fixtures-record" "exit $_status"
elif ! grep -Eq '^FIXTURE-RECORD set=outbound-contract exchanges=[1-9][0-9]* provenance=synthetic redistribution=repository-tests-only$' "$TMP/record.log"; then
	fail_control "make fixtures-record" "no complete recorder result"
elif ! cmp -s "$TMP/exchanges.before" internal/outbound/testdata/fixtures/outbound-contract/exchanges.json; then
	fail_control "make fixtures-record" "the committed exchange file changed"
else
	pass "make fixtures-record reproduced the committed synthetic exchange file byte-for-byte"
fi

_status=0
scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 ./internal/fixture/... ./internal/outbound/... >"$TMP/replay.log" 2>&1 || _status=$?
emit_identities offline-replay "$TMP/replay.log"
_replayed=$(grep -c '^ok[[:space:]]' "$TMP/replay.log" || :)
if [ "$_status" != 0 ]; then
	fail_control "offline fixture replay" "exit $_status"
elif [ "${_replayed:-0}" -lt 1 ]; then
	fail_control "offline fixture replay" "no package reported ok"
elif grep -q '^FAIL' "$TMP/replay.log"; then
	fail_control "offline fixture replay" "a package or test failed"
else
	pass "the committed fixture set replays offline in $_replayed packages"
fi

# A failed target makes the measurement branch meaningless; report the partial
# run distinctly instead of paying for a full-scale series.
if [ "$FAILED" -ne 0 ]; then
	partial_verdict
fi

# ---- the bench consumer: exact initially-unexported INPUT_RUN sequence ---

bench_consumer() (
	set +a
	unset INPUT_RUN
	INPUT_RUN=$PREPARED_INPUT_RUN
	test -n "$INPUT_RUN" || exit 3
	test -s "$INPUT_RUN/inputs.json" || exit 3
	sh -c 'test "${INPUT_RUN+x}" != x' || exit 3
	make bench CPUSET="$CPUSET" RUN="$RUN" MODE=aa INPUT_RUN="$INPUT_RUN"
)

_before_inputs=$(sha256sum "$PREPARED_INPUT_RUN/inputs.json" | cut -d' ' -f1)
_before_head=$(sha256sum "$PREPARED_INPUT_RUN/samples/head.bin" | cut -d' ' -f1)
_status=0
bench_consumer >"$TMP/bench.log" 2>&1 || _status=$?
emit_identities make-bench "$TMP/bench.log"
_run_name=${RUN##*/}
_after_inputs=$(sha256sum "$PREPARED_INPUT_RUN/inputs.json" | cut -d' ' -f1)
_after_head=$(sha256sum "$PREPARED_INPUT_RUN/samples/head.bin" | cut -d' ' -f1)
if [ "$_status" = 3 ]; then
	fail_control "make bench INPUT_RUN handoff" "INPUT_RUN was exported before make"
elif [ "$_status" != 0 ]; then
	fail_control "make bench" "exit $_status"
elif [ "$(grep -c '^CLOSURE-RUN-COMPLETE ' "$TMP/bench.log" || :)" != 1 ]; then
	fail_control "make bench" "not exactly one completed series"
elif ! grep -Eq '^CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 ' "$TMP/bench.log"; then
	fail_control "make bench" "the complete fixed twenty-execution aa series did not run"
elif ! [ -s "$RUN/samples/samples.jsonl" ]; then
	fail_control "make bench" "no samples.jsonl"
elif [ "$_before_inputs" != "$_after_inputs" ] || [ "$_before_head" != "$_after_head" ]; then
	fail_control "make bench bundle identity" "the prepared bundle changed"
elif ! head -n 1 "$RUN/samples/samples.jsonl" |
	jq -e --arg run "$_run_name" --arg inputs "$_before_inputs" \
		'.type == "header" and .mode == "aa" and .run == $run and .source_inputs == $inputs' >/dev/null; then
	fail_control "make bench bundle identity" "the header does not bind the prepared manifest byte-for-byte"
else
	pass "make bench ran the prepared bundle unchanged: $RUN bound to sha256=$_before_inputs"
fi

if [ "$FAILED" -ne 0 ]; then
	fail_verdict
fi
printf 'CLOSURE-COMMANDS-PASS targets=5 controls=%s packages=%s\n' "$CONTROLS" "$PACKAGES"
