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
# the only one, and that no Node/npm/pnpm/yarn lockfile exists.
#
# --acquire is the sole healthy-action owner: it runs the eight command steps
# (test, lint, build, the two selection lists, fixtures-record, the offline
# replay, and make bench last, exactly once, through the evidence annex's
# initially-unexported INPUT_RUN sequence), persists each step's original
# bounded output and producer/sink status as it runs, correlates the forward
# runner marker DEV-RUN-BENCH-PUBLISHED and the runner's retained terminal with
# the helper summary CLOSURE-RUN-COMPLETE and the wire header, and only then
# publishes RUN/command-proof.json through the 005 codec in the frozen image
# over real distinct /command-proof and /command-run binds. It needs the
# already authorized healthy acquisition: PREPARED_INPUT_RUN is a successful
# prepare output, RUN a fresh docs/spikes/data/bench-<UTC>, CPUSET the owner's
# reserved cpuset, BOXSET_BENCH_CONFIG the read-only host configuration,
# BOXSET_CLOSURE_COMMAND_ORIGIN the root-observed 32-hex origin and
# BOXSET_CLOSURE_INPUTS_SHA256 the retained READY digest. Without them the
# bench branch is NOT-RUN, never success, and nothing is run.
#
# The execution-only declaration BOXSET_BENCH_EXECUTION_ONLY belongs to the
# bench step alone: the owner holds it at entry, runs every other step with it
# unset (the runner refuses a set value without --bench), and hands the exact
# declared value to make bench -- never synthesized when absent, never coerced.
#
# The default invocation is read-only proof verification. It consumes the
# retained expectations RUN, PREPARED_INPUT_RUN, BOXSET_CLOSURE_COMMAND_ORIGIN
# and BOXSET_CLOSURE_INPUTS_SHA256 -- never values read from the receipt --
# independently rehashes the retained evidence, checks the exact argv, counts,
# statuses, source-input/manifest/header relations and the forward marker
# correlation, and passes the same emitted bytes to the 005 verifier over
# read-only binds. It never executes make, prepare, run or acquisition, and
# never creates, writes, removes or syncs either proof root. Missing
# expectations are NOT-RUN; missing, stale, mixed or malformed proof refuses.
#
# --self-check drives the actual --acquire branch under disposable command and
# I/O seams (synthetic fixtures, never measurement credit), retains the emitted
# evidence at the default host locations, verifies it with the default path,
# and contrasts identical recovered candidates with opposed/lost/foreign
# original observations and fabricated marker/status bytes. Every verify and
# refusal counts zero make/prepare/helper-run calls.
#
# Verdicts, printed once as the last token line:
#   CLOSURE-COMMANDS-PASS     exit 0  every host control and every target ran green,
#                                     or the retained proof verified read-only
#   CLOSURE-COMMANDS-FAIL     exit 1  a host control or a target failed
#   CLOSURE-COMMANDS-PARTIAL  exit 1  a target failed, so the bench measurement was
#                                     skipped rather than paying for a full series
#   CLOSURE-COMMANDS-NOT-RUN  exit 2  the bench prerequisite or the retained
#                                     expectations are absent; nothing was measured
#   CLOSURE-COMMANDS-REFUSED  exit 1  the retained proof is missing, stale, mixed,
#                                     malformed or its original observations refuse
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
for _t in make sh sha256sum cmp od grep awk jq stat head sync; do
	command -v "$_t" >/dev/null 2>&1 || fail "tool_missing $_t"
done

MODE=default
case $# in
0) ;;
1)
	case $1 in
	--acquire) MODE=acquire ;;
	--self-check) MODE=self-check ;;
	*) fail "usage: $0 [--acquire|--self-check]" ;;
	esac
	;;
