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
for _t in make sh sha256sum cmp od grep awk jq stat; do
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
# The self-check exercises --acquire in a disposable tree through a physical
# seam and a stub judge; production runs leave all three unset.
SEAM=${CLOSURE_COMMANDS_TEST_SEAM:-}
EVIDENCE_BASE=${CLOSURE_COMMANDS_TEST_EVIDENCE_BASE:-docs/spikes/diagnostics}
DATA_BASE=${CLOSURE_COMMANDS_TEST_DATA_BASE:-docs/spikes/data}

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

closure_judge() {
	if [ -n "$SEAM" ]; then
		closure-judge "$@"
	else
		./bin/closure-judge "$@"
	fi
}

refuse() {
	printf 'CLOSURE-COMMANDS-REFUSED %s\n' "$1" >&2
	exit 1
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

# ---- default: verify the retained receipt, never execute a target --------

# default_verify finds the one retained proof, has the judge verify it against
# staged receipt and evidence, and independently recomputes the identity,
# counts and argv the receipt claims. Every refusal is distinct and exits 1.
default_verify() {
	_proofs=
	for _candidate in "$DATA_BASE"/*/work/command-proof.json; do
		[ -f "$_candidate" ] || continue
		_proofs="$_proofs $_candidate"
	done
	set -- $_proofs
	if [ "$#" -eq 0 ]; then
		# The old prerequisite refusal survives only where no proof exists.
		if [ -n "$NOTRUN" ]; then
			printf 'CLOSURE-COMMANDS-NOT-RUN bench=%s\n' "$NOTRUN"
			exit 2
		fi
		refuse no_receipt
	fi
	[ "$#" -eq 1 ] || refuse "multiple_receipts:$*"
	_proof=$1
	_leaf=${_proof%/work/command-proof.json}
	_leaf=${_leaf##*/}
	EVID=$EVIDENCE_BASE/$_leaf
	_run_root=$DATA_BASE/$_leaf/work
	[ -f "$EVID/receipt.json" ] || refuse incomplete_receipt
	_request=$(jq -cn --slurpfile p "$_proof" \
		'{schema:1,operation:"verify",run:$p[0].run,input_run:$p[0].input_run,origin:$p[0].origin,source_inputs:$p[0].source_inputs}' 2>/dev/null) ||
		refuse incomplete_receipt
	_status=0
	(
		export BOXSET_CLOSURE_COMMAND_PROOF_ROOT=$EVID
		export BOXSET_CLOSURE_COMMAND_RUN_ROOT=$_run_root
		printf '%s\n' "$_request" | closure_judge -closure-command-proof verify
	) >"$TMP/verify.out" 2>"$TMP/verify.err" || _status=$?
	_digest=$(awk '/^CLOSURE-COMMAND-PROOF-VERIFIED sha256:[0-9a-f]+$/{sub(/.*sha256:/, ""); print; exit}' "$TMP/verify.out")
	if [ "$_status" != 0 ] || [ -z "$_digest" ]; then
		refuse "judge_refused $(awk 'END { print }' "$TMP/verify.err")"
	fi
	cmp -s "$_proof" "$EVID/receipt.json" || refuse mixed_receipt
	if ! jq -e '
		.schema == 1 and .kind == "closure-command-proof" and .status == "complete" and
		.target_count == 5 and .healthy_actions == 1 and .inputs_initially_unexported == true and
		(.steps | length) == 8 and
		([.steps[].id] == ["test","lint","build","selection-ordinary","selection-race","fixtures-record","replay","bench"]) and
		.steps[0].runner_invocations == 3 and .steps[0].packages > 0 and .steps[0].tests > 0 and
		.steps[3].tests > 0 and .steps[4].tests > 0 and .steps[5].tests > 0 and .steps[6].tests > 0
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
	_run_claim=$(jq -r .run "$EVID/receipt.json") || refuse incomplete_receipt
	_input_claim=$(jq -r .input_run "$EVID/receipt.json") || refuse incomplete_receipt
	jq -e --arg run "$_run_claim" --arg input "$_input_claim" '
		.steps[7].argv[0] == "make" and .steps[7].argv[1] == "bench" and
		(.steps[7].argv | index("MODE=aa")) != null and
		(.steps[7].argv | map(select(startswith("RUN=") and endswith("/" + $run))) | length) == 1 and
		(.steps[7].argv | map(select(startswith("INPUT_RUN=") and endswith("/" + $input))) | length) == 1
	' "$EVID/receipt.json" >/dev/null || refuse mixed_receipt

	_inputs_sha=$(sha256sum "$EVID/inputs.json" | cut -d' ' -f1) || refuse incomplete_receipt
	[ "$_inputs_sha" = "$(jq -r .source_inputs "$EVID/receipt.json")" ] || refuse stale_evidence
	[ "$(jq -r .run "$EVID/inputs.json")" = "$_input_claim" ] || refuse stale_evidence
	[ "$(jq -r .capture_image "$EVID/inputs.json")" = "$(jq -r .capture_image "$EVID/receipt.json")" ] || refuse stale_evidence
	[ "$(jq -r .capture_inputs_sha256 "$EVID/inputs.json")" = "$(jq -r .capture_inputs_sha256 "$EVID/receipt.json")" ] || refuse stale_evidence

	head -n 1 "$_run_root/samples/samples.jsonl" >"$TMP/header.expected" || refuse incomplete_receipt
	cmp -s "$TMP/header.expected" "$EVID/header.json" || refuse stale_evidence
	[ "$(sha256sum "$EVID/header.json" | cut -d' ' -f1)" = "$(jq -r .header_sha256 "$EVID/receipt.json")" ] || refuse stale_evidence
	jq -e --arg run "$_run_claim" --arg source "$_inputs_sha" '
		.type == "header" and .mode == "aa" and .run == $run and .source_inputs == $source
	' "$EVID/header.json" >/dev/null || refuse mixed_receipt
	[ "$(sha256sum "$_run_root/samples/samples.jsonl" | cut -d' ' -f1)" = "$(jq -r .samples_sha256 "$EVID/receipt.json")" ] || refuse stale_evidence
	jq -s -e '
		length == 21 and ([.[1:][] | (.jobs | length)] | add) == 1000 and
		([.[1:][] | .type] | all(. == "execution"))
	' "$_run_root/samples/samples.jsonl" >/dev/null || refuse incomplete_receipt
	[ "$(sha256sum "$EVID/command-inputs.json" | cut -d' ' -f1)" = "$(jq -r .command_inputs_sha256 "$EVID/receipt.json")" ] || refuse stale_evidence

	for _id in test lint build selection-ordinary selection-race fixtures-record replay bench; do
		[ -f "$EVID/$_id.log" ] || refuse incomplete_receipt
		[ "$(sha256sum "$EVID/$_id.log" | cut -d' ' -f1)" = "$(jq -r --arg id "$_id" '.steps[] | select(.id == $id) | .output_sha256' "$EVID/receipt.json")" ] || refuse stale_evidence
		[ "$(wc -c <"$EVID/$_id.log" | tr -d ' ')" = "$(jq -r --arg id "$_id" '.steps[] | select(.id == $id) | .output_bytes' "$EVID/receipt.json")" ] || refuse stale_evidence
		jq -e --arg id "$_id" '
			.schema == 1 and .id == $id and .phase == "complete" and .producer_exit == 0 and .sink_exit == 0
		' "$EVID/$_id.status.json" >/dev/null || refuse incomplete_receipt
	done

	_packages=$(grep -c '^ok[[:space:]]' "$EVID/test.log" || :)
	[ "${_packages:-0}" -gt 0 ] || refuse incomplete_receipt
	[ "$_packages" = "$(jq -r '.steps[0].packages' "$EVID/receipt.json")" ] || refuse stale_evidence
	[ "$(grep -c '^CLOSURE-RUN-COMPLETE ' "$EVID/bench.log" || :)" = 1 ] || refuse incomplete_receipt

	printf 'CLOSURE-COMMANDS-PASS targets=5 controls=%s packages=%s receipt=sha256:%s\n' \
		"$CONTROLS" "$_packages" "$_digest"
	exit 0
}