*) fail "usage: $0 [--acquire|--self-check]" ;;
esac
# The execution-only opt-in belongs to the bench step alone: the six
# dev-run.sh-backed non-bench steps refuse a set value, so the owner holds the
# declaration here and hands the exact declared value to make bench -- never
# synthesized when absent, never coerced. The default mode stays byte-identical.
EXECUTION_ONLY_DECLARED=${BOXSET_BENCH_EXECUTION_ONLY:-}
unset BOXSET_BENCH_EXECUTION_ONLY
# The self-check exercises --acquire in a disposable tree through a physical
# seam; production runs leave the hooks unset. INPUT_BASE names the repository
# whose command inputs are inventoried when the execution tree is disposable.
SEAM=${CLOSURE_COMMANDS_TEST_SEAM:-}
EVIDENCE_BASE=${CLOSURE_COMMANDS_TEST_EVIDENCE_BASE:-docs/spikes/diagnostics}
DATA_BASE=${CLOSURE_COMMANDS_TEST_DATA_BASE:-docs/spikes/data}
INPUT_BASE=${CLOSURE_COMMANDS_TEST_INPUT_BASE:-$REPO}
# Docker bind sources must be absolute; the relative defaults resolve against
# the repository root, never the caller's working directory.
case $EVIDENCE_BASE in /*) ;; *) EVIDENCE_BASE=$REPO/$EVIDENCE_BASE ;; esac
case $DATA_BASE in /*) ;; *) DATA_BASE=$REPO/$DATA_BASE ;; esac

TMP=$(mktemp -d "${TMPDIR:-/tmp}/closure-commands-test.XXXXXX") || fail temp_dir_failed
{ [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; } || fail temp_dir_failed
EXISTING_RUN=
trap 'if [ -n "$EXISTING_RUN" ]; then rmdir -- "$EXISTING_RUN" 2>/dev/null || :; fi; if [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; then rm -rf "$TMP"; fi' EXIT
trap 'exit 1' HUP INT TERM

CONTROLS=0
FAILED=0
PACKAGES=0
CANARY=$TMP/injected
CONTROL_LOG=$TMP/host-controls.log
: >"$CONTROL_LOG"

pass() {
	CONTROLS=$((CONTROLS + 1))
	printf 'ok: %s\n' "$1" >>"$CONTROL_LOG"
	printf 'ok: %s\n' "$1"
}

fail_control() {
	CONTROLS=$((CONTROLS + 1))
	FAILED=$((FAILED + 1))
	printf 'FAIL: %s: %s\n' "$1" "$2" >>"$CONTROL_LOG"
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

refuse() {
	printf 'CLOSURE-COMMANDS-REFUSED %s\n' "$1" >&2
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

json_argv() {
	jq -cn --args '$ARGS.positional' -- "$@"
}

# target_run runs one accepted command. The self-check points it at a
# disposable physical seam so the acquire branch is exercised without Docker.
target_run() {
	if [ -n "$SEAM" ]; then
		"$SEAM/physical" "$@"
	else
		"$@"
	fi
}

sha() { sha256sum "$1" | cut -d' ' -f1; }

lower_hex() {
	case $1 in
	"") return 1 ;;
	esac
	[ "${#1}" = "$2" ] || return 1
	case $1 in
	*[!0-9a-f]*) return 1 ;;
	esac
	return 0
}

valid_run_leaf() {
	case $1 in
	bench-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) return 0 ;;
	*) return 1 ;;
	esac
}

# ---- recipes are their documented concrete commands ----------------------

cat >"$TMP/want-test" <<'EOF'
scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -p 1 -timeout 2670s ./...'
scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
scripts/dev-run.sh -- bun --cwd=web run test
EOF
cat >"$TMP/want-lint" <<'EOF'
scripts/dev-run.sh --timeout 1800 -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'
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
mkdir -p -- docs/spikes/data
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

# ---- command evidence custody --------------------------------------------

# write_status ID PHASE PRODUCER SINK persists one step's status relation:
# in_flight with -1 unknown exits before its command, the original completed
# exits immediately after it. A persistence failure keeps the last synced
# relation and is itself a failure, never a silently successful step.
write_status() {
	printf '{"schema":1,"id":"%s","phase":"%s","producer_exit":%s,"sink_exit":%s}\n' \
		"$1" "$2" "$3" "$4" >"$EVID/$1.status.json" || return 1
	chmod 0600 "$EVID/$1.status.json" || return 1
	sync -- "$EVID/$1.status.json" || return 1
}

# step_run ID COMMAND... runs one command with its original bounded output and
# separate producer/capped-sink statuses. The log is capped at 1 MiB plus one
# sentinel byte; an overflow is a failure, never a truncated success.
step_run() {
	_sr_id=$1
	shift
	write_status "$_sr_id" in_flight -1 -1 ||
		{ fail_control "closure evidence" "cannot persist the pending $_sr_id status"; fail_verdict; }
	_sr_rc=$TMP/$_sr_id.producer
	( set +e; "$@" 2>&1; printf '%s' "$?" >"$_sr_rc" ) | head -c 1048577 >"$EVID/$_sr_id.log"
	_sr_sink=$?
	chmod 0600 "$EVID/$_sr_id.log" ||
		{ fail_control "closure evidence" "cannot hold the $_sr_id log at 0600"; fail_verdict; }
	_sr_prod=$(cat "$_sr_rc" 2>/dev/null || printf 'unknown')
	case $_sr_prod in
	'' | *[!0-9]*)
		# The synced in_flight -1 -1 relation stays pending: an unknown producer
		# exit is never persisted as a fabricated complete terminal.
		fail_control "$_sr_id" "the producer exit is unknown"
		return 0
		;;
	esac
	write_status "$_sr_id" complete "$_sr_prod" "$_sr_sink" ||
		{ fail_control "closure evidence" "cannot persist the completed $_sr_id status"; fail_verdict; }
	if [ "$(wc -c <"$EVID/$_sr_id.log" | tr -d ' ')" -gt 1048576 ]; then
		fail_control "$_sr_id" "output exceeds the 1 MiB cap"
		return 0
	fi
	if [ "$_sr_prod" != 0 ] || [ "$_sr_sink" != 0 ]; then
		fail_control "$_sr_id" "producer_exit=$_sr_prod sink_exit=$_sr_sink"
	fi
}

# step_deadlines ID DEADLINE...: the emitted runner identities must request exactly
# these child deadlines in order; the recipe cmp and receipt argv pins never see them.
step_deadlines() {
	_sd_id=$1
	shift
	_sd_got=$(awk '/^dev-run: image=sha256:[0-9a-f]+ inputs=[0-9a-f]+ timeout=[0-9]+s container=boxset-dev-run-[[:alnum:]]+ log=none$/ { sub(/^timeout=/, "", $4); sub(/s$/, "", $4); print $4 }' "$EVID/$_sd_id.log" | tr '\n' ' ')
	_sd_want=$(printf '%s ' "$@")
	if [ "$_sd_got" != "$_sd_want" ]; then
		fail_control "$_sd_id deadlines" "the identity lines requested '${_sd_got% }', want '${_sd_want% }'"
	fi
}

# command_inputs_inventory BASE writes the canonical ordered path/mode/size/hash
# inventory of the command surface: the frozen measured sources/locks, the
# non-integration fixture/build/lint inputs and the exact command scripts. The
# later records-only leaves are excluded from currentness by construction.
command_inputs_inventory() {
	_ci_base=$1
	: >"$TMP/command-inputs.entries"
	for _path in .dockerignore .golangci.yml Makefile deploy/dev/Dockerfile go.mod go.sum \
		internal/outbound/testdata/fixtures/outbound-contract/exchanges.json \
		scripts/bench-compare.sh scripts/closure-commands-test.sh scripts/dev-run.sh \
		web/bun.lock web/package.json; do
		[ -f "$_ci_base/$_path" ] || return 1
		jq -cn --arg path "$_path" --arg mode "$(stat -c '%a' -- "$_ci_base/$_path")" \
			--argjson size "$(wc -c <"$_ci_base/$_path" | tr -d ' ')" \
			--arg sha256 "$(sha "$_ci_base/$_path")" \
			'{path:$path,mode:$mode,size:$size,sha256:$sha256}' >>"$TMP/command-inputs.entries" || return 1
	done
	jq -s '{schema:1,kind:"closure-command-inputs",inputs:.}' "$TMP/command-inputs.entries"
}

# forward_reason LOG RUN_LEAF DIAG INPUTS_JSON HEADER_JSON READY echoes the
# first broken forward-custody relation, or nothing when the whole chain holds:
# exactly one post-finalization DEV-RUN-BENCH-PUBLISHED runner marker for this
# run, exactly one fixed-count CLOSURE-RUN-COMPLETE helper summary after it,
# the runner's retained identity/terminal complete at generation 1 with the
# same attempt as the wire header, and the prepared manifest's capture
# identity. Generation 1 is the independent sole-finalization expectation:
# init writes generation 0 in_flight and the one healthy complete finalize
# adds exactly one (retention.go's generation+1 rule; annex finalize once).
# This is the shell command policy's correlation; the 005 codec checks only the
# helper summary, so a missing runner marker refuses here even when the codec
# would verify the same bytes.
forward_reason() {
	_fr_log=$1 _fr_leaf=$2 _fr_diag=$3 _fr_inputs=$4 _fr_header=$5 _fr_ready=$6
	if [ "$(grep -c "^DEV-RUN-BENCH-PUBLISHED run=$_fr_leaf files=4$" "$_fr_log" || :)" != 1 ]; then
		printf 'runner_marker'; return 0
	fi
	if [ "$(grep -c '^CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 ' "$_fr_log" || :)" != 1 ]; then
		printf 'helper_summary'; return 0
	fi
	_fr_order=$(awk -v leaf="$_fr_leaf" '
		$0 == "DEV-RUN-BENCH-PUBLISHED run=" leaf " files=4" { m = NR }
		/^CLOSURE-RUN-COMPLETE mode=aa executions=20 / { s = NR }
		END { if (m && s && m < s) print "ok"; else print "bad" }' "$_fr_log")
	if [ "$_fr_order" != ok ]; then
		printf 'marker_order'; return 0
	fi
	if [ ! -f "$_fr_diag/identity.json" ] || [ ! -f "$_fr_diag/terminal.json" ]; then
		printf 'runner_terminal'; return 0
	fi
	_fr_attempt=$(jq -r '.attempt // empty' "$_fr_diag/identity.json" 2>/dev/null) || _fr_attempt=
	if ! lower_hex "$_fr_attempt" 32; then
		printf 'runner_identity'; return 0
	fi
	if ! jq -e --arg run "$_fr_leaf" --arg image "$(jq -r '.capture_image // empty' "$_fr_inputs" 2>/dev/null)" \
		--arg inputs "$(jq -r '.capture_inputs_sha256 // empty' "$_fr_inputs" 2>/dev/null)" '
		.schema == 1 and .run == $run and .image == $image and .inputs == $inputs
	' "$_fr_diag/identity.json" >/dev/null 2>&1; then
		printf 'runner_identity'; return 0
	fi
	if ! jq -e --arg attempt "$_fr_attempt" '
		.schema == 1 and .attempt == $attempt and .generation == 1 and .state == "complete" and
		.primary == "none" and .child_exit == 0 and .published == true and
		.work_state == "private_retained" and .artifact_state == "durable"
	' "$_fr_diag/terminal.json" >/dev/null 2>&1; then
		printf 'runner_terminal'; return 0
	fi
	if ! jq -e --arg run "$_fr_leaf" --arg attempt "$_fr_attempt" --arg ready "$_fr_ready" \
		--arg image "$(jq -r '.capture_image // empty' "$_fr_inputs" 2>/dev/null)" \
		--arg inputs "$(jq -r '.capture_inputs_sha256 // empty' "$_fr_inputs" 2>/dev/null)" '
		.type == "header" and .mode == "aa" and .run == $run and .attempt == $attempt and
		.source_inputs == $ready and .image == $image and .inputs == $inputs
	' "$_fr_header" >/dev/null 2>&1; then
		printf 'header_context'; return 0
	fi
}

# proof_transport OP EVID RUNDIR IMAGE REQFILE RW OUTPREFIX runs the actual 005
# codec in the frozen image over the two exact evidence binds, with the
# selected daemon, a fresh empty private client configuration, network none,
# all capabilities dropped, no-new-privileges, no daemon log, user 1000:1000
# and workdir /src. The proof binary is built offline inside the image; no
# source, checkout, owner-config or socket bind reaches it. The created
# container's image/user/log/mount/RW facts are inspected before start; the
# attach, terminal, inspect and removal statuses stay separate, and the host
# rechecks are the caller's. RW is ro for verify and rw for publish.
proof_transport() {
	_pt_op=$1 _pt_evid=$2 _pt_run=$3 _pt_img=$4 _pt_req=$5 _pt_rw=$6 _pt_out=$7
	command -v docker >/dev/null 2>&1 || return 1
	case $_pt_op in publish | verify) ;; *) return 1 ;; esac
	case $_pt_rw in ro | rw) ;; *) return 1 ;; esac
	[ -f "$_pt_req" ] || return 1
	[ "$(wc -c <"$_pt_req" | tr -d ' ')" -le 8192 ] || return 1
	_pt_did=$(timeout 30 docker info --format '{{.ID}}' 2>/dev/null) || return 1
	_pt_dh=$(timeout 30 docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null) || return 1
	_pt_cfg=$TMP/pt-cfg.$_pt_op
	mkdir -m 0700 "$_pt_cfg" || return 1
	(
		set +e
		export DOCKER_CONFIG="$_pt_cfg" DOCKER_HOST="$_pt_dh"
		unset DOCKER_CONTEXT
		[ "$(timeout 30 docker info --format '{{.ID}}' 2>/dev/null)" = "$_pt_did" ] || exit 1
		_pt_id=$(timeout 30 docker image inspect --format '{{.Id}}' "$_pt_img" 2>/dev/null) || exit 1
		[ "$_pt_id" = "$_pt_img" ] || exit 1
		_pt_cid=$(timeout 30 docker create -i --network none --cap-drop ALL \
			--security-opt no-new-privileges --log-driver none --user 1000:1000 --workdir /src \
			-v "$_pt_evid:/command-proof:ro" -v "$_pt_run:/command-run:$_pt_rw" "$_pt_img" \
			sh -euc 'env GOPATH=/go GOMODCACHE=/go/pkg/mod GOCACHE=/var/cache/go-build GOTOOLCHAIN=local GOENV=off GOFLAGS=-mod=readonly GOPROXY=off CGO_ENABLED=0 go build -trimpath -o /tmp/closure-proof ./bench/effects && exec /tmp/closure-proof -closure-command-proof '"$_pt_op" 2>/dev/null) || exit 1
		case $_pt_cid in
		????????????*) ;;
		*) exit 1 ;;
		esac
		_pt_meta=$(timeout 30 docker inspect --format '{{.Config.Image}}|{{.Config.User}}|{{.HostConfig.LogConfig.Type}}|{{.HostConfig.NetworkMode}}|{{.HostConfig.CapDrop}}|{{.HostConfig.SecurityOpt}}|{{.HostConfig.Privileged}}' "$_pt_cid" 2>/dev/null) ||
			{ timeout 30 docker rm -f "$_pt_cid" >/dev/null 2>&1; exit 1; }
		if [ "$_pt_meta" != "$_pt_img|1000:1000|none|none|[ALL]|[no-new-privileges]|false" ]; then
			timeout 30 docker rm -f "$_pt_cid" >/dev/null 2>&1
			exit 1
		fi
		_pt_mounts=$(timeout 30 docker inspect --format '{{range .Mounts}}{{.Type}} {{.Source}} {{.Destination}} {{.RW}}{{println}}{{end}}' "$_pt_cid" 2>/dev/null) ||
			{ timeout 30 docker rm -f "$_pt_cid" >/dev/null 2>&1; exit 1; }
		_pt_runrw=false
		[ "$_pt_rw" = rw ] && _pt_runrw=true
		if [ "$_pt_mounts" != "bind $_pt_evid /command-proof false
bind $_pt_run /command-run $_pt_runrw" ]; then
			timeout 30 docker rm -f "$_pt_cid" >/dev/null 2>&1
			exit 1
		fi
		timeout 600 docker start -a -i "$_pt_cid" <"$_pt_req" >"$_pt_out.out" 2>"$_pt_out.err"
		printf '%s\n' "$?" >"$_pt_out.attach"
		timeout 30 docker inspect --format '{{.State.ExitCode}}' "$_pt_cid" >"$_pt_out.terminal" 2>/dev/null
		printf '%s\n' "$?" >"$_pt_out.inspect"
		timeout 30 docker rm "$_pt_cid" >/dev/null 2>&1
		printf '%s\n' "$?" >"$_pt_out.removal"
	) || return 1
	for _pt_f in attach terminal inspect removal; do
		_pt_v=$(cat "$_pt_out.$_pt_f" 2>/dev/null) || return 1
		[ "$_pt_v" = 0 ] || return 1
	done
	[ "$(wc -c <"$_pt_out.out" | tr -d ' ')" -le 65536 ] || return 1
	[ "$(wc -c <"$_pt_out.err" | tr -d ' ')" -le 65536 ] || return 1
	[ ! -s "$_pt_out.err" ] || return 1
	_pt_marker=$(grep -E '^CLOSURE-COMMAND-PROOF-(PUBLISHED|VERIFIED) sha256=[0-9a-f]+$' "$_pt_out.out" | head -n 1) || return 1
	_pt_digest=${_pt_marker##*sha256=}
	lower_hex "$_pt_digest" 64 || return 1
	case $_pt_op in
	publish) case $_pt_marker in CLOSURE-COMMAND-PROOF-PUBLISHED\ *) ;; *) return 1 ;; esac ;;
	verify) case $_pt_marker in CLOSURE-COMMAND-PROOF-VERIFIED\ *) ;; *) return 1 ;; esac ;;
	esac
	printf '%s\n' "$_pt_digest" >"$_pt_out.digest"
	return 0
}

# ---- default: verify the retained receipt, never execute a target --------

# default_verify consumes the independently retained expectations, recomputes
# every identity from the actual retained bytes, checks the exact argv, counts,
# statuses and the forward marker/terminal correlation, and passes the same
# emitted bytes to the 005 verifier over read-only binds. It writes nothing.
default_verify() {
	_dv_missing=
	[ -n "${PREPARED_INPUT_RUN:-}" ] || _dv_missing=PREPARED_INPUT_RUN
	[ -n "${RUN:-}" ] || _dv_missing=${_dv_missing:-RUN}
	[ -n "${BOXSET_CLOSURE_COMMAND_ORIGIN:-}" ] || _dv_missing=${_dv_missing:-origin}
	[ -n "${BOXSET_CLOSURE_INPUTS_SHA256:-}" ] || _dv_missing=${_dv_missing:-ready_digest}
	if [ -n "$_dv_missing" ]; then
		printf 'CLOSURE-COMMANDS-NOT-RUN bench=%s\n' "$_dv_missing"
		exit 2
	fi
	_run_leaf=${RUN##*/}
	_input_leaf=${PREPARED_INPUT_RUN##*/}
	valid_run_leaf "$_run_leaf" || refuse run_shape
	valid_run_leaf "$_input_leaf" || refuse input_run_shape
	[ "$_run_leaf" != "$_input_leaf" ] || refuse same_runs
	lower_hex "$BOXSET_CLOSURE_COMMAND_ORIGIN" 32 || refuse origin_shape
	lower_hex "$BOXSET_CLOSURE_INPUTS_SHA256" 64 || refuse ready_shape
	pass "default expectations are the retained run, input run, origin and READY digest"

	EVID=$EVIDENCE_BASE/commands-$_run_leaf
	_run_root=$DATA_BASE/$_run_leaf
	_diag=$EVIDENCE_BASE/$_run_leaf
	[ -d "$EVID" ] && [ ! -L "$EVID" ] || refuse missing_evidence
	[ -d "$_run_root" ] && [ ! -L "$_run_root" ] || refuse missing_run
	[ ! -e "$_run_root/.command-proof.part" ] || refuse part_present
	[ -f "$_run_root/command-proof.json" ] && [ ! -L "$_run_root/command-proof.json" ] || refuse no_receipt
	[ -f "$EVID/receipt.json" ] && [ ! -L "$EVID/receipt.json" ] || refuse incomplete_receipt
	cmp -s "$_run_root/command-proof.json" "$EVID/receipt.json" || refuse mixed_receipt
	_receipt_digest=$(sha "$_run_root/command-proof.json")
	[ "$(stat -c '%a %h %u' "$_run_root/command-proof.json")" = "600 1 $(id -u)" ] || refuse public_identity

	# The verify request is built only from the independent expectations.
	_request=$(jq -cn --arg run "$_run_leaf" --arg input "$_input_leaf" \
		--arg origin "$BOXSET_CLOSURE_COMMAND_ORIGIN" --arg source "$BOXSET_CLOSURE_INPUTS_SHA256" \
		'{schema:1,operation:"verify",run:$run,input_run:$input,origin:$origin,source_inputs:$source}') ||
		refuse request_encode
	printf '%s\n' "$_request" >"$TMP/verify.request"

	[ -f "$EVID/inputs.json" ] || refuse incomplete_receipt
	_inputs_sha=$(sha "$EVID/inputs.json")
	[ "$_inputs_sha" = "$BOXSET_CLOSURE_INPUTS_SHA256" ] || refuse stale_evidence
	[ "$(jq -r '.run // empty' "$EVID/inputs.json")" = "$_input_leaf" ] || refuse stale_evidence
	_capture_image=$(jq -r '.capture_image // empty' "$EVID/inputs.json") || refuse incomplete_receipt
	_capture_inputs=$(jq -r '.capture_inputs_sha256 // empty' "$EVID/inputs.json") || refuse incomplete_receipt
	case $_capture_image in sha256:*) ;; *) refuse stale_evidence ;; esac
	lower_hex "${_capture_image#sha256:}" 64 || refuse stale_evidence
	lower_hex "$_capture_inputs" 64 || refuse stale_evidence
	if [ -d "$DATA_BASE/$_input_leaf" ]; then
		cmp -s "$EVID/inputs.json" "$DATA_BASE/$_input_leaf/inputs.json" || refuse stale_evidence
	fi
	jq -e --arg image "$_capture_image" --arg inputs "$_capture_inputs" --arg source "$_inputs_sha" \
		--arg run "$_run_leaf" --arg input "$_input_leaf" --arg origin "$BOXSET_CLOSURE_COMMAND_ORIGIN" '
		.capture_image == $image and .capture_inputs_sha256 == $inputs and .source_inputs == $source and
		.run == $run and .input_run == $input and .origin == $origin
	' "$EVID/receipt.json" >/dev/null || refuse mixed_receipt
	pass "the retained manifest binds the READY digest and the receipt identity"

	[ -f "$EVID/header.json" ] || refuse incomplete_receipt
	[ -s "$_run_root/samples/samples.jsonl" ] || refuse incomplete_receipt
	head -n 1 "$_run_root/samples/samples.jsonl" >"$TMP/header.expected" || refuse incomplete_receipt
	cmp -s "$TMP/header.expected" "$EVID/header.json" || refuse stale_evidence
	[ "$(sha "$EVID/header.json")" = "$(jq -r '.header_sha256 // empty' "$EVID/receipt.json")" ] || refuse stale_evidence
	[ "$(sha "$_run_root/samples/samples.jsonl")" = "$(jq -r '.samples_sha256 // empty' "$EVID/receipt.json")" ] || refuse stale_evidence
	# jq -s slurps the whole file; hold the codec's 32 MiB samples cap first.
	[ "$(wc -c <"$_run_root/samples/samples.jsonl" | tr -d ' ')" -le 33554432 ] || refuse samples_bounds
	jq -s -e '
		length == 21 and
		([.[1:][] | .type] | all(. == "execution")) and
		([.[1:][] | .workers | length] | add) == 2620 and
		([.[1:][] | .jobs | length] | add) == 1000 and
		([.[1:][].workers[].queries[].samples[]] | length) == 54600
	' "$_run_root/samples/samples.jsonl" >/dev/null || refuse incomplete_receipt
	pass "the published samples rehash to the receipt and hold the fixed series counts"

	[ -f "$EVID/command-inputs.json" ] || refuse incomplete_receipt
	[ "$(sha "$EVID/command-inputs.json")" = "$(jq -r '.command_inputs_sha256 // empty' "$EVID/receipt.json")" ] || refuse stale_evidence
	command_inputs_inventory "$REPO" >"$TMP/command-inputs.current" || refuse incomplete_receipt
	cmp -s "$TMP/command-inputs.current" "$EVID/command-inputs.json" || refuse stale_evidence
	pass "the command-input inventory is current with the repository"

	if ! jq -e '
		.schema == 1 and .kind == "closure-command-proof" and .status == "complete" and
		.target_count == 5 and .healthy_actions == 1 and .inputs_initially_unexported == true and
		(.steps | length) == 8 and
		([.steps[].id] == ["test","lint","build","selection-ordinary","selection-race","fixtures-record","replay","bench"]) and
		([.steps[].cwd] | all(. == ".")) and
		([.steps[] | .exit, .producer_exit, .sink_exit] | all(. == 0)) and
		.steps[0].runner_invocations == 3 and .steps[0].packages > 0 and .steps[0].tests > 0 and
		.steps[3].tests > 0 and .steps[4].tests > 0 and .steps[5].tests > 0 and .steps[6].tests > 0 and
		.steps[7].tests == 20 and .steps[7].controls == 1
	' "$EVID/receipt.json" >/dev/null; then
		refuse mixed_receipt
	fi
	if ! jq -e '
		.steps[0].argv == ["make","test"] and
		.steps[1].argv == ["make","lint"] and
		.steps[2].argv == ["make","build"] and
		.steps[3].argv == ["scripts/dev-run.sh","--","env","CGO_ENABLED=0","go","test","-count=1","-list",".*","./internal/ingest","./internal/parse"] and
		.steps[4].argv == ["scripts/dev-run.sh","--","env","CGO_ENABLED=1","go","test","-race","-count=1","-list",".*","./internal/ingest","./internal/parse"] and
		.steps[5].argv == ["make","fixtures-record","SET=outbound-contract"] and
		.steps[6].argv == ["scripts/dev-run.sh","--","env","CGO_ENABLED=0","go","test","-count=1","./internal/fixture/...","./internal/outbound/..."]
	' "$EVID/receipt.json" >/dev/null; then
		refuse mixed_receipt
	fi
	jq -e --arg run "$_run_leaf" --arg input "$_input_leaf" '
		.steps[7].argv[0] == "make" and .steps[7].argv[1] == "bench" and
		([.steps[7].argv[] | select(. == "MODE=aa")] | length) == 1 and
		([.steps[7].argv[] | select(startswith("RUN=") and (endswith("/" + $run) or . == "RUN=" + $run))] | length) == 1 and
		([.steps[7].argv[] | select(startswith("INPUT_RUN=") and (endswith("/" + $input) or . == "INPUT_RUN=" + $input))] | length) == 1 and
		([.steps[7].argv[] | select(startswith("CPUSET="))] | length) == 1
	' "$EVID/receipt.json" >/dev/null || refuse mixed_receipt
	_cpuset_arg=$(jq -r '.steps[7].argv[] | select(startswith("CPUSET=")) | sub("^CPUSET="; "")' "$EVID/receipt.json")
	case $_cpuset_arg in
	'' | *[!0-9,-]*) refuse mixed_receipt ;;
	esac
	if [ -n "${CPUSET:-}" ] && [ "$_cpuset_arg" != "$CPUSET" ]; then
	 refuse mixed_receipt
	fi
	pass "the receipt holds the exact five-target argv and the bench handoff relations"

	for _id in test lint build selection-ordinary selection-race fixtures-record replay bench; do
		[ -f "$EVID/$_id.log" ] || refuse incomplete_receipt
		[ "$(sha "$EVID/$_id.log")" = "$(jq -r --arg id "$_id" '.steps[] | select(.id == $id) | .output_sha256' "$EVID/receipt.json")" ] || refuse stale_evidence
		[ "$(wc -c <"$EVID/$_id.log" | tr -d ' ')" = "$(jq -r --arg id "$_id" '.steps[] | select(.id == $id) | .output_bytes' "$EVID/receipt.json")" ] || refuse stale_evidence
		[ "$(jq -r --arg id "$_id" '.steps[] | select(.id == $id) | .output_leaf' "$EVID/receipt.json")" = "$_id.log" ] || refuse mixed_receipt
		jq -e --arg id "$_id" '
			.schema == 1 and .id == $id and .phase == "complete" and .producer_exit == 0 and .sink_exit == 0
		' "$EVID/$_id.status.json" >/dev/null || refuse incomplete_receipt
	done
	_packages=$(grep -c '^ok[[:space:]]' "$EVID/test.log" || :)
	[ "${_packages:-0}" -gt 0 ] || refuse incomplete_receipt
	[ "$_packages" = "$(jq -r '.steps[0].packages' "$EVID/receipt.json")" ] || refuse stale_evidence
	_selection_tests=$(grep -c '^Test' "$EVID/selection-ordinary.log" || :)
	_race_tests=$(grep -c '^Test' "$EVID/selection-race.log" || :)
	[ "$_selection_tests" = "$(jq -r '.steps[3].tests' "$EVID/receipt.json")" ] || refuse stale_evidence
	[ "$_race_tests" = "$(jq -r '.steps[4].tests' "$EVID/receipt.json")" ] || refuse stale_evidence
	for _name in TestInputLimits TestInputLimitsLarge TestBodyGzipBomb TestRejectHeapBounded TestSharedParserIsConcurrencySafe; do
		grep -qx "$_name" "$EVID/selection-ordinary.log" || refuse incomplete_receipt
	done
	grep -qx 'TestInputLimits' "$EVID/selection-race.log" || refuse incomplete_receipt
	if grep -Eqx 'TestInputLimitsLarge|TestBodyGzipBomb|TestRejectHeapBounded|TestSharedParserIsConcurrencySafe' "$EVID/selection-race.log"; then
		refuse mixed_receipt
	fi
	[ "${_race_tests:-0}" -lt "${_selection_tests:-0}" ] || refuse mixed_receipt
	_replayed=$(grep -c '^ok[[:space:]]' "$EVID/replay.log" || :)
	[ "${_replayed:-0}" -gt 0 ] || refuse incomplete_receipt
	[ "$_replayed" = "$(jq -r '.steps[6].packages' "$EVID/receipt.json")" ] || refuse stale_evidence
	pass "the original logs, statuses and named-test selections rehash and agree"

	_fr_reason=$(forward_reason "$EVID/bench.log" "$_run_leaf" "$_diag" "$EVID/inputs.json" "$EVID/header.json" "$BOXSET_CLOSURE_INPUTS_SHA256")
	[ -z "$_fr_reason" ] || refuse "forward_custody:$_fr_reason"
	pass "the forward runner marker, retained terminal and header bind one healthy completion"

	_before_receipt=$(sha "$EVID/receipt.json")
	if ! proof_transport verify "$EVID" "$_run_root" "$_capture_image" "$TMP/verify.request" ro "$TMP/verify"; then
		refuse "judge_refused $(awk 'END { print }' "$TMP/verify.err" 2>/dev/null)"
	fi
	_ver_digest=$(cat "$TMP/verify.digest")
	[ "$_ver_digest" = "$_receipt_digest" ] || refuse mixed_receipt
	[ ! -e "$_run_root/.command-proof.part" ] || refuse part_present
	[ "$(sha "$EVID/receipt.json")" = "$_before_receipt" ] || refuse mixed_receipt
	pass "the 005 verifier consumed the same emitted bytes over read-only binds"

	printf 'CLOSURE-COMMANDS-PASS targets=5 controls=%s packages=%s receipt=sha256:%s\n' \
		"$CONTROLS" "$_packages" "$_receipt_digest"
	exit 0
}