# ---- self-check: drive --acquire through disposable seams ----------------

self_check() {
	_seam=$TMP/self-check
	_stamp=bench-$(date -u +%Y%m%dT%H%M%SZ)
	_repo=$_seam/repo
	_counter=$_seam/counter
	mkdir -p "$_seam/bin" "$_seam/evidence" "$_seam/data" \
		"$_repo/scripts" "$_repo/web" "$_repo/deploy" "$_repo/internal/outbound/testdata/fixtures" \
		"$_repo/docs/spikes/data" \
		"$_seam/prepared/$_stamp/samples" || fail_control "closure self-check" "cannot stage the disposable tree"
	cp Makefile go.mod "$_repo/"
	cp -R deploy/. "$_repo/deploy/"
	cp web/bun.lock "$_repo/web/"
	cp -R internal/outbound/testdata/fixtures/outbound-contract "$_repo/internal/outbound/testdata/fixtures/"
	cp scripts/closure-commands-test.sh "$_repo/scripts/"
	_hex=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
	printf '{"schema":1,"kind":"closure-inputs","run":"%s","capture_image":"sha256:%s","capture_inputs_sha256":"%s"}\n' \
		"$_stamp" "$_hex" "$_hex" >"$_seam/prepared/$_stamp/inputs.json"
	printf 'stub\n' >"$_seam/prepared/$_stamp/samples/head.bin"
	chmod 0755 "$_seam/prepared/$_stamp/samples/head.bin"

	cat >"$_seam/physical" <<'STUB'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$CLOSURE_COMMANDS_TEST_COUNTER"
_image=sha256:0000000000000000000000000000000000000000000000000000000000000000
_inputs=0000000000000000000000000000000000000000000000000000000000000000
_identity() {
	printf 'dev-run: image=%s inputs=%s timeout=600s container=boxset-dev-run-seam log=none\n' "$_image" "$_inputs"
}
case "$*" in
"make test")
	_identity
	_identity
	_identity
	printf 'ok  \texample/one\t0.01s\nok  \texample/two\t0.01s\nok  \texample/three\t0.01s\n'
	printf 'Tests 42 passed\n'
	;;