# ---- self-check: drive --acquire through disposable seams ----------------

self_check() {
	command -v docker >/dev/null 2>&1 || { fail_control "closure self-check" "docker is unavailable"; fail_verdict; }
	# The set-without-bench rule the scoping avoids, through the real runner
	# before Docker: a declared opt-in on a non-bench invocation is exit 125.
	_status=0
	BOXSET_BENCH_EXECUTION_ONLY=1 scripts/dev-run.sh -- true >"$TMP/exec-only-host.out" 2>&1 || _status=$?
	if [ "$_status" != 125 ] || ! grep -qx 'dev-run: bench_invalid side=execution_only' "$TMP/exec-only-host.out"; then
		fail_control "execution-only host control" "exit $_status: $(awk 'END { print }' "$TMP/exec-only-host.out")"
		fail_verdict
	fi
	pass "execution-only host control: BOXSET_BENCH_EXECUTION_ONLY=1 without --bench refuses exit 125 bench_invalid side=execution_only"

	# The seam bench identity mirrors the real producer's run deadline; extract
	# it read-only so a producer edit cannot drift from the 3600 s pin unseen.
	_producer_deadline=$(awk 'substr($0, 1, 1) == "\t" && substr($0, 2) ~ /^timeout=[0-9]+$/ { v = substr($0, 2); sub(/^timeout=/, "", v); print v }' scripts/bench-compare.sh)
	if [ "$_producer_deadline" = 3600 ]; then
		pass "the bench producer requests the 3600 s run deadline the seam bench identity mirrors"
	else
		fail_control "bench producer deadline" "scripts/bench-compare.sh requests '${_producer_deadline}', want exactly one 3600 s run deadline"
	fi

	_seam=$TMP/self-check
	_input_stamp=bench-19990101T000010Z
	_run_stamp=bench-19990101T000011Z
	_origin=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
	_attempt=0123456789abcdef0123456789abcdef
	_evid_base=$REPO/docs/spikes/diagnostics
	_data_base=$REPO/docs/spikes/data
	_repo=$_seam/repo
	_counter=$_seam/counter
	mkdir -p "$_seam/evidence" "$_seam/data" "$_evid_base" "$_data_base" \
		"$_repo/scripts" "$_repo/web" "$_repo/deploy" "$_repo/internal/outbound/testdata/fixtures" \
		"$_repo/docs/spikes/data" || fail_control "closure self-check" "cannot stage the disposable tree"

	# A prior self-check world is removed only when its public bytes positively
	# identify as this self-check's own synthetic fixture; anything else refuses
	# and stays untouched.
	for _prior in "$_data_base/$_run_stamp" "$_evid_base/commands-$_run_stamp" "$_evid_base/$_run_stamp" "$_data_base/$_input_stamp"; do
		[ -e "$_prior" ] || continue
		_synthetic=0
		case $_prior in
		"$_data_base/$_run_stamp")
			if [ -f "$_prior/command-proof.json" ] &&
				jq -e --arg run "$_run_stamp" --arg input "$_input_stamp" --arg origin "$_origin" '
					.kind == "closure-command-proof" and .run == $run and .input_run == $input and .origin == $origin
				' "$_prior/command-proof.json" >/dev/null 2>&1; then
				_synthetic=1
			fi
			;;
		"$_evid_base/commands-$_run_stamp")
			if [ -f "$_prior/receipt.json" ] &&
				jq -e --arg run "$_run_stamp" --arg input "$_input_stamp" --arg origin "$_origin" '
					.kind == "closure-command-proof" and .run == $run and .input_run == $input and .origin == $origin
				' "$_prior/receipt.json" >/dev/null 2>&1; then
				_synthetic=1
			fi
			;;
		"$_evid_base/$_run_stamp")
			if [ -f "$_prior/identity.json" ] &&
				jq -e --arg run "$_run_stamp" --arg attempt "$_attempt" '
					.run == $run and .attempt == $attempt
				' "$_prior/identity.json" >/dev/null 2>&1; then
				_synthetic=1
			fi
			;;
		"$_data_base/$_input_stamp")
			if [ -f "$_prior/inputs.json" ] &&
				jq -e --arg run "$_input_stamp" '.kind == "closure-inputs" and .run == $run' "$_prior/inputs.json" >/dev/null 2>&1; then
				_synthetic=1
			fi
			;;
		esac
		if [ "$_synthetic" != 1 ]; then
			fail_control "closure self-check" "unrecognized prior evidence at $_prior; remove it manually"
			fail_verdict
		fi
		rm -rf -- "$_prior"
	done

	# The frozen image is the current work image resolved to its immutable id,
	# exactly as prepare freezes it; the proof transport builds inside it.
	if ! timeout --kill-after=10s 1800s docker build --file deploy/dev/Dockerfile --target work \
		--iidfile "$_seam/iid" --progress plain . >"$_seam/image.log" 2>&1 </dev/null; then
		fail_control "closure self-check" "the work image build failed"
		fail_verdict
	fi
	_img=$(cat "$_seam/iid" 2>/dev/null)
	case $_img in
	sha256:????????????????????????????????????????????????????????????????) ;;
	*) fail_control "closure self-check" "no immutable image id"; fail_verdict ;;
	esac
	[ "$(timeout 30 docker image inspect --format '{{.Id}}' "$_img" 2>/dev/null)" = "$_img" ] ||
		{ fail_control "closure self-check" "the daemon does not hold the frozen image"; fail_verdict; }
	# The image inputs digest is read through one throwaway reader container,
	# created, copied and removed, never started.
	_reader=$(timeout 30 docker create --network none --cap-drop ALL --security-opt no-new-privileges \
		--log-driver none --user 1000:1000 "$_img" 2>/dev/null) ||
		{ fail_control "closure self-check" "the inputs reader create failed"; fail_verdict; }
	if ! timeout 60 docker cp "$_reader:/usr/local/share/boxset/inputs.sha256" "$_seam/image-inputs" >/dev/null 2>&1; then
		timeout 30 docker rm -f "$_reader" >/dev/null 2>&1
		fail_control "closure self-check" "the inputs reader copy failed"
		fail_verdict
	fi
	timeout 30 docker rm "$_reader" >/dev/null 2>&1 ||
		{ fail_control "closure self-check" "the inputs reader removal failed"; fail_verdict; }
	_ci=$(sha "$_seam/image-inputs")
	_mh=$(printf '[]' | sha256sum | cut -d' ' -f1)
	_d=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef

	# The synthetic prepared bundle is a strictly decodable ClosureInputs whose
	# capture identity is the frozen image; it is fixture evidence, never a
	# measurement or an actual-command credit.
	mkdir -p "$_data_base/$_input_stamp/samples" || fail_control "closure self-check" "cannot stage the prepared bundle"
	_files='[{"path":"go.mod","mode":420,"bytes":1,"sha256":"'"$_d"'"}]'
	_src=$(printf '%s' "$_files" | sha256sum | cut -d' ' -f1)
	jq -cn --arg run "$_input_stamp" --arg img "$_img" --arg ci "$_ci" --arg d "$_d" \
		--arg src "$_src" --arg mh "$_mh" --argjson files "$_files" '
		def build($tags): {go_version:"go1.27.2",goos:"linux",goarch:"amd64",compiler:"gc",cgo_enabled:false,trimpath:true,race:false,coverage:false,gomaxprocs:4,tags:$tags,modules:[],modules_sha256:$mh};
		{schema:1,kind:"closure-inputs",run:$run,capture_image:$img,capture_inputs_sha256:$ci,
		 harness_sha256:$d,protocol_sha256:$d,fixture_recipe_sha256:$d,schema_sha256:$d,
		 toolchain_sha256:$d,benchstat_sha256:$d,profile_sha256:$d,embedded_shell_sha256:$d,
		 baseline_disposition:"first_candidate",baseline_manifest_sha256:"none",
		 head:{kind:"image",identity:$img,archive_sha256:$d,source_sha256:$src,files:$files},
		 base:"none",
		 builds:[{role:"head",leaf:"samples/head.bin",source_sha256:$src,overlay_sha256:$d,binary_sha256:$d,build:build([])},
		         {role:"query",leaf:"samples/query.bin",source_sha256:$src,overlay_sha256:$d,binary_sha256:("e" * 64),build:build(["benchqueryslow"])}]}' \
		>"$_data_base/$_input_stamp/inputs.json" ||
		{ fail_control "closure self-check" "cannot encode the prepared manifest"; fail_verdict; }
	chmod 0600 "$_data_base/$_input_stamp/inputs.json"
	printf 'stub\n' >"$_data_base/$_input_stamp/samples/head.bin"
	chmod 0755 "$_data_base/$_input_stamp/samples/head.bin"
	_ready=$(sha "$_data_base/$_input_stamp/inputs.json")

	cp Makefile go.mod "$_repo/"
	cp -R deploy/. "$_repo/deploy/"
	cp web/bun.lock "$_repo/web/"
	cp -R internal/outbound/testdata/fixtures/outbound-contract "$_repo/internal/outbound/testdata/fixtures/"
	cp scripts/closure-commands-test.sh "$_repo/scripts/"
	printf 'synthetic self-check configuration\n' >"$_seam/bench.conf"

	# The wire fixture is the frozen twenty-execution aa series with the fixed
	# units, population, inventory and counts; every digest is a synthetic
	# constant and every duration a small integer, never a measurement.
	cat >"$_seam/wire.jq" <<'WIREJQ'
def digest: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
def build: {go_version:"go1.27.2",goos:"linux",goarch:"amd64",compiler:"gc",cgo_enabled:false,trimpath:true,race:false,coverage:false,gomaxprocs:4,tags:[],modules:[],modules_sha256:$modules_hash};
def process: {rss_start_bytes:100,rss_end_bytes:100,hwm_bytes:100,heap_start_bytes:10,heap_end_bytes:10,go_sys_start_bytes:20,go_sys_end_bytes:20,mallocs_start:1,mallocs_end:1,alloc_bytes_start:1,alloc_bytes_end:1,read_bytes_start:5,read_bytes_end:6,write_bytes_start:7,write_bytes_end:10,operations:1,local_start_ns:0,local_end_ns:1};
def policy: {foreign_keys:1,busy_timeout_ms:0,cache_size:-8192,mmap_size:0,journal_size_limit:0,journal_mode:"wal",synchronous:2,query_only:0,auto_vacuum:0,full_fsync:0,checkpoint_full_fsync:0};
def store: {settings:{writer:policy,reader:policy,reader_count:2,writer_max_open:1,reader_max_open:2},connects_writer:1,connects_reader:1,commits_start:0,commits_end:1,probes:[{wait_ns:1,commit_ns:1,ordinal:1}],wal:{file_bytes:1,db_bytes:1,page_size:4096,checkpoint_busy:0,log_frames:1,checkpointed:1},written_bytes:3,logical_bytes:1};
def load($end): {slots:2,acquired_ns:[0,0],released_ns:[$end,$end],operations:[1,1],commits:[1,0],interval_operations:[[0,1]]};
def case($id): {id:$id,limit:50,
  library:(if $id >= 24 then "all" elif $id < 12 then "all" else "second" end),
  kind:(if $id >= 24 then "all" else (["all","movie","series"][(($id % 12) / 4 | floor)]) end),
  sort:(if $id >= 24 then "id" else (["id","kind"][(($id % 4) / 2 | floor)]) end),
  desc:(if $id >= 24 then false else ($id % 2 == 1) end),
  search:(if $id == 24 then "unique-alias" elif $id == 25 then "common-title" else "none" end)};
def call($n): {ordinal:$n,start_ns:(1000+$n),end_ns:(1000+$n+500000),elapsed_ns:500000,result_sha256:digest,result_count:1};
def cold($id;$end): {id:$id,kind:"cold",binary_sha256:digest,build_sha256:digest,launch_ns:0,exit_ns:$end,local_elapsed_ns:$end,resources:process,queries:[{case:case(($id-1)%26),cache:"cold",warmups:0,samples:[call(1)]}],load:load($end),store:store};
def warm($end): {id:131,kind:"warm",binary_sha256:digest,build_sha256:digest,launch_ns:0,exit_ns:$end,local_elapsed_ns:$end,resources:process,queries:[range(26) as $i | {case:case($i),cache:"warm",warmups:20,samples:[range(1;101) | call(.)]}],load:load($end),store:store};
def jobs: [range(1;51) | {ordinal:.,worker:131,job_id:.,accept_start_ns:1,accept_end_ns:2,running_ns:10,succeeded_ns:20,start_ns:9,post_accept_ns:8,control_hold_ns:0,writer_wait_ns:1,bulk_commits:1}];
def execution($pair;$slot;$arm;$end;$pos): {schema:1,type:"execution",header_sha256:$header_hash,position:$pos,pair:$pair,slot:$slot,arm:$arm,start_ns:0,end_ns:$end,fixture_logical_sha256:digest,workers:([range(1;131) | cold(.;$end)] + [warm($end)]),jobs:jobs,parent:process,container:{current_start_bytes:1,current_end_bytes:1,peak_bytes:1,oom_start:0,oom_end:0,oom_kill_start:0,oom_kill_end:0},work_peak_bytes:1,elapsed_ns:$end};
def header: {schema:1,type:"header",run:$run,attempt:$attempt,purpose:"acquisition",mode:"aa",image:$image,inputs:$inputs,source_inputs:$source,protocol:"closure-v1",protocol_sha256:digest,fixture_recipe_sha256:digest,fixture_logical_sha256:digest,schema_sha256:digest,harness_sha256:digest,toolchain_sha256:digest,benchstat_sha256:digest,profile_sha256:digest,time_unit:"ns",byte_unit:"B",counter_unit:"count",cache_definition:"process-sqlite-cold/kernel-uncontrolled",seed:20261029,fixture:{movies:10000,series:5000,episodes:150000,slot_episodes:300000,history:500000,releases:1000,visible_aliases:30000,titles:15000,slots:30000},arms:[{id:"a1",source_sha256:digest,binary_sha256:digest,build:build,control:"none"},{id:"a2",source_sha256:digest,binary_sha256:digest,build:build,control:"none"}],expected:{pairs:10,executions:20,list_cases:24,fts_cases:2,cold_per_case:5,warmups_per_case:20,warm_per_case:100,cold_workers_per_execution:130,warm_workers_per_execution:1,jobs_per_execution:50}};
if $part == "header" then header
else [range(1;11) as $pair | (if $pair % 2 == 1 then ["a1","a2"] else ["a2","a1"] end) as $arms |
  execution($pair;1;$arms[0];(1000000000+2*($pair-1));(2*($pair-1)+1)),
  execution($pair;2;$arms[1];(1000000001+2*($pair-1));(2*($pair-1)+2))] | .[]
end
WIREJQ

	cat >"$_seam/physical" <<'STUB'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$CLOSURE_COMMANDS_TEST_COUNTER"
printf '%s\n' "${BOXSET_BENCH_EXECUTION_ONLY-UNSET}" >>"${CLOSURE_COMMANDS_TEST_ENVLOG:-/dev/null}"
# The runner refuses a set execution-only declaration on every non-bench
# invocation; make build is raw docker build outside the runner.
case "$*" in
"make build" | "make bench "*) ;;
*)
	if [ -n "${BOXSET_BENCH_EXECUTION_ONLY:-}" ]; then
		printf 'dev-run: bench_invalid side=execution_only\n' >&2
		exit 125
	fi
	;;
esac
# The identity mirrors each child's requested deadline: the ordinary and race
# children ask the 2700 s ceiling, the lint child asks 1800 s, the bench child
# asks 3600 s, and every other child keeps the 600 s default.
_identity() {
	printf 'dev-run: image=%s inputs=%s timeout=%ss container=boxset-dev-run-seam log=none\n' \
		"$CLOSURE_COMMANDS_TEST_IMAGE" "$CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS" "$1"
}
case "$*" in
"make test")
	_identity 2700
	_identity 2700
	_identity 600
	printf 'ok  \texample/one\t0.01s\nok  \texample/two\t0.01s\nok  \texample/three\t0.01s\n'
	printf 'Tests 42 passed\n'
	;;
"make lint")
	_identity 1800
	;;
"make build")
	mkdir -p bin
	printf '\177ELF seam CGO_ENABLED=0\n' >bin/boxset
	;;
*"-list"*)
	_identity 600
	if [ "${*#*-race}" != "$*" ]; then
		printf 'TestInputLimits\n'
	else
		printf 'TestInputLimits\nTestInputLimitsLarge\nTestBodyGzipBomb\nTestRejectHeapBounded\nTestSharedParserIsConcurrencySafe\n'
	fi
	;;
"make fixtures-record SET=outbound-contract")
	_identity 600
	printf 'FIXTURE-RECORD set=outbound-contract exchanges=12 provenance=synthetic redistribution=repository-tests-only\n'
	;;
*"go test -count=1 ./internal/fixture/..."*)
	_identity 600
	printf 'ok  \texample/fixture\t0.01s\nok  \texample/outbound\t0.01s\n'
	;;