"make lint")
	_identity
	;;
"make build")
	mkdir -p bin
	printf '\177ELF seam CGO_ENABLED=0\n' >bin/boxset
	;;
*"-list"*)
	_identity
	if [ "${*#*-race}" != "$*" ]; then
		printf 'TestInputLimits\n'
	else
		printf 'TestInputLimits\nTestInputLimitsLarge\nTestBodyGzipBomb\nTestRejectHeapBounded\nTestSharedParserIsConcurrencySafe\n'
	fi
	;;
"make fixtures-record SET=outbound-contract")
	_identity
	printf 'FIXTURE-RECORD set=outbound-contract exchanges=12 provenance=synthetic redistribution=repository-tests-only\n'
	;;
*"go test -count=1 ./internal/fixture/..."*)
	_identity
	printf 'ok  \texample/fixture\t0.01s\nok  \texample/outbound\t0.01s\n'
	;;
"make bench "*)
	_identity
	_run= _input=
	for _arg in "$@"; do
		case $_arg in
		RUN=*) _run=${_arg#RUN=} ;;
		INPUT_RUN=*) _input=${_arg#INPUT_RUN=} ;;
		esac
	done
	mkdir -p "$_run/samples"
	_sha=$(sha256sum "$_input/inputs.json" | cut -d' ' -f1)
	printf '{"type":"header","mode":"aa","run":"%s","source_inputs":"%s"}\n' "${_run##*/}" "$_sha" >"$_run/samples/samples.jsonl"
	_jobs=$(jq -cn '[range(50) | {}]')
	_i=0
	while [ "$_i" -lt 20 ]; do
		printf '{"type":"execution","jobs":%s}\n' "$_jobs" >>"$_run/samples/samples.jsonl"
		_i=$((_i + 1))
	done
	for _artifact in before during after; do
		printf '{}\n' >"$_run/$_artifact.json"
	done
	printf 'CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 \n'
	;;
*"go build"*)
	_identity
	;;
*)
	printf 'seam: unexpected command: %s\n' "$*" >&2
	exit 1
	;;
esac
STUB
	chmod 0755 "$_seam/physical"

	cat >"$_seam/bin/closure-judge" <<'STUB'