"make bench "*)
	case ${BOXSET_BENCH_EXECUTION_ONLY:-} in
	'' | 1) ;;
	*)
		printf 'dev-run: bench_invalid side=execution_only\n' >&2
		exit 125
		;;
	esac
	if [ "${BOXSET_BENCH_EXECUTION_ONLY:-}" = 1 ]; then
		printf 'dev-run: bench_mode execution-only window=non-reserved budget_valid=false\n' >&2
	fi
	_identity 3600
	_run= _input=
	for _arg in "$@"; do
		case $_arg in
		RUN=*) _run=${_arg#RUN=} ;;
		INPUT_RUN=*) _input=${_arg#INPUT_RUN=} ;;
		esac
	done
	# The runner creates RUN under its own umask; the command owner tightens it
	# to 0700 before the proof transport, so the seam leaves the runner's mode.
	mkdir -p "$_run/samples"
	_source=$(sha256sum "$_input/inputs.json" | cut -d' ' -f1)
	_args="--arg run ${_run##*/} --arg attempt $CLOSURE_COMMANDS_TEST_ATTEMPT --arg image $CLOSURE_COMMANDS_TEST_IMAGE --arg inputs $CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS --arg source $_source --arg modules_hash $CLOSURE_COMMANDS_TEST_MODULES_HASH"
	# shellcheck disable=SC2086
	jq -cn -f "$CLOSURE_COMMANDS_TEST_WIRE_JQ" $_args --arg header_hash "" --arg part header >"$_run/samples/samples.jsonl"
	_hh=$(sha256sum "$_run/samples/samples.jsonl" | cut -d' ' -f1)
	# shellcheck disable=SC2086
	jq -cn -f "$CLOSURE_COMMANDS_TEST_WIRE_JQ" $_args --arg header_hash "$_hh" --arg part executions >>"$_run/samples/samples.jsonl"
	chmod 0600 "$_run/samples/samples.jsonl"
	for _artifact in before during after; do
		printf '{}\n' >"$_run/$_artifact.json"
		chmod 0600 "$_run/$_artifact.json"
	done
	if [ "${BOXSET_BENCH_EXECUTION_ONLY:-}" = 1 ]; then
		# The runner's leafless declaration seam: one private part, complete
		# copy, mode, sync and atomic rename beside the stage records.
		_eo_part=$(mktemp "$_run/.execution-only.json.part.XXXXXX")
		printf '{"declaration":"execution-only","window":"non-reserved","budget_valid":false,"run":"%s","image":"%s","inputs":"%s","protocol":"closure-v1"}\n' \
			"${_run##*/}" "$CLOSURE_COMMANDS_TEST_IMAGE" "$CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS" >"$_eo_part"
		chmod 0644 "$_eo_part"
		sync -- "$_eo_part"
		mv -f -T -- "$_eo_part" "$_run/execution-only.json"
	fi
	_diag=$CLOSURE_COMMANDS_TEST_EVIDENCE_BASE/${_run##*/}
	mkdir -m 0700 "$_diag"
	_proto=$(printf 'closure-v1' | sha256sum | cut -d' ' -f1)
	_fix=$(printf 'closure-fixture-v1' | sha256sum | cut -d' ' -f1)
	_build=$(printf '%s:%s' "$CLOSURE_COMMANDS_TEST_IMAGE" "$CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS" | sha256sum | cut -d' ' -f1)
	jq -cn --arg run "${_run##*/}" --arg attempt "$CLOSURE_COMMANDS_TEST_ATTEMPT" \
		--arg image "$CLOSURE_COMMANDS_TEST_IMAGE" --arg inputs "$CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS" \
		--arg proto "$_proto" --arg fix "$_fix" --arg build "$_build" \
		'{schema:1,run:$run,attempt:$attempt,image:$image,inputs:$inputs,protocol:$proto,fixture:$fix,build:$build}' \
		>"$_diag/identity.json"
	jq -cn --arg attempt "$CLOSURE_COMMANDS_TEST_ATTEMPT" \
		'{schema:1,attempt:$attempt,generation:1,state:"complete",primary:"none",cleanup:[],last_stage:"publish",last_operation:0,child_exit:0,artifact_state:"durable",work_state:"private_retained",published:true,event_count:0}' \
		>"$_diag/terminal.json"
	chmod 0600 "$_diag/identity.json" "$_diag/terminal.json"
	sync -- "$_diag/identity.json" "$_diag/terminal.json"
	printf 'DEV-RUN-BENCH-PUBLISHED run=%s files=4\n' "${_run##*/}"
	_bytes=$(wc -c <"$_run/samples/samples.jsonl" | tr -d ' ')
	_header_bytes=$(head -n 1 "$_run/samples/samples.jsonl" | wc -c | tr -d ' ')
	_forecast=$((_header_bytes + (_bytes - _header_bytes) / 20 * 20))
	printf 'CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 bytes=%s forecast_20=%s\n' \
		"$_bytes" "$_forecast"
	;;
*)
	printf 'seam: unexpected command: %s\n' "$*" >&2
	exit 1
	;;
esac
STUB
	chmod 0755 "$_seam/physical"

	# Each acquire world names its own evidence/data bases, env observation log
	# and declared execution-only value; empty means the absent-declaration world.
	_world_evid=$_evid_base
	_world_data=$_data_base
	_world_envlog=$_seam/envlog.absent
	_world_exec=
	_acquire() {
		(
			cd "$_repo" || exit 2
			if [ -n "$_world_exec" ]; then
				export BOXSET_BENCH_EXECUTION_ONLY="$_world_exec"
			else
				unset BOXSET_BENCH_EXECUTION_ONLY
			fi
			CLOSURE_COMMANDS_TEST_SEAM=$_seam \
				CLOSURE_COMMANDS_TEST_COUNTER=$_counter \
				CLOSURE_COMMANDS_TEST_EVIDENCE_BASE=$_world_evid \
				CLOSURE_COMMANDS_TEST_DATA_BASE=$_world_data \
				CLOSURE_COMMANDS_TEST_INPUT_BASE=$REPO \
				CLOSURE_COMMANDS_TEST_ENVLOG=$_world_envlog \
				CLOSURE_COMMANDS_TEST_WIRE_JQ=$_seam/wire.jq \
				CLOSURE_COMMANDS_TEST_ATTEMPT=$_attempt \
				CLOSURE_COMMANDS_TEST_IMAGE=$_img \
				CLOSURE_COMMANDS_TEST_CAPTURE_INPUTS=$_ci \
				CLOSURE_COMMANDS_TEST_MODULES_HASH=$_mh \
				PREPARED_INPUT_RUN=$_world_data/$_input_stamp \
				CPUSET=0 RUN=$_world_data/$_run_stamp BOXSET_BENCH_CONFIG=$_seam/bench.conf \
				BOXSET_CLOSURE_COMMAND_ORIGIN=$_origin \
				BOXSET_CLOSURE_INPUTS_SHA256=$_ready \
				sh scripts/closure-commands-test.sh "$@"
		)
	}

	# verify_world EVID_BASE DATA_BASE: one default invocation against a named
	# evidence world, with the same independent expectations and the physical
	# counter attached so any accidental action call is visible.
	verify_world() {
		(
			cd "$REPO" || exit 2
			CLOSURE_COMMANDS_TEST_SEAM=$_seam \
				CLOSURE_COMMANDS_TEST_COUNTER=$_counter \
				CLOSURE_COMMANDS_TEST_EVIDENCE_BASE=$1 \
				CLOSURE_COMMANDS_TEST_DATA_BASE=$2 \
				RUN=$_run_stamp PREPARED_INPUT_RUN=$_input_stamp CPUSET=0 \
				BOXSET_CLOSURE_COMMAND_ORIGIN=$_origin \
				BOXSET_CLOSURE_INPUTS_SHA256=$_ready \
				sh scripts/closure-commands-test.sh
		)
	}

	: >"$_counter"
	_status=0
	_acquire --acquire >"$TMP/self-check-acquire.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] || ! grep -q '^CLOSURE-COMMANDS-PASS targets=5 ' "$TMP/self-check-acquire.out"; then
		grep '^FAIL:' "$TMP/self-check-acquire.out" >&2 || :
		fail_control "closure self-check acquire" "exit $_status: $(awk 'END { print }' "$TMP/self-check-acquire.out")"
		fail_verdict
	fi
	_physical=$(wc -l <"$_counter" | tr -d ' ')
	if [ "$_physical" != 8 ] ||
		[ "$(grep -c '^make test$' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c '^make lint$' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c '^make build$' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c '^make fixtures-record SET=outbound-contract$' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c '^make bench ' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c 'go test -count=1 ./internal/fixture/... ./internal/outbound/...' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c 'go test -race' "$_counter" || :)" != 1 ] ||
		[ "$(grep -c 'go test -count=1 -list' "$_counter" || :)" != 1 ]; then
		fail_control "closure self-check acquire" "$_physical physical commands, want the exact eight-step set"
		fail_verdict
	fi
	pass "self-check acquire executed every accepted command through the seam and published the receipt"
	_receipt_digest=$(awk '{ for (i = 1; i <= NF; i++) if ($i ~ /^receipt=sha256:/) { sub(/^receipt=sha256:/, "", $i); print $i; exit } }' "$TMP/self-check-acquire.out")

	: >"$_counter"
	_status=0
	verify_world "$_evid_base" "$_data_base" >"$TMP/self-check-default.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] ||
		! grep -Eq '^CLOSURE-COMMANDS-PASS targets=5 controls=[0-9]+ packages=[0-9]+ receipt=sha256:[0-9a-f]{64}$' "$TMP/self-check-default.out"; then
		fail_control "closure self-check default" "exit $_status: $(awk 'END { print }' "$TMP/self-check-default.out")"
		fail_verdict
	fi
	if [ -s "$_counter" ]; then
		fail_control "closure self-check default" "the default path executed $(wc -l <"$_counter" | tr -d ' ') accepted commands"
		fail_verdict
	fi
	pass "self-check default verified the retained receipt and executed no accepted command"

	# Snapshot the healthy world's bytes; every mutant contrasts a disposable
	# recovered candidate against these originals, which must survive untouched.
	: >"$TMP/survival.before"
	for _leaf in "$_evid_base/commands-$_run_stamp" "$_evid_base/$_run_stamp" "$_data_base/$_run_stamp"; do
		find "$_leaf" -type f -exec sha256sum {} + >>"$TMP/survival.before"
	done
	LC_ALL=C sort -o "$TMP/survival.before" "$TMP/survival.before"

	# mutant_world NAME: one disposable copy of the healthy evidence and run.
	mutant_world() {
		_mw=$TMP/mutants/$1
		mkdir -p "$_mw/evidence" "$_mw/data"
		cp -a "$_evid_base/commands-$_run_stamp" "$_mw/evidence/commands-$_run_stamp"
		cp -a "$_evid_base/$_run_stamp" "$_mw/evidence/$_run_stamp"
		cp -a "$_data_base/$_run_stamp" "$_mw/data/$_run_stamp"
		printf '%s' "$_mw"
	}

	# mutant_receipt WORLD JQARGS... applies one jq filter to both the staged
	# and the public receipt, so a fabricated world stays internally consistent
	# and only the shell policy discriminates.
	mutant_receipt() {
		_mr_world=$1
		shift
		for _r in "$_mr_world/evidence/commands-$_run_stamp/receipt.json" "$_mr_world/data/$_run_stamp/command-proof.json"; do
			jq "$@" "$_r" >"$_r.new" && mv "$_r.new" "$_r"
			chmod 0600 "$_r"
		done
	}

	# mutant_receipt_sync WORLD recomputes the bench step's output binding in
	# both candidates after a log mutation, so only the original observation
	# discriminates.
	mutant_receipt_sync() {
		_mrs=$1
		_mrs_log=$_mrs/evidence/commands-$_run_stamp/bench.log
		chmod 0600 "$_mrs_log"
		_mrs_sha=$(sha "$_mrs_log")
		_mrs_bytes=$(wc -c <"$_mrs_log" | tr -d ' ')
		mutant_receipt "$_mrs" --arg sha "$_mrs_sha" --argjson bytes "$_mrs_bytes" \
			'.steps |= map(if .id == "bench" then .output_sha256 = $sha | .output_bytes = $bytes else . end)'
	}

	# expect_refusal NAME WORLD [TOKEN] runs the default verifier against one
	# mutant world and requires the pinned refusal reason with zero action calls.
	expect_refusal() {
		_er_name=$1 _er_world=$2 _er_token=${3:-}
		: >"$_counter"
		_er_status=0
		verify_world "$_er_world/evidence" "$_er_world/data" >"$TMP/mutant-$1.out" 2>&1 || _er_status=$?
		if [ "$_er_status" != 1 ] || ! grep -q '^CLOSURE-COMMANDS-REFUSED ' "$TMP/mutant-$1.out"; then
			fail_control "self-check mutant $1" "exit $_er_status: $(awk 'END { print }' "$TMP/mutant-$1.out")"
			return 0
		fi
		if [ -n "$_er_token" ] && ! grep -q "^CLOSURE-COMMANDS-REFUSED $_er_token\$" "$TMP/mutant-$1.out"; then
			fail_control "self-check mutant $1" "the refusal reason is not $_er_token"
			return 0
		fi
		if grep -q '^CLOSURE-COMMANDS-PASS' "$TMP/mutant-$1.out"; then
			fail_control "self-check mutant $1" "a refused world printed PASS"
			return 0
		fi
		if [ -s "$_counter" ]; then
			fail_control "self-check mutant $1" "the refusal executed $(wc -l <"$_counter" | tr -d ' ') accepted commands"
			return 0
		fi
		pass "self-check mutant $1 refuses with zero action calls: $(awk '/^CLOSURE-COMMANDS-REFUSED /{print $2; exit}' "$TMP/mutant-$1.out")"
	}

	_mutants=0

	# S1: the forward runner marker is absent while the helper summary remains.
	# The 005 codec alone verifies these bytes; the shell correlation refuses.
	_mw=$(mutant_world missing-runner-marker)
	grep -v '^DEV-RUN-BENCH-PUBLISHED ' "$_mw/evidence/commands-$_run_stamp/bench.log" >"$_mw/bench.log" &&
		mv "$_mw/bench.log" "$_mw/evidence/commands-$_run_stamp/bench.log"
	mutant_receipt_sync "$_mw"
	: >"$_counter"
	_blind_status=0
	_blind_req=$TMP/blind.request
	jq -cn --arg run "$_run_stamp" --arg input "$_input_stamp" --arg origin "$_origin" --arg source "$_ready" \
		'{schema:1,operation:"verify",run:$run,input_run:$input,origin:$origin,source_inputs:$source}' >"$_blind_req"
	if proof_transport verify "$_mw/evidence/commands-$_run_stamp" "$_mw/data/$_run_stamp" "$_img" "$_blind_req" ro "$TMP/blind"; then
		pass "self-check mutant missing-runner-marker: the codec alone verifies the marker-less bytes"
	else
		fail_control "self-check mutant missing-runner-marker" "the codec refused before the shell correlation could discriminate"
	fi
	expect_refusal missing-runner-marker "$_mw" forward_custody:runner_marker
	_mutants=$((_mutants + 1))

	# Opposed final-Sync outcome: identical candidate bytes, failed terminal.
	_mw=$(mutant_world opposed-terminal)
	jq '.state = "failed" | .published = false' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal opposed-terminal "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Lost controller observation: the terminal is gone, the bytes remain.
	_mw=$(mutant_world lost-terminal)
	rm "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal lost-terminal "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Lost helper closure: the summary is absent while the runner marker remains.
	_mw=$(mutant_world lost-helper-closure)
	grep -v '^CLOSURE-RUN-COMPLETE ' "$_mw/evidence/commands-$_run_stamp/bench.log" >"$_mw/bench.log" &&
		mv "$_mw/bench.log" "$_mw/evidence/commands-$_run_stamp/bench.log"
	mutant_receipt_sync "$_mw"
	expect_refusal lost-helper-closure "$_mw" forward_custody:helper_summary
	_mutants=$((_mutants + 1))

	# Foreign context: the retained attempt is another acquisition's.
	_mw=$(mutant_world foreign-context)
	jq '.attempt = ("b" * 32)' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal foreign-context "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Fabricated marker: the runner marker is present but the terminal is still
	# in flight at generation 0 (the truthful init shape), so finalization never
	# completed.
	_mw=$(mutant_world fabricated-marker)
	jq '.state = "in_flight" | .generation = 0 | .published = false | .child_exit = "unavailable"' \
		"$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal fabricated-marker "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Fabricated status: the original pending relation replaces the completed
	# one while the receipt still claims success.
	_mw=$(mutant_world fabricated-status)
	printf '{"schema":1,"id":"bench","phase":"in_flight","producer_exit":-1,"sink_exit":-1}\n' \
		>"$_mw/evidence/commands-$_run_stamp/bench.status.json"
	expect_refusal fabricated-status "$_mw" incomplete_receipt
	_mutants=$((_mutants + 1))

	# Generation 2 complete: the sole-finalization misread. The real runner
	# finalizes once, so a second-generation complete terminal is fabricated.
	_mw=$(mutant_world gen2-complete)
	jq '.generation = 2' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal gen2-complete "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Single-field terminal conjuncts: each alone must refuse.
	_mw=$(mutant_world terminal-gen0-complete)
	jq '.generation = 0' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal terminal-gen0-complete "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	_mw=$(mutant_world terminal-unpublished)
	jq '.published = false' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal terminal-unpublished "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	_mw=$(mutant_world terminal-child-exit)
	jq '.child_exit = 1' "$_mw/evidence/$_run_stamp/terminal.json" >"$_mw/t" &&
		mv "$_mw/t" "$_mw/evidence/$_run_stamp/terminal.json"
	expect_refusal terminal-child-exit "$_mw" forward_custody:runner_terminal
	_mutants=$((_mutants + 1))

	# Receipt content: the shell-only exact-argv/count/selection/currentness
	# layer. The codec validates bounds and schema, never these values, so each
	# internally consistent world must still refuse here.
	_mw=$(mutant_world receipt-no-input-run)
	mutant_receipt "$_mw" '.steps |= map(if .id == "bench" then .argv |= map(select(startswith("INPUT_RUN=") | not)) else . end)'
	expect_refusal receipt-no-input-run "$_mw" mixed_receipt
	_mutants=$((_mutants + 1))

	_mw=$(mutant_world receipt-bench-tests-19)
	mutant_receipt "$_mw" '.steps |= map(if .id == "bench" then .tests = 19 else . end)'
	expect_refusal receipt-bench-tests-19 "$_mw" mixed_receipt
	_mutants=$((_mutants + 1))

	_mw=$(mutant_world receipt-selection-missing)
	_sel=$_mw/evidence/commands-$_run_stamp/selection-ordinary.log
	grep -vx 'TestInputLimitsLarge' "$_sel" >"$_mw/sel" && mv "$_mw/sel" "$_sel"
	chmod 0600 "$_sel"
	_sel_sha=$(sha "$_sel")
	_sel_bytes=$(wc -c <"$_sel" | tr -d ' ')
	_sel_tests=$(grep -c '^Test' "$_sel" || :)
	mutant_receipt "$_mw" --arg sha "$_sel_sha" --argjson bytes "$_sel_bytes" --argjson tests "$_sel_tests" \
		'.steps |= map(if .id == "selection-ordinary" then .output_sha256 = $sha | .output_bytes = $bytes | .tests = $tests else . end)'
	expect_refusal receipt-selection-missing "$_mw" incomplete_receipt
	_mutants=$((_mutants + 1))

	_mw=$(mutant_world receipt-command-inputs)
	_ci_file=$_mw/evidence/commands-$_run_stamp/command-inputs.json
	jq '.inputs[0].sha256 = ("f" * 64)' "$_ci_file" >"$_mw/ci" && mv "$_mw/ci" "$_ci_file"
	chmod 0600 "$_ci_file"
	mutant_receipt "$_mw" --arg sha "$(sha "$_ci_file")" '.command_inputs_sha256 = $sha'
	expect_refusal receipt-command-inputs "$_mw" stale_evidence
	_mutants=$((_mutants + 1))

	# The originals survive every mutant byte-for-byte and still verify green.
	: >"$TMP/survival.after"
	for _leaf in "$_evid_base/commands-$_run_stamp" "$_evid_base/$_run_stamp" "$_data_base/$_run_stamp"; do
		find "$_leaf" -type f -exec sha256sum {} + >>"$TMP/survival.after"
	done
	LC_ALL=C sort -o "$TMP/survival.after" "$TMP/survival.after"
	if ! cmp -s "$TMP/survival.before" "$TMP/survival.after"; then
		fail_control "self-check survival" "the original evidence changed under the mutants"
		fail_verdict
	fi
	: >"$_counter"
	_status=0
	verify_world "$_evid_base" "$_data_base" >"$TMP/self-check-survival.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] || ! grep -q '^CLOSURE-COMMANDS-PASS targets=5 ' "$TMP/self-check-survival.out" || [ -s "$_counter" ]; then
		fail_control "self-check survival" "exit $_status: $(awk 'END { print }' "$TMP/self-check-survival.out")"
		fail_verdict
	fi
	pass "self-check survival: the original evidence is byte-identical and verifies again with zero action calls"

	# ---- execution-only env scoping: absent, declared and non-1 worlds -----
	# The healthy world above is the absent-declaration world; its non-bench
	# receipts are the byte-identity baseline for the declared and non-1 worlds.
	mkdir -p "$_seam/nonbench.absent"
	for _id in test lint build selection-ordinary selection-race fixtures-record replay; do
		cp "$_evid_base/commands-$_run_stamp/$_id.log" "$_seam/nonbench.absent/$_id.log"
		cp "$_evid_base/commands-$_run_stamp/$_id.status.json" "$_seam/nonbench.absent/$_id.status.json"
	done
	jq '.steps[:7]' "$_evid_base/commands-$_run_stamp/receipt.json" >"$_seam/nonbench.absent/steps.json"
	jq '.steps[7].argv' "$_evid_base/commands-$_run_stamp/receipt.json" | sed "s|$_data_base|DATA|g" >"$_seam/nonbench.absent/bench-argv.json"
	if [ "$(wc -l <"$_seam/envlog.absent" | tr -d ' ')" != 8 ] ||
		[ "$(grep -vc UNSET "$_seam/envlog.absent" || :)" != 0 ]; then
		fail_control "execution-only absent world" "the absent world did not run every step with the declaration unset"
		fail_verdict
	fi
	if [ -e "$_data_base/$_run_stamp/execution-only.json" ]; then
		fail_control "execution-only absent world" "the absent world published an execution-only declaration"
		fail_verdict
	fi
	pass "execution-only absent world: every step saw the declaration unset and no execution-only.json was published"

	# expect_nonbench_identical EVID DATA: the seven non-bench logs, statuses and
	# receipt entries must equal the absent world exactly; the bench argv must
	# match once each world's data base is normalized to the same token.
	expect_nonbench_identical() {
		_eni=$1
		for _id in test lint build selection-ordinary selection-race fixtures-record replay; do
			cmp -s "$_eni/commands-$_run_stamp/$_id.log" "$_seam/nonbench.absent/$_id.log" ||
				{ fail_control "execution-only receipts" "$_id.log differs from the absent world"; return 1; }
			cmp -s "$_eni/commands-$_run_stamp/$_id.status.json" "$_seam/nonbench.absent/$_id.status.json" ||
				{ fail_control "execution-only receipts" "$_id.status.json differs from the absent world"; return 1; }
		done
		jq '.steps[:7]' "$_eni/commands-$_run_stamp/receipt.json" >"$TMP/nonbench.steps"
		cmp -s "$TMP/nonbench.steps" "$_seam/nonbench.absent/steps.json" ||
			{ fail_control "execution-only receipts" "the non-bench receipt entries differ from the absent world"; return 1; }
		jq '.steps[7].argv' "$_eni/commands-$_run_stamp/receipt.json" | sed "s|$2|DATA|g" >"$TMP/nonbench.bench-argv"
		cmp -s "$TMP/nonbench.bench-argv" "$_seam/nonbench.absent/bench-argv.json" ||
			{ fail_control "execution-only receipts" "the bench argv differs from the absent world"; return 1; }
		return 0
	}

	# The declared (=1) world: only the bench step carries the declaration.
	_world_evid=$_seam/world-declared/evidence
	_world_data=$_seam/world-declared/data
	_world_envlog=$_seam/envlog.declared
	_world_exec=1
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	: >"$_counter"
	_status=0
	_acquire --acquire >"$TMP/self-check-declared.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] || ! grep -q '^CLOSURE-COMMANDS-PASS targets=5 ' "$TMP/self-check-declared.out"; then
		grep '^FAIL:' "$TMP/self-check-declared.out" >&2 || :
		fail_control "execution-only declared world" "exit $_status: $(awk 'END { print }' "$TMP/self-check-declared.out")"
		fail_verdict
	fi
	if [ "$(wc -l <"$_seam/envlog.declared" | tr -d ' ')" != 8 ] ||
		[ "$(head -n 7 "$_seam/envlog.declared" | grep -vc UNSET || :)" != 0 ] ||
		[ "$(tail -n 1 "$_seam/envlog.declared")" != 1 ]; then
		fail_control "execution-only declared world" "the declaration did not reach the bench step alone as exactly 1"
		fail_verdict
	fi
	_eo=$_world_data/$_run_stamp/execution-only.json
	if [ ! -f "$_eo" ] || [ "$(stat -c '%a' "$_eo")" != 644 ] ||
		! jq -e --arg run "$_run_stamp" --arg image "$_img" --arg inputs "$_ci" '
			.declaration == "execution-only" and .window == "non-reserved" and .budget_valid == false and
			.run == $run and .image == $image and .inputs == $inputs and .protocol == "closure-v1"
		' "$_eo" >/dev/null; then
		fail_control "execution-only declared world" "the bench step did not publish the fixed execution-only declaration"
		fail_verdict
	fi
	if [ "$(grep -c '^dev-run: bench_mode execution-only window=non-reserved budget_valid=false$' "$_world_evid/commands-$_run_stamp/bench.log" || :)" != 1 ]; then
		fail_control "execution-only declared world" "the bench log does not carry the execution-only mode line"
		fail_verdict
	fi
	expect_nonbench_identical "$_world_evid" "$_world_data" || fail_verdict
	: >"$_counter"
	_status=0
	verify_world "$_world_evid" "$_world_data" >"$TMP/self-check-declared-verify.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] || ! grep -q '^CLOSURE-COMMANDS-PASS targets=5 ' "$TMP/self-check-declared-verify.out" || [ -s "$_counter" ]; then
		fail_control "execution-only declared world" "the default verifier did not consume the declared receipt read-only: exit $_status: $(awk '/^CLOSURE-COMMANDS-REFUSED/{print; exit}' "$TMP/self-check-declared-verify.out")"
		fail_verdict
	fi
	pass "execution-only declared world: only the bench step saw exactly 1, published the declaration, and the non-bench receipts are byte-identical"

	# The non-1 (=2) world: exact pass-through, runner refusal, no declaration.
	_world_evid=$_seam/world-non1/evidence
	_world_data=$_seam/world-non1/data
	_world_envlog=$_seam/envlog.non1
	_world_exec=2
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	: >"$_counter"
	_status=0
	_acquire --acquire >"$TMP/self-check-non1.out" 2>&1 || _status=$?
	if [ "$_status" != 1 ] || ! grep -q '^CLOSURE-COMMANDS-FAIL ' "$TMP/self-check-non1.out"; then
		fail_control "execution-only non-1 world" "exit $_status: $(awk 'END { print }' "$TMP/self-check-non1.out")"
		fail_verdict
	fi
	if [ "$(wc -l <"$_seam/envlog.non1" | tr -d ' ')" != 8 ] ||
		[ "$(head -n 7 "$_seam/envlog.non1" | grep -vc UNSET || :)" != 0 ] ||
		[ "$(tail -n 1 "$_seam/envlog.non1")" != 2 ]; then
		fail_control "execution-only non-1 world" "the bench step did not see exactly 2 pass-through"
		fail_verdict
	fi
	if ! grep -q '^dev-run: bench_invalid side=execution_only$' "$_world_evid/commands-$_run_stamp/bench.log" ||
		[ "$(jq -r '.producer_exit' "$_world_evid/commands-$_run_stamp/bench.status.json")" != 125 ]; then
		fail_control "execution-only non-1 world" "the bench step did not refuse the non-1 declaration at exit 125"
		fail_verdict
	fi
	if [ -e "$_world_data/$_run_stamp/execution-only.json" ]; then
		fail_control "execution-only non-1 world" "a refused non-1 declaration published execution-only.json"
		fail_verdict
	fi
	for _id in test lint build selection-ordinary selection-race fixtures-record replay; do
		cmp -s "$_world_evid/commands-$_run_stamp/$_id.log" "$_seam/nonbench.absent/$_id.log" ||
			{ fail_control "execution-only non-1 world" "$_id.log differs from the absent world"; fail_verdict; }
		cmp -s "$_world_evid/commands-$_run_stamp/$_id.status.json" "$_seam/nonbench.absent/$_id.status.json" ||
			{ fail_control "execution-only non-1 world" "$_id.status.json differs from the absent world"; fail_verdict; }
	done
	pass "execution-only non-1 world: the bench step saw exactly 2, refused bench_invalid side=execution_only at exit 125 and published no declaration"

	# ---- execution-only owner mutants: each must break its world's pin -----
	cp "$_repo/scripts/closure-commands-test.sh" "$_seam/owner.pristine"
	# owner_mutant NAME SED_EXPR: one perturbed owner copy swapped into the
	# disposable repo; the caller restores the pristine owner after the run.
	owner_mutant() {
		sed "$2" "$_seam/owner.pristine" >"$_seam/mutant-owner.sh"
		if cmp -s "$_seam/mutant-owner.sh" "$_seam/owner.pristine"; then
			fail_control "execution-only mutant $1" "the perturbation did not apply"
			fail_verdict
		fi
		cp "$_seam/mutant-owner.sh" "$_repo/scripts/closure-commands-test.sh"
	}

	# Synthesize-when-absent: an absent declaration becomes a fabricated 1.
	owner_mutant synthesize-when-absent 's/EXECUTION_ONLY_DECLARED=${BOXSET_BENCH_EXECUTION_ONLY:-}/EXECUTION_ONLY_DECLARED=${BOXSET_BENCH_EXECUTION_ONLY:-1}/'
	_world_evid=$_seam/mutant-synthesize/evidence
	_world_data=$_seam/mutant-synthesize/data
	_world_envlog=$_seam/envlog.mutant-synthesize
	_world_exec=
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	_status=0
	_acquire --acquire >"$TMP/mutant-synthesize.out" 2>&1 || _status=$?
	cp "$_seam/owner.pristine" "$_repo/scripts/closure-commands-test.sh"
	if [ "$_status" != 0 ] || [ ! -f "$_world_data/$_run_stamp/execution-only.json" ] ||
		[ "$(tail -n 1 "$_seam/envlog.mutant-synthesize")" != 1 ]; then
		fail_control "execution-only mutant synthesize-when-absent" "the synthesizing owner did not reach the bench step with a fabricated 1"
		fail_verdict
	fi
	pass "execution-only mutant synthesize-when-absent is RED: an absent declaration became a published execution-only.json with bench env 1"
	_mutants=$((_mutants + 1))

	# Coerce-to-1: a declared 2 becomes a published 1 with no refusal.
	owner_mutant coerce-to-1 's/BOXSET_BENCH_EXECUTION_ONLY=$EXECUTION_ONLY_DECLARED/BOXSET_BENCH_EXECUTION_ONLY=1/'
	_world_evid=$_seam/mutant-coerce/evidence
	_world_data=$_seam/mutant-coerce/data
	_world_envlog=$_seam/envlog.mutant-coerce
	_world_exec=2
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	_status=0
	_acquire --acquire >"$TMP/mutant-coerce.out" 2>&1 || _status=$?
	cp "$_seam/owner.pristine" "$_repo/scripts/closure-commands-test.sh"
	if [ "$_status" != 0 ] || [ ! -f "$_world_data/$_run_stamp/execution-only.json" ] ||
		[ "$(tail -n 1 "$_seam/envlog.mutant-coerce")" != 1 ] ||
		grep -q '^dev-run: bench_invalid side=execution_only$' "$_world_evid/commands-$_run_stamp/bench.log"; then
		fail_control "execution-only mutant coerce-to-1" "the coercing owner did not turn the non-1 world into a published 1"
		fail_verdict
	fi
	pass "execution-only mutant coerce-to-1 is RED: a declared 2 became bench env 1 with a published declaration and no refusal"
	_mutants=$((_mutants + 1))

	# Non-bench leak: the declaration stays exported into the non-bench steps.
	owner_mutant non-bench-leak '/^unset BOXSET_BENCH_EXECUTION_ONLY$/d'
	_world_evid=$_seam/mutant-leak/evidence
	_world_data=$_seam/mutant-leak/data
	_world_envlog=$_seam/envlog.mutant-leak
	_world_exec=1
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	_status=0
	_acquire --acquire >"$TMP/mutant-leak.out" 2>&1 || _status=$?
	cp "$_seam/owner.pristine" "$_repo/scripts/closure-commands-test.sh"
	if [ "$_status" != 1 ] || ! grep -q '^CLOSURE-COMMANDS-PARTIAL bench=skipped failed=6 ' "$TMP/mutant-leak.out"; then
		fail_control "execution-only mutant non-bench-leak" "exit $_status: $(awk 'END { print }' "$TMP/mutant-leak.out")"
		fail_verdict
	fi
	if [ "$(wc -l <"$_seam/envlog.mutant-leak" | tr -d ' ')" != 7 ] ||
		[ "$(grep -vc 1 "$_seam/envlog.mutant-leak" || :)" != 0 ] ||
		! grep -q '^dev-run: bench_invalid side=execution_only$' "$_world_evid/commands-$_run_stamp/test.log"; then
		fail_control "execution-only mutant non-bench-leak" "the leak did not reach the non-bench steps before make bench"
		fail_verdict
	fi
	pass "execution-only mutant non-bench-leak is RED: the leaked declaration refused six non-bench steps before make bench"
	_mutants=$((_mutants + 1))
	_world_exec=

	# Seam deadline revert: the ordinary test child's identity drops to the 600 s
	# default; the per-child deadline control must refuse the acquire. The acquire
	# worlds share the materialized stub, so perturb the seam bytes directly.
	cp "$_seam/physical" "$_seam/physical.pristine"
	sed '0,/^\t_identity 2700$/s//\t_identity 600/' "$_seam/physical.pristine" >"$_seam/physical"
	if cmp -s "$_seam/physical" "$_seam/physical.pristine"; then
		fail_control "seam mutant ordinary-deadline-revert" "the perturbation did not apply"
		fail_verdict
	fi
	_world_evid=$_seam/mutant-deadline/evidence
	_world_data=$_seam/mutant-deadline/data
	_world_envlog=$_seam/envlog.mutant-deadline
	_world_exec=
	mkdir -p "$_world_evid" "$_world_data"
	cp -a "$_data_base/$_input_stamp" "$_world_data/$_input_stamp"
	_status=0
	_acquire --acquire >"$TMP/mutant-deadline.out" 2>&1 || _status=$?
	cp "$_seam/physical.pristine" "$_seam/physical"
	if [ "$_status" != 1 ] || ! grep -q '^CLOSURE-COMMANDS-PARTIAL bench=skipped failed=1 ' "$TMP/mutant-deadline.out" ||
		! grep -q '^FAIL: test deadlines: ' "$TMP/mutant-deadline.out"; then
		fail_control "seam mutant ordinary-deadline-revert" "exit $_status: $(awk 'END { print }' "$TMP/mutant-deadline.out")"
		fail_verdict
	fi
	_first=$(awk '/^dev-run: /{for (i = 1; i <= NF; i++) if ($i ~ /^timeout=/) { print $i; exit } }' "$_world_evid/commands-$_run_stamp/test.log")
	if [ "$_first" != timeout=600s ]; then
		fail_control "seam mutant ordinary-deadline-revert" "the reverted seam did not emit the 600 s ordinary identity"
		fail_verdict
	fi
	pass "seam mutant ordinary-deadline-revert is RED: $(awk '/^FAIL: test deadlines: /{print; exit}' "$TMP/mutant-deadline.out")"
	_mutants=$((_mutants + 1))

	# ---- the actual runner terminal sequence through forward_reason --------
	# The seam terminal is a fixture; this probe drives the actual runner
	# producer functions against the real helper, so the generation expectation
	# binds the real sole-finalization shape instead of the seam's bytes.
	if ! timeout --kill-after=10s 600s docker build --file deploy/dev/Dockerfile --target host-redact \
		--output "type=local,dest=$_seam/redact" . >"$_seam/redact.log" 2>&1 </dev/null; then
		fail_control "closure self-check" "the host-redact helper build failed"
		fail_verdict
	fi
	_rs_r=$_seam/redact/redact
	[ -x "$_rs_r" ] || { fail_control "closure self-check" "no host-redact helper binary"; fail_verdict; }
	retain_extract() {
		_rx_out=$1 _rx_src=$2
		shift 2
		: >"$_rx_out" || return 1
		for _rx_name in "$@"; do
			[ "$(grep -c "^$_rx_name() {" "$_rx_src")" = 1 ] || return 1
			awk -v name="$_rx_name" '
				substr($0, 1, length(name) + 4) == name "() {" { on = 1 }
				on { print }
				on && $0 == "}" { exit }
			' "$_rx_src" >>"$_rx_out" || return 1
		done
	}
	_rs=$TMP/real-sequence
	mkdir -p "$_rs/docs/spikes/diagnostics" ||
		{ fail_control "closure self-check" "cannot stage the real-sequence world"; fail_verdict; }
	mkdir -m 0700 "$_rs/docs/spikes/diagnostics/$_run_stamp" ||
		{ fail_control "closure self-check" "cannot create the real-sequence diagnostic root"; fail_verdict; }
	retain_extract "$_rs/functions.sh" "$REPO/scripts/dev-run.sh" \
		bench_retain_failed bench_retain_event bench_journal bench_retain_terminal bench_cleanup_allowed bench_success_cleanup ||
		{ fail_control "closure self-check" "cannot extract the runner producer functions"; fail_verdict; }
	[ "$(grep -c '^bench_.*() {' "$_rs/functions.sh")" = 6 ] ||
		{ fail_control "closure self-check" "the runner function extraction is incomplete"; fail_verdict; }
	_rs_proto=$(printf '%s' closure-v1 | sha256sum | cut -d' ' -f1)
	_rs_fix=$(printf '%s' closure-fixture-v1 | sha256sum | cut -d' ' -f1)
	_rs_build=$(printf '%s:%s' "$_img" "$_ci" | sha256sum | cut -d' ' -f1)
	_rs_ctx='{"run":"'"$_run_stamp"'","attempt":"'"$_attempt"'","image":"'"$_img"'","inputs":"'"$_ci"'","protocol":"'"$_rs_proto"'","fixture":"'"$_rs_fix"'","build":"'"$_rs_build"'"}'
	_rs_ctx=$(printf '%s' "$_rs_ctx" | sed 's/["\\]/\\&/g') ||
		{ fail_control "closure self-check real sequence" "cannot escape the original context"; fail_verdict; }
	if ! (
		cd "$_rs" || exit 1
		set +u
		BOXSET_BENCH_ORIGINAL_CONTEXT7='["'"$_rs_ctx"'",null]'
		BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
		export BOXSET_BENCH_ORIGINAL_CONTEXT7 BOXSET_BENCH_ORIGINAL_BUDGET_CS
		timeout 5 "$_rs_r" -bench-retain init -dir "docs/spikes/diagnostics/$_run_stamp" \
			-run "$_run_stamp" -attempt "$_attempt" -image "$_img" -inputs "$_ci" \
			-protocol "$_rs_proto" -fixture "$_rs_fix" -build "$_rs_build" || exit 1
		. "$_rs/functions.sh"
		R=$_rs_r RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/$_run_stamp \
			RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0 CHILD=0
		export R RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN RET_TERMINAL CHILD
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		[ "$(jq -r '.state' "$RET_DIR/terminal.json")" = in_flight ] || exit 9
		[ "$(jq -r '.generation' "$RET_DIR/terminal.json")" = 0 ] || exit 9
		bench_success_cleanup || exit 1
		[ "$(jq -r '.state' "$RET_DIR/terminal.json")" = complete ] || exit 9
		[ "$(jq -r '.generation' "$RET_DIR/terminal.json")" = 1 ] || exit 9
	); then
		fail_control "closure self-check real sequence" "the actual runner did not finalize complete at generation 1"
		fail_verdict
	fi
	pass "self-check real sequence: init gen0 in_flight, diagnostic event, success cleanup, complete gen1 through the actual runner functions"
	cp "$_evid_base/commands-$_run_stamp/bench.log" "$_rs/bench.log" ||
		{ fail_control "closure self-check real sequence" "cannot stage the original bench log"; fail_verdict; }
	_rs_reason=$(forward_reason "$_rs/bench.log" "$_run_stamp" "$_rs/docs/spikes/diagnostics/$_run_stamp" \
		"$_data_base/$_input_stamp/inputs.json" "$_evid_base/commands-$_run_stamp/header.json" "$_ready")
	if [ -n "$_rs_reason" ]; then
		fail_control "closure self-check real sequence" "forward_reason refuses the actual terminal: $_rs_reason"
		fail_verdict
	fi
	pass "self-check real sequence: forward_reason accepts the actual generation-1 terminal"
	mkdir -p "$_rs/gen2" ||
		{ fail_control "closure self-check real sequence" "cannot stage the generation-2 candidate"; fail_verdict; }
	cp "$_rs/docs/spikes/diagnostics/$_run_stamp/identity.json" "$_rs/gen2/identity.json" ||
		{ fail_control "closure self-check real sequence" "cannot copy the real identity"; fail_verdict; }
	jq '.generation = 2' "$_rs/docs/spikes/diagnostics/$_run_stamp/terminal.json" >"$_rs/gen2/terminal.json" ||
		{ fail_control "closure self-check real sequence" "cannot encode the generation-2 terminal"; fail_verdict; }
	_rs_reason=$(forward_reason "$_rs/bench.log" "$_run_stamp" "$_rs/gen2" \
		"$_data_base/$_input_stamp/inputs.json" "$_evid_base/commands-$_run_stamp/header.json" "$_ready")
	if [ "$_rs_reason" != runner_terminal ]; then
		fail_control "closure self-check real sequence" "a generation-2 complete terminal is not refused as runner_terminal: ${_rs_reason:-accepted}"
		fail_verdict
	fi
	pass "self-check real sequence: forward_reason refuses a generation-2 complete terminal as runner_terminal"

	# ---- unknown producer exit: the truthful pending relation survives -----
	# The producer subshell dies before writing its rc file. The synced
	# in_flight -1 -1 relation must stay pending and the step must FAIL; a
	# fabricated complete terminal would destroy the truthful unknown.
	rm -f "$TMP/unknown-producer.producer"
	if (
		EVID=$_seam/unknown-producer
		mkdir -m 0700 "$EVID" || exit 1
		CONTROL_LOG=$EVID/host-controls.log
		: >"$CONTROL_LOG"
		FAILED=0
		CONTROLS=0
		step_run unknown-producer sh -c 'kill -9 "$PPID"'
		[ "$FAILED" = 1 ] || exit 1
		grep -q '^FAIL: unknown-producer: the producer exit is unknown$' "$CONTROL_LOG" || exit 1
		[ "$(jq -r '.phase' "$EVID/unknown-producer.status.json")" = in_flight ] || exit 1
		[ "$(jq -r '.producer_exit' "$EVID/unknown-producer.status.json")" = -1 ] || exit 1
		[ "$(jq -r '.sink_exit' "$EVID/unknown-producer.status.json")" = -1 ] || exit 1
	); then
		pass "self-check unknown producer: the pending in_flight -1 -1 relation survives with a FAIL verdict"
	else
		fail_control "self-check unknown producer" "the unknown exit did not keep the truthful pending relation"
		fail_verdict
	fi

	# ---- missing expectations: the default path is NOT-RUN, exit 2 ---------
	: >"$_counter"
	_status=0
	(
		cd "$REPO" || exit 2
		unset RUN PREPARED_INPUT_RUN CPUSET BOXSET_BENCH_CONFIG BOXSET_CLOSURE_COMMAND_ORIGIN BOXSET_CLOSURE_INPUTS_SHA256
		CLOSURE_COMMANDS_TEST_SEAM=$_seam \
			CLOSURE_COMMANDS_TEST_COUNTER=$_counter \
			CLOSURE_COMMANDS_TEST_EVIDENCE_BASE=$_evid_base \
			CLOSURE_COMMANDS_TEST_DATA_BASE=$_data_base \
			sh scripts/closure-commands-test.sh
	) >"$TMP/self-check-notrun.out" 2>&1 || _status=$?
	if [ "$_status" != 2 ] || ! grep -q '^CLOSURE-COMMANDS-NOT-RUN bench=PREPARED_INPUT_RUN$' "$TMP/self-check-notrun.out"; then
		fail_control "self-check missing expectations" "exit $_status: $(awk 'END { print }' "$TMP/self-check-notrun.out")"
		fail_verdict
	fi
	if [ -s "$_counter" ]; then
		fail_control "self-check missing expectations" "the NOT-RUN path executed $(wc -l <"$_counter" | tr -d ' ') accepted commands"
		fail_verdict
	fi
	pass "self-check missing expectations: the default path is NOT-RUN exit 2 with zero action calls"
	if [ "$FAILED" -ne 0 ]; then
		fail_verdict
	fi

	printf 'CLOSURE-COMMANDS-SELF-CHECK-PASS targets=5 controls=%s mutants=%s actions=0 receipt=sha256:%s\n' \
		"$CONTROLS" "$_mutants" "$_receipt_digest"
	exit 0
}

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
elif [ -z "${BOXSET_CLOSURE_COMMAND_ORIGIN:-}" ]; then
	NOTRUN=origin
elif [ -z "${BOXSET_CLOSURE_INPUTS_SHA256:-}" ]; then
	NOTRUN=ready_digest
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

if [ "$MODE" = self-check ]; then
	self_check
fi
if [ "$MODE" = default ]; then
	default_verify
fi
if [ -n "$NOTRUN" ]; then
	printf 'CLOSURE-COMMANDS-NOT-RUN bench=%s\n' "$NOTRUN"
	exit 2
fi

# ---- the actual targets in the pinned private environment ----------------

# The command evidence root is exclusive, private and outside RUN/work/runner
# scratch; it is created and synced before the first target, never reused.
_run_leaf=${RUN##*/}
_input_leaf=${PREPARED_INPUT_RUN##*/}
valid_run_leaf "$_run_leaf" || refuse run_shape
valid_run_leaf "$_input_leaf" || refuse input_run_shape
[ "$_run_leaf" != "$_input_leaf" ] || refuse same_runs
lower_hex "$BOXSET_CLOSURE_COMMAND_ORIGIN" 32 || refuse origin_shape
lower_hex "$BOXSET_CLOSURE_INPUTS_SHA256" 64 || refuse ready_shape
_source_inputs=$(sha "$PREPARED_INPUT_RUN/inputs.json")
[ "$_source_inputs" = "$BOXSET_CLOSURE_INPUTS_SHA256" ] || refuse ready_digest_mismatch
mkdir -p -m 0700 "$EVIDENCE_BASE" 2>/dev/null || :
EVID=$EVIDENCE_BASE/commands-$_run_leaf
if [ -e "$EVID" ]; then
	fail_control "closure evidence" "$EVID already exists; a receipt root is never reused"
	fail_verdict
fi
mkdir -m 0700 "$EVID" || { fail_control "closure evidence" "cannot create $EVID"; fail_verdict; }
sync -- "$EVID" || { fail_control "closure evidence" "cannot sync $EVID"; fail_verdict; }

step_run test target_run make test
emit_identities make-test "$EVID/test.log"
if [ "$FAILED" -eq 0 ]; then
	PACKAGES=$(grep -c '^ok[[:space:]]' "$EVID/test.log" || :)
	_invocations=$(grep -cE '^dev-run: image=sha256:[0-9a-f]+ inputs=[0-9a-f]+ timeout=[0-9]+s container=boxset-dev-run-[[:alnum:]]+ log=none$' "$EVID/test.log" || :)
	_bun=$(awk '{ gsub(/\033\[[0-9;]*m/, "") } /^ *Tests[[:space:]]+[0-9]+ passed/ { print; exit }' "$EVID/test.log" || :)
	if [ "${PACKAGES:-0}" -lt 1 ]; then
		fail_control "make test" "no package reported ok"
	elif grep -q '^FAIL' "$EVID/test.log"; then
		fail_control "make test" "a package or test failed"
	elif [ -z "$_bun" ]; then
		fail_control "make test" "no Bun test summary"
	elif [ "${_invocations:-0}" != 3 ]; then
		fail_control "make test" "the pinned private runner ran ${_invocations:-0} invocations, want 3"
	else
		BUN_TESTS=$(printf '%s' "$_bun" | awk '{ print $2 }')
		pass "make test ran $PACKAGES packages in 3 pinned invocations and $BUN_TESTS Bun tests: ordinary, native race over ./internal/... ./cmd/... ./deploy/dev/redact/..., Bun"
	fi
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines test 2700 2700 600
fi

step_run lint target_run make lint
emit_identities make-lint "$EVID/lint.log"
if [ "$FAILED" -eq 0 ] && ! grep -Eq '^dev-run: image=sha256:[0-9a-f]+ inputs=' "$EVID/lint.log"; then
	fail_control "make lint" "the pinned private runner did not run it"
elif [ "$FAILED" -eq 0 ]; then
	pass "make lint ran with explicit CGO_ENABLED=0"
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines lint 1800
fi

step_run build target_run make build
if [ "$FAILED" -eq 0 ]; then
	if [ ! -s bin/boxset ]; then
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
fi

step_run selection-ordinary target_run scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -list '.*' ./internal/ingest ./internal/parse
step_run selection-race target_run scripts/dev-run.sh -- env CGO_ENABLED=1 go test -race -count=1 -list '.*' ./internal/ingest ./internal/parse
if [ "$FAILED" -eq 0 ]; then
	_ordinary=$(grep -c '^Test' "$EVID/selection-ordinary.log" || :)
	_race=$(grep -c '^Test' "$EVID/selection-race.log" || :)
	if ! grep -qx 'TestInputLimits' "$EVID/selection-ordinary.log" ||
		! grep -qx 'TestInputLimitsLarge' "$EVID/selection-ordinary.log" ||
		! grep -qx 'TestBodyGzipBomb' "$EVID/selection-ordinary.log" ||
		! grep -qx 'TestRejectHeapBounded' "$EVID/selection-ordinary.log" ||
		! grep -qx 'TestSharedParserIsConcurrencySafe' "$EVID/selection-ordinary.log"; then
		fail_control "ordinary selection" "the ordinary run does not build every retained test"
	elif ! grep -qx 'TestInputLimits' "$EVID/selection-race.log"; then
		fail_control "small ingest selection" "the race run does not build TestInputLimits"
	elif grep -Eqx 'TestInputLimitsLarge|TestBodyGzipBomb|TestRejectHeapBounded|TestSharedParserIsConcurrencySafe' "$EVID/selection-race.log"; then
		fail_control "race exclusion" "a whole-limit or wall-clock test is built for the race run"
	elif [ "${_race:-0}" -ge "${_ordinary:-0}" ]; then
		fail_control "race exclusion" "race selected $_race of $_ordinary tests"
	else
		pass "selection is $_race of $_ordinary tests over ingest and parse: whole-limit and wall-clock bodies stay ordinary-only"
	fi
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines selection-ordinary 600
	step_deadlines selection-race 600
fi

cp internal/outbound/testdata/fixtures/outbound-contract/exchanges.json "$TMP/exchanges.before"
step_run fixtures-record target_run make fixtures-record SET=outbound-contract
emit_identities make-fixtures-record "$EVID/fixtures-record.log"
if [ "$FAILED" -eq 0 ]; then
	if ! grep -Eq '^FIXTURE-RECORD set=outbound-contract exchanges=[1-9][0-9]* provenance=synthetic redistribution=repository-tests-only$' "$EVID/fixtures-record.log"; then
		fail_control "make fixtures-record" "no complete recorder result"
	elif ! cmp -s "$TMP/exchanges.before" internal/outbound/testdata/fixtures/outbound-contract/exchanges.json; then
		fail_control "make fixtures-record" "the committed exchange file changed"
	else
		pass "make fixtures-record reproduced the committed synthetic exchange file byte-for-byte"
	fi
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines fixtures-record 600
fi

step_run replay target_run scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 ./internal/fixture/... ./internal/outbound/...
emit_identities offline-replay "$EVID/replay.log"
_replayed=$(grep -c '^ok[[:space:]]' "$EVID/replay.log" || :)
if [ "$FAILED" -eq 0 ]; then
	if [ "${_replayed:-0}" -lt 1 ]; then
		fail_control "offline fixture replay" "no package reported ok"
	elif grep -q '^FAIL' "$EVID/replay.log"; then
		fail_control "offline fixture replay" "a package or test failed"
	else
		pass "the committed fixture set replays offline in $_replayed packages"
	fi
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines replay 600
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
	if [ -n "$EXECUTION_ONLY_DECLARED" ]; then
		BOXSET_BENCH_EXECUTION_ONLY=$EXECUTION_ONLY_DECLARED
		export BOXSET_BENCH_EXECUTION_ONLY
	fi
	target_run make bench CPUSET="$CPUSET" RUN="$RUN" MODE=aa INPUT_RUN="$INPUT_RUN"
)

_before_inputs=$(sha "$PREPARED_INPUT_RUN/inputs.json")
_before_head=$(sha "$PREPARED_INPUT_RUN/samples/head.bin")
step_run bench bench_consumer
emit_identities make-bench "$EVID/bench.log"
_after_inputs=$(sha "$PREPARED_INPUT_RUN/inputs.json")
_after_head=$(sha "$PREPARED_INPUT_RUN/samples/head.bin")
if [ "$FAILED" -eq 0 ]; then
	if [ "$(grep -c '^CLOSURE-RUN-COMPLETE ' "$EVID/bench.log" || :)" != 1 ]; then
		fail_control "make bench" "not exactly one completed series"
	elif ! grep -Eq '^CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 ' "$EVID/bench.log"; then
		fail_control "make bench" "the complete fixed twenty-execution aa series did not run"
	elif ! [ -s "$RUN/samples/samples.jsonl" ]; then
		fail_control "make bench" "no samples.jsonl"
	elif [ "$_before_inputs" != "$_after_inputs" ] || [ "$_before_head" != "$_after_head" ]; then
		fail_control "make bench bundle identity" "the prepared bundle changed"
	elif ! head -n 1 "$RUN/samples/samples.jsonl" |
		jq -e --arg run "$_run_leaf" --arg inputs "$_before_inputs" \
			'.type == "header" and .mode == "aa" and .run == $run and .source_inputs == $inputs' >/dev/null; then
		fail_control "make bench bundle identity" "the header does not bind the prepared manifest byte-for-byte"
	else
		pass "make bench ran the prepared bundle unchanged: $RUN bound to sha256=$_before_inputs"
	fi
fi

if [ "$FAILED" -eq 0 ]; then
	step_deadlines bench 3600
fi

if [ "$FAILED" -ne 0 ]; then
	fail_verdict
fi

# ---- forward custody: the runner marker, terminal and header agree -------

head -n 1 "$RUN/samples/samples.jsonl" >"$TMP/header.json" ||
	{ fail_control "closure evidence" "no run header"; fail_verdict; }
_fr_reason=$(forward_reason "$EVID/bench.log" "$_run_leaf" "$EVIDENCE_BASE/$_run_leaf" \
	"$PREPARED_INPUT_RUN/inputs.json" "$TMP/header.json" "$_source_inputs")
if [ -n "$_fr_reason" ]; then
	fail_control "make bench forward custody" "the original observations refuse: $_fr_reason"
	fail_verdict
fi
pass "the forward runner marker, retained terminal and header bind one healthy completion"

# ---- retain the original evidence and encode the receipt -----------------

cp -- "$PREPARED_INPUT_RUN/inputs.json" "$EVID/inputs.json" ||
	{ fail_control "closure evidence" "cannot stage inputs.json"; fail_verdict; }
chmod 0600 "$EVID/inputs.json"
[ "$(wc -c <"$EVID/inputs.json" | tr -d ' ')" -le 1048576 ] ||
	{ fail_control "closure evidence" "inputs.json exceeds 1 MiB"; fail_verdict; }
command_inputs_inventory "$INPUT_BASE" >"$EVID/command-inputs.json" ||
	{ fail_control "closure evidence" "cannot inventory the command inputs"; fail_verdict; }
chmod 0600 "$EVID/command-inputs.json"
[ "$(wc -c <"$EVID/command-inputs.json" | tr -d ' ')" -le 1048576 ] ||
	{ fail_control "closure evidence" "command-inputs.json exceeds 1 MiB"; fail_verdict; }
cp -- "$TMP/header.json" "$EVID/header.json" ||
	{ fail_control "closure evidence" "cannot stage header.json"; fail_verdict; }
chmod 0600 "$EVID/header.json"
[ "$(wc -c <"$EVID/header.json" | tr -d ' ')" -le 65536 ] ||
	{ fail_control "closure evidence" "header.json exceeds 64 KiB"; fail_verdict; }
for _artifact in before during after; do
	[ -f "$RUN/$_artifact.json" ] ||
		{ fail_control "closure evidence" "the runner published no $_artifact.json"; fail_verdict; }
	cp -- "$RUN/$_artifact.json" "$EVID/$_artifact.json" ||
		{ fail_control "closure evidence" "cannot stage $_artifact.json"; fail_verdict; }
	chmod 0600 "$EVID/$_artifact.json"
	[ "$(wc -c <"$EVID/$_artifact.json" | tr -d ' ')" -le 65536 ] ||
		{ fail_control "closure evidence" "$_artifact.json exceeds 64 KiB"; fail_verdict; }
done
cp -- "$CONTROL_LOG" "$EVID/host-controls.log" ||
	{ fail_control "closure evidence" "cannot stage host-controls.log"; fail_verdict; }
chmod 0600 "$EVID/host-controls.log"
sync -- "$EVID" ||
	{ fail_control "closure evidence" "cannot sync the evidence root"; fail_verdict; }

_capture_image=$(jq -r '.capture_image // empty' "$PREPARED_INPUT_RUN/inputs.json")
_capture_inputs=$(jq -r '.capture_inputs_sha256 // empty' "$PREPARED_INPUT_RUN/inputs.json")
case $_capture_image in sha256:*) ;; *) fail_control "closure proof request" "inputs.json has no capture_image"; fail_verdict ;; esac
lower_hex "$_capture_inputs" 64 || { fail_control "closure proof request" "inputs.json has no capture_inputs_sha256"; fail_verdict; }