#!/bin/sh
set -eu
printf 'judge %s\n' "$*" >>"$CLOSURE_COMMANDS_TEST_COUNTER"
_operation=$(jq -r .operation)
_staged=$BOXSET_CLOSURE_COMMAND_PROOF_ROOT/receipt.json
_public=$BOXSET_CLOSURE_COMMAND_RUN_ROOT/command-proof.json
case $_operation in
publish)
	if [ -e "$_public" ] || [ -e "$BOXSET_CLOSURE_COMMAND_RUN_ROOT/.command-proof.part" ]; then
		printf 'CLOSURE-COMMAND-PROOF-INVALID destination_present\n' >&2
		exit 2
	fi
	cp "$_staged" "$_public"
	chmod 0600 "$_public"
	printf 'CLOSURE-COMMAND-PROOF-PUBLISHED sha256:%s\n' "$(sha256sum "$_public" | cut -d' ' -f1)"
	;;
verify)
	if [ -e "$BOXSET_CLOSURE_COMMAND_RUN_ROOT/.command-proof.part" ]; then
		printf 'CLOSURE-COMMAND-PROOF-INVALID part_present\n' >&2
		exit 2
	fi
	if ! cmp -s "$_staged" "$_public"; then
		printf 'CLOSURE-COMMAND-PROOF-INVALID receipt_mismatch\n' >&2
		exit 2
	fi
	printf 'CLOSURE-COMMAND-PROOF-VERIFIED sha256:%s\n' "$(sha256sum "$_public" | cut -d' ' -f1)"
	;;
*)
	printf 'CLOSURE-COMMAND-PROOF-INVALID request_operation\n' >&2
	exit 2
	;;
esac
STUB
	chmod 0755 "$_seam/bin/closure-judge"

	_acquire() {
		(
			cd "$_repo" || exit 2
			CLOSURE_COMMANDS_TEST_SEAM=$_seam \
				CLOSURE_COMMANDS_TEST_COUNTER=$_counter \
				CLOSURE_COMMANDS_TEST_EVIDENCE_BASE=$_seam/evidence \
				CLOSURE_COMMANDS_TEST_DATA_BASE=$_seam/data \
				PATH=$_seam/bin:$PATH \
				PREPARED_INPUT_RUN=$_seam/prepared/$_stamp \
				CPUSET=0 RUN=$_seam/data/$_stamp BOXSET_BENCH_CONFIG=$_seam/bench.conf \
				sh scripts/closure-commands-test.sh "$@"
		)
	}

	: >"$_counter"
	_status=0
	_acquire --acquire >"$TMP/self-check-acquire.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] || ! grep -q '^CLOSURE-COMMANDS-PASS targets=5 ' "$TMP/self-check-acquire.out"; then
		grep '^FAIL:' "$TMP/self-check-acquire.out" >&2 || :
		fail_control "closure self-check acquire" "exit $_status: $(awk 'END { print }' "$TMP/self-check-acquire.out")"
	else
		_physical=$(grep -vc '^judge ' "$_counter" || :)
		if [ "${_physical:-0}" != 9 ]; then
			fail_control "closure self-check acquire" "$_physical physical commands, want 9"
		elif [ "$(grep -c '^make test$' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c '^make lint$' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c '^make build$' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c '^make fixtures-record SET=outbound-contract$' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c '^make bench ' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c 'go test -count=1 ./internal/fixture/... ./internal/outbound/...' "$_counter" || :)" != 1 ] ||
			[ "$(grep -c 'go test -race' "$_counter" || :)" != 1 ]; then
			fail_control "closure self-check acquire" "an accepted command is missing from the physical counters"
		else
			pass "self-check acquire executed every accepted command through the seam"
		fi
	fi

	: >"$_counter"
	_status=0
	_acquire >"$TMP/self-check-default.out" 2>&1 || _status=$?
	if [ "$_status" != 0 ] ||
		! grep -Eq '^CLOSURE-COMMANDS-PASS targets=5 controls=[0-9]+ packages=[0-9]+ receipt=sha256:[0-9a-f]{64}$' "$TMP/self-check-default.out"; then
		fail_control "closure self-check default" "exit $_status: $(awk 'END { print }' "$TMP/self-check-default.out")"
	elif grep -Eq '^(make|scripts/dev-run\.sh|go )' "$_counter"; then
		fail_control "closure self-check default" "the default path executed $(grep -Ec '^(make|scripts/dev-run\.sh|go )' "$_counter") accepted commands"
	else
		_digest=$(awk '{ for (i = 1; i <= NF; i++) if ($i ~ /^receipt=sha256:/) { sub(/^receipt=sha256:/, "", $i); print $i; exit } }' "$TMP/self-check-default.out")
		pass "self-check default verified the retained receipt and executed no accepted command"
		printf 'CLOSURE-COMMANDS-SELF-CHECK-PASS targets=5 controls=%s receipt=sha256:%s\n' "$CONTROLS" "$_digest"
		exit 0
	fi
	fail_verdict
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