_selection_tests=$({ grep -c '^Test' "$EVID/selection-ordinary.log" || :; } | tr -d ' ')
_race_tests=$({ grep -c '^Test' "$EVID/selection-race.log" || :; } | tr -d ' ')
_fixture_tests=$(awk '/^FIXTURE-RECORD /{ for (i = 1; i <= NF; i++) if ($i ~ /^exchanges=/) { sub(/^exchanges=/, "", $i); print $i } }' "$EVID/fixtures-record.log")
: "${_fixture_tests:=1}"
: "${BUN_TESTS:=1}"
: >"$TMP/steps.jsonl"
step_entry() {
	id=$1 argv=$2 packages=$3 tests=$4 controls=$5 runner=$6
	_sha=$(sha "$EVID/$id.log")
	_bytes=$(wc -c <"$EVID/$id.log" | tr -d ' ')
	jq -cn --arg id "$id" --argjson argv "$argv" --argjson packages "$packages" \
		--argjson tests "$tests" --argjson controls "$controls" --argjson runner "$runner" \
		--arg leaf "$id.log" --argjson bytes "$_bytes" --arg sha "$_sha" \
		'{id:$id,argv:$argv,cwd:".",exit:0,producer_exit:0,sink_exit:0,output_leaf:$leaf,
		  output_bytes:$bytes,output_sha256:$sha,runner_invocations:$runner,
		  packages:$packages,tests:$tests,controls:$controls}' >>"$TMP/steps.jsonl" ||
		{ fail_control "closure receipt" "cannot encode $id"; fail_verdict; }
}
step_entry test "$(json_argv make test)" "$PACKAGES" "$BUN_TESTS" 0 3
step_entry lint "$(json_argv make lint)" 1 1 0 1
step_entry build "$(json_argv make build)" 1 1 0 1
step_entry selection-ordinary "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -list '.*' ./internal/ingest ./internal/parse)" 2 "${_selection_tests:-1}" 0 1
step_entry selection-race "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=1 go test -race -count=1 -list '.*' ./internal/ingest ./internal/parse)" 2 "${_race_tests:-1}" 0 1
step_entry fixtures-record "$(json_argv make fixtures-record SET=outbound-contract)" 1 "${_fixture_tests:-1}" 0 1
step_entry replay "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 ./internal/fixture/... ./internal/outbound/...)" "${_replayed:-1}" "${_replayed:-1}" 0 1
step_entry bench "$(json_argv make bench CPUSET="$CPUSET" RUN="$RUN" MODE=aa INPUT_RUN="$PREPARED_INPUT_RUN")" 1 20 1 1