_status=0
target_run make test >"$TMP/test.log" 2>&1 || _status=$?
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
target_run make lint >"$TMP/lint.log" 2>&1 || _status=$?
emit_identities make-lint "$TMP/lint.log"
if [ "$_status" != 0 ]; then
	fail_control "make lint" "exit $_status: $(awk 'END { print }' "$TMP/lint.log")"
elif ! grep -Eq '^dev-run: image=sha256:[0-9a-f]+ inputs=' "$TMP/lint.log"; then
	fail_control "make lint" "the pinned private runner did not run it"
else
	pass "make lint ran with explicit CGO_ENABLED=0"
fi

_status=0
target_run make build >"$TMP/build.log" 2>&1 || _status=$?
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

if target_run scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -list '.*' ./internal/ingest ./internal/parse >"$TMP/list-ordinary" 2>&1 &&
	target_run scripts/dev-run.sh -- env CGO_ENABLED=1 go test -race -count=1 -list '.*' ./internal/ingest ./internal/parse >"$TMP/list-race" 2>&1; then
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
target_run make fixtures-record SET=outbound-contract >"$TMP/record.log" 2>&1 || _status=$?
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
target_run scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 ./internal/fixture/... ./internal/outbound/... >"$TMP/replay.log" 2>&1 || _status=$?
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
	target_run make bench CPUSET="$CPUSET" RUN="$RUN" MODE=aa INPUT_RUN="$INPUT_RUN"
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

# ---- publish the run's receipt through the built judge -------------------

_status=0
target_run scripts/dev-run.sh -- env CGO_ENABLED=0 go build -trimpath -buildvcs=false -o bin/closure-judge ./bench/effects \
	>"$TMP/judge-build.log" 2>&1 || _status=$?
if [ "$_status" != 0 ]; then
	fail_control "closure judge build" "exit $_status"
	fail_verdict
fi
# The runner's own filesystem never reaches this host, so the publisher is
# linked here from the identical inputs the runner just compiled.
if [ -z "$SEAM" ]; then
	command -v go >/dev/null 2>&1 || { fail_control "closure judge build" "the host has no go toolchain"; fail_verdict; }
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o bin/closure-judge ./bench/effects \
		>>"$TMP/judge-build.log" 2>&1 ||
		{ fail_control "closure judge build" "the host compile failed"; fail_verdict; }
fi

_run_leaf=${RUN##*/}
_input_leaf=${PREPARED_INPUT_RUN##*/}
_source_inputs=$(sha256sum "$PREPARED_INPUT_RUN/inputs.json" | cut -d' ' -f1)
_capture_image=$(jq -r .capture_image "$PREPARED_INPUT_RUN/inputs.json") || fail_control "closure proof request" "inputs.json has no capture_image"
_capture_inputs=$(jq -r .capture_inputs_sha256 "$PREPARED_INPUT_RUN/inputs.json") || fail_control "closure proof request" "inputs.json has no capture_inputs_sha256"
_origin=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
case $_origin in
*[!0-9a-f]* | '') fail_control "closure proof request" "origin is not 32 lowercase hex" ;;
esac
EVID=$EVIDENCE_BASE/$_run_leaf
mkdir -p -m 0700 "$EVID" 2>/dev/null || :
chmod 0700 "$EVID" 2>/dev/null || :
for _pair in "test:$TMP/test.log" "lint:$TMP/lint.log" "build:$TMP/build.log" \
	"selection-ordinary:$TMP/list-ordinary" "selection-race:$TMP/list-race" \
	"fixtures-record:$TMP/record.log" "replay:$TMP/replay.log" "bench:$TMP/bench.log"; do
	_id=${_pair%%:*}
	_src=${_pair#*:}
	cp -- "$_src" "$EVID/$_id.log" || { fail_control "closure evidence" "cannot stage $_id.log"; fail_verdict; }
	chmod 0600 "$EVID/$_id.log" 2>/dev/null || :
	if [ "$(wc -c <"$EVID/$_id.log" | tr -d ' ')" -gt 1048576 ]; then
		fail_control "closure evidence" "$_id.log exceeds 1 MiB"
	fi
	printf '{"schema":1,"id":"%s","phase":"complete","producer_exit":0,"sink_exit":0}\n' "$_id" \
		>"$EVID/$_id.status.json"
	chmod 0600 "$EVID/$_id.status.json" 2>/dev/null || :
done
cp -- "$PREPARED_INPUT_RUN/inputs.json" "$EVID/inputs.json" || fail_control "closure evidence" "cannot stage inputs.json"
chmod 0600 "$EVID/inputs.json" 2>/dev/null || :

: >"$TMP/command-inputs.entries"
for _path in go.mod go.sum Makefile scripts/dev-run.sh scripts/bench-compare.sh \
	scripts/closure-commands-test.sh deploy/dev/Dockerfile web/bun.lock web/package.json \
	internal/outbound/testdata/fixtures/outbound-contract/exchanges.json; do
	[ -f "$_path" ] || continue
	jq -cn --arg path "$_path" --arg mode "$(stat -c '%a' -- "$_path")" \
		--argjson size "$(wc -c <"$_path" | tr -d ' ')" \
		--arg sha256 "$(sha256sum "$_path" | cut -d' ' -f1)" \
		'{path:$path,mode:$mode,size:$size,sha256:$sha256}' >>"$TMP/command-inputs.entries" ||
		fail_control "closure evidence" "cannot inventory $_path"
done
jq -s '{schema:1,kind:"closure-command-inputs",inputs:.}' "$TMP/command-inputs.entries" >"$EVID/command-inputs.json" ||
	fail_control "closure evidence" "cannot write command-inputs.json"
chmod 0600 "$EVID/command-inputs.json" 2>/dev/null || :

head -n 1 "$RUN/samples/samples.jsonl" >"$EVID/header.json" || fail_control "closure evidence" "no run header"
chmod 0600 "$EVID/header.json" 2>/dev/null || :
for _artifact in before during after; do
	if [ -f "$RUN/$_artifact.json" ]; then
		cp -- "$RUN/$_artifact.json" "$EVID/$_artifact.json" || fail_control "closure evidence" "cannot stage $_artifact.json"
	else
		printf '{}\n' >"$EVID/$_artifact.json"
	fi
	chmod 0600 "$EVID/$_artifact.json" 2>/dev/null || :
done

# The command root is this run's work child; the judge re-derives the series
# from its own samples copy, so it is staged from the published measurement.
mkdir -p "$RUN/work/samples" 2>/dev/null || fail_control "closure command root" "cannot create $RUN/work"
chmod 0700 "$RUN/work" 2>/dev/null || :
cp -- "$RUN/samples/samples.jsonl" "$RUN/work/samples/samples.jsonl" || fail_control "closure command root" "cannot stage samples"
chmod 0600 "$RUN/work/samples/samples.jsonl" 2>/dev/null || :

_selection_tests=$({ grep -c '^Test' "$TMP/list-ordinary" || :; } | tr -d ' ')
_race_tests=$({ grep -c '^Test' "$TMP/list-race" || :; } | tr -d ' ')
_fixture_tests=$(awk '/^FIXTURE-RECORD /{ for (i = 1; i <= NF; i++) if ($i ~ /^exchanges=/) { sub(/^exchanges=/, "", $i); print $i } }' "$TMP/record.log")
: "${_fixture_tests:=1}"
: >"$TMP/steps.jsonl"
step_entry() {
	id=$1 argv=$2 packages=$3 tests=$4 controls=$5 runner=$6
	_sha=$(sha256sum "$EVID/$id.log" | cut -d' ' -f1)
	_bytes=$(wc -c <"$EVID/$id.log" | tr -d ' ')
	jq -cn --arg id "$id" --argjson argv "$argv" --argjson packages "$packages" \
		--argjson tests "$tests" --argjson controls "$controls" --argjson runner "$runner" \
		--arg leaf "$id.log" --argjson bytes "$_bytes" --arg sha "$_sha" \
		'{id:$id,argv:$argv,cwd:".",exit:0,producer_exit:0,sink_exit:0,output_leaf:$leaf,
		  output_bytes:$bytes,output_sha256:$sha,runner_invocations:$runner,
		  packages:$packages,tests:$tests,controls:$controls}' >>"$TMP/steps.jsonl" ||
		fail_control "closure receipt" "cannot encode $id"
}
step_entry test "$(json_argv make test)" "$PACKAGES" "$PACKAGES" 0 3
step_entry lint "$(json_argv make lint)" 1 1 0 1
step_entry build "$(json_argv make build)" 1 1 0 1
step_entry selection-ordinary "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 -list '.*' ./internal/ingest ./internal/parse)" 2 "${_selection_tests:-1}" 0 1
step_entry selection-race "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=1 go test -race -count=1 -list '.*' ./internal/ingest ./internal/parse)" 2 "${_race_tests:-1}" 0 1
step_entry fixtures-record "$(json_argv make fixtures-record SET=outbound-contract)" 1 "${_fixture_tests:-1}" 0 1
step_entry replay "$(json_argv scripts/dev-run.sh -- env CGO_ENABLED=0 go test -count=1 ./internal/fixture/... ./internal/outbound/...)" 2 "${_replayed:-1}" 0 1
step_entry bench "$(json_argv make bench CPUSET="$CPUSET" RUN="$RUN" MODE=aa INPUT_RUN="$PREPARED_INPUT_RUN")" 1 20 1 1

_header_sha=$(sha256sum "$EVID/header.json" | cut -d' ' -f1)
_samples_sha=$(sha256sum "$RUN/work/samples/samples.jsonl" | cut -d' ' -f1)
_command_sha=$(sha256sum "$EVID/command-inputs.json" | cut -d' ' -f1)
jq -s --arg run "$_run_leaf" --arg input_run "$_input_leaf" --arg origin "$_origin" \
	--arg source "$_source_inputs" --arg image "$_capture_image" --arg inputs "$_capture_inputs" \
	--arg header "$_header_sha" --arg samples "$_samples_sha" --arg command "$_command_sha" '
	{schema:1,kind:"closure-command-proof",run:$run,input_run:$input_run,origin:$origin,
	 source_inputs:$source,capture_image:$image,capture_inputs_sha256:$inputs,
	 header_sha256:$header,samples_sha256:$samples,command_inputs_sha256:$command,
	 target_count:5,healthy_actions:1,inputs_initially_unexported:true,status:"complete",steps:.}
' "$TMP/steps.jsonl" >"$EVID/receipt.json" || fail_control "closure receipt" "cannot encode the receipt"
chmod 0600 "$EVID/receipt.json" 2>/dev/null || :

_request=$(jq -cn --arg run "$_run_leaf" --arg input_run "$_input_leaf" --arg origin "$_origin" \
	--arg source "$_source_inputs" \
	'{schema:1,operation:"publish",run:$run,input_run:$input_run,origin:$origin,source_inputs:$source}') ||
	fail_control "closure receipt" "cannot encode the publish request"
_status=0
(
	export BOXSET_CLOSURE_COMMAND_PROOF_ROOT=$EVID
	export BOXSET_CLOSURE_COMMAND_RUN_ROOT=$RUN/work
	printf '%s\n' "$_request" | closure_judge -closure-command-proof publish
) >"$TMP/publish.out" 2>"$TMP/publish.err" || _status=$?
_receipt_digest=$(awk '/^CLOSURE-COMMAND-PROOF-PUBLISHED sha256:[0-9a-f]+$/{ sub(/.*sha256:/, ""); print; exit }' "$TMP/publish.out")
if [ "$_status" != 0 ] || [ -z "$_receipt_digest" ]; then
	fail_control "closure publish" "exit $_status: $(awk 'END { print }' "$TMP/publish.err")"
	fail_verdict
fi
pass "the run's receipt is published at sha256:$_receipt_digest"

if [ "$FAILED" -ne 0 ]; then
	fail_verdict
fi
printf 'CLOSURE-COMMANDS-PASS targets=5 controls=%s packages=%s receipt=sha256:%s\n' \
	"$CONTROLS" "$PACKAGES" "$_receipt_digest"