_header_sha=$(sha "$EVID/header.json")
_samples_sha=$(sha "$RUN/samples/samples.jsonl")
_command_sha=$(sha "$EVID/command-inputs.json")
jq -s --arg run "$_run_leaf" --arg input_run "$_input_leaf" --arg origin "$BOXSET_CLOSURE_COMMAND_ORIGIN" \
	--arg source "$_source_inputs" --arg image "$_capture_image" --arg inputs "$_capture_inputs" \
	--arg header "$_header_sha" --arg samples "$_samples_sha" --arg command "$_command_sha" '
	{schema:1,kind:"closure-command-proof",run:$run,input_run:$input_run,origin:$origin,
	 source_inputs:$source,capture_image:$image,capture_inputs_sha256:$inputs,
	 header_sha256:$header,samples_sha256:$samples,command_inputs_sha256:$command,
	 target_count:5,healthy_actions:1,inputs_initially_unexported:true,status:"complete",steps:.}
' "$TMP/steps.jsonl" >"$EVID/receipt.json" ||
	{ fail_control "closure receipt" "cannot encode the receipt"; fail_verdict; }
chmod 0600 "$EVID/receipt.json"
[ "$(wc -c <"$EVID/receipt.json" | tr -d ' ')" -le 65536 ] ||
	{ fail_control "closure receipt" "the receipt exceeds 64 KiB"; fail_verdict; }
sync -- "$EVID/receipt.json" ||
	{ fail_control "closure receipt" "cannot sync the receipt"; fail_verdict; }

# ---- publish through the 005 codec over the two exact binds --------------

# The runner published RUN under its own umask; the command owner holds it at
# 0700 for the rooted publisher and rechecks the held identity after transport.
{ [ -d "$RUN" ] && [ ! -L "$RUN" ] && [ -O "$RUN" ]; } ||
	{ fail_control "closure command root" "RUN is not an owned directory"; fail_verdict; }
chmod 0700 "$RUN" ||
	{ fail_control "closure command root" "cannot hold RUN at 0700"; fail_verdict; }
_run_dev=$(stat -c '%d' "$RUN")
_run_ino=$(stat -c '%i' "$RUN")
[ "$(stat -c '%u' "$RUN/samples")" = "$(id -u)" ] ||
	{ fail_control "closure command root" "the samples directory is not owned"; fail_verdict; }
[ ! -e "$RUN/command-proof.json" ] && [ ! -e "$RUN/.command-proof.part" ] ||
	{ fail_control "closure command root" "RUN already holds a receipt or part"; fail_verdict; }

_request=$(jq -cn --arg run "$_run_leaf" --arg input_run "$_input_leaf" --arg origin "$BOXSET_CLOSURE_COMMAND_ORIGIN" \
	--arg source "$_source_inputs" \
	'{schema:1,operation:"publish",run:$run,input_run:$input_run,origin:$origin,source_inputs:$source}') ||
	{ fail_control "closure receipt" "cannot encode the publish request"; fail_verdict; }
printf '%s\n' "$_request" >"$TMP/publish.request"
_before_receipt=$(sha "$EVID/receipt.json")
_run_abs=$(cd -- "$RUN" && pwd -P) ||
	{ fail_control "closure command root" "cannot resolve RUN"; fail_verdict; }
if ! proof_transport publish "$EVID" "$_run_abs" "$_capture_image" "$TMP/publish.request" rw "$TMP/publish"; then
	fail_control "closure publish" "attach=$(cat "$TMP/publish.attach" 2>/dev/null || printf unavailable) terminal=$(cat "$TMP/publish.terminal" 2>/dev/null || printf unavailable) removal=$(cat "$TMP/publish.removal" 2>/dev/null || printf unavailable): $(awk 'END { print }' "$TMP/publish.err" 2>/dev/null)"
	fail_verdict
fi
_receipt_digest=$(cat "$TMP/publish.digest")
# Host rechecks after the checked transport and removal: the public receipt is
# the original bytes at a single-link 0600 owned identity, the part is gone,
# the staged receipt and the held RUN identity are unchanged.
[ -f "$RUN/command-proof.json" ] && [ ! -L "$RUN/command-proof.json" ] ||
	{ fail_control "closure publish" "no public receipt"; fail_verdict; }
[ "$(stat -c '%a %h %u' "$RUN/command-proof.json")" = "600 1 $(id -u)" ] ||
	{ fail_control "closure publish" "the public identity is not owned 0600 single-link"; fail_verdict; }
cmp -s "$RUN/command-proof.json" "$EVID/receipt.json" ||
	{ fail_control "closure publish" "the public bytes differ from the staged receipt"; fail_verdict; }
[ "$(sha "$RUN/command-proof.json")" = "$_receipt_digest" ] ||
	{ fail_control "closure publish" "the public digest differs"; fail_verdict; }
[ ! -e "$RUN/.command-proof.part" ] ||
	{ fail_control "closure publish" "the part survived publication"; fail_verdict; }
[ "$(sha "$EVID/receipt.json")" = "$_before_receipt" ] ||
	{ fail_control "closure publish" "the staged receipt changed under transport"; fail_verdict; }
[ "$(stat -c '%d %i' "$RUN")" = "$_run_dev $_run_ino" ] ||
	{ fail_control "closure publish" "the held RUN identity changed under transport"; fail_verdict; }
pass "the run's receipt is published at sha256:$_receipt_digest"

if [ "$FAILED" -ne 0 ]; then
	fail_verdict
fi
printf 'CLOSURE-COMMANDS-PASS targets=5 controls=%s packages=%s receipt=sha256:%s\n' \
	"$CONTROLS" "$PACKAGES" "$_receipt_digest"
