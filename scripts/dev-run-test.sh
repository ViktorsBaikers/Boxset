#!/bin/sh
# Host-side contract driver for scripts/dev-run.sh, repository root only:
#   scripts/dev-run-test.sh
# Runs the real runner (a SHA-256-identical copy) against an isolated checkout of
# the current allowlisted inputs and asserts what the shell lifecycle executes: exact argv
# and statuses, the host deadline (status 124, the identity line and no reason word), the
# stock child identity, the issue-draft publication (the child creates its own names; a name
# it never created stays absent), the refused write roots, the benchmark deadline and
# data-directory refusals, binary-safe redaction, the capture
# handoff (real pinned chrome-headless-shell provider, validator and lifetime controls), the
# validator and redactor unit tests through the same runner, and the toolchain admission
# mutation, support-block and lock-export controls. Every rejecting mutant runs the same
# named assertion twice: RED against the SHA-bound mutant and GREEN against the original (a
# mutant or fault copy is a shell copy of the runner that changes one token of it).
# Exit: 0 all controls pass; 1 an assertion failed; 3 the browser provider is
# unavailable (T31-PROVIDER-UNAVAILABLE).
#   --tools-failure and --benchmark-evidence belong to later slices.
#   --classifier-self-check runs only the permanent self-check (no container, no build, no clock helper): the shared classifier, its case
#   latch and plain-credit gate, the plain-control targets, the parent-owned unknown observations, the lint-target shapes, the readiness
#   probes, the driver clock reader, the host-loss result classes, registration and watcher and the bounded terminal helper on a virtual
#   clock, the logging-shim receipts and natural-cell premise, the clock-recovery diagnostic, the overlap scan's cgroup
#   path and cpuset value, the observation's task-count bound, the hash-record oracle, the work image's sample-binary rule,
#   the frozen capture image and its refusals, and the prepared-directory bind.
#   It is the exact deterministic command root runs before the full proof, which also begins with it.
# The runner is the shell lifecycle: it uses deploy/dev/redact only as -check, -cap and -tail and never execs -run, so no controller source is mutated
# here; a runner mutant is a shell copy (variant) that changes a token of scripts/dev-run.sh, or a compiled copy of the host helper's main.go (gvariant).
set -u
set -f
LC_ALL=C
export LC_ALL
# No benchmark value of the caller's shell reaches a gate: every benchmark case names its own, so a
# caller-exported placement or frozen image cannot move a measurement or mask a refusal.
unset BOXSET_BENCH_CPUSET BOXSET_BENCH_CONFIG BOXSET_BENCH_CGROUP_PARENT BOXSET_CLOSURE_IMAGE BOXSET_BENCH_EXECUTION_ONLY
# The runner's own initializers for the globals its extracted seams read; every benchmark case that drives
# them sets its own values on top.
HAVE_BENCHINPUT=0 BENCHIMAGE= INSRC= BENCHINPUT=

SELFCHECK_ONLY=0
WIRE_CHECK=0
MOVIE_CHECK=0
RETAIN_CHECK=0
LIBRARY_CHECK=0
case "${1:-}" in
--tools-failure | --benchmark-evidence)
	printf 'DEV-RUN-TEST-UNOWNED: %s is owned by a later slice and is not implemented here\n' "$1" >&2
	exit 2
	;;
--classifier-self-check)
	if [ $# != 1 ]; then
		printf 'usage: scripts/dev-run-test.sh [--classifier-self-check|--bench-wire-self-check|--bench-retention-self-check|--library-stage-self-check|--movie-proof-entry-self-check]\n' >&2
		exit 2
	fi
	SELFCHECK_ONLY=1
	;;
--bench-wire-self-check)
	[ $# = 1 ] || exit 2
	WIRE_CHECK=1
	;;
--bench-retention-self-check)
	[ $# = 1 ] || exit 2
	RETAIN_CHECK=1
	;;
--library-stage-self-check)
	[ $# = 1 ] || exit 2
	LIBRARY_CHECK=1
	;;
--movie-proof-entry-self-check)
	[ $# = 1 ] || exit 2
	MOVIE_CHECK=1
	;;
'') ;;
*)
	printf 'usage: scripts/dev-run-test.sh [--classifier-self-check|--bench-wire-self-check|--bench-retention-self-check|--library-stage-self-check|--movie-proof-entry-self-check]\n' >&2
	exit 2
	;;
esac

# MP-ENTRY: dispatched before any Docker/tool/build/capture setup. Requires
# only the already-exported helper/fixture (bootstrap is separately admitted
# and never prepared here); missing export refuses, never falls back.
if [ "$MOVIE_CHECK" = 1 ]; then
	MP_ROOT=$(pwd -P)
	MP_HOST=$MP_ROOT/docs/spikes/movie-proof/.host
	MP_ID=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
	[ -f "$MP_ROOT/scripts/movie-proof.sh" ] && [ -x "$MP_HOST/redact" ] && [ -f "$MP_HOST/manifest.json" ] && [ -d "$MP_HOST/entry-fixture/$MP_ID" ] || {
		printf 'MOVIE-PROOF-ENTRY: missing_export\n' >&2; exit 1; }
	MP_TMP=$(mktemp -d) || exit 1
	chmod 0700 "$MP_TMP" || exit 1
	trap 'rm -rf "$MP_TMP"' EXIT HUP INT TERM
	MP_ISO=$MP_TMP/iso
	mkdir -m 0700 -p "$MP_ISO/scripts" "$MP_ISO/docs/spikes/movie-proof/.host" || exit 1
	cp "$MP_ROOT/scripts/movie-proof.sh" "$MP_ISO/scripts/movie-proof.sh" || exit 1
	cp "$MP_HOST/redact" "$MP_ISO/docs/spikes/movie-proof/.host/redact" || exit 1
	chmod 0700 "$MP_ISO/docs/spikes/movie-proof/.host/redact" || exit 1
	cp "$MP_HOST/manifest.json" "$MP_ISO/docs/spikes/movie-proof/.host/manifest.json" || exit 1
	cp -R "$MP_HOST/entry-fixture/$MP_ID" "$MP_ISO/docs/spikes/movie-proof/$MP_ID" || exit 1
	chmod 0700 "$MP_ISO/docs/spikes/movie-proof/$MP_ID" || exit 1
	find "$MP_ISO/docs/spikes/movie-proof/$MP_ID" -type f -exec chmod 0600 {} + || exit 1
	mkdir -p "$MP_ISO/deploy/dev" "$MP_ISO/internal/movieproof" "$MP_ISO/internal/proof" "$MP_ISO/internal/identify" "$MP_ISO/testdata/import" || exit 1
	cp "$MP_ROOT/go.mod" "$MP_ISO/go.mod" || exit 1
	cp "$MP_ROOT/deploy/dev/Dockerfile" "$MP_ISO/deploy/dev/Dockerfile" || exit 1
	cp "$MP_ROOT/internal/movieproof/contract.go" "$MP_ISO/internal/movieproof/contract.go" || exit 1
	cp "$MP_ROOT/internal/proof/qbit.image" "$MP_ISO/internal/proof/qbit.image" || exit 1
	cp "$MP_ROOT/internal/identify/ffprobe.pin" "$MP_ISO/internal/identify/ffprobe.pin" || exit 1
	cp "$MP_ROOT/testdata/import/movie.mp4" "$MP_ISO/testdata/import/movie.mp4" || exit 1
	[ "$(sha256sum "$MP_ISO/scripts/movie-proof.sh" | cut -d' ' -f1)" = "$(sha256sum "$MP_ROOT/scripts/movie-proof.sh" | cut -d' ' -f1)" ] || exit 1
	MP_CASES=0
	MP_FAIL=0
	mp_run() {
		MP_OUT=$(cd "$MP_ISO" && timeout 30 sh scripts/movie-proof.sh "$@" 2>&1); MP_ST=$?
	}
	mp_expect_fixture() {
		MP_CASES=$((MP_CASES + 1))
		case "$MP_OUT" in *fixture_origin*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: %s out=%s\n' "$1" "$MP_OUT" >&2 ;; esac
		case "$MP_OUT" in *GATE*) MP_FAIL=1 ;; esac
		[ "$MP_ST" = 3 ] || MP_FAIL=1
	}
	mp_run check-journey "$MP_ID"; mp_expect_fixture check-journey
	mp_run check-loop "$MP_ID"; mp_expect_fixture check-loop
	MP_CASES=$((MP_CASES + 1))
	mp_run check-journey "$MP_ID" extra; [ "$MP_ST" != 0 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	mp_run check-journey AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA; [ "$MP_ST" != 0 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	mp_run check-journey ../escape; [ "$MP_ST" != 0 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	sed 's|exec timeout 30 "$HELPER" movie "$mode" "$ROOT" "$2"|exec timeout 30 "$HELPER" movie run|' "$MP_ISO/scripts/movie-proof.sh" >"$MP_ISO/scripts/movie-proof.mut.sh" || exit 1
	MP_MUTOUT=$(cd "$MP_ISO" && timeout 30 sh "$MP_ISO/scripts/movie-proof.mut.sh" check-journey "$MP_ID" 2>&1); MP_MUTST=$?
	case "$MP_MUTOUT" in *admission_required*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: mutant out=%s\n' "$MP_MUTOUT" >&2 ;; esac
	case "$MP_MUTOUT" in *fixture_origin*) MP_FAIL=1 ;; esac
	case "$MP_MUTOUT" in *GATE*) MP_FAIL=1 ;; esac
	[ "$MP_MUTST" = 9 ] || MP_FAIL=1
	# Tampered shell_sha256 in the manifest must refuse before any GATE.
	MP_CASES=$((MP_CASES + 1))
	cp "$MP_ISO/docs/spikes/movie-proof/.host/manifest.json" "$MP_TMP/manifest.bak" || exit 1
	sed 's/"shell_sha256":"[0-9a-f]*"/"shell_sha256":"0000000000000000000000000000000000000000000000000000000000000000"/' "$MP_TMP/manifest.bak" >"$MP_ISO/docs/spikes/movie-proof/.host/manifest.json" || exit 1
	mp_run check-journey "$MP_ID"
	case "$MP_OUT" in *stale_manifest*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: tamper out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *GATE*) MP_FAIL=1 ;; esac
	[ "$MP_ST" = 2 ] || MP_FAIL=1
	cp "$MP_TMP/manifest.bak" "$MP_ISO/docs/spikes/movie-proof/.host/manifest.json" || exit 1
	# Tampered helper and codec files must refuse stale_manifest before any GATE.
	MP_CASES=$((MP_CASES + 1))
	printf 'x' >>"$MP_ISO/docs/spikes/movie-proof/.host/redact" || exit 1
	mp_run check-journey "$MP_ID"
	case "$MP_OUT" in *stale_manifest*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: helper-tamper out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *GATE*) MP_FAIL=1 ;; esac
	[ "$MP_ST" = 2 ] || MP_FAIL=1
	cp "$MP_HOST/redact" "$MP_ISO/docs/spikes/movie-proof/.host/redact" || exit 1
	chmod 0700 "$MP_ISO/docs/spikes/movie-proof/.host/redact" || exit 1
	MP_CASES=$((MP_CASES + 1))
	printf '\n// tamper\n' >>"$MP_ISO/internal/movieproof/contract.go" || exit 1
	mp_run check-journey "$MP_ID"
	case "$MP_OUT" in *stale_manifest*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: codec-tamper out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *GATE*) MP_FAIL=1 ;; esac
	[ "$MP_ST" = 2 ] || MP_FAIL=1
	cp "$MP_ROOT/internal/movieproof/contract.go" "$MP_ISO/internal/movieproof/contract.go" || exit 1
	# probe-check arms (K02): playlist sniff before exec, stub invalid_media
	# after asset verification, tampered pin refused, run admission.
	MP_HELPER=$MP_ISO/docs/spikes/movie-proof/.host/redact
	MP_CASES=$((MP_CASES + 1))
	printf '#EXTM3U\n#EXTINF:0,\n/etc/passwd\n' >"$MP_ISO/testdata/import/evil.m3u8" || exit 1
	MP_OUT=$(cd "$MP_ISO" && timeout 30 "$MP_HELPER" probe-check "$MP_ISO/testdata/import/evil.m3u8" 2>&1); MP_ST=$?
	case "$MP_OUT" in *playlist_rejected*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: playlist out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *"root:"*) MP_FAIL=1 ;; esac
	[ "$MP_ST" = 5 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	MP_OUT=$(cd "$MP_ISO" && timeout 30 "$MP_HELPER" probe-check "$MP_ISO/testdata/import/movie.mp4" 2>&1); MP_ST=$?
	case "$MP_OUT" in *invalid_media*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: stub out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *"probe ok"*) MP_FAIL=1 ;; esac
	[ "$MP_ST" = 5 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	cp "$MP_ISO/internal/identify/ffprobe.pin" "$MP_TMP/ffprobe.pin.bak" || exit 1
	sed 's/^sha256=.*/sha256=0000000000000000000000000000000000000000000000000000000000000000/' "$MP_TMP/ffprobe.pin.bak" >"$MP_ISO/internal/identify/ffprobe.pin" || exit 1
	MP_OUT=$(cd "$MP_ISO" && timeout 30 "$MP_HELPER" probe-check "$MP_ISO/testdata/import/movie.mp4" 2>&1); MP_ST=$?
	case "$MP_OUT" in *ffprobe_asset_mismatch*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: pin-tamper out=%s\n' "$MP_OUT" >&2 ;; esac
	[ "$MP_ST" = 5 ] || MP_FAIL=1
	MP_CASES=$((MP_CASES + 1))
	printf 'path=/usr/bin/ffprobe\n' >>"$MP_ISO/internal/identify/ffprobe.pin" || exit 1
	MP_OUT=$(cd "$MP_ISO" && timeout 30 "$MP_HELPER" probe-check "$MP_ISO/testdata/import/movie.mp4" 2>&1); MP_ST=$?
	case "$MP_OUT" in *ffprobe_pin_malformed*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: pin-dup out=%s\n' "$MP_OUT" >&2 ;; esac
	[ "$MP_ST" = 5 ] || MP_FAIL=1
	cp "$MP_TMP/ffprobe.pin.bak" "$MP_ISO/internal/identify/ffprobe.pin" || exit 1
	MP_CASES=$((MP_CASES + 1))
	mp_run run
	# Terminal outcome honesty: unadmitted -> admission_required; admitted
	# in the iso -> supervisor_failed (no proof-binary inputs by design).
	# supervisor_ok in the iso is always a FAIL: it cannot build the binary.
	case "$MP_OUT" in *admission_required*|*supervisor_failed*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: run-admission out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *supervisor_ok*) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: run-supervisor-ok out=%s\n' "$MP_OUT" >&2 ;; esac
	case "$MP_OUT" in *GATE*) MP_FAIL=1 ;; esac
	MP_REF=$(cat "$MP_ISO/internal/proof/qbit.image" 2>/dev/null)
	MP_WANT=${MP_REF##*@sha256:}
	MP_IMAGE_OK=0
	if command -v docker >/dev/null 2>&1 && [ -n "$MP_WANT" ] && [ "$MP_WANT" != "$MP_REF" ]; then
		MP_ID=$(docker image inspect --format '{{.Id}}' "$MP_REF" 2>/dev/null) && [ "$MP_ID" = "sha256:$MP_WANT" ] && MP_IMAGE_OK=1
	fi
	if [ "$MP_IMAGE_OK" = 1 ]; then
		case "$MP_OUT" in *admission_ok*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: run-ok out=%s\n' "$MP_OUT" >&2 ;; esac
	else
		case "$MP_OUT" in *"admission_refused image_missing"*) ;; *) MP_FAIL=1; printf 'MOVIE-PROOF-ENTRY-FAIL: run-refused out=%s\n' "$MP_OUT" >&2 ;; esac
	fi
	[ "$MP_ST" != 0 ] || MP_FAIL=1
	trap - EXIT HUP INT TERM
	rm -rf "$MP_TMP" || exit 1
	[ "$MP_FAIL" = 0 ] || exit 1
	printf 'MOVIE-PROOF-ENTRY-PASS cases=%s\n' "$MP_CASES"
	exit 0
fi

# LS-ENTRY: Library native stage provider self-check. Runs the portable and
# identity-bound provider tests (fault-reader stage_read control included),
# the built binary's argv refusals, the sole-retainer consumption test, and
# a cleanup survival/refusal pair over the retained source record. No
# acquisition and no workload are started.
if [ "$LIBRARY_CHECK" = 1 ]; then
	LS_ROOT=$(pwd -P)
	LS_TMP=$(mktemp -d) || exit 1
	chmod 0700 "$LS_TMP" || exit 1
	trap 'rm -rf "$LS_TMP"' EXIT HUP INT TERM
	LS_FAIL=0
	LS_CASES=0
	ls_bad() {
		LS_FAIL=1
		printf 'LIBRARY-STAGE-HOST-FAIL: %s %s\n' "$1" "$2" >&2
	}
	if command -v go >/dev/null 2>&1; then
		(cd "$LS_ROOT" && CGO_ENABLED=0 go test -count=1 -timeout 600s -v ./bench/internal/benchprofile ./bench/effects -run 'TestLibraryStage|TestLibraryProtocol') >"$LS_TMP/gotest.log" 2>&1
		LS_ST=$?
		LS_CASES=$((LS_CASES + 1))
		[ "$LS_ST" = 0 ] || ls_bad "provider tests exit" "status=$LS_ST"
		for _ls_name in TestLibraryStageRecord TestLibraryStageAdapter TestLibraryProtocol TestLibraryStageCLI; do
			LS_CASES=$((LS_CASES + 1))
			grep -Fq -- "--- PASS: $_ls_name " "$LS_TMP/gotest.log" || ls_bad "missing positive" "$_ls_name"
			grep -Fq -- "--- PASS: $_ls_name" "$LS_TMP/gotest.log" || ls_bad "missing positive" "$_ls_name"
		done
		LS_CLI_SUB=$(grep -c -- '--- PASS: TestLibraryStageCLI/' "$LS_TMP/gotest.log" || true)
		LS_CASES=$((LS_CASES + 1))
		[ "$LS_CLI_SUB" -eq 16 ] || ls_bad "cli subtests" "count=$LS_CLI_SUB want=16"
		grep -Fq -- '--- PASS: TestLibraryStageBranches ' "$LS_TMP/gotest.log" || ls_bad "missing positive" "TestLibraryStageBranches"
		(cd "$LS_ROOT" && CGO_ENABLED=0 go test -count=1 -timeout 600s -v ./deploy/dev/redact -run '^TestLibraryRetention$') >"$LS_TMP/retention.log" 2>&1
		LS_ST=$?
		LS_CASES=$((LS_CASES + 1))
		{ [ "$LS_ST" = 0 ] && grep -Fq -- '--- PASS: TestLibraryRetention' "$LS_TMP/retention.log"; } || ls_bad "retention consumption" "status=$LS_ST"
		(cd "$LS_ROOT" && CGO_ENABLED=0 go build -trimpath -o "$LS_TMP/bencheffects" ./bench/effects) >"$LS_TMP/build.log" 2>&1 || ls_bad "binary build" "see build.log"
	else
		ls_bad "go toolchain" "missing"
	fi
	if [ -x "$LS_TMP/bencheffects" ]; then
		# argv refusal on the real binary: fixed case vocabulary, relation 2.
		LS_CASES=$((LS_CASES + 1))
		printf '' | "$LS_TMP/bencheffects" -library-stage-read -library-case Q99 -library-visit 1 >"$LS_TMP/out" 2>"$LS_TMP/err"
		LS_ST=$?
		{ [ "$LS_ST" = 2 ] && grep -Fq 'BC-LR:prepare:native_cli:library_cli:contract:case' "$LS_TMP/err" && grep -Fq '"reason":"native_cli_case"' "$LS_TMP/err"; } || ls_bad "binary case refusal" "status=$LS_ST err=$(cat "$LS_TMP/err")"
		# Duplicate flag conflict on the real binary.
		LS_CASES=$((LS_CASES + 1))
		printf '' | "$LS_TMP/bencheffects" -library-stage-read -library-case Q07 -library-case Q07 -library-visit 1 >"$LS_TMP/out" 2>"$LS_TMP/err"
		LS_ST=$?
		{ [ "$LS_ST" = 2 ] && grep -Fq '"reason":"native_cli_conflict"' "$LS_TMP/err"; } || ls_bad "binary conflict refusal" "status=$LS_ST err=$(cat "$LS_TMP/err")"
		# Outer driver pattern: the native relation exit is retained verbatim
		# in the checkpoint, the driver itself exits 7.
		LS_CASES=$((LS_CASES + 1))
		(
			printf '' | "$LS_TMP/bencheffects" -library-stage-read -library-case Q99 -library-visit 1 >"$LS_TMP/out2" 2>"$LS_TMP/err2"
			printf 'native=%s\n' "$?" >"$LS_TMP/native-status"
			cat "$LS_TMP/err2" >"$LS_TMP/checkpoint-source.json"
			exit 7
		)
		LS_OUTER=$?
		{ [ "$LS_OUTER" = 7 ] && [ "$(cat "$LS_TMP/native-status")" = "native=2" ] && grep -Fq 'native_cli_case' "$LS_TMP/checkpoint-source.json"; } || ls_bad "outer exit pattern" "outer=$LS_OUTER native=$(cat "$LS_TMP/native-status" 2>/dev/null)"
		# Real binary framing and shape refusals over stdin (relation 3).
		# Cleanup/refusal custody over the same produced bytes is proven by
		# the retainer test above (TestLibraryRetention), not re-claimed here.
		LS_CASES=$((LS_CASES + 1))
		printf '{"schema":1' | "$LS_TMP/bencheffects" -library-stage-read -library-case Q07 -library-visit 1 >"$LS_TMP/out" 2>"$LS_TMP/err"
		LS_ST=$?
		{ [ "$LS_ST" = 3 ] && grep -Fq '"reason":"native_input_framing"' "$LS_TMP/err"; } || ls_bad "binary framing refusal" "status=$LS_ST err=$(cat "$LS_TMP/err")"
		LS_CASES=$((LS_CASES + 1))
		printf '{}\n' | "$LS_TMP/bencheffects" -library-stage-read -library-case Q07 -library-visit 1 >"$LS_TMP/out" 2>"$LS_TMP/err"
		LS_ST=$?
		{ [ "$LS_ST" = 3 ] && grep -Fq '"reason":"native_input_shape"' "$LS_TMP/err"; } || ls_bad "binary shape refusal" "status=$LS_ST err=$(cat "$LS_TMP/err")"
	fi
	trap - EXIT HUP INT TERM
	rm -rf "$LS_TMP" || exit 1
	[ "$LS_FAIL" = 0 ] || exit 1
	printf 'LIBRARY-STAGE-HOST-PASS cases=%s cli_subtests=%s\n' "$LS_CASES" "${LS_CLI_SUB:-0}"
	exit 0
fi

for t in sh docker tar cp cmp mktemp sleep kill base64 comm sort find grep od tr sha256sum wc date head tail id cat timeout ln mv rm mkdir dd sed cut awk setsid env; do
	command -v "$t" >/dev/null 2>&1 || {
		printf 'dev-run-test: host tool %s missing\n' "$t" >&2
		exit 125
	}
done
{ [ -f scripts/dev-run.sh ] && [ -f deploy/dev/Dockerfile ]; } || {
	printf 'dev-run-test: run from the repository root\n' >&2
	exit 125
}
SRC=$(pwd -P)

TMP=$(mktemp -d) || exit 125
ISO=$TMP/iso
CANARY=$TMP/outside
MUT=$TMP/mut
BAR=$TMP/bar
PASSES=0
FAILS=0
DRIVER_CLEANFAIL=0
DRIVER_REMOVING=
OBS=
SETUP=0
REACHED=0
META=0
CASE_FAILED=0
PLAIN_RAN=0
PLAIN_WANT=
CLOCK=
SELF=$0
BGDIR=$ISO
mkdir -p "$MUT" "$BAR" "$TMP/hl"
# The proof-wide contamination records are pre-created: a record is one appended byte, so it needs no new inode and a
# full inode table cannot turn an unknown observation into a clean one.
{ true >"$TMP/unknown" && true >"$TMP/infra" && true >"$TMP/rerr"; } || exit 125
# Bind the runner's exact name, run label and reported image before tracking a residual.
driver_owned() {
	_do_base=${1%-v-*}
	case $_do_base in boxset-dev-run-????????????????) ;; *) return 1 ;; esac
	case $1 in "$_do_base" | "$_do_base-v-dev-desktop" | "$_do_base-v-dev-mobile" | "$_do_base-v-preview-desktop" | "$_do_base-v-preview-mobile" | "$_do_base-v-bench-data") ;; *) return 1 ;; esac
	_do_run=${_do_base#boxset-dev-run-}
	case $_do_run in *[!0-9a-f]*) return 1 ;; esac
	_do_img=$(sed -n 's/^dev-run: image=\(sha256:[0-9a-f]*\) inputs=.*/\1/p' "$TMP/rerr")
	[ "${#_do_img}" = 71 ] || return 1
	_do_obs=$(timeout 30 docker inspect --format '{{.Id}} {{.Name}} {{index .Config.Labels "boxset.dev-run"}} {{.Image}}' "$1" 2>/dev/null) || {
		_do_abs=$(timeout 30 docker ps -a --no-trunc --filter "name=^$1\$" --format '{{.ID}}' 2>/dev/null && printf x) || return 1
		[ "$_do_abs" = x ]
		return
	}
	_do_id=${_do_obs%% *}
	[ "${#_do_id}" = 64 ] || return 1
	case $_do_id in *[!0-9a-f]*) return 1 ;; esac
	[ "$_do_obs" = "$_do_id /$1 $_do_run $_do_img" ] || return 1
	printf '%s\n' "$_do_obs" >>"$TMP/owned.list"
}
driver_run_owned() {
	# A capture cannot choose the first of several identities, or borrow a name
	# from a partial line. Pre-create refusals never call this registration seam.
	if [ "$(grep -c '^dev-run: image' "$TMP/rerr")" != 1 ] ||
		[ "$(grep -Ec "$RUNNER_STARTED_RE" "$TMP/rerr")" != 1 ] ||
		[ "$(sed -n 's/^dev-run: image=.* container=\([^ ]*\) log=none$/\1/p' "$TMP/rerr")" != "$1" ]; then
		DRIVER_CLEANFAIL=1
		return 1
	fi
	for _dro_name in "$1" "$1-v-dev-desktop" "$1-v-dev-mobile" "$1-v-preview-desktop" "$1-v-preview-mobile"; do
		driver_owned "$_dro_name" || { DRIVER_CLEANFAIL=1; return 1; }
	done
}
driver_remove() {
	[ "${#1}" = 64 ] || return 1
	case $1 in *[!0-9a-f]*) return 1 ;; esac
	_dr_present=$(timeout 30 docker ps -a --no-trunc --filter "id=$1" --format '{{.ID}}' 2>/dev/null && printf x) || return 1
	[ "$_dr_present" != x ] || return 0
	[ "$_dr_present" = "$1
x" ] || return 1
	_dr_obs=$(timeout 30 docker inspect --format '{{.Id}} {{.Name}} {{index .Config.Labels "boxset.dev-run"}} {{.Image}}' "$1" 2>/dev/null) || return 1
	[ "$_dr_obs" = "$1 $2 $3 $4" ] || return 1
	_dr_state=$(timeout 30 docker inspect --format '{{.State.Status}} {{.State.ExitCode}}' "$1" 2>/dev/null) || return 1
	case $_dr_state in
	running\ *)
		timeout 30 docker kill "$1" >/dev/null 2>&1 || return 1
		_dr_wait=$(timeout 60 docker wait "$1" 2>/dev/null) || return 1
		case $_dr_wait in '' | *[!0-9]*) return 1 ;; esac
		_dr_state=$(timeout 30 docker inspect --format '{{.State.Status}} {{.State.ExitCode}}' "$1" 2>/dev/null) || return 1
		[ "$_dr_state" = "exited $_dr_wait" ] || return 1
		;;
	esac
	case $_dr_state in
	created\ * | exited\ *)
		_dr_exit=${_dr_state#* }
		case $_dr_exit in '' | *[!0-9]*) return 1 ;; esac
		;;
	*) return 1 ;;
	esac
	_dr_obs=$(timeout 30 docker inspect --format '{{.Id}} {{.Name}} {{index .Config.Labels "boxset.dev-run"}} {{.Image}}' "$1" 2>/dev/null) || return 1
	[ "$_dr_obs" = "$1 $2 $3 $4" ] || return 1
	[ "$DRIVER_CLEANFAIL" = 0 ] || return 1
	DRIVER_REMOVING=$1
	timeout 60 docker rm "$1" >/dev/null 2>&1 || return 1
	_dr_abs=$(timeout 30 docker ps -a --no-trunc --filter "id=$1" --format '{{.ID}}' 2>/dev/null && printf x) || return 1
	[ "$_dr_abs" = x ] || return 1
	DRIVER_REMOVING=
}
driver_cleanup_owned() {
	[ -z "$DRIVER_REMOVING" ] || DRIVER_CLEANFAIL=1
	[ "$DRIVER_CLEANFAIL" = 0 ] || return 1
	_dco_status=0
	[ ! -e "$TMP/owned.list" ] || while read -r _dco_id _dco_name _dco_run _dco_img; do
		driver_remove "$_dco_id" "$_dco_name" "$_dco_run" "$_dco_img" || _dco_status=1
	done <"$TMP/owned.list"
	if [ "$_dco_status" = 0 ] && [ -e "$TMP/owned.list" ]; then
		: >"$TMP/owned.list" || _dco_status=1
	fi
	[ "$_dco_status" = 0 ] || DRIVER_CLEANFAIL=1
	return "$_dco_status"
}
driver_cleanup() {
	_dc_status=$?
	trap - EXIT
	trap 'DRIVER_CLEANFAIL=1' HUP INT TERM
	if ! driver_cleanup_owned; then
		printf 'dev-run-test: cleanup_failed\n' >&2
		[ "$_dc_status" != 0 ] || _dc_status=125
	fi
	if [ "$_dc_status" = 0 ] && [ "$FAILS" = 0 ]; then
		rm -rf "$TMP"
	else
		printf 'dev-run-test: diagnostics_retained=%s\n' "$TMP" >&2
	fi
	exit "$_dc_status"
}
trap driver_cleanup EXIT
trap 'exit 125' HUP INT TERM

# pass NAME: every credit in this driver goes through the shared classifier: a plain control is credited only as a
# GREEN whose assertion already held, so its target must have been reached and its setup, infrastructure and unknown
# observations must be clear (rg_verdict); only the classifier's own meta-tests (META=1) are exempt.
pass() {
	if [ "$META" = 1 ] || rg_verdict green 0; then
		printf 'ok - %s\n' "$1"
		PASSES=$((PASSES + 1))
	else
		fail "$1" "credit refused by the classifier:$RG_WHY $OBS"
	fi
}
fail() {
	printf 'not ok - %s: %s\n' "$1" "$2"
	FAILS=$((FAILS + 1))
	CASE_FAILED=1
}
expect() { # expect NAME GOT WANT
	if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "got '$2', want '$3'"; fi
}
reason() { # reason NAME WORD: stderr carries the fixed word
	if grep -Fq "dev-run: $2" "$TMP/rerr"; then pass "$1"; else fail "$1" "stderr lacks 'dev-run: $2': $(head -c 400 "$TMP/rerr")"; fi
}
noreason() { # noreason NAME WORD
	if grep -Fq "dev-run: $2" "$TMP/rerr"; then fail "$1" "stderr unexpectedly has 'dev-run: $2'"; else pass "$1"; fi
}

# --- runner invocation ---------------------------------------------------------------
RUNNER=$ISO/scripts/dev-run.sh
rrx() { # rrx DIR RUNNER ARGS...: sets RS; stdout $TMP/rout, stderr $TMP/rerr
	_xd=$1
	_xr=$2
	shift 2
	(cd "$_xd" && "$_xr" "$@") >"$TMP/rout" 2>"$TMP/rerr"
	RS=$?
	rerr_seen
	_xc=$(cname)
	[ -z "$_xc" ] || driver_run_owned "$_xc" || SETUP=1
}
# plain_target [WORD]: the target observation of a plain control's own runner run (its stderr is $TMP/rerr). The runner speaking is never evidence by
# itself (an earlier refusal speaks too): a control that expects the child to run is reached only when the runner's identity line, printed immediately
# before the child starts, is there; a control that expects the runner's own fixed refusal is reached only when that exact word is spoken. Anything else
# leaves the case unreached, so every credit of it is refused.
RUNNER_STARTED_RE='^dev-run: image=sha256:[0-9a-f]{64} inputs=[0-9a-f]{64} timeout=[0-9]+s container=boxset-dev-run-[0-9a-f]{16} log=none$'
plain_target() {
	if [ -n "${1:-}" ]; then
		grep -Fq "dev-run: $1" "$TMP/rerr" 2>/dev/null && reached
	else
		grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" 2>/dev/null && reached
	fi
	return 0
}
# rrp [-w WORD] [-s STATUS] DIR RUNNER ARGS...: a plain control run in a fresh case; its target is plain_target and its intended final status is declared by plain_declare
# (STATUS, else 125 when a refusal WORD is expected, else 0): rg_verdict refuses every credit of the case while the real status is another one, whatever order its assertions run in
rrp() {
	_rpw=
	_rps=
	while :; do
		case ${1:-} in
		-w)
			_rpw=$2
			shift 2
			;;
		-s)
			_rps=$2
			shift 2
			;;
		*) break ;;
		esac
	done
	rg_reset
	rrx "$@"
	plain_target "$_rpw"
	plain_declare "$_rpw" "$_rps"
}
rr() { # rr [-w WORD] [-s STATUS] ARGS...: rrp against the isolated checkout and its runner copy
	_rra=
	while :; do
		case ${1:-} in
		-w | -s)
			_rra="$_rra $1 $2"
			shift 2
			;;
		*) break ;;
		esac
	done
	# shellcheck disable=SC2086
	rrp $_rra "$ISO" "$RUNNER" "$@"
}
# plain_declare WORD STATUS: the intended final runner status of one plain run: STATUS when given, else the runner's own refusal status 125 when a refusal WORD is expected,
# else 0. It is the one place a plain case states what its run must end with.
plain_declare() {
	PLAIN_RAN=1
	if [ -n "${2:-}" ]; then PLAIN_WANT=$2; elif [ -n "${1:-}" ]; then PLAIN_WANT=125; else PLAIN_WANT=0; fi
}
# plain_seen [WORD [STATUS]]: after a plain control's own runner invocation: its stderr is recorded, its target is plain_target and its intended status is declared
plain_seen() {
	rerr_seen
	plain_target "${1:-}"
	plain_declare "${1:-}" "${2:-}"
}
# ctl_begin: a fresh case for a plain control that reads host state directly (no runner run)
ctl_begin() {
	rg_reset
	reached
}
cname() { grep -o 'container=boxset-dev-run-[0-9a-f]\{16\}' "$TMP/rerr" | head -n 1 | cut -d= -f2; }
runid() { cname | sed 's/^boxset-dev-run-//'; }

# cstate_to SECONDS NAME: present | absent | unknown. Only an empty answer (absent) or the exact requested name
# (present) from a status-0 query is an observation; a failed or timed-out query and any other output are unknown,
# never absence.
cstate_to() {
	_cso=$(timeout "$1" docker ps -a --filter "name=^$2\$" --format '{{.Names}}' 2>/dev/null) || {
		printf unknown
		return
	}
	case $_cso in
	'') printf absent ;;
	"$2") printf present ;;
	*) printf unknown ;;
	esac
}
# cstate NAME: CST is present, absent or unknown (cstate_to); an unknown observation is never RED or GREEN evidence. It is recorded in the pre-created
# unknown record and, when that record cannot be written, as SETUP: this runs in the parent shell (never inside a command substitution that could drop
# the contamination), so a failed recording contaminates the case whoever reads CST, an assertion or only a diagnostic.
CST=
cstate() {
	CST=$(cstate_to 30 "$1")
	[ "$CST" != unknown ] || unknown_obs || SETUP=1
}
gone() { # gone NAME CONTEXT: the named owned container is absent by a status-checked query
	if [ -z "$1" ]; then
		fail "$2" "no container name was observed for this case"
		return
	fi
	cstate "$1"
	expect "$2" "$CST" absent
}

hexline() { printf 'ARG '; printf '%s' "$1" | od -An -v -tx1 | tr -d ' \n'; echo; }

# mutate_file FILE OLD NEW: exact-string replace of the first occurrence in place, read back: the
# written bytes must be the intended change (and a real change), else the construction failed.
mutate_file() {
	_mfc=$(cat "$1"; printf x)
	_mfc=${_mfc%x}
	case $_mfc in
	*"$2"*) ;;
	*)
		fail "mutant setup" "pattern not found in $1: $2"
		return 1
		;;
	esac
	_mfw="${_mfc%%"$2"*}$3${_mfc#*"$2"}"
	printf '%s' "$_mfw" >"$1"
	_mfr=$(cat "$1"; printf x)
	if [ "${_mfr%x}" != "$_mfw" ] || [ "$_mfw" = "$_mfc" ]; then
		fail "mutant setup" "the replacement was not read back as the intended change in $1: $2"
		return 1
	fi
}
# mutate_file_second FILE OLD NEW: exact-string replace of the SECOND occurrence in place, read back.
# The two bench_obs opt-in guards share one token; an occurrence-targeted mutant reaches the rescan
# site that a first-occurrence-only replace can never touch.
mutate_file_second() {
	_mfs=$(cat "$1"; printf x)
	_mfs=${_mfs%x}
	_mfs_head=${_mfs%%"$2"*}
	_mfs_rest=${_mfs#*"$2"}
	case $_mfs_rest in
	*"$2"*) ;;
	*)
		fail "mutant setup" "pattern not present twice in $1: $2"
		return 1
		;;
	esac
	_mfs_new="${_mfs_head}$2${_mfs_rest%%"$2"*}$3${_mfs_rest#*"$2"}"
	printf '%s' "$_mfs_new" >"$1"
	_mfs_r=$(cat "$1"; printf x)
	if [ "${_mfs_r%x}" != "$_mfs_new" ] || [ "$_mfs_new" = "$_mfs" ]; then
		fail "mutant setup" "the second-occurrence replacement was not read back as the intended change in $1: $2"
		return 1
	fi
}
# variant NAME [OLD NEW]...: a SHA-bound copy of the runner with injected seams. Every replacement must
# be constructed and read back; a partly built variant is removed and can never run or earn a RED.
variant() {
	_vnm=$1
	shift
	rm -f "$MUT/$_vnm.sh"
	cp "$SRC/scripts/dev-run.sh" "$MUT/$_vnm.sh"
	chmod +x "$MUT/$_vnm.sh"
	while [ $# -ge 2 ]; do
		if ! mutate_file "$MUT/$_vnm.sh" "$1" "$2"; then
			rm -f "$MUT/$_vnm.sh"
			return 1
		fi
		shift 2
	done
	return 0
}
# gvariant NAME FILE OLD NEW...: a SHA-bound compiled copy of the host helper (deploy/dev/redact), the only Go the runner executes (-check, -cap, -tail). A private
# context holds copies of the isolated checkout's .dockerignore, go.mod and deploy/dev/redact/; every replacement is applied to FILE (main.go) inside it, read
# back, and the changed file's SHA is recorded in $MUT/NAME.csha. $MUT/NAME.sh is a runner copy whose only change is the helper-build context operand, which now
# points at that context: callbacks keep their cwd (the isolated checkout) and the work image still builds from it. A partly built copy is removed and can never
# run or earn a RED; one that does not compile ends in redact_unavailable, which is infrastructure (INFRA_RE), never RED.
GCTX_OLD='--output "type=local,dest=$T/bin" . >/dev/null 2>&1 || die redact_unavailable'
gvariant() {
	_gvn=$1
	_gvf=$2
	shift 2
	rm -rf "$MUT/ctx-$_gvn" "$MUT/$_gvn.sh" "$MUT/$_gvn.csha"
	mkdir -p "$MUT/ctx-$_gvn/deploy/dev" || return 1
	if ! cp "$ISO/.dockerignore" "$ISO/go.mod" "$MUT/ctx-$_gvn/" || ! cp -R "$ISO/deploy/dev/redact" "$MUT/ctx-$_gvn/deploy/dev/"; then
		rm -rf "$MUT/ctx-$_gvn"
		return 1
	fi
	while [ $# -ge 2 ]; do
		if ! mutate_file "$MUT/ctx-$_gvn/deploy/dev/redact/$_gvf" "$1" "$2"; then
			rm -rf "$MUT/ctx-$_gvn"
			return 1
		fi
		shift 2
	done
	if ! fhash "$MUT/ctx-$_gvn/deploy/dev/redact/$_gvf" >"$MUT/$_gvn.csha"; then
		rm -rf "$MUT/ctx-$_gvn"
		return 1
	fi
	cp "$SRC/scripts/dev-run.sh" "$MUT/$_gvn.sh" && chmod +x "$MUT/$_gvn.sh" || return 1
	if ! mutate_file "$MUT/$_gvn.sh" "$GCTX_OLD" "--output \"type=local,dest=\$T/bin\" $MUT/ctx-$_gvn >/dev/null 2>&1 || die redact_unavailable"; then
		rm -f "$MUT/$_gvn.sh"
		return 1
	fi
}
# fiso NAME: an isolated checkout copy for Dockerfile/source fault copies; sets FISO.
fiso() {
	FISO=$TMP/f-$1
	if ! { rm -rf "$FISO" && cp -a "$ISO" "$FISO" && mkdir -p "$FISO/testdata" "$FISO/docs/spikes/issue-drafts"; }; then
		printf 'dev-run-test: isolated fixture setup failed\n' >&2
		exit 125
	fi
}
# --- the shared classifier ----------------------------------------------------------------------------------
# Every RED and GREEN credit goes through rg_verdict: redgreen (runner, validator, redactor and S5 mutants),
# go_mutant (named Go tests), holds (single controls) and the host-loss results. A callback reports three things
# separately: REACHED (reached: set only after every prerequisite succeeded and the intended target observation
# was read), contamination (SETUP; an infrastructure failure on any runner stderr; an unknown Docker observation)
# and the assertion's own status. RED needs the target reached, the contamination clear and the assertion
# refused; GREEN needs the target reached, the contamination clear and the assertion held; every other
# combination is a failure, never RED or GREEN.
INFRA_RE='dev-run: (image_build_failed|docker_unavailable|redact_unavailable|host_tool_missing|capture_host_tool_missing|temp_dir_failed|not_repo_root|repo_path_unsupported)'
# CTRL_FATAL_RE: the controller's own panic or Go runtime fatal error prints its trace on the runner's stderr and exits 2 or 125. That text and
# its numeric status can never stand for an intended child result: it is infrastructure whatever the status coincides with.
CTRL_FATAL_RE='^(panic: |fatal error: |goroutine [0-9]+ \[|runtime: |\[signal )'
reached() { REACHED=1; }
# unknown_obs: record an unknown Docker observation as one appended byte of the pre-created record (it needs no new
# inode and crosses command substitutions); a record that could not be written fails and is never a clean observation
unknown_obs() { { printf u >>"$TMP/unknown"; } 2>/dev/null; }
# rerr_seen: called after every runner stderr capture; an infrastructure failure of any of several runners stays recorded
rerr_seen() {
	if grep -Eq "$INFRA_RE" "$TMP/rerr" 2>/dev/null || grep -Eq "$CTRL_FATAL_RE" "$TMP/rerr" 2>/dev/null; then { printf i >>"$TMP/infra"; } 2>/dev/null || SETUP=1; fi
	if grep -Fq 'dev-run: cleanup_failed' "$TMP/rerr" 2>/dev/null && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" 2>/dev/null; then DRIVER_CLEANFAIL=1; fi
}
# intended_refusal WORD FILE: FILE is the stderr of a run whose intended outcome is the fixed refusal WORD (an infrastructure word). Only that exact
# line is exempt from infrastructure attribution: the rest of the stream is judged by rerr_seen, so an earlier redactor, host-tool or setup failure stays
# contamination. Succeeds when the word was spoken; the caller adds its own positive observation of the injected step.
intended_refusal() {
	grep -Fxv "dev-run: $1" "$2" >"$TMP/rerr" 2>/dev/null
	[ $? -le 1 ] || SETUP=1
	rerr_seen
	grep -Fxq "dev-run: $1" "$2" 2>/dev/null
}
infra_failure() { [ -s "$TMP/infra" ] || grep -Eq "$INFRA_RE" "$TMP/rerr" 2>/dev/null || grep -Eq "$CTRL_FATAL_RE" "$TMP/rerr" 2>/dev/null; }
s5_done() { grep -Eq '^S5-(ADMISSION-(PASS|FAIL)|MANIFEST-ONLY-PASS) ' "$TMP/rout"; }
rg_reset() {
	OBS=
	SETUP=0
	REACHED=0
	CASE_FAILED=0
	PLAIN_RAN=0
	PLAIN_WANT=
	{ true >"$TMP/unknown" && true >"$TMP/infra" && true >"$TMP/rerr"; } 2>/dev/null || SETUP=1
}
# rg_verdict ROLE STATUS: ROLE red (the assertion must have been refused on a mutant) or green (it must hold on
# the original or a fault copy); STATUS is the callback's assertion status. Credited only when it returns 0;
# RG_WHY names every reason otherwise.
rg_verdict() {
	RG_WHY=
	[ "$REACHED" = 1 ] || RG_WHY="$RG_WHY the intended target was never reached;"
	[ "$SETUP" = 0 ] || RG_WHY="$RG_WHY a setup prerequisite failed;"
	! infra_failure || RG_WHY="$RG_WHY an infrastructure failure was recorded;"
	[ ! -s "$TMP/unknown" ] || RG_WHY="$RG_WHY an unknown Docker observation was recorded;"
	[ "$CASE_FAILED" = 0 ] || RG_WHY="$RG_WHY an earlier assertion of this case failed;"
	[ "$PLAIN_RAN" = 0 ] || { [ -n "$PLAIN_WANT" ] && [ "${RS:-}" = "$PLAIN_WANT" ]; } || RG_WHY="$RG_WHY the runner status ${RS:-none} is not the intended status ${PLAIN_WANT:-none} of this plain run;"
	case $1:$2 in
	red:0) RG_WHY="$RG_WHY the assertion held on the mutant;" ;;
	green:0) ;;
	green:*) RG_WHY="$RG_WHY the assertion failed on the original;" ;;
	red:*) ;;
	*) RG_WHY="$RG_WHY unknown role;" ;;
	esac
	[ -z "$RG_WHY" ]
}
# redgreen NAME FN RED_RUNNER GREEN_RUNNER: the same named assertion FN must be refused on the SHA-bound mutant
# (RED) and hold on the original or fault copy (GREEN), each through rg_verdict.
redgreen() {
	_rgn=$1
	_rgf=$2
	_rgr=$3
	_rgg=$4
	if [ ! -f "$_rgr" ] || [ ! -f "$_rgg" ]; then
		fail "$_rgn" "the mutant or the original was not constructed (setup failed above): $_rgr / $_rgg"
		return
	fi
	_rgs=$(sha256sum <"$_rgr")
	_rgcs=$(cat "${_rgr%.sh}.csha" 2>/dev/null)
	rg_reset
	_rgc=0
	"$_rgf" "$_rgr" || _rgc=$?
	if rg_verdict red "$_rgc"; then pass "$_rgn RED on mutant sha ${_rgs%% *}${_rgcs:+ (controller sha $_rgcs)} (observed: $OBS)"; else fail "$_rgn (mutant sha ${_rgs%% *}${_rgcs:+, controller sha $_rgcs})" "$RG_WHY $OBS"; fi
	rg_reset
	_rgc=0
	"${RG_GREEN_FN:-$_rgf}" "$_rgg" || _rgc=$?
	if rg_verdict green "$_rgc"; then pass "$_rgn GREEN on original"; else fail "$_rgn original" "$RG_WHY $OBS"; fi
}
# holds NAME FN ARGS...: one GREEN-only control (a fault copy that must be refused, a plain assertion) through
# the same classifier
holds() {
	_hn=$1
	_hf=$2
	shift 2
	rg_reset
	_hc=0
	"$_hf" "$@" || _hc=$?
	if rg_verdict green "$_hc"; then pass "$_hn"; else fail "$_hn" "$RG_WHY $OBS"; fi
}
# --- the monotonic clock ------------------------------------------------------------------------------------------
# Durations and deadlines use CLOCK_MONOTONIC through the shared `redact -clock` helper ("SECONDS.CC" floored to 10 ms), never wall-clock
# nanoseconds, which can step backward, and never /proc/uptime. MONO_NS is a lower bound: the true time is below MONO_NS + MONO_RES.
# shellcheck disable=SC2034 # used by the host-loss watcher and the closure-window oracle
MONO_RES=10000000
MONO_LAST=0
mono_parse() { # mono_parse TEXT: MONO_NS is the clock text in nanoseconds; a malformed text fails
	case $1 in [0-9]*.[0-9][0-9]) ;; *) return 1 ;; esac
	_mpi=${1%.??}
	_mpf=${1#"$_mpi".}
	case $_mpi$_mpf in *[!0-9]*) return 1 ;; esac
	_mpc=$_mpi$_mpf
	while case $_mpc in 0?*) true ;; *) false ;; esac; do _mpc=${_mpc#0}; done
	MONO_NS=$((_mpc * 10000000))
}
mono_ns() { # mono_ns: one reading of the shared CLOCK_MONOTONIC helper (`redact -clock`, floored to 10 ms); a failed, timed-out, malformed or backward reading fails and is never a time. There is no fallback clock.
	[ -n "$CLOCK" ] && [ -x "$CLOCK" ] || return 1
	_mt=$(timeout 2 "$CLOCK" -clock </dev/null 2>/dev/null) || return 1
	mono_parse "$_mt" || return 1
	[ "$MONO_NS" -ge "$MONO_LAST" ] || return 1
	MONO_LAST=$MONO_NS
}
# ns_budget NS: BUDGET is NS as the whole-seconds.milliseconds text a query budget takes, floored (never above NS)
ns_budget() {
	_nbm=$(($1 / 1000000))
	_nbf=$((_nbm % 1000))
	case $_nbf in ?) _nbf=00$_nbf ;; ??) _nbf=0$_nbf ;; esac
	BUDGET=$((_nbm / 1000)).$_nbf
}
# --- host-loss results: case-owned deferred state ---------------------------------------------------------------------
# Each registered case owns its contamination (launcher, readiness polling, runner stderr, unknown queries) in
# $HLD/KEY.taint; the deferred verdict loads it and never resets it away. A taint that could not even be written is kept
# in the shell (HL_TAINT_FAIL).
HLD=$TMP/hl
HL_TAINT_FAIL=
hl_taint() { # hl_taint KEY unknown|setup DETAIL
	{ printf '%s %s\n' "$2" "$3" >>"$HLD/$1.taint"; } 2>/dev/null || HL_TAINT_FAIL="$HL_TAINT_FAIL $1"
}
# shellcheck disable=SC2034 # HR_T and HR_D are the reading and deadline bound of a deferred result, set for the reporters of a host-loss proof
hl_result() { # hl_result KEY: sets HR_R HR_T HR_D (missing: never registered; unobserved: the watcher never read its registration)
	HR_R=missing
	HR_T=0
	HR_D=0
	if [ -s "$HLD/$1.res" ]; then
		read -r HR_R HR_T HR_D <"$HLD/$1.res"
	elif [ -e "$HLD/$1.reg" ] && [ ! -e "$HLD/$1.seen" ]; then
		HR_R=unobserved
	fi
}
hl_flags() { # hl_flags KEY: the result and the case's own contamination as classifier state. Only gone (observed absent inside
	# its own deadline) and expired-present (observed present by a query that started at or after it) are target
	# observations; an unknown result, an unobserved tail (late-gone) and every taint are contamination.
	hl_result "$1"
	rg_reset
	case $HR_R in
	gone | expired-present) reached ;;
	unknown | late-gone) unknown_obs || SETUP=1 ;;
	*) SETUP=1 ;;
	esac
	if [ -s "$HLD/$1.taint" ]; then
		while read -r _tk _td; do
			case $_tk in unknown) unknown_obs || SETUP=1 ;; *) SETUP=1 ;; esac
		done <"$HLD/$1.taint"
	fi
	case " $HL_TAINT_FAIL " in *" $1 "*) SETUP=1 ;; esac
}
hl_credit() { # hl_credit green|red KEY: the classifier verdict of one deferred host-loss result (the assertion holds iff gone)
	hl_flags "$2"
	_hcs=1
	[ "$HR_R" != gone ] || _hcs=0
	rg_verdict "$1" "$_hcs"
}
hl_terminal() { # hl_terminal STATE: the first status-checked query that started at or after the case's own deadline
	case $1 in
	present) printf expired-present ;;
	absent) printf late-gone ;;
	*) printf unknown ;;
	esac
}
# --- the trusted supervisor hash oracle ----------------------------------------------------------------------
# Four operands, four records: 64 lowercase hex, two spaces and that exact operand, in order, from a status-0 query.
SUP_HASH_PATHS='/usr/bin/stat /usr/bin/sh /usr/bin/cat /usr/local/share/boxset/inputs.sha256'
hash_records_ok() { # hash_records_ok TEXT
	_hrw=$SUP_HASH_PATHS
	_hrn=0
	while IFS= read -r _hrl; do
		_hrn=$((_hrn + 1))
		_hrd=${_hrl%%  *}
		set -- $_hrw
		[ $# -ge 1 ] || return 1
		[ "${#_hrd}" = 64 ] || return 1
		case $_hrd in *[!0-9a-f]*) return 1 ;; esac
		[ "$_hrl" = "$_hrd  $1" ] || return 1
		shift
		_hrw=$*
	done <<EOF
$1
EOF
	[ "$_hrn" = 4 ] && [ -z "$_hrw" ]
}
sup_hashes() { # sup_hashes CTR: prints the four validated records; nonzero and silent on a failed query or any malformed record
	_sh=$(timeout 30 docker exec -u 65534:65534 "$1" /usr/bin/sha256sum $SUP_HASH_PATHS 2>/dev/null) || return 1
	hash_records_ok "$_sh" || return 1
	printf '%s\n' "$_sh"
}
hr_expect() { expect "hash oracle: $1" "$(hash_records_ok "$2" && echo accepted || echo rejected)" "$3"; } # hr_expect NAME TEXT accepted|rejected
oracle_self_check() {
	_od=$(printf '%064d' 0)
	_o1="$_od  /usr/bin/stat"
	_o2="$_od  /usr/bin/sh"
	_o3="$_od  /usr/bin/cat"
	_o4="$_od  /usr/local/share/boxset/inputs.sha256"
	_nl='
'
	hr_expect "the four exact records are accepted" "$_o1$_nl$_o2$_nl$_o3$_nl$_o4" accepted
	hr_expect "three records are rejected" "$_o1$_nl$_o2$_nl$_o3" rejected
	hr_expect "five records are rejected" "$_o1$_nl$_o2$_nl$_o3$_nl$_o4$_nl$_o4" rejected
	hr_expect "a wrong operand path is rejected" "$_o1$_nl$_od  /usr/bin/zz$_nl$_o3$_nl$_o4" rejected
	hr_expect "records out of order are rejected" "$_o2$_nl$_o1$_nl$_o3$_nl$_o4" rejected
	hr_expect "a 63-digit digest is rejected" "$_o1$_nl$(printf '%063d' 0)  /usr/bin/sh$_nl$_o3$_nl$_o4" rejected
	hr_expect "an uppercase digest is rejected" "$_o1$_nl$(printf '%064d' 0 | tr 0 A)  /usr/bin/sh$_nl$_o3$_nl$_o4" rejected
	hr_expect "a one-space separator is rejected" "$_o1$_nl$_od /usr/bin/sh$_nl$_o3$_nl$_o4" rejected
	hr_expect "trailing text after an operand is rejected" "$_o1$_nl$_o2$_nl$_o3$_nl$_o4 x" rejected
	hr_expect "empty output is rejected" "" rejected
}
# --- the permanent classifier self-check ---------------------------------------------------------------------
# `scripts/dev-run-test.sh --classifier-self-check` runs only this (no container, no build) and the full proof
# begins with it. Ten outcome controls go through the real redgreen and rg_verdict with a synthetic target that
# sets exactly the state it describes through the real flag seams (reached, SETUP, a runner stderr infrastructure
# line, the unknown-observation flag): an unreached refusal and success are rejected; a reached refusal and
# success with setup, infrastructure or unknown set independently are rejected; only a clean reached refusal is
# RED and a clean reached success GREEN. Each guard is then removed from the extracted real rg_verdict text and
# the same five pairs must credit exactly that guard's two controls.
G_REACH='[ "$REACHED" = 1 ] || RG_WHY="$RG_WHY the intended target was never reached;"'
G_SETUP='[ "$SETUP" = 0 ] || RG_WHY="$RG_WHY a setup prerequisite failed;"'
G_INFRA='! infra_failure || RG_WHY="$RG_WHY an infrastructure failure was recorded;"'
G_UNK='[ ! -s "$TMP/unknown" ] || RG_WHY="$RG_WHY an unknown Docker observation was recorded;"'
G_CASE='[ "$CASE_FAILED" = 0 ] || RG_WHY="$RG_WHY an earlier assertion of this case failed;"'
G_PLAIN='[ "$PLAIN_RAN" = 0 ] || { [ -n "$PLAIN_WANT" ] && [ "${RS:-}" = "$PLAIN_WANT" ]; } || RG_WHY="$RG_WHY the runner status ${RS:-none} is not the intended status ${PLAIN_WANT:-none} of this plain run;"'
sc_state() { # the synthetic case state: exactly what SC_REACH SC_SETUP SC_INFRA SC_UNK describe, through the real flag seams
	[ "$SC_REACH" = 0 ] || reached
	[ "$SC_SETUP" = 0 ] || SETUP=1
	if [ "$SC_INFRA" != 0 ]; then
		printf 'dev-run: image_build_failed\n' >"$TMP/rerr"
		rerr_seen
	fi
	[ "$SC_UNK" = 0 ] || unknown_obs
}
sc_cb() { # the synthetic target: the mutant runner refuses (status 1), the original holds (status 0)
	sc_state
	case $1 in *sc-mut) return 1 ;; *) return 0 ;; esac
}
sc_credits() { # sc_credits NAME REACH SETUP INFRA UNK: SC_R / SC_G are 1 when the classifier credited RED / GREEN
	SC_REACH=$2
	SC_SETUP=$3
	SC_INFRA=$4
	SC_UNK=$5
	_scc=$(redgreen "selfcheck $1" sc_cb "$TMP/sc-mut" "$TMP/sc-orig")
	SC_R=0
	SC_G=0
	case $_scc in *"selfcheck $1 RED on mutant"*) SC_R=1 ;; esac
	case $_scc in *"selfcheck $1 GREEN on original"*) SC_G=1 ;; esac
}
sc_pairs() { # the five outcome pairs as "name:RG ..." (R, G are the credited flags)
	_scp=
	for _scx in 'unreached 0 0 0 0' 'setup 1 1 0 0' 'infra 1 0 1 0' 'unknown 1 0 0 1' 'clean 1 0 0 0'; do
		set -- $_scx
		sc_credits "$@"
		_scp="$_scp $1:$SC_R$SC_G"
	done
	printf '%s' "${_scp# }"
}
sc_pick() { # sc_pick RESULT NAME R|G: the credited flag of NAME's refusal (R) or success (G) control
	for _spk in $1; do
		[ "${_spk%%:*}" = "$2" ] || continue
		_spv=${_spk#*:}
		case $3 in R) printf '%s' "${_spv%?}" ;; G) printf '%s' "${_spv#?}" ;; esac
	done
}
sc_plain() { # sc_plain REACH SETUP INFRA UNK [WANT RS [FILE]]: 1 when the real plain `pass` credited a control in that state; WANT is the declared intended status (none: the run was made but its status never declared), RS the real one, FILE a perturbed rg_verdict
	_spo=$(
		META=0
		SC_REACH=$1 SC_SETUP=$2 SC_INFRA=$3 SC_UNK=$4
		rg_reset
		sc_state
		if [ -n "${5:-}" ]; then
			PLAIN_RAN=1
			PLAIN_WANT=$5
			[ "$5" != none ] || PLAIN_WANT=
			RS=$6
		fi
		[ -z "${7:-}" ] || . "$7"
		pass "plain control"
	)
	case $_spo in "ok - plain control") printf 1 ;; *) printf 0 ;; esac
}
plain_self_check() {
	sed -n '/^rg_verdict() {$/,/^}$/p' "$SELF" >"$TMP/plain-rgv.sh"
	cp "$TMP/plain-rgv.sh" "$TMP/plain-mut.sh"
	mutate_file "$TMP/plain-mut.sh" "$G_PLAIN" ':' || return
	expect "classifier self-check plain 1/5: a plain credit whose target was never reached is refused" "$(sc_plain 0 0 0 0)" 0
	expect "classifier self-check plain 2/5: a reached plain credit with a setup failure is refused" "$(sc_plain 1 1 0 0)" 0
	expect "classifier self-check plain 3/5: a reached plain credit with an infrastructure failure is refused" "$(sc_plain 1 0 1 0)" 0
	expect "classifier self-check plain 4/5: a reached plain credit with an unknown observation is refused" "$(sc_plain 1 0 0 1)" 0
	expect "classifier self-check plain 5/5: a clean reached plain credit is credited" "$(sc_plain 1 0 0 0)" 1
	expect "classifier self-check plain status 1/4: correct bytes with a late failure status (125 where 0 is intended) are refused" "$(sc_plain 1 0 0 0 0 125)" 0
	expect "classifier self-check plain status 2/4: the intended status held is credited" "$(sc_plain 1 0 0 0 0 0)" 1
	expect "classifier self-check plain status 3/4: another nonzero status than the intended one (7 wanted, 1 seen) is refused" "$(sc_plain 1 0 0 0 7 1)" 0
	expect "classifier self-check plain status 4/4: a plain run whose intended status was never declared is refused" "$(sc_plain 1 0 0 0 none 0)" 0
	expect "classifier self-check plain status: the gate-removed copy of the real classifier credits the wrong-status row, which counts as caught" "$(sc_caught "$(sc_plain 1 0 0 0 0 125 "$TMP/plain-mut.sh")" 1)" caught
}
sc_clock() { # sc_clock MODE TEXT PREV [FILE]: MONO_NS the real mono_ns reads from a CLOCK stub (MODE text: prints TEXT; fail: exits 1; hang: outlives its 2 s bound; none: CLOCK empty) after a previous reading PREV, or fail
	(
		_scd=$TMP/sck
		rm -rf "$_scd"
		mkdir -p "$_scd" || exit 1
		case $1 in
		text) printf '#!/bin/sh\nprintf "%%s\\n" "%s"\n' "$2" >"$_scd/clock" ;;
		fail) printf '#!/bin/sh\nexit 1\n' >"$_scd/clock" ;;
		hang) printf '#!/bin/sh\nsleep 5\nprintf "1.00\\n"\n' >"$_scd/clock" ;;
		esac
		chmod +x "$_scd/clock" 2>/dev/null
		CLOCK=$_scd/clock
		[ "$1" != none ] || CLOCK=
		[ -z "${4:-}" ] || . "$4"
		MONO_LAST=$3
		if mono_ns; then printf '%s' "$MONO_NS"; else printf fail; fi
	)
}
clock_self_check() {
	if ! sc_extract "$TMP/mono-real.sh" mono_ns; then
		fail "classifier self-check" "mono_ns could not be extracted from $SELF"
		return
	fi
	cp "$TMP/mono-real.sh" "$TMP/mono-mut.sh"
	mutate_file "$TMP/mono-mut.sh" '	_mt=$(timeout 2 "$CLOCK" -clock </dev/null 2>/dev/null) || return 1' '	if [ -z "$CLOCK" ]; then _mt=$(cut -d" " -f1 /proc/uptime) || return 1; else _mt=$(timeout 2 "$CLOCK" -clock </dev/null 2>/dev/null) || return 1; fi' || return
	mutate_file "$TMP/mono-mut.sh" '	[ -n "$CLOCK" ] && [ -x "$CLOCK" ] || return 1' ':' || return
	expect "classifier self-check clock: a well-formed helper reading is the floored text in nanoseconds" "$(sc_clock text 50879.64 0)" 50879640000000
	expect "classifier self-check clock: leading zeros are not octal" "$(sc_clock text 0.05 0)" 50000000
	expect "classifier self-check clock: a failed helper is not a time" "$(sc_clock fail '' 0)" fail
	expect "classifier self-check clock: a helper that outlives its 2 s bound (status 124) is not a time" "$(sc_clock hang '' 0)" fail
	expect "classifier self-check clock: text that is not digits.2digits is not a time" "$(sc_clock text 12.3 0):$(sc_clock text abc 0):$(sc_clock text '' 0):$(sc_clock text 1.2.34 0):$(sc_clock text 12.345 0):$(sc_clock text -1.00 0)" "fail:fail:fail:fail:fail:fail"
	expect "classifier self-check clock: a backward reading is not a time" "$(sc_clock text 12.30 12310000000)" fail
	expect "classifier self-check clock: an equal reading is accepted" "$(sc_clock text 12.31 12310000000)" 12310000000
	expect "classifier self-check clock: with CLOCK empty the real reader fails" "$(sc_clock none '' 0)" fail
	expect "classifier self-check clock: a /proc/uptime fallback copy completes a numeric reading with CLOCK empty, which counts as caught" "$(sc_isnum "$(sc_clock none '' 0 "$TMP/mono-mut.sh")")" caught
}
# --- the case latch (B01) ---------------------------------------------------------------------------------------------------------
# A case is one rg_reset scope. `fail` sets CASE_FAILED, rg_reset clears it and rg_verdict refuses every credit while it is set, so
# an intended outcome that failed can never be followed by a credited dependent control of the same case.
sc_latch() { # sc_latch ROW [RGV_FILE]: 1 when the real pass credited the dependent control of ROW
	_slo=$(
		META=0
		rg_reset
		reached
		[ -z "${2:-}" ] || . "$2"
		case $1 in
		failed) fail "intended outcome" "refused" >/dev/null ;;
		held) pass "intended outcome" >/dev/null ;;
		reset)
			fail "intended outcome" "refused" >/dev/null
			rg_reset
			reached
			;;
		esac
		pass "dependent control"
	)
	case $_slo in "ok - dependent control") printf 1 ;; *) printf 0 ;; esac
}
latch_self_check() {
	if ! sc_extract "$TMP/latch-rgv.sh" rg_verdict; then
		fail "classifier self-check" "rg_verdict could not be extracted from $SELF"
		return
	fi
	cp "$TMP/latch-rgv.sh" "$TMP/latch-mut.sh"
	mutate_file "$TMP/latch-mut.sh" "$G_CASE" ':' || return
	expect "classifier self-check latch 1/3: a failed intended outcome followed by a dependent credit is refused" "$(sc_latch failed)" 0
	expect "classifier self-check latch 2/3: a held intended outcome followed by a dependent credit is credited" "$(sc_latch held)" 1
	expect "classifier self-check latch 3/3: the next case after rg_reset is credited" "$(sc_latch reset)" 1
	expect "classifier self-check latch: the latch-removed copy credits the failed row, which counts as caught" "$([ "$(sc_latch failed "$TMP/latch-mut.sh")" = 1 ] && echo caught || echo missed)" caught
}
# --- the lint target (B02) ------------------------------------------------------------------------------------------------------------
# s5_lines LINE_RE: every blocked or unlisted line of the admission output is one the intended outcome names (a full-line ERE prefix); any other row
# is an unrelated failure: setup, never the target's outcome. An output with no such line (a PASS) holds vacuously.
s5_lines() {
	if grep -E '^ADMISSION-(BLOCKED|UNLISTED) ' "$TMP/rout" | grep -Ev "^($1)" | grep -q .; then
		OBS="$OBS; a blocked or unlisted row outside the intended outcome"
		SETUP=1
		return 1
	fi
	return 0
}
RA_LINT_ROW='ADMISSION-BLOCKED golangci-lint: planted printf defect not rejected with a named diagnostic \(status 0\):'
# ra_target: the lint target of the real admission is reached in exactly two shapes: (a) the CONTROL golangci-lint line with the PASS summary and no
# blocked or unlisted row; (b) the planted-defect block as the only blocked or unlisted row with S5-ADMISSION-FAIL blocked=1 unlisted=0 and status 1.
# Any other blocked or unlisted row is setup through s5_lines.
ra_target() {
	s5_lines "$RA_LINT_ROW" || return 1
	if grep -Eq '^CONTROL golangci-lint ' "$TMP/rout" && grep -Eq '^S5-ADMISSION-PASS blocked=0 unlisted=0 rows=' "$TMP/rout"; then
		reached
		return 0
	fi
	if [ "$(grep -Ec '^ADMISSION-(BLOCKED|UNLISTED) ' "$TMP/rout")" = 1 ] && grep -Eq "^$RA_LINT_ROW" "$TMP/rout" && grep -Eq '^S5-ADMISSION-FAIL blocked=1 unlisted=0' "$TMP/rout" && [ "${RS:-}" = 1 ]; then
		reached
		return 0
	fi
	return 1
}
sc_ra() { # sc_ra ROW [FILE]: reached, setup or no for one synthetic admission output through the real ra_target and s5_lines
	(
		TMP=$TMP/scra
		rm -rf "$TMP"
		mkdir -p "$TMP" || exit 1
		rg_reset
		RS=0
		case $1 in
		controlpass) printf 'CONTROL golangci-lint 2.14.0\nS5-ADMISSION-PASS blocked=0 unlisted=0 rows=3\n' >"$TMP/rout" ;;
		planted)
			printf 'ADMISSION-BLOCKED golangci-lint: planted printf defect not rejected with a named diagnostic (status 0): x\nS5-ADMISSION-FAIL blocked=1 unlisted=0\n' >"$TMP/rout"
			RS=1
			;;
		controlunrelated)
			printf 'CONTROL golangci-lint 2.14.0\nADMISSION-BLOCKED ADM-099: category_invalid\nS5-ADMISSION-FAIL blocked=1 unlisted=0\n' >"$TMP/rout"
			RS=1
			;;
		plantedunrelated)
			printf 'ADMISSION-BLOCKED golangci-lint: planted printf defect not rejected with a named diagnostic (status 0): x\nADMISSION-BLOCKED ADM-099: category_invalid\nS5-ADMISSION-FAIL blocked=2 unlisted=0\n' >"$TMP/rout"
			RS=1
			;;
		esac
		[ -z "${2:-}" ] || . "$2"
		ra_target >/dev/null
		if [ "$REACHED" = 1 ] && [ "$SETUP" = 0 ]; then printf reached; elif [ "$SETUP" = 1 ]; then printf setup; else printf no; fi
	)
}
SC_RA_WANT='controlpass:reached planted:reached controlunrelated:setup plantedunrelated:setup'
sc_ram() { # sc_ram [FILE]
	printf 'controlpass:%s planted:%s controlunrelated:%s plantedunrelated:%s' "$(sc_ra controlpass "${1:-}")" "$(sc_ra planted "${1:-}")" "$(sc_ra controlunrelated "${1:-}")" "$(sc_ra plantedunrelated "${1:-}")"
}
lint_self_check() {
	if ! sc_extract "$TMP/ra-real.sh" ra_target; then
		fail "classifier self-check" "ra_target could not be extracted from $SELF"
		return
	fi
	cp "$TMP/ra-real.sh" "$TMP/ra-mut.sh"
	mutate_file "$TMP/ra-mut.sh" '	if grep -Eq '"'"'^CONTROL golangci-lint '"'"' "$TMP/rout" && grep -Eq '"'"'^S5-ADMISSION-PASS blocked=0 unlisted=0 rows='"'"' "$TMP/rout"; then' '	if grep -Eq '"'"'^CONTROL golangci-lint '"'"' "$TMP/rout"; then' || return
	mutate_file "$TMP/ra-mut.sh" '	s5_lines "$RA_LINT_ROW" || return 1' ':' || return
	expect "classifier self-check lint target: the control with the PASS summary and the planted defect alone are reached; an unrelated block beside either is setup" "$(sc_ram)" "$SC_RA_WANT"
	expect "classifier self-check lint target: the copy with the unrelated-row filter removed reaches the control beside an unrelated block, which counts as caught" "$([ "$(sc_ra controlunrelated "$TMP/ra-mut.sh")" = reached ] && echo caught || echo missed)" caught
}
# --- clock acquisition and its recovery diagnostic ---------------------------------------------------------------------------------------
# The full driver acquires the shared CLOCK_MONOTONIC helper once, after the isolated checkout exists and before the first runner case: the same
# host-redact build the runner makes, exported into a private 0700 temp, then one valid reading. Any failure is status 125 with no credits and one
# fixed, secret-safe line naming the phase and the runner-notes recovery; raw build, environment and URL output never reach it.
clock_diag() { # clock_diag PHASE
	printf 'dev-run-test: clock unavailable phase=%s recovery=docs/spikes/s5-version-admission.md (runner notes: scripts/dev-run.sh -- true shows the redacted bootstrap diagnostics; the clock checks are never bypassed)\n' "$1" >&2
}
clock_build() { # clock_build DEST: the host-redact build of the isolated checkout, exactly the runner's
	(cd "$ISO" && docker build --file deploy/dev/Dockerfile --target host-redact --output "type=local,dest=$1" .)
}
clock_acquire() { # clock_acquire BUILDER...: BUILDER DEST builds and exports the helper (phase acquire); one valid reading is the probe (phase probe); sets CLOCK
	_cad=$TMP/clock-bin
	rm -rf "$_cad"
	mkdir -m 0700 "$_cad" || { clock_diag acquire; return 1; }
	"$@" "$_cad" >/dev/null 2>&1 || { clock_diag acquire; return 1; }
	{ [ -f "$_cad/redact" ] && [ -x "$_cad/redact" ]; } || { clock_diag acquire; return 1; }
	CLOCK=$_cad/redact
	MONO_LAST=0
	mono_ns || { CLOCK=; clock_diag probe; return 1; }
	return 0
}
sc_clockacq() { # sc_clockacq KIND [FILE]: the status, the diagnostic and the CLOCK of the real clock_acquire over a stub builder; the stub's own output carries a credential-bearing URL that must never surface
	(
		_scd=$TMP/sca
		rm -rf "$_scd"
		mkdir -p "$_scd" || exit 1
		cat >"$_scd/build" <<'BUILD'
#!/bin/sh
echo "build output https://user:pw@h.example/x?token=tt" >&2
echo "build output https://user:pw@h.example/x?token=tt"
case $SCA_KIND in
fail) exit 1 ;;
missing) exit 0 ;;
esac
printf '#!/bin/sh\n' >"$1/redact"
case $SCA_KIND in
garbage) printf 'echo abc\n' >>"$1/redact" ;;
failing) printf 'exit 1\n' >>"$1/redact" ;;
ok) printf 'echo 7.25\n' >>"$1/redact" ;;
esac
case $SCA_KIND in unusable) ;; *) chmod +x "$1/redact" ;; esac
exit 0
BUILD
		chmod +x "$_scd/build"
		TMP=$_scd
		SCA_KIND=$1
		export SCA_KIND
		CLOCK=
		[ -z "${2:-}" ] || . "$2"
		clock_acquire "$_scd/build" >/dev/null 2>"$_scd/diag"
		_scs=$?
		_sco=$(cat "$_scd/diag")
		case $_sco in *pw@* | *token=tt* | *"build output"*) _scs="$_scs-leak" ;; esac
		printf '%s|%s|%s' "$_scs" "$_sco" "${CLOCK:+clock}"
	)
}
clockdiag_self_check() {
	if ! sc_extract "$TMP/clockacq-real.sh" clock_diag clock_acquire; then
		fail "classifier self-check" "clock_diag or clock_acquire could not be extracted from $SELF"
		return
	fi
	_cdp='dev-run-test: clock unavailable phase='
	_cdr=' recovery=docs/spikes/s5-version-admission.md (runner notes: scripts/dev-run.sh -- true shows the redacted bootstrap diagnostics; the clock checks are never bypassed)'
	expect "classifier self-check clock acquisition: a failed build is phase=acquire with the recovery pointer and no raw output" "$(sc_clockacq fail)" "1|${_cdp}acquire${_cdr}|"
	expect "classifier self-check clock acquisition: a build that exports no binary is phase=acquire" "$(sc_clockacq missing)" "1|${_cdp}acquire${_cdr}|"
	expect "classifier self-check clock acquisition: an unusable (not executable) binary is phase=acquire" "$(sc_clockacq unusable)" "1|${_cdp}acquire${_cdr}|"
	expect "classifier self-check clock acquisition: malformed clock output fails the probe, phase=probe" "$(sc_clockacq garbage)" "1|${_cdp}probe${_cdr}|"
	expect "classifier self-check clock acquisition: a failing clock binary fails the probe, phase=probe" "$(sc_clockacq failing)" "1|${_cdp}probe${_cdr}|"
	expect "classifier self-check clock acquisition: a valid reading leaves the ordinary path unchanged (status 0, no diagnostic, CLOCK set)" "$(sc_clockacq ok)" "0||clock"
	cp "$TMP/clockacq-real.sh" "$TMP/clockacq-nophase.sh"
	cp "$TMP/clockacq-real.sh" "$TMP/clockacq-nopointer.sh"
	mutate_file "$TMP/clockacq-nophase.sh" 'phase=%s recovery=' 'recovery=' || return
	mutate_file "$TMP/clockacq-nopointer.sh" ' recovery=docs/spikes/s5-version-admission.md (runner notes: scripts/dev-run.sh -- true shows the redacted bootstrap diagnostics; the clock checks are never bypassed)' '' || return
	expect "classifier self-check clock acquisition: a diagnostic without its phase is exactly the phase-less recovery line, which counts as caught" "$(sc_caught "$(sc_clockacq garbage "$TMP/clockacq-nophase.sh")" "1|dev-run-test: clock unavailable${_cdr}|")" caught
	expect "classifier self-check clock acquisition: a diagnostic without its recovery pointer is exactly the bare phase line, which counts as caught" "$(sc_caught "$(sc_clockacq garbage "$TMP/clockacq-nopointer.sh")" "1|${_cdp}probe|")" caught
}
sc_hl() { # sc_hl WORD [TAINT]: "RG" with n for a verdict not credited: R is RED credited, G is GREEN credited for the deferred result WORD
	_sho=$(
		HLD=$TMP/hlsc
		HL_TAINT_FAIL=
		rm -rf "$HLD"
		mkdir -p "$HLD"
		printf '%s 1 2\n' "$1" >"$HLD/k.res"
		[ -z "${2:-}" ] || hl_taint k "$2" injected
		if hl_credit red k; then printf R; else printf n; fi
		if hl_credit green k; then printf G; else printf n; fi
	)
	printf '%s' "$_sho"
}
hl_self_check() {
	expect "classifier self-check host loss 1/9: absence observed inside the deadline is GREEN only" "$(sc_hl gone)" nG
	expect "classifier self-check host loss 2/9: survival observed by a query at or after the deadline is RED only" "$(sc_hl expired-present)" Rn
	expect "classifier self-check host loss 3/9: absence first seen after the deadline (the unobserved tail) is neither RED nor GREEN" "$(sc_hl late-gone)" nn
	expect "classifier self-check host loss 4/9: an unknown observation is neither RED nor GREEN" "$(sc_hl unknown)" nn
	expect "classifier self-check host loss 5/9: a result never observed by the watcher is neither" "$(sc_hl unobserved)" nn
	expect "classifier self-check host loss 6/9: absence inside the deadline with an earlier unknown query of the same case is not GREEN" "$(sc_hl gone unknown)" nn
	expect "classifier self-check host loss 7/9: survival with an earlier unknown query of the same case is not RED" "$(sc_hl expired-present unknown)" nn
	expect "classifier self-check host loss 8/9: absence inside the deadline with a failed launcher or readiness of the same case is not GREEN" "$(sc_hl gone setup)" nn
	expect "classifier self-check host loss 9/9: the terminal query states map to survivor, unobserved tail and unknown" "$(hl_terminal present):$(hl_terminal absent):$(hl_terminal unknown)" "expired-present:late-gone:unknown"
}
# --- permanent controls of the actual producers --------------------------------------------------------------------------
# Plain-control targets, parent-owned unknown observations, readiness probes, the cross-clock registration, the host-loss watcher, the bounded terminal
# helper and the natural-cell receipts. The real functions are extracted from this file (sc_extract) and run in a subshell; the time-dependent ones run on a
# virtual clock (sim_install: mono_ns, sleep and date read and advance one file, the query is a scenario stub with its own latency), so no control depends on
# host scheduling. Each real producer is then perturbed against the same assertions: a perturbation must change the outcomes.
sc_extract() { # sc_extract OUT NAME...: the real driver text of each named multi-line function, from this file; fails when one is missing
	_sce=$1
	shift
	: >"$_sce" || return 1
	for _scn in "$@"; do
		sed -n "/^$_scn() {/,/^}\$/p" "$SELF" >>"$_sce"
		grep -q "^$_scn() {" "$_sce" || return 1
	done
}
sc_rg() { # sc_rg NAME OUTPUT: R then G as 1 or 0: whether the redgreen OUTPUT credits RED on the mutant and GREEN on the original
	case $2 in *"$1 RED on mutant"*) printf 1 ;; *) printf 0 ;; esac
	case $2 in *"$1 GREEN on original"*) printf 1 ;; *) printf 0 ;; esac
}
sc_caught() { # sc_caught GOT WANT: a mutation row is caught only when the mutant's completed control output is exactly the wrong outcome the row promises; an empty, malformed or failed outcome is never a catch
	if [ -n "$1" ] && [ "$1" = "$2" ]; then printf caught; else printf missed; fi
}
sc_isnum() { # sc_isnum TEXT: caught when TEXT is a completed numeric reading
	case $1 in '' | *[!0-9]*) printf missed ;; *) printf caught ;; esac
}
sc_hlwrong() { # sc_hlwrong MUTANT: the exact credits (RED then GREEN) the host-loss mutation promises on its row
	case $1 in
	stale | uplaunch) printf Rn ;; # survival credited where the container was gone or only inside the unobserved tail
	label) printf nn ;; # the survivor is no longer credited at all
	forget | late | lowrun | recfallback | runstatus | payload | order) printf nG ;; # absence credited where the table refuses it
	esac
}
sc_cfwrong() { # sc_cfwrong MUTANT: the exact terminal matrix the terminal-helper mutation promises
	case $1 in
	late) printf 'absent=0:absent:0:0:1 late=0:absent:0:0:1 never=1::1:0:1 unk=0:absent:0:1:1' ;;
	budget) printf 'absent=0:absent:0:0:1 late=1::1:0:0 never=1::1:0:0 unk=0:absent:0:1:1' ;;
	source) printf 'absent=0:absent:0:0:1 late=1::1:0:1 never=1::0:0:1 unk=0:absent:0:1:1' ;;
	unk) printf 'absent=0:absent:0:0:1 late=1::1:0:1 never=1::1:0:1 unk=0:absent:0:0:1' ;;
	esac
}
# dshim_write DIR REAL CLOCKCMD: the logging `docker` PATH shim that passes every call to REAL. CLOCKCMD is a command printing one reading of the shared
# monotonic clock (the `redact -clock` text); there is no default clock. Each call takes the token T=<shim pid>.<start reading> and appends `S T START ARGS`
# to $DLOG (ARGS with LF and CR mapped to ?, the record at most 4096 bytes), then reads the whole line back; a record that cannot be written and read back
# makes the shim exit 125 without invoking REAL. A `docker ps` query then runs REAL and appends `E T END STATUS [ANSWER]` to $DLOG.q (read back likewise;
# a failure exits 125 with no answer), prints the answer and exits with REAL's status; every other subcommand execs REAL after its S record.
# DSHIM_HOLD=<pattern> holds a call whose ARGS contain the pattern after its S record: the shim writes its parent (the native process-group leader) to
# $BAR/hold.pid, creates $BAR/hold.ready and waits up to 120 s for $BAR/hold.go, then execs REAL; on a timeout it exits 125 without invoking REAL.
dshim_write() {
	mkdir -p "$1" || return 1
	cat >"$1/docker" <<SHIM
#!/bin/sh
_t=\$(timeout 2 $3 </dev/null 2>/dev/null) || exit 125
_k=\$\$.\$_t
_a=\$(printf '%s' "\$*" | tr '\n\r' '??')
_l="S \$_k \$_t \$_a"
[ "\${#_l}" -le 4096 ] || exit 125
{ printf '%s\n' "\$_l" >>"\$DLOG"; } 2>/dev/null && grep -Fxq -- "\$_l" "\$DLOG" 2>/dev/null || exit 125
if [ -n "\${DSHIM_HOLD:-}" ]; then
	case \$_a in
	*"\$DSHIM_HOLD"*)
		echo \$PPID >"\$BAR/hold.pid"
		: >"\$BAR/hold.ready"
		_n=0
		while [ ! -e "\$BAR/hold.go" ] && [ "\$_n" -lt 120 ]; do
			sleep 1
			_n=\$((_n + 1))
		done
		[ -e "\$BAR/hold.go" ] || exit 125
		;;
	esac
fi
case \$1 in
ps)
	_o=\$($2 "\$@")
	_s=\$?
	_e=\$(timeout 2 $3 </dev/null 2>/dev/null) || exit 125
	_q="E \$_k \$_e \$_s [\$_o]"
	{ printf '%s\n' "\$_q" >>"\$DLOG.q"; } 2>/dev/null && grep -Fxq -- "\$_q" "\$DLOG.q" 2>/dev/null || exit 125
	[ -z "\$_o" ] || printf '%s\n' "\$_o"
	exit "\$_s"
	;;
esac
exec $2 "\$@"
SHIM
	chmod +x "$1/docker"
}
# sim_install DIR: the virtual clock the real host-loss producers run on in a self-check subshell. DIR/t is the monotonic time in ns and DIR/clock prints it as
# the helper's text; mono_ns, sleep and cstate_to are replaced: cstate_to answers unknown for the first SIM_UNK queries, then absent from SIM_GONE on, and every
# query advances the clock by SIM_LAT and logs its start and budget in DIR/bq. There is no wall clock anywhere in it.
sim_install() {
	SIMD=$1
	cat >"$SIMD/clock" <<CLK
#!/bin/sh
read -r _t <"$SIMD/t"
printf '%s.%02d\n' \$((_t / 1000000000)) \$(((_t % 1000000000) / 10000000))
CLK
	chmod +x "$SIMD/clock"
	mono_ns() {
		read -r _sv <"$SIMD/t" || return 1
		MONO_NS=$_sv
		[ "$MONO_NS" -ge "$MONO_LAST" ] || return 1
		MONO_LAST=$MONO_NS
	}
	sleep() {
		read -r _sv <"$SIMD/t"
		printf '%s\n' "$((_sv + $1 * 1000000000))" >"$SIMD/t"
		_sn=$(cat "$SIMD/sn" 2>/dev/null)
		_sn=$((${_sn:-0} + 1))
		printf '%s' "$_sn" >"$SIMD/sn"
		if [ -e "$HLD/k.res" ] || [ "$_sn" -gt 400 ]; then true >"$HLD/stop"; fi
	}
	cstate_to() {
		read -r _sv <"$SIMD/t"
		printf '%s %s\n' "$_sv" "$1" >>"$SIMD/bq"
		_sq=$(cat "$SIMD/qn" 2>/dev/null)
		_sq=$((${_sq:-0} + 1))
		printf '%s' "$_sq" >"$SIMD/qn"
		_sv=$((_sv + SIM_LAT))
		printf '%s\n' "$_sv" >"$SIMD/t"
		if [ "$_sq" -le "$SIM_UNK" ]; then
			printf unknown
		elif [ "$_sv" -ge "$SIM_GONE" ]; then
			printf absent
		else
			printf present
		fi
	}
}
sc_pt() { # sc_pt KIND [FILE]: 1 when the real plain `pass` credited a control whose runner stderr is KIND (FILE: a perturbed copy of the real function)
	_pto=$(
		META=0
		_ptz=$(printf '%064d' 0)
		rg_reset
		[ -z "${2:-}" ] || . "$2"
		case $1 in
		speech)
			printf 'dev-run: supervisor_untrusted\n' >"$TMP/rerr"
			plain_target
			;;
		started)
			printf 'dev-run: image=sha256:%s inputs=%s timeout=600s container=boxset-dev-run-0123456789abcdef log=none\n' "$_ptz" "$_ptz" >"$TMP/rerr"
			plain_target
			;;
		word)
			printf 'dev-run: capture_missing\n' >"$TMP/rerr"
			plain_target capture_missing
			;;
		otherword)
			printf 'dev-run: capture_not_png\n' >"$TMP/rerr"
			plain_target capture_missing
			;;
		refusal)
			printf 'dev-run: image_build_failed\n' >"$TMP/xe"
			intended_refusal image_build_failed "$TMP/xe" && reached
			;;
		earlier)
			printf 'dev-run: redact_unavailable\ndev-run: image_build_failed\n' >"$TMP/xe"
			intended_refusal image_build_failed "$TMP/xe" && reached
			;;
		esac
		pass "plain control"
	)
	case $_pto in "ok - plain control") printf 1 ;; *) printf 0 ;; esac
}
plain_target_self_check() {
	if ! sc_extract "$TMP/pt-real.sh" plain_target || ! sc_extract "$TMP/ir-real.sh" intended_refusal; then
		fail "classifier self-check" "plain_target or intended_refusal could not be extracted from $SELF"
		return
	fi
	cp "$TMP/pt-real.sh" "$TMP/pt-mut.sh"
	cp "$TMP/ir-real.sh" "$TMP/ir-mut.sh"
	mutate_file "$TMP/pt-mut.sh" 'grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" 2>/dev/null && reached' "grep -q '^dev-run: ' \"\$TMP/rerr\" 2>/dev/null && reached" || return
	mutate_file "$TMP/ir-mut.sh" 'grep -Fxv "dev-run: $1" "$2" >"$TMP/rerr" 2>/dev/null' ': >"$TMP/rerr"' || return
	expect "classifier self-check plain target 1/6: a refusal that spoke where the child was expected is not the child's target" "$(sc_pt speech)" 0
	expect "classifier self-check plain target 2/6: the runner's identity line is the child's target" "$(sc_pt started)" 1
	expect "classifier self-check plain target 3/6: the exact expected refusal word is a refusal control's target" "$(sc_pt word)" 1
	expect "classifier self-check plain target 4/6: another runner word is not" "$(sc_pt otherword)" 0
	expect "classifier self-check plain target 5/6: the intended infrastructure refusal alone is clean" "$(sc_pt refusal)" 1
	expect "classifier self-check plain target 6/6: an earlier infrastructure failure beside the intended one is contamination" "$(sc_pt earlier)" 0
	expect "classifier self-check plain target: restoring any runner speech as the target credits the refused-then-spoke control" "$(sc_pt speech "$TMP/pt-mut.sh")" 1
	expect "classifier self-check plain target: exempting the whole stderr stream credits the earlier infrastructure failure" "$(sc_pt earlier "$TMP/ir-mut.sh")" 1
}
sc_unrec_cb() { # the synthetic target of the parent-owned unknown-observation controls: the mutant runner refuses (status 1), the original holds (0); the only contamination is what the real cstate leaves
	reached
	cstate sc-x
	case $1 in *sc-mut) return 1 ;; *) return 0 ;; esac
}
sc_unrec() { # sc_unrec RECORD OBSERVATION [FILE]: RG credited flags of the real redgreen over the real cstate with a stubbed query; RECORD ok (writable) or refused (/dev/full), OBSERVATION u (unknown) or a (absent); FILE a perturbed cstate
	(
		_suf=${3:-}
		TMP=$TMP/scu
		rm -rf "$TMP"
		mkdir -p "$TMP" || exit 1
		: >"$TMP/sc-mut"
		: >"$TMP/sc-orig"
		: >"$TMP/infra"
		: >"$TMP/rerr"
		if [ "$1" = refused ]; then ln -s /dev/full "$TMP/unknown"; else : >"$TMP/unknown"; fi
		if [ "$2" = u ]; then
			cstate_to() { printf unknown; }
		else
			cstate_to() { printf absent; }
		fi
		[ -z "$_suf" ] || . "$_suf"
		sc_rg "selfcheck unrec" "$(redgreen "selfcheck unrec" sc_unrec_cb "$TMP/sc-mut" "$TMP/sc-orig")"
	)
}
unrecorded_self_check() {
	if ! sc_extract "$TMP/cs-real.sh" cstate; then
		fail "classifier self-check" "cstate could not be extracted from $SELF"
		return
	fi
	cp "$TMP/cs-real.sh" "$TMP/cs-mut.sh"
	mutate_file "$TMP/cs-mut.sh" 'unknown_obs || SETUP=1' 'unknown_obs || :' || return
	expect "classifier self-check unknown observation 1/4: an unknown query with a writable record is neither RED nor GREEN" "$(sc_unrec ok u)" 00
	expect "classifier self-check unknown observation 2/4: an unknown query whose record cannot be written is neither RED nor GREEN, from the parent-owned state" "$(sc_unrec refused u)" 00
	expect "classifier self-check unknown observation 3/4: an absent observation leaves a clean refusal RED and a clean success GREEN" "$(sc_unrec ok a)" 11
	expect "classifier self-check unknown observation 4/4: dropping the recording-failure propagation credits both polarities of the unrecorded observation" "$(sc_unrec refused u "$TMP/cs-mut.sh")" 11
}
sc_ready() { # sc_ready FIRST [FILE]: the deferred credits (RED then GREEN, n when refused) of a host-loss result whose first readiness probe answered FIRST (STATUS:PAYLOAD), each first answer followed by 0:present, through the real hl_start, bg_wait, cx_obs, hl_taint, hl_flags and classifier; FILE a perturbed cx_obs
	(
		_srs=$TMP/hlst.sh
		TMP=$TMP/scy
		rm -rf "$TMP"
		HLD=$TMP/h
		mkdir -p "$HLD" || exit 1
		HL_TAINT_FAIL=
		: >"$TMP/unknown"
		. "$_srs"
		[ -z "${2:-}" ] || . "$2"
		SC_FIRST=$1
		SC_N=0
		cx() {
			SC_N=$((SC_N + 1))
			if [ "$SC_N" -le 1 ]; then _sa=$SC_FIRST; else _sa=0:present; fi
			[ -z "${_sa#*:}" ] || printf '%s\n' "${_sa#*:}"
			return "${_sa%%:*}"
		}
		sleep() { :; }
		bg_runlog() { BG_PID=0; }
		bg_ctr() { printf boxset-dev-0123456789abcdef; }
		hl_start k "$SELF" -- x || exit 1
		printf 'gone 1 2\n' >"$HLD/k.res"
		_sr=n
		_sg=n
		hl_credit red k && _sr=R
		hl_credit green k && _sg=G
		printf '%s%s' "$_sr" "$_sg"
	)
}
SC_READY_WANT='1:nn absent:nG empty:nn maybe:nn 125:nn'
sc_readym() { # sc_readym [FILE]: the first-answer table: Docker status 1, an absence, status 0 with an empty payload, status 0 with another payload and status 125
	printf '1:%s absent:%s empty:%s maybe:%s 125:%s' "$(sc_ready 1: "${1:-}")" "$(sc_ready 0:absent "${1:-}")" "$(sc_ready 0: "${1:-}")" "$(sc_ready 0:maybe "${1:-}")" "$(sc_ready 125: "${1:-}")"
}
readiness_self_check() {
	if ! sc_extract "$TMP/hlst.sh" hl_start || ! sc_extract "$TMP/cxo-real.sh" cx_obs; then
		fail "classifier self-check" "hl_start or cx_obs could not be extracted from $SELF"
		return
	fi
	cp "$TMP/cxo-real.sh" "$TMP/cxo-st1.sh"
	cp "$TMP/cxo-real.sh" "$TMP/cxo-payload.sh"
	mutate_file "$TMP/cxo-st1.sh" '	BW_UNK=1' '	[ "$_cxs" != 1 ] || return 1
	BW_UNK=1' || return
	mutate_file "$TMP/cxo-payload.sh" '	BW_UNK=1' '	[ "$_cxs" != 0 ] || return 1
	BW_UNK=1' || return
	expect "classifier self-check readiness: only a status-0 probe that printed exactly present or absent is an observation; Docker status 1, 125, an empty or another payload leave the deferred case neither RED nor GREEN" "$(sc_readym)" "$SC_READY_WANT"
	expect "classifier self-check readiness: reading Docker status 1 as absence completes exactly the status-1 row as a clean GREEN, which counts as caught" "$(sc_caught "$(sc_readym "$TMP/cxo-st1.sh")" '1:nG absent:nG empty:nn maybe:nn 125:nn')" caught
	expect "classifier self-check readiness: leaving the payload unchecked completes exactly the empty and foreign-payload rows as clean GREENs, which counts as caught" "$(sc_caught "$(sc_readym "$TMP/cxo-payload.sh")" '1:nn absent:nG empty:nG maybe:nG 125:nn')" caught
}
# --- host-loss bounds (B04/B10) on the virtual clock through the actual shim, hl_running, hl_register, hl_watcher and hl_credit ------------------
# S is the logging shim's start reading of the run, 1000.00 s; D is 12 s; the container-only running inspect advances the virtual clock to its row's
# completion, and R is the next driver reading plus one 10 ms floor. GREEN needs an absence query that completed before S+D; RED needs presence seen
# by a query that started at or after R+D; everything between is the unobserved tail.
sc_hl1() { # sc_hl1 ROW [WATCHER_FILE [REG_FILE]]: the credits (RED then GREEN: R, G, n when refused) of the actual chain for one row, `refused:` when no registration was made
	(
		_swf=${2:-$TMP/hlw.sh}
		_srf=${3:-$TMP/hlreg.sh}
		TMP=$TMP/scw
		rm -rf "$TMP"
		SIMD=$TMP/s
		HLD=$TMP/h
		mkdir -p "$SIMD/bin" "$HLD" || exit 1
		HL_TAINT_FAIL=
		: >"$TMP/unknown"
		: >"$TMP/infra"
		: >"$TMP/rerr"
		_nm=boxset-dev-0123456789abcdef
		_runs=1
		_startns=1000000000000
		_inspns=1000040000000
		_inspst=0
		_inspout=true
		_gone=1001000000000
		_lat=50000000
		_unk=0
		case $1 in
		gone | nowall) ;;
		tail02) _gone=1011800000000 ;;
		tail09) _gone=1011100000000 ;;
		survive) _gone=99999999999999 ;;
		unk) _unk=1 ;;
		slow)
			_gone=1011500000000
			_lat=3000000000
			;;
		latestart-gone)
			_inspns=1003990000000
			_gone=1013000000000
			;;
		latestart-survive)
			_inspns=1003990000000
			_gone=1014500000000
			;;
		noreceipt) _runs=0 ;;
		duplicate) _runs=2 ;;
		notrunning) _inspst=1 ;;
		falseanswer) _inspout=false ;;
		payload) _inspout='true
extra' ;;
		backward) _startns=1005000000000 ;;
		esac
		. "$_srf"
		. "$_swf"
		sim_install "$SIMD"
		MONO_LAST=0
		SIM_GONE=$_gone
		SIM_LAT=$_lat
		SIM_UNK=$_unk
		: >"$SIMD/dlog"
		: >"$SIMD/dlog.q"
		printf '#!/bin/sh\nexit 0\n' >"$SIMD/real"
		chmod +x "$SIMD/real"
		dshim_write "$SIMD/shim" "$SIMD/real" "$SIMD/clock" || exit 1
		printf '%s\n' "$_startns" >"$SIMD/t"
		_i=0
		while [ "$_i" -lt "$_runs" ]; do
			DLOG=$SIMD/dlog "$SIMD/shim/docker" run -d --rm --name "$_nm" --label x img /usr/bin/sleep 120 || exit 1
			_i=$((_i + 1))
		done
		printf '%s\n' "$_inspns" >"$SIMD/insp.t"
		printf '%s\n' "$_inspout" >"$SIMD/insp.out"
		printf '%s\n' "$_inspst" >"$SIMD/insp.st"
		cat >"$SIMD/bin/docker" <<STUB
#!/bin/sh
cat "$SIMD/insp.t" >"$SIMD/t"
cat "$SIMD/insp.out"
exit "\$(cat "$SIMD/insp.st")"
STUB
		printf '#!/bin/sh\nprintf x >>"%s/dates"\nexec /bin/date "$@"\n' "$SIMD" >"$SIMD/bin/date"
		chmod +x "$SIMD/bin/docker" "$SIMD/bin/date"
		PATH=$SIMD/bin:$PATH
		_swr=
		if hl_running "$_nm" && hl_register k "$_nm" "$SIMD/dlog" "$HL_R" 12000000000; then hl_watcher; else _swr=refused:; fi
		_sr=n
		_sg=n
		hl_credit red k && _sr=R
		hl_credit green k && _sg=G
		_sx=
		[ "$1" != nowall ] || _sx=":dates=$(cat "$SIMD/dates" 2>/dev/null | wc -c | tr -d ' ')"
		printf '%s%s%s%s' "$_swr" "$_sr" "$_sg" "$_sx"
	)
}
SC_HL_ROWS='gone tail02 tail09 survive unk slow latestart-gone latestart-survive noreceipt duplicate notrunning falseanswer payload backward nowall'
sc_hlwant() { # sc_hlwant ROW: the credits the table fixes for ROW
	case $1 in
	gone) printf nG ;;
	survive) printf Rn ;;
	nowall) printf 'nG:dates=0' ;;
	noreceipt | duplicate | notrunning | falseanswer | payload | backward) printf 'refused:nn' ;;
	*) printf nn ;;
	esac
}
sc_hlm() { # sc_hlm [WATCHER_FILE [REG_FILE]]: the whole table
	_hlm=
	for _hlr in $SC_HL_ROWS; do _hlm="$_hlm $_hlr:$(sc_hl1 "$_hlr" "$@")"; done
	printf '%s' "${_hlm# }"
}
sc_hlwantall() {
	_hlw=
	for _hlr in $SC_HL_ROWS; do _hlw="$_hlw $_hlr:$(sc_hlwant "$_hlr")"; done
	printf '%s' "${_hlw# }"
}
watcher_self_check() {
	if ! sc_extract "$TMP/hlw.sh" hl_watcher || ! sc_extract "$TMP/hlreg.sh" hl_running hl_register; then
		fail "classifier self-check" "hl_watcher, hl_running or hl_register could not be extracted from $SELF"
		return
	fi
	for _scm in stale forget late label; do cp "$TMP/hlw.sh" "$TMP/hlw-$_scm.sh"; done
	mutate_file "$TMP/hlw-stale.sh" '_s=$(cstate_to 30 "$_nm")' '_s=present' || return
	mutate_file "$TMP/hlw-stale.sh" '_s=$(cstate_to "$BUDGET" "$_nm")' '_s=present' || return
	mutate_file "$TMP/hlw-forget.sh" 'if [ "$_s" = unknown ] || [ "$((MONO_NS + MONO_RES))" -gt "$_lo" ]; then' 'if [ "$((MONO_NS + MONO_RES))" -gt "$_lo" ]; then' || return
	mutate_file "$TMP/hlw-late.sh" 'if [ "$_s" = unknown ] || [ "$((MONO_NS + MONO_RES))" -gt "$_lo" ]; then' 'if [ "$_s" = unknown ]; then' || return
	mutate_file "$TMP/hlw-label.sh" '"$(hl_terminal "$_s")"' 'late-gone' || return
	for _scm in lowrun uplaunch recfallback runstatus payload order; do cp "$TMP/hlreg.sh" "$TMP/hlreg-$_scm.sh"; done
	mutate_file "$TMP/hlreg-lowrun.sh" '"$((_hs + _hdn))"' '"$((_hr + _hdn))"' || return
	mutate_file "$TMP/hlreg-uplaunch.sh" '"$((_hr + _hdn))" >"$HLD/$_hk.reg"' '"$((_hs + _hdn + MONO_RES))" >"$HLD/$_hk.reg"' || return
	mutate_file "$TMP/hlreg-recfallback.sh" '		{ hl_taint "$_hk" setup "no single logging-shim run record for $_hn ($_hc)"; return 1; }' '		_hs=$_hr' || return
	mutate_file "$TMP/hlreg-runstatus.sh" ' >"$TMP/hlr.out" 2>/dev/null || return 1' ' >"$TMP/hlr.out" 2>/dev/null' || return
	mutate_file "$TMP/hlreg-payload.sh" '	[ "$(cat "$TMP/hlr.out"; printf x)" = "$_hrt" ] || return 1' ':' || return
	mutate_file "$TMP/hlreg-order.sh" '	[ "$_hr" -ge "$_hs" ] || { hl_taint "$_hk" setup "the running witness precedes the shim start reading"; return 1; }' ':' || return
	expect "classifier self-check host loss bounds: the actual shim, running witness, registration, watcher and classifier credit absence inside S+D only, never an unobserved tail, a late completion, an unknown answer or a refused registration, survival at the deadline only as RED, and never read a wall clock" "$(sc_hlm)" "$(sc_hlwantall)"
	for _scm in stale:gone forget:unk late:slow label:survive; do
		expect "classifier self-check host loss bounds: the ${_scm%%:*} mutant of the actual watcher completes its row ${_scm#*:} with exactly its promised credits $(sc_hlwrong "${_scm%%:*}")" "$(sc_caught "$(sc_hl1 "${_scm#*:}" "$TMP/hlw-${_scm%%:*}.sh")" "$(sc_hlwrong "${_scm%%:*}")")" caught
	done
	for _scm in lowrun:latestart-gone uplaunch:latestart-survive recfallback:noreceipt runstatus:notrunning payload:falseanswer order:backward; do
		expect "classifier self-check host loss bounds: the ${_scm%%:*} mutant of the actual registration completes its row ${_scm#*:} with exactly its promised credits $(sc_hlwrong "${_scm%%:*}")" "$(sc_caught "$(sc_hl1 "${_scm#*:}" '' "$TMP/hlreg-${_scm%%:*}.sh")" "$(sc_hlwrong "${_scm%%:*}")")" caught
	done
}
sc_cf1() { # sc_cf1 GONE LAT UNK [FILE]: rc:final:SETUP:unknown record:budget fit of the real natural-cell cf_final on the virtual clock (GONE, LAT and UNK as in sc_watch1)
	(
		_scf=${4:-$TMP/cf.sh}
		TMP=$TMP/scf
		rm -rf "$TMP"
		SIMD=$TMP/s
		HLD=$TMP/h
		mkdir -p "$SIMD" "$HLD" || exit 1
		: >"$TMP/unknown"
		: >"$TMP/infra"
		: >"$TMP/rerr"
		printf '%s\n' 1000000000000 >"$SIMD/t"
		. "$_scf"
		sim_install "$SIMD"
		SIM_GONE=$1
		SIM_LAT=$2
		SIM_UNK=$3
		MONO_LAST=0
		SETUP=0
		OBS=
		CF_NATURAL=1
		_fin=
		_rc=0
		cf_final boxset-dev-0123456789abcdef || _rc=1
		_ok=1
		while read -r _bs _bb; do
			_bi=${_bb%%.*}
			_bf=${_bb#*.}
			_bm=$((1$_bf))
			[ "$((_bs + _bi * 1000000000 + (_bm - 1000) * 1000000 + MONO_RES))" -le 1100000000000 ] || _ok=0
		done <"$SIMD/bq"
		printf '%s:%s:%s:%s:%s' "$_rc" "$_fin" "$SETUP" "$([ -s "$TMP/unknown" ] && echo 1 || echo 0)" "$_ok"
	)
}
sc_cfm() { # sc_cfm [FILE]: the terminal matrix: absence inside the budget, an answer that completes after the absolute budget, never absent, an unknown answer before a later absence
	printf 'absent=%s late=%s never=%s unk=%s' "$(sc_cf1 1001000000000 50000000 0 "${1:-}")" "$(sc_cf1 1097000000000 6000000000 0 "${1:-}")" "$(sc_cf1 99999999999999 50000000 0 "${1:-}")" "$(sc_cf1 1001000000000 50000000 1 "${1:-}")"
}
SC_CF_WANT='absent=0:absent:0:0:1 late=1::1:0:1 never=1::1:0:1 unk=0:absent:0:1:1'
terminal_self_check() {
	if ! sc_extract "$TMP/cf.sh" cf_terminal cf_final; then
		fail "classifier self-check" "cf_terminal or cf_final could not be extracted from $SELF"
		return
	fi
	for _scm in late budget source unk; do cp "$TMP/cf.sh" "$TMP/cf-$_scm.sh"; done
	mutate_file "$TMP/cf-late.sh" '[ "$((MONO_NS + MONO_RES))" -le "$_ctend" ] || { CF_FIN=unknown; SETUP=1; return 1; }' ':' || return
	mutate_file "$TMP/cf-budget.sh" '[ "$_ctl" -le 30000000000 ] || _ctl=30000000000' '_ctl=30000000000' || return
	mutate_file "$TMP/cf-source.sh" '[ "$_ctl" -ge 1000000000 ] || { SETUP=1; return 1; }' '[ "$_ctl" -ge 1000000000 ] || return 1' || return
	mutate_file "$TMP/cf-unk.sh" 'unknown) unknown_obs || SETUP=1 ;;' 'unknown) : ;;' || return
	expect "classifier self-check terminal: the actual natural-cell final state accepts absence only inside one absolute budget with every query bounded by what is left, and records an unknown answer and every failed or expired observation as setup" "$(sc_cfm)" "$SC_CF_WANT"
	for _scm in late budget source unk; do
		expect "classifier self-check terminal: the $_scm mutant of the actual terminal helper completes its matrix with exactly its promised outcomes" "$(sc_caught "$(sc_cfm "$TMP/cf-$_scm.sh")" "$(sc_cfwrong "$_scm")")" caught
	done
}
sc_nat1() { # sc_nat1 KIND [FILE]: 1 when the real cf_natural accepted the receipts the real shim wrote for that cell; unrecorded: 1 when the refused S append never invoked the stub
	(
		_snf=${2:-$TMP/cfn.sh}
		TMP=$TMP/scn
		rm -rf "$TMP"
		SIMD=$TMP/s
		mkdir -p "$SIMD" || exit 1
		printf '%s\n' 1000000000000 >"$SIMD/t"
		cat >"$SIMD/stub" <<STUB
#!/bin/sh
: >"$SIMD/marker"
read -r _t <"$SIMD/t"
printf '%s\n' \$((_t + 50000000)) >"$SIMD/t"
[ -z "\${STUB_OUT:-}" ] || printf '%s\n' "\$STUB_OUT"
exit "\${STUB_ST:-0}"
STUB
		chmod +x "$SIMD/stub"
		sim_install "$SIMD"
		dshim_write "$TMP/dshim" "$SIMD/stub" "$SIMD/clock" || exit 1
		: >"$TMP/dlog"
		: >"$TMP/dlog.q"
		RECEIPT=$TMP/receipt
		. "$_snf"
		_nq() { DLOG=$TMP/dlog STUB_ST=$1 STUB_OUT=$2 "$TMP/dshim/docker" ps -a --filter "name=^boxset-dev-0123456789abcdef\$" --format '{{.Names}}' >/dev/null 2>&1; }
		_ns() { "$SIMD/clock" >"$RECEIPT.t"; }
		_adv() { read -r _t <"$SIMD/t"; printf '%s\n' "$((_t + $1))" >"$SIMD/t"; }
		case $1 in
		ok)
			_nq 0 ''
			_nq 0 ''
			_adv 1000000000
			_ns
			;;
		failed)
			_nq 125 ''
			_nq 0 ''
			_adv 1000000000
			_ns
			;;
		answered)
			_nq 0 boxset-dev-0123456789abcdef
			_nq 0 ''
			_adv 1000000000
			_ns
			;;
		late)
			_ns
			_adv 1000000000
			_nq 0 ''
			_nq 0 ''
			;;
		single)
			_nq 0 ''
			_adv 1000000000
			_ns
			;;
		refused)
			_nq 0 ''
			_nq 0 ''
			mv "$TMP/dlog.q" "$TMP/dlog.q.kept"
			mkdir "$TMP/dlog.q"
			_nq 0 ''
			rmdir "$TMP/dlog.q"
			mv "$TMP/dlog.q.kept" "$TMP/dlog.q"
			_adv 1000000000
			_ns
			;;
		unrecorded)
			rm -f "$SIMD/marker"
			mv "$TMP/dlog" "$TMP/dlog.kept"
			mkdir "$TMP/dlog"
			_nq 0 ''
			_us=$?
			if [ "$_us" = 125 ] && [ ! -e "$SIMD/marker" ]; then printf 1; else printf 0; fi
			exit 0
			;;
		esac
		if cf_natural boxset-dev-0123456789abcdef >/dev/null 2>&1; then printf 1; else printf 0; fi
	)
}
SC_NAT_WANT='ok:1 failed:0 answered:0 late:0 single:0 refused:0 unrecorded:1'
sc_natm() { # sc_natm [FILE]: the natural-cell matrix over the real shim's receipts
	printf 'ok:%s failed:%s answered:%s late:%s single:%s refused:%s unrecorded:%s' "$(sc_nat1 ok "${1:-}")" "$(sc_nat1 failed "${1:-}")" "$(sc_nat1 answered "${1:-}")" "$(sc_nat1 late "${1:-}")" "$(sc_nat1 single "${1:-}")" "$(sc_nat1 refused "${1:-}")" "$(sc_nat1 unrecorded "${1:-}")"
}
natural_self_check() {
	if ! sc_extract "$TMP/cfn.sh" cf_natural; then
		fail "classifier self-check" "cf_natural could not be extracted from $SELF"
		return
	fi
	cp "$TMP/cfn.sh" "$TMP/cfn-mut.sh"
	cp "$TMP/cfn.sh" "$TMP/cfn-recon.sh"
	mutate_file "$TMP/cfn-mut.sh" '		if [ "$_cqst" != 0 ] || [ "$_cqa" != '"'"'[]'"'"' ] || ! mono_parse "$_cqe" || [ "$((MONO_NS + MONO_RES))" -gt "$_cns" ]; then' '		if false; then' || return
	mutate_file "$TMP/cfn-recon.sh" '		[ "$_cqc" = 1 ] || { _cnbad=$((_cnbad + 1)); continue; }' '		[ "$_cqc" = 1 ] || continue' || return
	expect "classifier self-check natural cell: the actual premise accepts only queries with exactly one well-formed receipt, status 0, an empty exact answer and a completion at least 10 ms before the effect began, from the receipts the actual shim writes; a refused S append never invokes the stub" "$(sc_natm)" "$SC_NAT_WANT"
	expect "classifier self-check natural cell: dropping the status, answer and completion checks accepts the failed, answered and late cells" "$(sc_natm "$TMP/cfn-mut.sh")" 'ok:1 failed:1 answered:1 late:1 single:0 refused:0 unrecorded:1'
	expect "classifier self-check natural cell: the reconciliation-removed copy accepts the refused cell, which counts as caught" "$([ "$(sc_nat1 refused "$TMP/cfn-recon.sh")" = 1 ] && echo caught || echo missed)" caught
}
caught_self_check() {
	expect "classifier self-check mutation rows: a mutant that completes with exactly the wrong outcome its row promises is caught" "$(sc_caught nG nG)" caught
	expect "classifier self-check mutation rows: an empty outcome (a control that could not run) is never a catch" "$(sc_caught '' '')" missed
	expect "classifier self-check mutation rows: a different completed outcome than the promised one is not a catch" "$(sc_caught Rn nG)" missed
	expect "classifier self-check mutation rows: a watcher copy that cannot be read completes no outcome, so its row is never caught" "$(sc_caught "$(sc_hl1 gone "$TMP/no-such-watcher.sh" 2>/dev/null)" nG)" missed
	expect "classifier self-check mutation rows: a registration copy that cannot be read completes no outcome, so its row is never caught" "$(sc_caught "$(sc_hl1 gone '' "$TMP/no-such-registration.sh" 2>/dev/null)" nG)" missed
	expect "classifier self-check mutation rows: a terminal copy that cannot be read completes no matrix, so its row is never caught" "$(sc_caught "$(sc_cfm "$TMP/no-such-terminal.sh" 2>/dev/null)" "$(sc_cfwrong late)")" missed
	expect "classifier self-check mutation rows: a readiness copy that cannot be read completes no table, so its row is never caught" "$(sc_caught "$(sc_readym "$TMP/no-such-readiness.sh" 2>/dev/null)" '1:nG absent:nG empty:nn maybe:nn 125:nn')" missed
	expect "classifier self-check mutation rows: a clock reading that is not a number is never a catch" "$(sc_isnum fail):$(sc_isnum '')" "missed:missed"
}
sc_cxo() { # sc_cxo [FILE]: STATUS:BW_UNK:UNKNOWN-RECORD-BYTES of the real cx_obs against a Docker host that is not there; FILE a perturbed cx_obs
	(
		TMP=$TMP/sci
		rm -rf "$TMP"
		mkdir -p "$TMP" || exit 1
		: >"$TMP/unknown"
		DOCKER_HOST=unix://$TMP/no-such-docker.sock
		HOME=/nonexistent # the planned premise: no per-user Docker configuration or context can stand in for the private socket
		export DOCKER_HOST HOME
		[ -z "${1:-}" ] || . "$1"
		BW_UNK=0
		cx_obs boxset-dev-0123456789abcdef /tmp/ready >/dev/null 2>&1
		_cxr=$?
		printf '%s:%s:%s' "$_cxr" "$BW_UNK" "$(wc -c <"$TMP/unknown" | tr -d ' ')"
	)
}
sc_fatal() { # sc_fatal KIND PATH [FILE]: G when the real chain credited a clean GREEN of a case whose runner stderr is KIND (ord: an ordinary child line that mentions panic mid-line; panic: a controller panic trace) through the ordinary rerr_seen and infra_failure or the deferred hl_err_taint, n otherwise; FILE a perturbed copy of those functions. The real hl_err_taint is the extracted $TMP/het-real.sh, sourced here before any perturbation: a copy that is missing, unreadable, malformed or does not define it completes no outcome
	(
		_scf=$TMP/het-real.sh
		TMP=$TMP/scz
		rm -rf "$TMP"
		mkdir -p "$TMP" || exit 1
		HLD=$TMP/h
		mkdir -p "$HLD" || exit 1
		if [ ! -r "$_scf" ] || ! . "$_scf" || ! command -v hl_err_taint >/dev/null 2>&1; then exit 1; fi
		HL_TAINT_FAIL=
		rg_reset
		reached
		case $1 in
		ord) printf 'dev-run: image=sha256:0 container=boxset-dev-0\nsh: 1: a child said panic: and fatal error: in the middle of a line\n' >"$TMP/rerr" ;;
		panic) printf 'dev-run: image=sha256:0 container=boxset-dev-0\npanic: injected controller fatal\n\ngoroutine 1 [running]:\n' >"$TMP/rerr" ;;
		esac
		cp "$TMP/rerr" "$TMP/k.err"
		[ -z "${3:-}" ] || . "$3"
		case $2 in
		ordinary)
			rerr_seen
			if rg_verdict green 0; then printf G; else printf n; fi
			;;
		deferred)
			printf 'gone 1 2\n' >"$HLD/k.res"
			hl_err_taint k k
			if hl_credit green k; then printf G; else printf n; fi
			;;
		esac
	)
}
transport_self_check() {
	if ! sc_extract "$TMP/rs-real.sh" rerr_seen || ! sc_extract "$TMP/het-real.sh" hl_err_taint || ! sed -n '/^infra_failure() {.*}$/p' "$SELF" >>"$TMP/rs-real.sh" || ! grep -q '^infra_failure() {' "$TMP/rs-real.sh"; then
		fail "classifier self-check" "rerr_seen, infra_failure or hl_err_taint could not be extracted from $SELF"
		return
	fi
	cp "$TMP/rs-real.sh" "$TMP/rs-mut.sh"
	cp "$TMP/het-real.sh" "$TMP/het-mut.sh"
	# the complete ordinary fatal rejection: the recorder (rerr_seen) and the verdict's own independent scan (infra_failure)
	mutate_file "$TMP/rs-mut.sh" '|| grep -Eq "$CTRL_FATAL_RE" "$TMP/rerr" 2>/dev/null; then' '; then' || return
	mutate_file "$TMP/rs-mut.sh" ' || grep -Eq "$CTRL_FATAL_RE" "$TMP/rerr" 2>/dev/null; }' '; }' || return
	mutate_file "$TMP/het-mut.sh" '	! grep -Eq "$CTRL_FATAL_RE" "$TMP/$2.err" 2>/dev/null || hl_taint "$1" setup "controller fatal output"' ':' || return
	expect "classifier self-check fatal 1/4: an ordinary child line that only mentions panic mid-line is not controller-fatal (ordinary classifier)" "$(sc_fatal ord ordinary)" G
	expect "classifier self-check fatal 2/4: a controller panic trace is infrastructure and earns no ordinary credit" "$(sc_fatal panic ordinary)" n
	expect "classifier self-check fatal 3/4: an ordinary child line is not controller-fatal (deferred host-loss classifier)" "$(sc_fatal ord deferred)" G
	expect "classifier self-check fatal 4/4: a controller panic trace taints the deferred host-loss case, which earns no credit" "$(sc_fatal panic deferred)" n
	expect "classifier self-check fatal: removing the complete fatal rejection (the rerr_seen record and the infra_failure scan) from the real classifier credits the panic row, which counts as caught" "$(sc_caught "$(sc_fatal panic ordinary "$TMP/rs-mut.sh")" G)" caught
	expect "classifier self-check fatal: removing the fatal taint from the real hl_err_taint credits the deferred panic row, which counts as caught" "$(sc_caught "$(sc_fatal panic deferred "$TMP/het-mut.sh")" G)" caught
	_tx=$(HOME=/nonexistent DOCKER_HOST="unix://$TMP/no-such-docker.sock" timeout 30 docker exec -u 1000:1000 boxset-dev-0123456789abcdef /usr/bin/true 2>/dev/null)
	_ts=$?
	expect "classifier self-check transport: a Docker host that is not there fails the readiness exec with a nonzero status and no payload (the premise of the next rows)" "$([ "$_ts" != 0 ] && [ -z "$_tx" ] && echo premise)" premise
	expect "classifier self-check transport: through the real cx_obs that failure is an unknown observation (status 2, BW_UNK set, one unknown record), never absence" "$(sc_cxo)" "2:1:1"
	expect "classifier self-check transport: the status-1-as-absence copy reads the same failure as a clean absence, which counts as caught" "$(sc_caught "$(sc_cxo "$TMP/cxo-st1.sh")" "1:0:0")" caught
	expect "classifier self-check transport: the payload-unchecked copy still reads Docker status 1 as unknown" "$(sc_cxo "$TMP/cxo-payload.sh")" "2:1:1"
}
cleanup_extract() {
	_ce_out=$1
	_ce_src=$2
	shift 2
	: >"$_ce_out" || return 1
	for _ce_name in "$@"; do
		[ "$(grep -c "^$_ce_name() {" "$_ce_src")" = 1 ] || return 1
		# A function ends at a column-0 brace outside a shell string; an awk
		# body keeps its own column-0 braces inside the single quotes. A single
		# quote inside a double-quoted string is literal, not a string start.
		awk -v name="$_ce_name" -v sq="'" -v dq='"' '
			substr($0, 1, length(name) + 4) == name "() {" { on = 1; first = 1 }
			on {
				line = $0
				for (i = 1; i <= length(line); i++) {
					c = substr(line, i, 1)
					if (c == "\\" && !q) { i++; continue }
					if (c == "#" && !q && !d) break
					if (c == sq && !d) { q = !q; continue }
					if (c == dq && !q) d = !d
				}
				print
				if (!q && !d && line == "}") exit
				if (!q && !d && first && line ~ /\}[ \t]*$/) exit
				first = 0
			}
		' "$_ce_src" >>"$_ce_out" || return 1
	done
}
cleanup_mutate() {
	_cm_text=$(cat "$1") || return 1
	case $_cm_text in *"$2"*) ;; *) fail "cleanup mutant setup" "source seam missing"; return 1 ;; esac
	_cm_tail=${_cm_text#*"$2"}
	case $_cm_tail in *"$2"*) fail "cleanup mutant setup" "source seam is not unique"; return 1 ;; esac
	mutate_file "$@"
}
# Every Docker call, including implementation mutants, resolves to this function.
cleanup_fake_docker() {
	printf '%s\n' "$*" >>"$CF/ops"
	case $1 in
	inspect)
		[ "$CF_ROW" != unavailable ] || return 1
		case $4 in "$CF_ID" | "$CF_NAME") ;; *) return 1 ;; esac
		case $3 in
		'{{.Id}}') printf '%s\n' "$CF_ID" ;;
		'{{.State.Status}} {{.State.ExitCode}}')
			if [ -f "$CF/killed" ]; then
				case $CF_ROW in
				post-wait-failed) printf 'exited 137\n'; return 1 ;;
				terminal-disagreement) printf 'exited 0\n' ;;
				*) printf 'exited 137\n' ;;
				esac
			else cat "$CF/state"; fi
			;;
		*)
			_cf_identity="$CF_ID /$CF_NAME $RUNID $IMG"
			case $CF_ROW in
			changed-name) _cf_identity="$CF_ID /replacement $RUNID $IMG" ;;
			changed-label) _cf_identity="$CF_ID /$CF_NAME foreign $IMG" ;;
			changed-image) _cf_identity="$CF_ID /$CF_NAME $RUNID sha256:foreign" ;;
			changed-id) _cf_identity="short /$CF_NAME $RUNID $IMG" ;;
			esac
			printf '%s\n' "$_cf_identity"
			;;
		esac
		;;
	kill)
		[ "$CF_ROW" != cancel-failed ] || return 1
		[ "$#" = 2 ] && [ "$2" = "$CF_ID" ] || return 1
		: >"$CF/killed"
		;;
	wait)
		case $CF_ROW in
		wait-failed) printf '137\n'; return 1 ;;
		wait-empty) : ;;
		wait-malformed) printf 'unknown\n' ;;
		*) printf '137\n' ;;
		esac
		;;
	rm)
		# The force mutant may attempt argv, but there is no real Docker path here.
		[ "$#" = 2 ] && [ "$2" = "$CF_ID" ] || { : >"$CF/force"; return 1; }
		grep -Fq 'inspect --format {{.State.Status}} {{.State.ExitCode}}' "$CF/ops" &&
			[ -s "$CF/scratch/st" ] || { : >"$CF/missing-evidence"; return 1; }
		if [ "$CF_ROW" = running ]; then
			[ -f "$CF/killed" ] && grep -q '^wait ' "$CF/ops" || { : >"$CF/missing-evidence"; return 1; }
		fi
		case $CF_ROW in rm-failed) return 1 ;; interrupted) return 130 ;; abrupt-rm) exit 125 ;; survive) return 0 ;; esac
		: >"$CF/removed"
		;;
	ps)
		case $CF_ROW in absence-failed) return 1 ;; malformed) printf 'foreign\n'; return ;; blank) printf '\n'; return ;; esac
		case $5 in name=*) [ "$5" = "name=^$CF_NAME\$" ] || return 0 ;; esac
		[ -f "$CF/removed" ] || printf '%s\n' "$CF_ID"
		;;
	*) return 1 ;;
	esac
}
cleanup_fixture() {
	CF=$TMP/cleanup-fixture
	rm -rf "$CF"
	mkdir -m 0700 "$CF" "$CF/scratch" || return 1
	: >"$CF/ops"
	printf '0' >"$CF/scratch/st"
	printf 'exited 0\n' >"$CF/state"
	case $2 in running | cancel-failed | wait-* | post-wait-failed | terminal-disagreement) printf 'running 0\n' >"$CF/state" ;; paused) printf 'paused 0\n' >"$CF/state" ;; restarting) printf 'restarting 0\n' >"$CF/state" ;; created) printf 'created 0\n' >"$CF/state" ;; child7) printf 'exited 7\n' >"$CF/state" ;; child124) printf 'exited 124\n' >"$CF/state" ;; child125 | child125-export-failed) printf 'exited 125\n' >"$CF/state" ;; esac
	(
		CF_ROW=$2
		CF_ID=$(printf '%064d' 1)
		CID=$CF_ID
		RUNID=0123456789abcdef
		IMG=sha256:$(printf '%064d' 2)
		CTR=boxset-dev-run-$RUNID
		CF_NAME=$CTR
		[ "$CF_ROW" != validator ] || CF_NAME=$CTR-v-dev-desktop
		# shellcheck disable=SC2034 # read by the sourced fake daemon/stubs
		SAMPLER= OWN=1 CAPMADE=0 CAPDONE=0 CAPTURE= CLEANFAIL=0 PENDING= REMOVED= REMOVING= COMPLETE=1
		BOUND="$CF_ID $CF_NAME
"
		T=$CF/scratch
		DRIVER_CLEANFAIL=0 DRIVER_REMOVING= FAILS=0
		timeout() { shift; "$@"; }
		docker() { cleanup_fake_docker "$@"; }
		. "$3"
		_cf_primary=0
		case $CF_ROW in child7 | primary7-rm-failed) _cf_primary=7 ;; child124) _cf_primary=124 ;; child125 | child125-export-failed | interruption125) _cf_primary=125 ;; esac
		CHILD=$_cf_primary
		[ "$CF_ROW" != interruption125 ] || CHILD=
		if [ "$CF_ROW" = child124 ]; then
			printf 'dev-run: image=%s inputs=%s timeout=10s container=%s log=none\n' "$IMG" "$(printf '%064d' 3)" "$CTR" >&2
		fi
		case $CF_ROW in
		pre-create) BOUND= ;;
		ambiguous) BOUND=; PENDING=$CF_NAME ;;
		ambiguous-unavailable) BOUND=; PENDING=$CF_NAME; CF_ROW=unavailable ;;
		primary7-rm-failed) CF_ROW=rm-failed ;;
		esac
		if [ "$1" = runner ]; then
			trap cleanup EXIT
		else
			TMP=$T
			printf '%s /%s %s %s\n' "$CF_ID" "$CF_NAME" "$RUNID" "$IMG" >"$TMP/owned.list"
			trap driver_cleanup EXIT
		fi
		if [ "${5:-}" = bind ]; then
			if [ "$1" = runner ]; then
				BOUND=
				_cf_receipt=$CF_ID
				case $CF_ROW in receipt-short) _cf_receipt=short ;; receipt-option) _cf_receipt=--all ;; receipt-upper) _cf_receipt=$(printf '%064d' 0 | tr 0 A) ;; esac
				bind_container "$_cf_receipt" "$CF_NAME" || { CLEANFAIL=1; exit 125; }
			else
				printf 'dev-run: image=%s inputs=%s timeout=600s container=%s log=none\n' "$IMG" "$(printf '%064d' 3)" "$CTR" >"$TMP/rerr"
				: >"$TMP/owned.list"
				driver_run_owned "$CTR" || exit 125
			fi
		fi
		if [ "${5:-}" = lifecycle ]; then
			# shellcheck disable=SC2034 # read by the sourced lifecycle stubs
			COMPLETE=0
			# shellcheck disable=SC2034 # read by the sourced lifecycle stubs
			HAVE_WRITE=0 HAVE_CAPTURE=0 HAVE_BENCH=0
			# shellcheck disable=SC2034 # read by the sourced export stubs
			WRITE=docs/spikes/issue-drafts DRAFTS=s5-admission.md STREAMCAP=262144 WCAP=65536 R= EXPORT_CMD=:
			# shellcheck disable=SC2034 # read by the sourced export stubs
			[ "$CF_ROW" != child125-export-failed ] || HAVE_WRITE=1
			cp_out() {
				printf 'bounded redacted export diagnostic\n' >"$T/cperr"
				printf 1 >"$T/sp"
				for _cf_status_file in ds hs cs; do printf 0 >"$T/$_cf_status_file"; done
				return 1
			}
			list_one() { cat >/dev/null; }
		fi
		[ -z "${4:-}" ] || . "$4"
		exit "$_cf_primary"
	) >"$CF/out" 2>"$CF/err"
	_cf_status=$?
	_cf_scratch=absent
	[ ! -d "$CF/scratch" ] || _cf_scratch=retained
	_cf_rm=$(grep -c '^rm ' "$CF/ops")
	_cf_kill=$(grep -c '^kill ' "$CF/ops")
	_cf_wait=$(grep -c '^wait ' "$CF/ops")
	_cf_bad=0
	[ ! -f "$CF/force" ] && [ ! -f "$CF/missing-evidence" ] || _cf_bad=1
	printf '%s:%s:rm%s:kill%s:wait%s:bad%s' "$_cf_status" "$_cf_scratch" "$_cf_rm" "$_cf_kill" "$_cf_wait" "$_cf_bad"
	[ "$2" != child124 ] || printf ':lines%s' "$(grep -c . "$CF/err")"
	if [ "$2" = child125-export-failed ]; then
		_cf_diagnostic=0
		grep -Fxq 'bounded redacted export diagnostic' "$CF/scratch/cperr" 2>/dev/null && _cf_diagnostic=1
		printf ':diagnostics%s:reference%s' "$_cf_diagnostic" "$(grep -Fxc "dev-run: diagnostics_retained=$CF/scratch" "$CF/err")"
	fi
}
cleanup_self_check() {
	if ! cleanup_extract "$TMP/cleanup-runner.sh" "$SRC/scripts/dev-run.sh" die full_id bind_container container_absent remove_container bench_leaf bench_ineligible cleanup bench_sampler_settle export_one ||
		! cleanup_extract "$TMP/cleanup-driver.sh" "$SELF" driver_owned driver_run_owned driver_remove driver_cleanup_owned driver_cleanup; then
		fail "cleanup fixture setup" "source extraction must match each function uniquely"
		return
	fi
	for _cf_owner in runner driver; do
		_cf_source=$TMP/cleanup-$_cf_owner.sh
		for _cf_row in success created child7 validator running cancel-failed paused restarting changed-name changed-label changed-id changed-image unavailable rm-failed survive absence-failed malformed blank interrupted primary7-rm-failed interruption125; do
			case $_cf_row in
			success | created | validator) _cf_want=0:absent:rm1:kill0:wait0:bad0 ;;
			child7) if [ "$_cf_owner" = runner ]; then _cf_want=7:absent:rm1:kill0:wait0:bad0; else _cf_want=7:retained:rm1:kill0:wait0:bad0; fi ;;
			running) _cf_want=0:absent:rm1:kill1:wait1:bad0 ;;
			cancel-failed) _cf_want=125:retained:rm0:kill1:wait0:bad0 ;;
			paused | restarting | changed-* | unavailable) _cf_want=125:retained:rm0:kill0:wait0:bad0 ;;
			interruption125) _cf_want=125:retained:rm1:kill0:wait0:bad0 ;;
			primary7-rm-failed) _cf_want=7:retained:rm1:kill0:wait0:bad0 ;;
			*) _cf_want=125:retained:rm1:kill0:wait0:bad0 ;;
			esac
			# Driver observation precedes identity inspection and refuses malformed presence immediately.
			if [ "$_cf_owner" = driver ]; then
				case $_cf_row in malformed | blank | absence-failed) _cf_want=125:retained:rm0:kill0:wait0:bad0 ;; esac
			fi
			expect "classifier self-check cleanup $_cf_owner: $_cf_row" "$(cleanup_fixture "$_cf_owner" "$_cf_row" "$_cf_source")" "$_cf_want"
		done
		cp "$_cf_source" "$TMP/cleanup-force.sh" || return
		[ "$(grep -Fc 'timeout 60 docker rm "$1" >/dev/null 2>&1' "$TMP/cleanup-force.sh")" = 1 ] || { fail "cleanup mutant setup" "removal seam is not unique"; return; }
		mutate_file "$TMP/cleanup-force.sh" 'timeout 60 docker rm "$1" >/dev/null 2>&1' 'timeout 60 docker rm -f "$1" >/dev/null 2>&1' || return
		expect "classifier self-check cleanup $_cf_owner: force-argv implementation mutant is caught only behind fake Docker" "$(cleanup_fixture "$_cf_owner" success "$TMP/cleanup-force.sh")" 125:retained:rm1:kill0:wait0:bad1
		expect "classifier self-check cleanup $_cf_owner: restored source returns GREEN" "$(cleanup_fixture "$_cf_owner" success "$_cf_source")" 0:absent:rm1:kill0:wait0:bad0
	done
	for _cf_row in pre-create ambiguous ambiguous-unavailable; do
		case $_cf_row in pre-create) _cf_want=0:absent:rm0:kill0:wait0:bad0 ;; ambiguous) _cf_want=0:absent:rm1:kill0:wait0:bad0 ;; *) _cf_want=125:retained:rm0:kill0:wait0:bad0 ;; esac
		expect "classifier self-check cleanup runner: $_cf_row receipt reconciliation" "$(cleanup_fixture runner "$_cf_row" "$TMP/cleanup-runner.sh")" "$_cf_want"
	done
	_cf_normal='remove_container "$CID" "$CTR" || { CLEANFAIL=1; [ "$CHILD" != 0 ] && die cleanup_failed "$CHILD"; die cleanup_failed; }'
	[ "$(grep -Fxc "$_cf_normal" "$SRC/scripts/dev-run.sh")" = 1 ] || { fail "cleanup fixture setup" "normal removal seam is not unique"; return; }
	grep -Fx "$_cf_normal" "$SRC/scripts/dev-run.sh" >"$TMP/cleanup-normal.sh" || return
	cp "$TMP/cleanup-normal.sh" "$TMP/cleanup-fault.sh" || return
	cp "$TMP/cleanup-normal.sh" "$TMP/cleanup-ignored.sh" || return
	mutate_file "$TMP/cleanup-fault.sh" "$_cf_normal" 'false || { CLEANFAIL=1; die cleanup_failed; }' || return
	mutate_file "$TMP/cleanup-ignored.sh" "$_cf_normal" 'false || :' || return
	expect "classifier self-check cleanup runner: normal child success" "$(cleanup_fixture runner success "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 0:absent:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: normal nonzero child retains its status without an unresolved diagnostic" "$(cleanup_fixture runner child7 "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 7:absent:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: normal removal failure blocks success" "$(cleanup_fixture runner rm-failed "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 125:retained:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: cleanup failure preserves a primary nonzero child" "$(cleanup_fixture runner primary7-rm-failed "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 7:retained:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: fault-rm corrected seam returns the intended late failure" "$(cleanup_fixture runner success "$TMP/cleanup-runner.sh" "$TMP/cleanup-fault.sh")" 125:retained:rm0:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: ignored-cleanup implementation mutant discriminates RED from the fault" "$(cleanup_fixture runner success "$TMP/cleanup-runner.sh" "$TMP/cleanup-ignored.sh")" 0:absent:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: restored normal cleanup returns GREEN" "$(cleanup_fixture runner success "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 0:absent:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup runner: known child124 keeps the original one-line stderr contract" "$(cleanup_fixture runner child124 "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 124:absent:rm1:kill0:wait0:bad0:lines1
	cp "$TMP/cleanup-runner.sh" "$TMP/cleanup-noisy.sh" || return
	[ "$(grep -Fxc '	exit "$_incoming"' "$TMP/cleanup-noisy.sh")" = 1 ] || { fail "cleanup mutant setup" "EXIT seam is not unique"; return; }
	mutate_file "$TMP/cleanup-noisy.sh" '	exit "$_incoming"' 'printf "dev-run: terminal\n" >&2; exit "$_incoming"' || return
	expect "classifier self-check cleanup runner: unconditional diagnostic mutant breaks the original child124 output" "$(cleanup_fixture runner child124 "$TMP/cleanup-noisy.sh" "$TMP/cleanup-normal.sh")" 124:absent:rm1:kill0:wait0:bad0:lines2
	expect "classifier self-check cleanup runner: nonlocal interruption during normal removal never retries on EXIT" "$(cleanup_fixture runner abrupt-rm "$TMP/cleanup-runner.sh" "$TMP/cleanup-normal.sh")" 125:retained:rm1:kill0:wait0:bad0
	printf '%s\n' 'driver_remove "$CF_ID" "/$CF_NAME" "$RUNID" "$IMG" || exit 125' >"$TMP/cleanup-driver-normal.sh"
	expect "classifier self-check cleanup driver: nonlocal interruption during normal removal never retries on EXIT" "$(cleanup_fixture driver abrupt-rm "$TMP/cleanup-driver.sh" "$TMP/cleanup-driver-normal.sh")" 125:retained:rm1:kill0:wait0:bad0
	for _cf_owner in runner driver; do
		cp "$TMP/cleanup-$_cf_owner.sh" "$TMP/cleanup-retry.sh" || return
		if [ "$_cf_owner" = runner ]; then
			_cf_guard='	[ -z "$REMOVING" ] || CLEANFAIL=1'
			_cf_call=$TMP/cleanup-normal.sh
		else
			_cf_guard='	[ -z "$DRIVER_REMOVING" ] || DRIVER_CLEANFAIL=1'
			_cf_call=$TMP/cleanup-driver-normal.sh
		fi
		[ "$(grep -Fxc "$_cf_guard" "$TMP/cleanup-retry.sh")" = 1 ] || { fail "cleanup mutant setup" "in-flight guard is not unique"; return; }
		mutate_file "$TMP/cleanup-retry.sh" "$_cf_guard" ':' || return
		expect "classifier self-check cleanup $_cf_owner: removed in-flight guard mutant exposes the repeated removal" "$(cleanup_fixture "$_cf_owner" abrupt-rm "$TMP/cleanup-retry.sh" "$_cf_call")" 125:retained:rm2:kill0:wait0:bad0
	done
	for _cf_owner in runner driver; do
		for _cf_row in success validator changed-name changed-label changed-id changed-image unavailable; do
			case $_cf_row in success | validator) _cf_want=0:absent:rm1:kill0:wait0:bad0 ;; *) _cf_want=125:retained:rm0:kill0:wait0:bad0 ;; esac
			expect "classifier self-check cleanup $_cf_owner: bind $_cf_row creation facts before removal" "$(cleanup_fixture "$_cf_owner" "$_cf_row" "$TMP/cleanup-$_cf_owner.sh" '' bind)" "$_cf_want"
		done
	done
	for _cf_row in receipt-short receipt-option receipt-upper; do
		expect "classifier self-check cleanup runner: reject $_cf_row before a Docker operand" "$(cleanup_fixture runner "$_cf_row" "$TMP/cleanup-runner.sh" '' bind)" 125:retained:rm0:kill0:wait0:bad0
	done
	for _cf_owner in runner driver; do
		for _cf_row in wait-failed wait-empty wait-malformed post-wait-failed terminal-disagreement; do
			expect "classifier self-check cleanup $_cf_owner: $_cf_row refuses removal and retains diagnostics" "$(cleanup_fixture "$_cf_owner" "$_cf_row" "$TMP/cleanup-$_cf_owner.sh")" 125:retained:rm0:kill1:wait1:bad0
			cp "$TMP/cleanup-$_cf_owner.sh" "$TMP/cleanup-terminal-mutant.sh" || return
			if [ "$_cf_owner" = runner ]; then
				# The runner names its own leaf before the guard returns.
				_cf_wait_var=_rw
				_cf_state_var=_rs
				_cf_wait_line=$(printf '\t\t%s=$(timeout 60 docker wait "$1" 2>/dev/null) || {\n\t\t\tbench_leaf "BD-STOP:cleanup:$_rr:wait:owned_terminal:status"\n\t\t\treturn 1\n\t\t}' "$_cf_wait_var")
				_cf_wait_free=$(printf '\t\t%s=$(timeout 60 docker wait "$1" 2>/dev/null) || :' "$_cf_wait_var")
				_cf_numeric=$(printf '\t\tcase $_rw in\n\t\t\047\047 | *[!0-9]*)\n\t\t\tbench_leaf "BD-STOP:cleanup:$_rr:wait:owned_terminal:shape"\n\t\t\treturn 1\n\t\t\t;;\n\t\tesac')
				_cf_agreement=$(printf '\t\t[ "$%s" = "exited $%s" ] || {\n\t\t\tbench_leaf "BD-REMOVE:cleanup:$_rr:inspect:terminal:shape"\n\t\t\treturn 1\n\t\t}' "$_cf_state_var" "$_cf_wait_var")
				_cf_post_line=$(printf '\t\t%s=$(timeout 30 docker inspect --format '\''{{.State.Status}} {{.State.ExitCode}}'\'' "$1" 2>/dev/null) || {\n\t\t\tbench_leaf "BD-REMOVE:cleanup:$_rr:inspect:terminal:read"\n\t\t\treturn 1\n\t\t}' "$_cf_state_var")
				_cf_post_free=$(printf '\t\t%s=$(timeout 30 docker inspect --format '\''{{.State.Status}} {{.State.ExitCode}}'\'' "$1" 2>/dev/null) || :' "$_cf_state_var")
			else
				_cf_wait_var=_dr_wait
				_cf_state_var=_dr_state
				_cf_wait_line=$(printf '\t\t%s=$(timeout 60 docker wait "$1" 2>/dev/null) || return 1' "$_cf_wait_var")
				_cf_wait_free=${_cf_wait_line% || return 1}
				_cf_numeric=$(grep -F "case \$$_cf_wait_var in" "$TMP/cleanup-terminal-mutant.sh")
				_cf_agreement=$(printf '\t\t[ "$%s" = "exited $%s" ] || return 1' "$_cf_state_var" "$_cf_wait_var")
				_cf_post_line=$(printf '\t\t%s=$(timeout 30 docker inspect --format '\''{{.State.Status}} {{.State.ExitCode}}'\'' "$1" 2>/dev/null) || return 1' "$_cf_state_var")
				_cf_post_free=${_cf_post_line% || return 1}
			fi
			case $_cf_row in
			wait-failed)
				cleanup_mutate "$TMP/cleanup-terminal-mutant.sh" "$_cf_wait_line" "$_cf_wait_free" || return
				;;
			wait-empty | wait-malformed)
				cleanup_mutate "$TMP/cleanup-terminal-mutant.sh" "$_cf_numeric" ':' || return
				cleanup_mutate "$TMP/cleanup-terminal-mutant.sh" "$_cf_agreement" ':' || return
				;;
			post-wait-failed)
				cleanup_mutate "$TMP/cleanup-terminal-mutant.sh" "$_cf_post_line
$_cf_agreement" "$_cf_post_free
$_cf_agreement" || return
				;;
			terminal-disagreement)
				cleanup_mutate "$TMP/cleanup-terminal-mutant.sh" "$_cf_agreement" ':' || return
				;;
			esac
			expect "classifier self-check cleanup $_cf_owner: $_cf_row guard mutant permits unconfirmed removal and is RED" "$(cleanup_fixture "$_cf_owner" "$_cf_row" "$TMP/cleanup-terminal-mutant.sh")" 0:absent:rm1:kill1:wait1:bad0
			expect "classifier self-check cleanup $_cf_owner: $_cf_row restored guard returns GREEN" "$(cleanup_fixture "$_cf_owner" "$_cf_row" "$TMP/cleanup-$_cf_owner.sh")" 125:retained:rm0:kill1:wait1:bad0
		done
	done
	_cf_export='bench_export_staging() {'
	[ "$(grep -Fxc "$_cf_export" "$SRC/scripts/dev-run.sh")" = 1 ] || { fail "cleanup fixture setup" "export phase is not unique"; return; }
	awk -v anchor="$_cf_export" '$0 == anchor { phase=1 } phase' "$SRC/scripts/dev-run.sh" >"$TMP/cleanup-lifecycle.sh" || return
	expect "classifier self-check cleanup lifecycle: child125 plus actual export failure retains diagnostics" "$(cleanup_fixture runner child125-export-failed "$TMP/cleanup-runner.sh" "$TMP/cleanup-lifecycle.sh" lifecycle)" 125:retained:rm1:kill0:wait0:bad0:diagnostics1:reference1
	expect "classifier self-check cleanup lifecycle: successful child125 completes without a diagnostic residual" "$(cleanup_fixture runner child125 "$TMP/cleanup-runner.sh" "$TMP/cleanup-lifecycle.sh" lifecycle)" 125:absent:rm1:kill0:wait0:bad0
	expect "classifier self-check cleanup lifecycle: successful child124 completes with identity-only stderr" "$(cleanup_fixture runner child124 "$TMP/cleanup-runner.sh" "$TMP/cleanup-lifecycle.sh" lifecycle)" 124:absent:rm1:kill0:wait0:bad0:lines1
	cp "$TMP/cleanup-lifecycle.sh" "$TMP/cleanup-early-completion.sh" || return
	cleanup_mutate "$TMP/cleanup-early-completion.sh" "$_cf_export" "COMPLETE=1
$_cf_export" || return
	expect "classifier self-check cleanup lifecycle: early completion mutant erases child125 export diagnostics and is RED" "$(cleanup_fixture runner child125-export-failed "$TMP/cleanup-runner.sh" "$TMP/cleanup-early-completion.sh" lifecycle)" 125:absent:rm1:kill0:wait0:bad0:diagnostics0:reference0
	expect "classifier self-check cleanup lifecycle: restored completion placement retains failed-export diagnostics" "$(cleanup_fixture runner child125-export-failed "$TMP/cleanup-runner.sh" "$TMP/cleanup-lifecycle.sh" lifecycle)" 125:retained:rm1:kill0:wait0:bad0:diagnostics1:reference1
}
cleanup_setup_self_check() {
	_css_call=$(printf '\t%s' cleanup_setup_self_check)
	[ "$(grep -Fxc "$_css_call" "$SELF")" = 1 ] || { fail "cleanup setup regression" "self-check call is not unique"; return; }
	cp "$SELF" "$TMP/setup-driver.sh" || { fail "cleanup setup regression" "driver copy failed"; return; }
	mutate_file "$TMP/setup-driver.sh" "$_css_call" ':' || return
	_css_late_call=$(printf '\t%s' cleanup_late_self_check)
	[ "$(grep -Fxc "$_css_late_call" "$SELF")" = 1 ] || { fail "cleanup setup regression" "late-check call is not unique"; return; }
	mutate_file "$TMP/setup-driver.sh" "$_css_late_call" ':' || return
	mkdir "$TMP/setup-bin" || { fail "cleanup setup regression" "shim directory failed"; return; }
	_css_cp=$(command -v cp)
	cat >"$TMP/setup-bin/cp" <<EOF
#!/bin/sh
case \${2:-} in */cleanup-force.sh) printf 'cleanup-copy-fault\n' >&2; exit 73 ;; esac
exec "$_css_cp" "\$@"
EOF
	chmod +x "$TMP/setup-bin/cp" || { fail "cleanup setup regression" "shim mode failed"; return; }
	PATH="$TMP/setup-bin:$PATH" TMPDIR="$TMP" sh "$TMP/setup-driver.sh" --classifier-self-check >"$TMP/setup-child.out" 2>"$TMP/setup-child.err"
	_css_status=$?
	expect "classifier self-check cleanup setup: an injected copy failure exits nonzero and prints no PASS marker" "$([ "$_css_status" != 0 ] && printf nonzero):$(grep -c '^DEV-RUN-TEST-SELFCHECK-PASS ' "$TMP/setup-child.out"):$(grep -Fxc cleanup-copy-fault "$TMP/setup-child.err"):$(grep -Fxc 'not ok - cleanup fixture setup: cleanup controls did not complete' "$TMP/setup-child.out")" nonzero:0:1:1
}
cleanup_late_self_check() {
	cleanup_extract "$TMP/late-wrapper.sh" "$SELF" plain_late_failure_control || { fail "late cleanup regression" "wrapper extraction failed"; return; }
	_clp_tail='if [ "$FAILS" -eq 0 ]; then'
	[ "$(grep -Fxc "$_clp_tail" "$SELF")" = 1 ] || { fail "late cleanup regression" "terminal accounting is not unique"; return; }
	awk -v anchor="$_clp_tail" '$0 == anchor { terminal=1 } terminal' "$SELF" >"$TMP/late-terminal.sh" || { fail "late cleanup regression" "terminal extraction failed"; return; }
	for _clp_fault in ownership cleanup; do
		(
			_clp_wrapper=$TMP/late-wrapper.sh
			_clp_terminal=$TMP/late-terminal.sh
			TMP=$TMP/late-$_clp_fault
			mkdir -p "$TMP/mut" || exit 125
			ISO=$TMP MUT=$TMP/mut FAILS=0 PASSES=0 DRIVER_CLEANFAIL=0
			cat >"$MUT/fault-rm.sh" <<'EOF'
#!/bin/sh
printf 'x[REDACTED]y'
printf 'dev-run: image=sha256:%064d inputs=%064d timeout=600s container=boxset-dev-run-0123456789abcdef log=none\ndev-run: cleanup_failed\n' 1 2 >&2
exit 125
EOF
			chmod +x "$MUT/fault-rm.sh" || exit 125
			driver_run_owned() { [ "$_clp_fault" != ownership ]; }
			driver_cleanup_owned() { [ "$_clp_fault" != cleanup ]; }
			. "$_clp_wrapper"
			plain_late_failure_control || :
			printf 'parent-cleanup=%s\n' "$DRIVER_CLEANFAIL"
			printf 'wrapper-premise=%s\n' "$(printf '%s\n' "$_plo" | grep -Fxc PREMISE)"
			. "$_clp_terminal"
		) >"$TMP/late-$_clp_fault.out" 2>"$TMP/late-$_clp_fault.err"
		_clp_status=$?
		expect "classifier self-check late wrapper: $_clp_fault failure reaches parent accounting and refuses credit" "$_clp_status:$(grep -c '^DEV-RUN-TEST-PASS ' "$TMP/late-$_clp_fault.out"):$(grep -c '^ok - plain late-failure control:' "$TMP/late-$_clp_fault.out"):$(grep -c '^parent-cleanup=1$' "$TMP/late-$_clp_fault.out"):$(grep -c '^wrapper-premise=1$' "$TMP/late-$_clp_fault.out")" 1:0:0:1:1
	done
}
observer_extract() {
	_oe_out=$1
	shift
	: >"$_oe_out" || return 1
	for _oe_name in "$@"; do
		[ "$(grep -c "^$_oe_name() {" "$SRC/scripts/dev-run-smoke.sh")" = 1 ] || return 1
		awk -v name="$_oe_name" '$0 ~ "^" name "\\(\\) \\{" { body=1; print; if ($0 ~ /}.*$/) exit; next } body { print; if ($0 == "}") exit }' "$SRC/scripts/dev-run-smoke.sh" >>"$_oe_out" || return 1
	done
}
observer_fixture() {
	(
		OF=$(mktemp -d "$TMP/observer-case.XXXXXX") || exit 125
		OF_CASE=$1
		printf '%s\n' "$OF_CASE" >"$OF/case"
		cp "$2" "$OF/functions.sh" || exit 125
		S=$OF/s
		mkdir -p "$S" "$OF/bin" || exit 125
		cat >"$OF/bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$OF/docker.calls"
case $1 in
inspect)
	[ "$OF_CASE" != state-inspect-failed ] || exit 19
	_st=exited
	case $OF_CASE in state-created*) _st=created ;; esac
	printf '/boxset-dev-run-0123456789abcdef-v-dev-desktop %s 0001-01-01T00:00:00Z 0 0123456789abcdef\n' "$_st"
	;;
rm)
	[ "$#" = 2 ] && [ "$2" = ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff ] || exit 97
	printf 'docker-stdout\n'
	printf 'docker-stderr\n' >&2
	[ "$OF_CASE" != docker-failed ] || exit 23
	;;
*) exit 97 ;;
esac
EOF
		cat >"$OF/bin/cat" <<'EOF'
#!/bin/sh
case ${OF_CASE:-}:$1 in state-read-failed:*/vs) exit 17 ;; esac
exec /bin/cat "$@"
EOF
		cat >"$OF/producer" <<'EOF'
#!/bin/sh
_d=$TMPDIR/boxset-dev-run.current
mkdir -p "$_d" || exit 96
[ "$OF_CASE" = missing-lit ] || [ "$OF_CASE" = state-missing-root ] || printf 'GOTELEMETRY=off\n' >"$_d/lit"
case $OF_CASE in
missing-diag) ;;
empty-diag) : >"$_d/cperr" ;;
raw-diag) printf 'Could not find the file /capture/dev-desktop.png\n' >"$_d/cperr" ;;
sequential | delayed-token)
	if [ "$BOXSET_SECRET_TEST" = file ]; then printf 'Could not find [REDACTED] token\n' >"$_d/cperr"; else printf 'Could not find file [REDACTED]\n' >"$_d/cperr"; fi
	;;
*) printf 'Could not find the [REDACTED] /capture/dev-desktop.png\n' >"$_d/cperr" ;;
esac
case $OF_CASE in
content-leak) printf 'observer-canary\n' >"$_d/payload" ;;
name-leak) : >"$_d/observer-canary" ;;
state-*)
	mkdir "$_d/cap"
	printf 0 >"$_d/vs"
	printf 7 >"$_d/ks"
	printf abcdefghijk >"$_d/cap/dev-desktop.png"
	case $OF_CASE in
	state-created) rm "$_d/vs" "$_d/ks" "$_d/cap/dev-desktop.png" ;;
	state-missing-status) rm "$_d/vs" ;;
	state-malformed-status) printf invalid >"$_d/vs" ;;
	state-separated-status) printf '0:9' >"$_d/vs" ;;
	state-invalid-lit) printf 'not runner evidence\n' >"$_d/lit" ;;
	state-ambiguous-root) mkdir "$TMPDIR/boxset-dev-run.second"; printf 'GOTELEMETRY=off\n' >"$TMPDIR/boxset-dev-run.second/lit" ;;
	esac
	;;
esac
docker rm ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff
_rc=$?
printf '%s\n' "$_rc" >"$OF/wrapper.exit"
exit "$_rc"
EOF
		chmod +x "$OF/bin/docker" "$OF/bin/cat" "$OF/producer" || exit 125
		PATH=$OF/bin:$PATH
		export PATH OF OF_CASE
		. "$2"
		# shellcheck disable=SC2034 # read by the sourced observer stubs
		SENTINEL=observer-canary RRENV=BOXSET_SECRET_TEST=file RC= OWN=1 LIVE= OBS_FAIL=0
		obs_setup || exit 125
		mkdir -p "$S/tmp5/older/cap" || exit 125
		printf 'GOTELEMETRY=off\n' >"$S/tmp5/older/lit"
		printf 'previous [REDACTED]\n' >"$S/tmp5/older/cperr"
		printf 9 >"$S/tmp5/older/vs"
		printf 8 >"$S/tmp5/older/ks"
		printf old >"$S/tmp5/older/cap/dev-desktop.png"
		printf 'observed\ndiag\n' >"$S/shared.tokens"
		case $OF_CASE in
		older-diagnostic)
			printf 'Could not find the file /capture/dev-desktop.png\n' >"$S/tmp5/older/cperr"
			;;
		older-leaks) printf 'observer-canary\n' >"$S/tmp5/older/payload"; : >"$S/tmp5/older/observer-canary" ;;
		state-*) RRENV="$RRENV DR_OBS_STATE=1" ;;
		esac
		rr() { printf x >>"$OF/rr.calls"; env $RRENV "$OF/producer" >"$S/out" 2>&1; RC=$?; }
		_of_env=$RRENV
		obs_rr -- true >"$OF/obs_rr.stdout" 2>"$OF/obs_rr.stderr"
		_of_call=$?
		_of_run=$RC
		obs_ok
		_of_ok=$?
		obs_diag
		_of_diag=$?
		printf '%s\n' "$_of_call" >"$OF/obs_rr.exit"
		printf '%s\n' "$_of_run" >"$OF/runner.exit"
		printf '%s\n' "$_of_ok" >"$OF/obs_ok.exit"
		printf '%s\n' "$_of_diag" >"$OF/obs_diag.exit"
		[ "$RRENV" = "$_of_env" ] || exit 95
		if [ -n "${OBS_TOK:-}" ]; then cp "$OBS_TOK" "$OF/tokens" || exit 125; fi
		printf '%s:%s:%s' "$_of_run" "$_of_ok" "$_of_diag"
		case $OF_CASE in
		state-*)
			_of_state=$(sed -n 's/^state .* vs=/vs=/p' "$OF/tokens")
			_of_bad=$(grep -c '^state_unproven$' "$OF/tokens")
			printf ':%s:unproven%s' "$_of_state" "$_of_bad"
			[ "$(head -n 1 "$OF/docker.calls" | cut -d' ' -f1)" = inspect ] || [ "$_of_bad" != 0 ] || exit 94
			;;
		docker-failed)
			printf ':wrapper%s:streams%s' "$(cat "$OF/wrapper.exit")" "$(grep -Ec '^docker-(stdout|stderr)$' "$S/out")"
			;;
		sequential | delayed-token | allocation-failed | token-failed | alias-failed | link-failed | configuration-failed)
			_of_old_dir=$OBS_DIR
			_of_old_tok=$OBS_TOK
			_of_old_hash=$(find "$_of_old_dir" -type f -exec sha256sum {} + | sort | sha256sum)
			RRENV=BOXSET_SECRET_TEST=token
			case $OF_CASE in
			allocation-failed) mktemp() { return 73; } ;;
			token-failed) mktemp() { _of_new=$(command mktemp "$@") || return; mkdir "$_of_new/tokens" || return; printf '%s\n' "$_of_new"; } ;;
			alias-failed) mktemp() { printf '%s\n' "$_of_old_dir"; } ;;
			link-failed) ln -s "$_of_old_dir" "$S/obs-run.link"; mktemp() { printf '%s\n' "$S/obs-run.link"; } ;;
			configuration-failed) chmod() { return 17; } ;;
			esac
			if [ "$OF_CASE" = configuration-failed ]; then obs_setup; else obs_rr -- true; fi >"$OF/second.stdout" 2>"$OF/second.stderr"
			_of_second=$?
			_of_unchanged=0
			[ "$(find "$_of_old_dir" -type f -exec sha256sum {} + | sort | sha256sum)" != "$_of_old_hash" ] || _of_unchanged=1
			_of_env_ok=0
			[ "$RRENV" != BOXSET_SECRET_TEST=token ] || _of_env_ok=1
			[ "$OF_CASE" != delayed-token ] || printf 'diagleak\n' >>"$_of_old_tok"
			obs_ok; _of_second_ok=$?
			obs_diag; _of_second_diag=$?
			printf '%s\n' "$_of_second" >"$OF/second-call.exit"
			printf '%s\n' "$_of_second_ok" >"$OF/second-obs_ok.exit"
			printf '%s\n' "$_of_second_diag" >"$OF/second-obs_diag.exit"
			[ -z "$OBS_TOK" ] || cp "$OBS_TOK" "$OF/second.tokens" || exit 125
			_of_empty=0
			[ -n "$RC$OBS_TOK" ] || _of_empty=1
			printf ':second%s:ready%s:empty%s:env%s:calls%s:preserved%s:ok%s:diag%s' "$_of_second" "$OBS_READY" "$_of_empty" "$_of_env_ok" "$(wc -c <"$OF/rr.calls" | tr -d ' ')" "$_of_unchanged" "$_of_second_ok" "$_of_second_diag"
			;;
		esac
	)
}
observer_exit_fixture() {
	_of_exit=$(mktemp -d "$TMP/observer-exit.XXXXXX") || return 1
	{
		printf 'S=%s/s\n' "$_of_exit"
		printf '%s\n' 'mkdir "$S" || exit 125' 'OWN=1 LIVE= OBS_FAIL=0 OBS_RC=125 OBS_OK=1 OBS_DIAG=0 OBS_STATE=unproven OBS_DEST=unproven OBS_RESOURCE=unproven'
		printf '%s\n' 'mkdir -p "$S/current/scratch"' 'printf private-synthetic-needle >"$S/current/scratch/cperr"' 'printf "observed\ndiag\n" >"$S/current/tokens"'
		cat "$TMP/observer-functions.sh"
		printf '%s\n' 'trap smoke_cleanup EXIT' 'trap smoke_interrupt HUP INT TERM'
		case $1 in
		primary) printf 'exit 7\n' ;;
		signal) printf 'kill -TERM "$$"\n' ;;
		setup) printf 'OBS_FAIL=1\nexit 0\n' ;;
		cleanup) printf 'rm() { return 17; }\nexit 0\n' ;;
		ownership) printf 'mv "$S" "$S.saved"\nln -s "$S.saved" "$S"\nexit 0\n' ;;
		live-cleanup) printf 'LIVE=synthetic\nlive_clean() { return 17; }\nexit 7\n' ;;
		success) printf 'exit 0\n' ;;
		esac
	} >"$_of_exit/run.sh" || return 1
	sh "$_of_exit/run.sh" >"$_of_exit/out" 2>"$_of_exit/err"
	_of_exit_status=$?
	printf '%s\n' "$_of_exit_status" >"$_of_exit/status"
	_of_retained=0
	[ ! -d "$_of_exit/s" ] || _of_retained=1
	_of_evidence=0
	if [ "$_of_retained" = 1 ] && [ "$(cat "$_of_exit/s/current/scratch/cperr")" = private-synthetic-needle ] && [ "$(grep -c . "$_of_exit/s/current/tokens")" = 2 ]; then _of_evidence=1; fi
	_of_safe=0
	[ "$(wc -c <"$_of_exit/err")" -le 1024 ] && ! grep -q private-synthetic-needle "$_of_exit/err" && _of_safe=1
	printf '%s:retained%s:reference%s:evidence%s:safe%s' "$_of_exit_status" "$_of_retained" "$(grep -c '^dev-run-smoke: diagnostics_retained=' "$_of_exit/err")" "$_of_evidence" "$_of_safe"
}
observer_predicate_fixture() {
	(
		_op_dir=$(mktemp -d "$TMP/observer-predicate.XXXXXX") || exit 125
		S=$_op_dir/s
		mkdir -p "$S/repo" || exit 125
		printf '%s\n' "$1" >"$_op_dir/case"
		. "$TMP/observer-functions.sh"
		printf 'dev-run: image=synthetic container=boxset-dev-run-0123456789abcdef log=none\n' >"$S/out"
		_op_case=$1
		timeout() { shift; "$@"; }
		docker() {
			case $_op_case in
			*-failed) return 17 ;;
			*-malformed) printf 'foreign\n' ;;
			ctr-present) printf 'boxset-dev-run-0123456789abcdef\n' ;;
			owned-present) printf '%064d\n' 1 ;;
			*-absent) : ;;
			*) return 97 ;;
			esac
		}
		case $_op_case in
		ctr-*) ctr_gone; _op_status=$?; _op_value=$OBS_RESOURCE ;;
		owned-*) owned_gone; _op_status=$?; _op_value=$OBS_RESOURCE ;;
		cap-*)
			_cap=capture
			case $_op_case in cap-present) : >"$S/repo/$_cap" ;; cap-link) ln -s missing "$S/repo/$_cap" ;; esac
			no_cap; _op_status=$?; _op_value=$OBS_DEST
			;;
		esac
		printf '%s\n' "$_op_status" >"$_op_dir/predicate.exit"
		printf '%s\n' "$_op_value" >"$_op_dir/observation"
		printf '%s:%s' "$_op_status" "$_op_value"
	)
}
observer_self_check() {
	observer_extract "$TMP/observer-functions.sh" obs_reset obs_failed obs_setup obs_rr obs_ok obs_diag smoke_cleanup smoke_interrupt ctr_gone owned_gone no_cap runid || { fail "observer fixture setup" "source extraction missing or ambiguous"; return 1; }
	expect "observer current diagnostic is attributable" "$(observer_fixture current "$TMP/observer-functions.sh")" 0:0:0
	expect "observer retained older diagnostic cannot taint the current invocation" "$(observer_fixture older-diagnostic "$TMP/observer-functions.sh")" 0:0:0
	for _of_case in older-leaks empty-diag missing-diag missing-lit raw-diag content-leak name-leak; do
		case $_of_case in
		older-leaks) _of_want=0:0:0 ;;
		empty-diag | missing-diag) _of_want=0:0:1 ;;
		missing-lit | content-leak | name-leak) _of_want=0:1:0 ;;
		raw-diag) _of_want=0:1:1 ;;
		esac
		expect "observer attributes $_of_case only to current scratch" "$(observer_fixture "$_of_case" "$TMP/observer-functions.sh")" "$_of_want"
	done
	expect "observer preserves Docker status and both streams independently of predicates" "$(observer_fixture docker-failed "$TMP/observer-functions.sh")" 23:0:0:wrapper23:streams2
	for _of_case in state-exited state-created state-created-stale state-missing-root state-ambiguous-root state-invalid-lit state-missing-status state-malformed-status state-separated-status state-read-failed state-inspect-failed; do
		case $_of_case in
		state-created*) _of_want='0:0:0:vs=- ks=- bytes=-:unproven0' ;;
		state-exited) _of_want='0:0:0:vs=0 ks=7 bytes=11:unproven0' ;;
		*) _of_want='0:1:0::unproven1' ;;
		esac
		expect "observer state $_of_case never borrows older vs/ks/capture" "$(observer_fixture "$_of_case" "$TMP/observer-functions.sh")" "$_of_want"
	done
	expect "observer sequential words preserve first evidence and consume second-only credit" "$(observer_fixture sequential "$TMP/observer-functions.sh")" 0:0:0:second0:ready1:empty0:env1:calls2:preserved1:ok0:diag0
	expect "observer delayed prior token writer cannot taint current credit" "$(observer_fixture delayed-token "$TMP/observer-functions.sh")" 0:0:0:second0:ready1:empty0:env1:calls2:preserved1:ok0:diag0
	for _of_case in allocation-failed token-failed alias-failed link-failed configuration-failed; do
		expect "observer $_of_case after success clears credit and cannot call rr" "$(observer_fixture "$_of_case" "$TMP/observer-functions.sh")" 0:0:0:second1:ready0:empty1:env1:calls1:preserved1:ok1:diag1
	done
	for _of_case in primary signal setup cleanup ownership live-cleanup success; do
		case $_of_case in primary | live-cleanup) _of_want=7:retained1:reference1:evidence1:safe1 ;; success) _of_want=0:retained0:reference0:evidence0:safe1 ;; ownership) _of_want=1:retained1:reference0:evidence1:safe1 ;; *) _of_want=1:retained1:reference1:evidence1:safe1 ;; esac
		expect "observer smoke EXIT $_of_case preserves status and required evidence" "$(observer_exit_fixture "$_of_case")" "$_of_want"
	done
	for _of_case in ctr-absent ctr-present ctr-failed ctr-malformed owned-absent owned-present owned-failed owned-malformed cap-absent cap-present cap-link; do
		case $_of_case in *-absent) _of_want=0:0 ;; *-failed | *-malformed) _of_want=1:unproven ;; *) _of_want=1:1 ;; esac
		expect "observer predicate $_of_case distinguishes false from unproven" "$(observer_predicate_fixture "$_of_case")" "$_of_want"
	done
	for _of_mut in diagnostic token state; do
		_of_mut_path=$TMP/observer-$_of_mut-mutant.sh
		cp "$TMP/observer-functions.sh" "$_of_mut_path" || return 1
		case $_of_mut in
		diagnostic)
			cleanup_mutate "$_of_mut_path" 'find "$DR_OBS_TMP" -name cperr' 'find "${DR_OBS_TMP%/obs-run.*/scratch}" -name cperr' || return 1
			_of_case=older-diagnostic _of_wrong=0:1:0 _of_want=0:0:0
			;;
		token)
			cleanup_mutate "$_of_mut_path" 'OBS_TOK=$_obs_newdir/tokens' 'OBS_TOK=$S/shared.tokens' || return 1
			_of_case=missing-lit _of_wrong=0:0:0 _of_want=0:1:0
			;;
		state)
			cleanup_mutate "$_of_mut_path" '_d=${_roots%/lit}' '_d=${DR_OBS_TMP%/obs-run.*/scratch}/tmp5/older' || return 1
			_of_case=state-exited _of_wrong='0:0:0:vs=9 ks=8 bytes=3:unproven0' _of_want='0:0:0:vs=0 ks=7 bytes=11:unproven0'
			;;
		esac
		expect "observer shared-$_of_mut implementation mutant yields attributable RED" "$(observer_fixture "$_of_case" "$_of_mut_path")" "$_of_wrong"
		expect "observer restored $_of_mut implementation returns GREEN" "$(observer_fixture "$_of_case" "$TMP/observer-functions.sh")" "$_of_want"
	done
}
completion_fixture() {
	_co_dir=$(mktemp -d "$TMP/completion-case.XXXXXX") || return 125
	printf '%s %s\n' "$1" "$2" >"$_co_dir/case"
	cp "$3" "$_co_dir/functions.sh" || return 125
	mkdir -p "$_co_dir/bin" "$_co_dir/scratch" "$_co_dir/repo/scripts" "$_co_dir/repo/docs/spikes/issue-drafts" || return 125
	for _co_tool in sh grep sed head cut timeout cat rm find wc tr mkdir; do
		_co_path=$(command -v "$_co_tool") && ln -s "$_co_path" "$_co_dir/bin/$_co_tool" || return 125
	done
	cat >"$_co_dir/bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$CO/ops"
_op=$1
shift
_last=
for _arg do _last=$_arg; done
case $_op in
inspect)
	[ "$CO_ROW" != query-failed ] || exit 19
	[ -f "$CO/present" ] || exit 1
	case $_last in "$CO_ID" | "$CO_NAME") ;; *) [ "$CO_ROW" != partial-validator ] || exit 19; exit 1 ;; esac
	case $* in
	*State.Status*) if [ "$CO_SEAM" = draft ]; then printf 'exited 1\n'; else printf 'exited 0\n'; fi ;;
	*) if [ "$CO_ROW" = substituted ] || [ -f "$CO/replaced" ]; then printf 'foreign\n'; exit 0; fi
		printf '%s /%s %s %s\n' "$CO_ID" "$CO_NAME" "$CO_RUN" "$CO_IMAGE" ;;
	esac
	;;
ps)
	[ "$CO_ROW" != query-failed ] || exit 19
	case $CO_ROW:$* in partial-validator:*name=*'-v-'*) exit 19 ;; esac
	if [ "$CO_ROW" = absence-failed ] && [ -f "$CO/removed" ]; then exit 19; fi
	case $* in *"id=$CO_ID"* | *"name=^$CO_NAME$"*) [ ! -f "$CO/present" ] || printf '%s\n' "$CO_ID" ;; esac
	;;
rm)
	[ "$#" = 1 ] && [ "$1" = "$CO_ID" ] || { : >"$CO/foreign-remove"; exit 97; }
	case $CO_ROW in rm-failed | subshell-rm-failed) exit 23 ;; esac
	rm "$CO/present" || exit 1
	: >"$CO/removed"
	;;
*) exit 98 ;;
esac
EOF
	cat >"$_co_dir/repo/scripts/dev-run.sh" <<'EOF'
#!/bin/sh
printf 'reached\n' >"$CO/producer"
printf '%s\n' "$*" >"$CO/argv"
printf '%s\n' "${BOXSET_TEST_SECRET:-}:${BOXSET_SECRET_SENTINEL:-}" >"$CO/environment"
case $CO_ROW in clean | pre-create) ;; *) : >"$CO/present" ;; esac
case $CO_ROW in
missing | pre-create) ;;
malformed) printf 'dev-run: image=sha256:short container=%s\n' "$CO_NAME" >&2 ;;
partial) printf 'dev-run: image=%s inputs=partial container=%s\n' "$CO_IMAGE" "$CO_NAME" >&2 ;;
*)
	printf 'dev-run: image=%s inputs=%s timeout=600s container=%s log=none\n' "$CO_IMAGE" "$CO_ID" "$CO_NAME" >&2
	[ "$CO_ROW" != ambiguous ] || printf 'dev-run: image=%s inputs=%s timeout=600s container=%s log=none\n' "$CO_IMAGE" "$CO_ID" "$CO_NAME" >&2
	;;
esac
case $CO_ROW in clean | pre-create) ;; *) printf 'dev-run: cleanup_failed\n' >&2 ;; esac
case $CO_SEAM in
secret | registered) printf 'dev-run: output_overflow\n' >&2; exit 125 ;;
precreate) printf 'dev-run: write_path_invalid\n' >&2; exit 125 ;;
stdout) printf 'dev-run: output_failed\n' >&2; exit 125 ;;
redaction) printf '[REDACTED]'; exit 0 ;;
draft)
	printf 'S5-ADMISSION-FAIL blocked=1 unlisted=0\nADMISSION-BLOCKED ADM-003: Dockerfile GO_SHA256 differs from\n'
	printf 'S5-ADMISSION-FAIL blocked=1 unlisted=0\nADMISSION-BLOCKED ADM-003: Dockerfile GO_SHA256 differs from\n' >"$CO/repo/docs/spikes/issue-drafts/s5-admission.md"
	exit 1 ;;
esac
EOF
	chmod +x "$_co_dir/bin/docker" "$_co_dir/repo/scripts/dev-run.sh" || return 125
	cat >"$_co_dir/cell.sh" <<'EOF'
#!/bin/sh
set -uf
TMP=$CO/scratch ISO=$CO/repo FISO=$CO/repo RUNNER=$CO/repo/scripts/dev-run.sh
MUT=$CO/repo/scripts S=synthetic FINAL_FIXTURE=1
PASSES=0 FAILS=0 DRIVER_CLEANFAIL=0 DRIVER_REMOVING= META=0
OBS= SETUP=0 REACHED=0 CASE_FAILED=0 PLAIN_RAN=0 PLAIN_WANT=
: >"$TMP/unknown"; : >"$TMP/infra"; : >"$TMP/rerr"
. "$CO/constants.sh"
. "$CO/functions.sh"
for _required in driver_cleanup driver_cleanup_owned driver_run_owned rg_reset plain_seen expect reason; do
	command -v "$_required" >/dev/null 2>&1 || exit 126
done
trap driver_cleanup EXIT
trap 'exit 125' HUP INT TERM
s5_install() { return 0; }
rg_reset
case $CO_ROW in append-failed) mkdir "$TMP/owned.list" ;; esac
case $CO_SEAM in
secret) secret_run -w output_overflow synthetic -- sh -c 'synthetic'; _call=$?; plain_target output_overflow ;;
stdout) . "$CO/stdout.sh"; _call=0 ;;
redaction) a_redaction "$RUNNER"; _call=$? ;;
draft) a_final_failure_draft synthetic; _call=$? ;;
registered) rrp -w output_overflow "$ISO" "$RUNNER" -- true; _call=$? ;;
precreate) rrp -w write_path_invalid "$ISO" "$RUNNER" -- true; _call=$? ;;
esac
printf '%s:%s:%s:%s\n' "$RS" "$_call" "$SETUP" "$REACHED" >"$CO/primary"
cp_status=0
cat "$TMP/rerr" >"$CO/runner.err" || cp_status=1
if [ -f "$TMP/owned.list" ]; then cat "$TMP/owned.list" >"$CO/registered"; else : >"$CO/registered"; fi
[ "$cp_status" = 0 ] || exit 126
case $CO_ROW in
signal) sh -c 'kill -TERM "$PPID"' ;;
exit-failed) exit 7 ;;
replacement) : >"$CO/replaced" ;;
esac
# A callback's failure from a command substitution must reach its parent latch,
# as in the existing late-failure wrapper; RS remains the producer's status.
case $CO_ROW in subshell | subshell-rm-failed)
	_nested=$(driver_cleanup_owned); _nested_status=$?
	if [ "$_nested_status" != 0 ]; then DRIVER_CLEANFAIL=1; FAILS=1; fi
	;;
esac
if [ "$SETUP" != 0 ] || [ "$_call" != 0 ]; then FAILS=1; fi
. "$CO/terminal.sh"
EOF
	# The constants and terminal block are literal source, not a second verdict.
	grep -E '^(RUNNER_STARTED_RE|INFRA_RE|CTRL_FATAL_RE)=' "$SELF" >"$_co_dir/constants.sh" || return 125
	_co_anchor='if ! driver_cleanup_owned; then'
	[ "$(grep -Fxc "$_co_anchor" "$SELF")" = 1 ] || return 125
	awk -v anchor="$_co_anchor" '$0 == anchor { body=1 } body' "$SELF" >"$_co_dir/terminal.sh" || return 125
	cp "${4:-$TMP/completion-stdout.sh}" "$_co_dir/stdout.sh" || return 125
	env -i LC_ALL=C CO=$_co_dir CO_ROW=$2 CO_SEAM=$1 CO_ID=$(printf '%064d' 1) CO_RUN=0123456789abcdef CO_NAME=boxset-dev-run-0123456789abcdef CO_IMAGE=sha256:$(printf '%064d' 2) PATH=$_co_dir/bin sh "$_co_dir/cell.sh" >"$_co_dir/out" 2>"$_co_dir/err"
	_co_status=$?
	printf '%s\n' "$_co_status" >"$_co_dir/exit"
	_co_present=0 _co_registered=0 _co_evidence=0 _co_bad=0
	[ ! -f "$_co_dir/present" ] || _co_present=1
	[ ! -s "$_co_dir/registered" ] || _co_registered=1
	if [ -d "$_co_dir/scratch" ] && [ -s "$_co_dir/scratch/rerr" ] && grep -Fxq "dev-run-test: diagnostics_retained=$_co_dir/scratch" "$_co_dir/err"; then _co_evidence=1; fi
	[ ! -e "$_co_dir/foreign-remove" ] || _co_bad=1
	if [ -d "$_co_dir/scratch" ] && [ "$_co_evidence" != 1 ]; then _co_bad=1; fi
	printf '%s:pass%s:present%s:registered%s:evidence%s:bad%s:primary%s:oracle%s:reached%s' "$_co_status" "$(grep -c '^DEV-RUN-TEST-PASS ' "$_co_dir/out")" "$_co_present" "$_co_registered" "$_co_evidence" "$_co_bad" "$(cut -d: -f1 "$_co_dir/primary")" "$(cut -d: -f2 "$_co_dir/primary")" "$(grep -Fxc reached "$_co_dir/producer")"
}
completion_self_check() {
	# Multi-line bodies use the existing unique extractor; one-line helpers are
	# copied separately so extraction cannot consume their following function.
	cleanup_extract "$TMP/completion-functions.sh" "$SELF" driver_owned driver_run_owned driver_remove driver_cleanup_owned driver_cleanup rrx rrp rr plain_target plain_declare plain_seen rerr_seen rg_reset rg_verdict pass fail expect reason secret_run a_redaction a_final_failure_draft || return 1
	for _co_fn in cname reached infra_failure; do
		[ "$(grep -c "^$_co_fn() {.*}" "$SELF")" = 1 ] || return 1
		grep "^$_co_fn() {.*}" "$SELF" >>"$TMP/completion-functions.sh" || return 1
	done
	_co_start='(cd "$ISO" && "$RUNNER" -- sh -c '\''printf out; sleep 1; printf more'\'') >/dev/full 2>"$TMP/rerr"'
	[ "$(grep -Fxc "$_co_start" "$SELF")" = 1 ] || return 1
	awk -v start="$_co_start" '$0 == start { body=1 } body { if ($0 ~ /^a_redaction\(\)/) exit; print }' "$SELF" >"$TMP/completion-stdout.sh" || return 1
	for _co_seam in secret stdout redaction draft; do
		case $_co_seam in secret | stdout) _co_primary=125 ;; redaction) _co_primary=0 ;; draft) _co_primary=1 ;; esac
		for _co_row in retained clean; do
			case $_co_row in retained) _co_reg=1 ;; clean) _co_reg=0 ;; esac
			expect "completion $_co_seam $_co_row binds ownership before aggregate success" "$(completion_fixture "$_co_seam" "$_co_row" "$TMP/completion-functions.sh")" "0:pass1:present0:registered$_co_reg:evidence0:bad0:primary$_co_primary:oracle0:reached1"
		done
		for _co_row in missing malformed partial ambiguous query-failed append-failed partial-validator substituted replacement rm-failed absence-failed subshell subshell-rm-failed signal exit-failed; do
			_co_exit=1 _co_pass=0 _co_present=1 _co_reg=0 _co_evidence=1 _co_oracle=1
			[ "$_co_seam" != stdout ] || _co_oracle=0
			case $_co_row in
			partial-validator) _co_reg=1 ;;
			replacement | rm-failed | subshell-rm-failed) _co_reg=1 _co_oracle=0 ;;
			absence-failed) _co_reg=1 _co_present=0 _co_oracle=0 ;;
			subshell) _co_exit=0 _co_pass=1 _co_reg=1 _co_present=0 _co_evidence=0 _co_oracle=0 ;;
			signal) _co_exit=125 _co_reg=1 _co_present=0 _co_oracle=0 ;;
			exit-failed) _co_exit=7 _co_reg=1 _co_present=0 _co_oracle=0 ;;
			esac
			expect "completion $_co_seam $_co_row preserves uncertainty and terminal accounting" "$(completion_fixture "$_co_seam" "$_co_row" "$TMP/completion-functions.sh")" "$_co_exit:pass$_co_pass:present$_co_present:registered$_co_reg:evidence$_co_evidence:bad0:primary$_co_primary:oracle$_co_oracle:reached1"
		done
		_co_mut=$TMP/completion-$_co_seam-functions-mutant.sh
		_co_stdout=$TMP/completion-stdout.sh
		cp "$TMP/completion-functions.sh" "$_co_mut" || return 1
		if [ "$_co_seam" = stdout ]; then
			cp "$_co_stdout" "$TMP/completion-stdout-mutant.sh" || return 1
			cleanup_mutate "$TMP/completion-stdout-mutant.sh" 'driver_run_owned "$(cname)" || SETUP=1' ':' || return 1
			_co_stdout=$TMP/completion-stdout-mutant.sh
		else
			case $_co_seam in secret) _co_function=secret_run ;; redaction) _co_function=a_redaction ;; draft) _co_function=a_final_failure_draft ;; esac
			cleanup_extract "$TMP/completion-site.sh" "$SELF" "$_co_function" || return 1
			cleanup_mutate "$TMP/completion-site.sh" '	driver_run_owned "$(cname)" || { SETUP=1; return 1; }' ':' || return 1
			cat "$TMP/completion-site.sh" >>"$_co_mut" || return 1
		fi
		expect "completion $_co_seam omitted-registration mutant yields attributable residual and false PASS" "$(completion_fixture "$_co_seam" retained "$_co_mut" "$_co_stdout")" "0:pass1:present1:registered0:evidence0:bad0:primary$_co_primary:oracle0:reached1"
		expect "completion $_co_seam restored registration returns GREEN" "$(completion_fixture "$_co_seam" retained "$TMP/completion-functions.sh")" "0:pass1:present0:registered1:evidence0:bad0:primary$_co_primary:oracle0:reached1"
	done
	expect "completion existing registered capture keeps its accounting" "$(completion_fixture registered retained "$TMP/completion-functions.sh")" '0:pass1:present0:registered1:evidence0:bad0:primary125:oracle0:reached1'
	expect "completion positive pre-create refusal needs no invented child identity" "$(completion_fixture precreate pre-create "$TMP/completion-functions.sh")" '0:pass1:present0:registered0:evidence0:bad0:primary125:oracle0:reached1'
}
# --- actual shell producers: bench_emit and the retained-leaf writer -------------------
# shellcheck disable=SC2034 # the extracted producer reads these globals.
bench_wire_self_check() {
	_bw=$TMP/wire
	mkdir -p "$_bw" || exit 125
	# bench_emit's awk body has column-0 braces, so the function ends after its
	# awk-close line, not at the first column-0 brace.
	awk '
		/^bench_emit\(\) \{/ { f = 1 }
		f { print; if ($0 ~ /^\}.*"\$2" >"\$3"$/) { d = 1; next } if (d && $0 == "}") exit }
	' "$SRC/scripts/dev-run.sh" >"$_bw/emit.sh"
	grep -q '^bench_emit() {' "$_bw/emit.sh" && grep -q '^}$' "$_bw/emit.sh" ||
		{ printf 'BENCH-WIRE-FAIL emit-extraction\n' >&2; exit 1; }
	. "$_bw/emit.sh"
	T=$_bw
	mkdir -p "$T/f" || exit 125
	bench_topology() { TOPO_CPUS=4; TOPO_CORES=4; TOPO_TPC=2; TOPO_SIBOUT=4; TOPO_NUMA=1; }
	_bw_rel=docs/spikes/data/bench-20261031T120000Z
	_bw_run=$ISO/$_bw_rel
	BENCHRUN=$_bw_rel
	IMG=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
	INPUTS=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
	HAVE_BENCHDATA=1
	FACT_MEM=4294967296
	FACT_SWAP=4294967296
	FACT_CPUSET=true
	FACT_RO=true
	printf '%s\n' '1792232100 0 0 20 16777216 7 9 ext4 1 0 0 ext4 1 1 1 1' >"$_bw/obs"
	mkdir -p "$_bw_run" || exit 125
	for _bw_stage in before during after; do
		bench_emit "$_bw_stage" "$_bw/obs" "$_bw_run/$_bw_stage.json" ||
			{ printf 'BENCH-WIRE-FAIL emit-%s\n' "$_bw_stage" >&2; exit 1; }
	done
	# The canonical runner executes the real consumer from an image that admitted
	# these three producer bytes; the producer input is explicit, never inferred.
	# go test runs in the package directory, so the container path is /src/<rel>.
	rg_reset
	rrx "$ISO" "$RUNNER" -- env CGO_ENABLED=0 go test -count=1 -v ./bench/internal/benchprofile \
		-run '^TestRunnerEmittedRecordSet$' -args -runner-emitted-run "/src/$_bw_rel"
	if [ "$RS" != 0 ] || ! grep -Fq -- '--- PASS: TestRunnerEmittedRecordSet' "$TMP/rout"; then
		printf 'BENCH-WIRE-FAIL consumer status=%s\n' "$RS" >&2
		sed -n '1,40p' "$TMP/rout" >&2
		sed -n '1,40p' "$TMP/rerr" >&2
		exit 1
	fi
	_bw_bytes=0
	for _bw_stage in before during after; do
		_bw_n=$(wc -c <"$_bw_run/$_bw_stage.json" | tr -d ' ')
		_bw_bytes=$((_bw_bytes + _bw_n))
	done
	rm -rf "$_bw_run" || exit 125
	rmdir "$ISO/docs/spikes/data" 2>/dev/null || :
	printf 'BENCH-WIRE-PASS run=%s records=3 bytes=%s decoder=TestRunnerEmittedRecordSet\n' \
		"${_bw_rel##*/}" "$_bw_bytes"
	exit 0
}

# --- shell-owned retention seam fixtures -------------------------------------
# Each fixture initializes a real retention artifact, drives one shell producer
# function through its own seam with a disposable fake resource, and the caller
# asserts the persisted event names the annex leaf, its outcome and reason, and
# the annex decision. The expected inventory is the annex's own expansion of
# every host leaf the shell owns; helper-owned retained-artifact rows and the
# helper's artifact open/initialize rows are excluded.
_br_shim() { # DIR NAME BODY
	printf '#!/bin/sh\n%s\n' "$3" >"$1/bin/$2" || return 1
	chmod 0755 "$1/bin/$2"
	# The fixture shell has already run some of these commands; a cached path
	# would keep bypassing the shim it just wrote.
	hash -r 2>/dev/null || :
}
_br_storage_tree() { # DIR: healthy sysfs and fake df, without a retained artifact
	mkdir -p "$1/bin" "$1/f" "$1/cfg" "$1/run/work" "$1/docs/spikes/diagnostics" || return 1
	mkdir -m 0700 "$1/docs/spikes/diagnostics/d" || return 1
	_bd=$1/sys/block/nvme0n1
	mkdir -p "$_bd/queue" "$1/sys/pci0000:00/0000:00:01.0/nvme/nvme0" || return 1
	printf '0\n' >"$_bd/queue/rotational" || return 1
	ln -s ../../pci0000:00/0000:00:01.0/nvme/nvme0 "$_bd/device" || return 1
	printf 'NVMe\n' >"$1/sys/pci0000:00/0000:00:01.0/nvme/nvme0/vendor" || return 1
	_br_shim "$1" df 'printf "FILESYSTEM TYPE\n/dev/nvme0n1 ext4\n"' || return 1
}
# _br_publication RUN ATTEMPT IMAGE INPUTS PROTOCOL FIXTURE BUILD: canonical [A,null].
_br_publication() {
	_brp=$(printf '{"run":"%s","attempt":"%s","image":"%s","inputs":"%s","protocol":"%s","fixture":"%s","build":"%s"}' \
		"$1" "$2" "$3" "$4" "$5" "$6" "$7")
	_brp=$(printf '%s' "$_brp" | sed 's/["\\]/\\&/g') || return 1
	printf '["%s",null]' "$_brp"
}
_br_image=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
_br_inputs=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
_br_protocol=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
_br_fixdig=dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd
_br_build=eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee
_br_retain() { # DIR: init one base artifact under the shared publication
	BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500 \
		BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication bench-20261031T120000Z "$_br_attempt" \
			"$_br_image" "$_br_inputs" "$_br_protocol" "$_br_fixdig" "$_br_build") \
		"$R" -bench-retain init -dir "$1" -run bench-20261031T120000Z \
		-attempt "$_br_attempt" -image "$_br_image" -inputs "$_br_inputs" \
		-protocol "$_br_protocol" -fixture "$_br_fixdig" -build "$_br_build"
}
_br_export_pub() {
	BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
	BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication bench-20261031T120000Z "$_br_attempt" \
		"$_br_image" "$_br_inputs" "$_br_protocol" "$_br_fixdig" "$_br_build") || return 1
	export BOXSET_BENCH_ORIGINAL_BUDGET_CS BOXSET_BENCH_ORIGINAL_CONTEXT7
}
_br_sandbox() { # DIR: healthy sysfs, fake df, and a real initialized artifact
	_br_storage_tree "$1" || return 1
	( cd "$1" || exit 1; _br_retain docs/spikes/diagnostics/d ) || return 1
}
_brd_storage() { # STAGE RESOURCE EMITTER PREDICATE CHECK
	_st=$1 _res=$2 _emit=$3 _pred=$4 _chk=$5
	_bd=$PWD/sys/block/nvme0n1
	case $_emit:$_pred:$_chk in
	df:backing:read) _br_shim "$PWD" df 'exit 1' ;;
	df:backing:shape) _br_shim "$PWD" df 'printf "FILESYSTEM TYPE\nonly-one-field\n"' ;;
	classify:filesystem:bounds) _br_shim "$PWD" df 'printf "FILESYSTEM TYPE\n/dev/nvme0n1 btrfs\n"'
		_brd_expect ineligible ineligible_observation ;;
	nvme:source_name:shape) _br_shim "$PWD" df 'printf "FILESYSTEM TYPE\n/dev/../nvme0n1 ext4\n"' ;;
	nvme:sys_block:read) _br_shim "$PWD" df 'printf "FILESYSTEM TYPE\n/dev/nvme9n1 ext4\n"' ;;
	nvme:slave_list:read) mkdir -p "$_bd/slaves" && chmod 000 "$_bd/slaves" ;;
	nvme:slave_list:bounds) mkdir -p "$_bd/slaves" ;;
	nvme:member_directory:read) mkdir -p "$_bd/slaves" && : >"$_bd/slaves/not-a-dir" ;;
	readlink:member_disk:read) _br_shim "$PWD" readlink 'exit 1' ;;
	readlink:member_disk:bounds) _br_shim "$PWD" readlink 'exit 0' ;;
	rotational:attribute:read) rm -f "$_bd/queue/rotational" ;;
	device_link:attribute:identity) rm -f "$_bd/device" ;;
	device_link:attribute:read) _br_shim "$PWD" readlink 'case $* in */device) exit 1 ;; esac
exec /usr/bin/readlink "$@"' ;;
	device_link:attribute:bounds) rm -f "$_bd/device" && ln -s ../../missing/nvme0 "$_bd/device"
		_br_shim "$PWD" readlink 'case $* in */device) printf "/nonexistent\n"; exit 0 ;; esac
exec /usr/bin/readlink "$@"' ;;
	classify:nvme_local:bounds) printf '1\n' >"$_bd/queue/rotational"
		_brd_expect ineligible ineligible_observation ;;
	esac
	BENCHCFG=$PWD/cfg BENCHRUN=$PWD/run WORKSRC=$PWD/run/work SYSROOT=$PWD/sys BENCH_OBS_STAGE=$_st
	if [ "$_res" = config ]; then bench_config; else bench_data_obs 0; fi
}
_brd_confstat() { # STAGE CHECK
	_st=$1 _chk=$2
	_cfgid=$(/usr/bin/stat -c '%d:%i' -- "$PWD/cfg")
	case $_chk in
	read) _br_shim "$PWD" stat 'case $* in *cfg*) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
	shape) _br_shim "$PWD" stat 'case $* in *cfg*) printf "garbage\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
	identity) CFG_ID=1:1
		_brd_expect ineligible ineligible_observation ;;
	esac
	CFG_ID=${CFG_ID:-$_cfgid}
	BENCHCFG=$PWD/cfg BENCHRUN=$PWD/run WORKSRC=$PWD/run/work SYSROOT=$PWD/sys BENCH_OBS_STAGE=$_st
	bench_config
}
_brd_confscan() { # STAGE CHECK
	_st=$1 _chk=$2
	case $_chk in
	read) _br_shim "$PWD" find 'exit 1' ;;
	bounds) : >"$PWD/cfg/present"
		_brd_expect ineligible ineligible_observation ;;
	esac
	CFG_ID=$(/usr/bin/stat -c '%d:%i' -- "$PWD/cfg")
	BENCHCFG=$PWD/cfg BENCHRUN=$PWD/run WORKSRC=$PWD/run/work SYSROOT=$PWD/sys BENCH_OBS_STAGE=$_st
	bench_config
}
_brd_mounts_stub() {
	_br_shim "$PWD" docker 'case $* in
*"{{range .Mounts}}"*) printf "bind %s /config false\nbind %s /bench-data true\n" "$BENCHCFG" "$WORKSRC" ;;
*"{{.State.Pid}}"*) printf "0 false\n" ;;
*) exit 1 ;;
esac'
}
_brd_dataid() { # STAGE EMITTER PREDICATE CHECK
	_st=$1 _emit=$2 _pred=$3 _chk=$4
	_rd=$(/usr/bin/stat -c '%d:%i' -- "$PWD/run")
	_wd=$(/usr/bin/stat -c '%d:%i' -- "$PWD/run/work")
	case $_emit:$_pred:$_chk in
	stat:owner_mode_inode:read) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
	stat:owner_mode_inode:shape) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) printf "1000\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
	stat:owner_mode_inode:identity) _wd=9:9
		_brd_expect ineligible ineligible_observation ;;
	stat:owner_mode_inode:bounds) chmod 0777 "$PWD/run/work"
		_brd_expect ineligible ineligible_observation ;;
	stat:parent:read) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */run) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
	stat:parent:identity) _rd=9:9
		_brd_expect ineligible ineligible_observation ;;
	find:empty:read) _br_shim "$PWD" find 'exit 1' ;;
	find:empty:bounds) : >"$PWD/run/work/entry"
		_brd_expect ineligible ineligible_observation ;;
	esac
	_brd_mounts_stub
	BENCHCFG=$PWD/cfg BENCHRUN=$PWD/run WORKSRC=$PWD/run/work SYSROOT=$PWD/sys BENCH_OBS_STAGE=$_st
	HAVE_BENCH=1 HAVE_BENCHDATA=1 RUN_DEVID=$_rd WORK_DEVID=$_wd
	export BENCHCFG WORKSRC HAVE_BENCH HAVE_BENCHDATA RUN_DEVID WORK_DEVID
	bench_data_obs "$([ "$_st" = before ] && printf 1 || printf 0)"
}
_brd_obs() { # STAGE EMITTER PREDICATE CHECK
	_st=$1 _emit=$2 _pred=$3 _chk=$4
	mkdir -p "$PWD/proc" || return 1
	printf '0.00 0.00 0.00 1/1 1\n' >"$PWD/proc/loadavg"
	printf 'MemAvailable: 1024\n' >"$PWD/proc/meminfo"
	printf 'pswpin 1\npswpout 2\n' >"$PWD/proc/vmstat"
	case $_emit:$_pred:$_chk in
	date:unix_seconds:read) _br_shim "$PWD" date 'exit 1' ;;
	date:unix_seconds:shape) _br_shim "$PWD" date 'printf "soon\n"' ;;
	awk:load_milli:read) rm -f "$PWD/proc/loadavg" ;;
	awk:load_milli:shape) printf 'abc\n' >"$PWD/proc/loadavg"
		_br_shim "$PWD" awk 'case $* in *loadavg*) printf "x\n"; exit 0 ;; esac
exec /usr/bin/awk "$@"' ;;
	awk:available_kib:read) rm -f "$PWD/proc/meminfo" ;;
	awk:available_kib:shape) printf 'MemAvailable: abc\n' >"$PWD/proc/meminfo" ;;
	awk:swap_in:read) rm -f "$PWD/proc/vmstat" ;;
	awk:swap_in:shape) : >"$PWD/proc/vmstat" ;;
	awk:swap_out:read) printf 'pswpin 1\n' >"$PWD/proc/vmstat"
		_br_shim "$PWD" awk 'case $* in *pswpout*) exit 2 ;; esac
exec /usr/bin/awk "$@"' ;;
	awk:swap_out:shape) printf 'pswpin 1\n' >"$PWD/proc/vmstat" ;;
	esac
	PROCROOT=$PWD/proc BENCH_OBS_STAGE=$_st
	_obs_file=$PWD/before.obs
	case $_st in
	during_live) _obs_file=$PWD/during.obs BENCH_SAMPLER=1 ;;
	during_final) _obs_file=$PWD/during.obs BENCH_SAMPLER=0 ;;
	after) _obs_file=$PWD/after.obs ;;
	esac
	export BENCH_SAMPLER
	bench_obs "$_obs_file" "$([ "$_st" = before ] && printf 1 || printf 0)"
}
_brd_encode() { # STAGE EMITTER PREDICATE CHECK
	_st=$1 _emit=$2 _pred=$3 _chk=$4
	_cpu=$PWD/sys/devices/system/cpu/cpu0/topology
	mkdir -p "$_cpu" || return 1
	printf '0\n' >"$_cpu/physical_package_id"
	printf '0\n' >"$_cpu/core_id"
	printf '0\n' >"$_cpu/thread_siblings_list"
	case $_emit:$_pred:$_chk in
	read:stage_input:read) rm -f "$PWD/obs" ;;
	read:stage_input:bounds) : >"$PWD/obs" ;;
	read:stage_input:shape) printf '0 0 0 0 0 0 0 ext4 1 1\n' >"$PWD/obs" ;;
	write:canonical_record:write)
		mkdir -p "$PWD/out.json"
		printf '1792232100 0 0 20 16777216 7 9 ext4 1 1 0\n' >"$PWD/obs"
		;;
	esac
	BENCH_TOPO_STAGE="encode_${_st#encode_}" SYSROOT=$PWD/sys SYSCPU=$PWD/sys/devices/system/cpu
	BENCHLIST='0' BENCH_OBS_STAGE=$_st
	export BENCH_TOPO_STAGE SYSROOT SYSCPU BENCHLIST
	bench_emit "${_st#encode_}" "$PWD/obs" "$PWD/out.json"
}
_brd_topo() { # STAGE EMITTER PREDICATE CHECK
	_st=$1 _emit=$2 _pred=$3 _chk=$4
	_topo_list=0
	_cpu=$PWD/sys/devices/system/cpu/cpu0
	mkdir -p "$_cpu/topology" "$PWD/f" || return 1
	printf '0\n' >"$_cpu/topology/physical_package_id"
	printf '0\n' >"$_cpu/topology/core_id"
	printf '0\n' >"$_cpu/topology/thread_siblings_list"
	case $_emit:$_pred:$_chk in
	write:initialize:write)
		case $_res in
		cores_scratch) mkdir -p "$PWD/f/cores" ;;
		nodes_scratch) mkdir -p "$PWD/f/nodes" ;;
		esac
		;;
	read:package_id:read) rm -f "$_cpu/topology/physical_package_id" ;;
	read:package_id:shape) printf 'x\n' >"$_cpu/topology/physical_package_id" ;;
	read:core_id:read) rm -f "$_cpu/topology/core_id" ;;
	read:core_id:shape) printf 'x\n' >"$_cpu/topology/core_id" ;;
	read:sibling_list:read) rm -f "$_cpu/topology/thread_siblings_list" ;;
	read:sibling_list:shape) printf 'bad\n' >"$_cpu/topology/thread_siblings_list" ;;
	find:numa_membership:read) _br_shim "$PWD" find 'exit 1' ;;
	find:numa_membership:shape) mkdir -p "$PWD/sys/devices/system/node" ;;
	aggregate:unique_cores:read) _br_shim "$PWD" sort 'case $* in */f/cores) exit 1 ;; esac
exec /usr/bin/sort "$@"' ;;
	aggregate:unique_nodes:read) _br_shim "$PWD" sort 'case $* in */f/nodes) exit 1 ;; esac
exec /usr/bin/sort "$@"' ;;
	aggregate:unique_cores:shape) _br_shim "$PWD" wc 'exit 1' ;;
	aggregate:unique_nodes:shape) _br_shim "$PWD" wc 'n=$(cat "$PWD/wc.n" 2>/dev/null || printf 0); n=$((n + 1)); printf "%s" "$n" >"$PWD/wc.n"
[ "$n" -gt 1 ] && exit 1
exec /usr/bin/wc "$@"' ;;
	classify:reference_shape:bounds)
		# An SMT sibling outside the reserved set is eligible: nothing is recorded.
		printf '0-1\n' >"$_cpu/topology/thread_siblings_list"
		_ev=$PWD/docs/spikes/diagnostics/d/events.jsonl
		_n0=$(wc -c <"$_ev" 2>/dev/null || printf 0)
		BENCH_TOPO_STAGE=$_st SYSROOT=$PWD/sys SYSCPU=$PWD/sys/devices/system/cpu BENCHLIST='0'
		export BENCH_TOPO_STAGE SYSROOT SYSCPU BENCHLIST
		bench_topology || return 1
		[ "$(wc -c <"$_ev" 2>/dev/null || printf 0)" = "$_n0" ] || return 1
		# Two members on one physical core are an inside-set sibling: refused.
		mkdir -p "$PWD/sys/devices/system/cpu/cpu1/topology" || return 1
		printf '0\n' >"$PWD/sys/devices/system/cpu/cpu1/topology/physical_package_id"
		printf '0\n' >"$PWD/sys/devices/system/cpu/cpu1/topology/core_id"
		printf '0-1\n' >"$PWD/sys/devices/system/cpu/cpu1/topology/thread_siblings_list"
		_topo_list='0 1'
		_brd_expect ineligible ineligible_observation ;;
	append:package_core:write) ln -s /dev/full "$PWD/f/cores" ;;
	esac
	BENCH_TOPO_STAGE=$_st SYSROOT=$PWD/sys SYSCPU=$PWD/sys/devices/system/cpu BENCHLIST="$_topo_list"
	export BENCH_TOPO_STAGE SYSROOT SYSCPU BENCHLIST
	bench_topology
}
# --- shell-owned acquisition, cleanup, publish and export leaves ---------------
# The disposable daemon: $FD holds the next answer per operation; a *.fail
# marker makes that operation fail. No real container, network or host path is
# touched.
_br_fake_docker() {
	cat >"$1/bin/docker" <<'EOF'
#!/bin/sh
op=$1
shift
case $op in
create)
	[ ! -e "$FD/create.fail" ] || exit 1
	[ ! -e "$FD/create.empty" ] || exit 0
	_prev=
	for _a in "$@"; do
		[ "$_prev" = --name ] && printf '%s\n' "$_a" >"$FD/name"
		_prev=$_a
	done
	if [ -e "$FD/create.id" ]; then cat "$FD/create.id"; else printf '%064d\n' 1; fi
	;;
cp)
	# A streamed stdin is drained before any status is returned: otherwise a
	# producer (the ownership tar) sees EPIPE and changes the leaf under test.
	_last=
	_stdin=0
	for _a in "$@"; do
		_last=$_a
		[ "$_a" = - ] && _stdin=1
	done
	[ "$_stdin" = 0 ] || cat >/dev/null
	[ ! -e "$FD/cp.fail" ] || exit 1
	case $* in
	*:/usr/local/share/boxset/inputs.sha256\ *)
		[ ! -e "$FD/inputs.fail" ] || exit 1
		[ ! -e "$FD/cp.none" ] || exit 0
		cp "$FD/inputs" "$_last" ;;
	*closure-diagnostic.json)
		[ ! -e "$FD/no_diag" ] || { printf 'Could not find the file' >&2; exit 1; }
		[ ! -e "$FD/tar" ] || cat "$FD/tar" ;;
	*)
		[ ! -e "$FD/no_payload" ] || { printf 'Could not find the file' >&2; exit 1; }
		[ ! -e "$FD/payload" ] || cat "$FD/payload" ;;
	esac
	;;
inspect)
	fmt=$2
	case $fmt in
	'{{.Id}}') tag=id ;;
	'{{.Id}} '*) tag=identity ;;
	'{{.State.Status}}'*) tag=state ;;
	'{{.State.Pid}}'*) tag=pid ;;
	'{{.State.Running}}') tag=running ;;
	'{{.HostConfig.LogConfig.Type}}') tag=log ;;
	'{{.HostConfig.Memory}}'*) tag=limits ;;
	*'{{range .Config.Env}}'*) tag=env ;;
	'{{range .Mounts}}'*) tag=mounts ;;
	*'{{range .Mounts}}'*) tag=policy ;;
	*) exit 1 ;;
	esac
	[ ! -e "$FD/$tag.fail" ] || exit 1
	if [ -e "$FD/$tag.then" ]; then
		if [ -e "$FD/$tag.seen" ]; then
			[ ! -e "$FD/$tag.then.fail" ] || exit 1
			cat "$FD/$tag.then"
		else
			: >"$FD/$tag.seen"
			cat "$FD/$tag"
		fi
	elif [ -e "$FD/$tag" ]; then cat "$FD/$tag"; else
		case $tag in
		id) printf '%064d\n' 1 ;;
		identity)
			_last=
			for _a in "$@"; do _last=$_a; done
			_n=$(cat "$FD/name" 2>/dev/null)
			[ -n "$_n" ] || _n=$_last
			printf '%s /%s %s %s\n' "$FD_ID" "$_n" "$RUNID" "$IMG"
			;;
		state) printf 'created 0\n' ;;
		pid) printf '0 false\n' ;;
		running) printf 'false\n' ;;
		log) printf 'none\n' ;;
		limits) printf '4294967296 4294967296 0\n' ;;
		env) cat "$FD/lit" 2>/dev/null ;;
		mounts) printf 'bind %s /config false\nbind %s /bench-data true\n' "$BENCHCFG" "$WORKSRC" ;;
		policy) printf 'none 1000:1000 /bench-data true\n' ;;
		*) exit 1 ;;
		esac
	fi
	;;
image)
	[ "$1" = inspect ] || exit 1
	[ ! -e "$FD/imgenv.fail" ] || exit 1
	cat "$FD/imgenv" 2>/dev/null
	;;
start)
	[ ! -e "$FD/start.fail" ] || exit 1
	cat "$FD/start.out" 2>/dev/null
	_s=0
	[ ! -e "$FD/start.status" ] || _s=$(cat "$FD/start.status")
	exit "$_s"
	;;
logs)
	[ ! -e "$FD/logs.fail" ] || { printf 'Error grabbing logs: configured logging driver does not support reading\n' >&2; exit 1; }
	[ ! -e "$FD/logs.big" ] || awk 'BEGIN { for (i = 0; i < 128; i++) printf "%064d\n", i }'
	printf 'fixture_copy: execution 8: open /bench-data/fixture: permission denied\n' >&2
	printf 'authorization: Bearer %s\n' "${BOXSET_TEST_SECRET:-fixture-token}" >&2
	;;
kill) [ ! -e "$FD/kill.fail" ] || exit 1 ;;
wait) [ ! -e "$FD/wait.fail" ] || exit 1; [ ! -e "$FD/wait" ] || cat "$FD/wait" ;;
rm) [ ! -e "$FD/rm.fail" ] || exit 1 ;;
ps) [ ! -e "$FD/ps.fail" ] || exit 1; [ ! -e "$FD/present" ] || cat "$FD/present"; exit 0 ;;
info) printf 'kernel\n' ;;
*) exit 1 ;;
esac
EOF
	chmod 0755 "$1/bin/docker"
}
# A fake daemon for the measured work-bind stdout/stderr face: create records the exact child argv
# (one argument per line, so quoting survives) beside the joined call line, and start executes the
# recorded container CMD with the rw work bind emulated by mapping /bench-data to the host work
# directory. The orchestrator's own exit code passes through exec unchanged; logs stays the
# log-driver=none refusal.
_br_childlog_docker() {
	cat >"$1/bin/docker" <<'EOF'
#!/bin/sh
op=$1
shift
case $op in
create)
	printf '%s\n' "$*" >>"$FD/ops"
	_prev=
	_img=0
	: >"$FD/cmd"
	for _a in "$@"; do
		[ "$_prev" = --name ] && printf '%s\n' "$_a" >"$FD/name"
		if [ "$_img" = 1 ]; then printf '%s\n' "$_a" >>"$FD/cmd"; fi
		[ "$_a" = "$IMG" ] && _img=1
		_prev=$_a
	done
	printf 'created 0\n' >"$FD/state"
	printf '%064d\n' 1
	;;
inspect)
	fmt=$2
	case $fmt in
	'{{.Id}}') printf '%064d\n' 1 ;;
	'{{.Id}} '*) printf '%s /%s %s %s\n' "$(printf '%064d' 1)" "$(cat "$FD/name")" "$RUNID" "$IMG" ;;
	'{{.State.Status}}'*) cat "$FD/state" ;;
	'{{.HostConfig.LogConfig.Type}}') printf 'none\n' ;;
	*'{{range .Mounts}}'*) cat "$FD/mounts" ;;
	*) exit 1 ;;
	esac
	;;
start)
	set --
	while IFS= read -r _l; do set -- "$@" "$_l"; done <"$FD/cmd"
	_script=$(printf '%s\n' "$3" | sed "s|/bench-data|$WORKSRC|g")
	shift 3
	sh -c "$_script" "$@"
	_s=$?
	printf 'exited %s\n' "$_s" >"$FD/state"
	exit "$_s"
	;;
logs)
	printf 'Error grabbing logs: configured logging driver does not support reading\n' >&2
	exit 1
	;;
kill) : ;;
wait) printf '0\n' ;;
rm) printf 'removed 0\n' >"$FD/state" ;;
ps) exit 0 ;;
*) exit 1 ;;
esac
EOF
	chmod 0755 "$1/bin/docker"
}
_brd_prep() { # STAGE
	CTR=boxset-dev-run-0123456789abcdef
	RUNID=0123456789abcdef
	IMG=sha256:$(printf '%064d' 3)
	FD_ID=$(printf '%064d' 1)
	CID=$FD_ID
	BENCHCFG=$PWD/cfg BENCHRUN=$PWD/run WORKSRC=$PWD/run/work
	RUN_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN")
	WORK_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN/work")
	FD=$PWD/fd
	mkdir -p "$FD" "$PWD/proc/self" "$PWD/sys/fs/cgroup" "$PWD/sys/devices/system/cpu" "$T/f" "$T/x" "$T/p" || return 1
	printf '%s\n' "$CTR" >"$FD/name" || return 1
	HAVE_BENCH=1 HAVE_BENCHDATA=1 BENCH_OBS_STAGE=$1 BENCHCPU=0 BENCHLIST=0 BENCHCG=
	CLEANFAIL=0 REMOVED=
	PROCROOT=$PWD/proc SYSROOT=$PWD/sys
	DRAFTS='s5-admission.md s5-tools.md' WRITE=docs/spikes/issue-drafts
	printf 'HOME=/home/boxset\nLANG=C.UTF-8\n' >"$T/lit" || return 1
	cp "$T/lit" "$FD/lit" || return 1
	_br_fake_docker "$PWD"
	export CTR RUNID IMG FD_ID CID BENCHCFG BENCHRUN WORKSRC RUN_DEVID WORK_DEVID FD
	export HAVE_BENCH HAVE_BENCHDATA BENCH_OBS_STAGE BENCHCPU BENCHLIST BENCHCG PROCROOT SYSROOT
	export DRAFTS WRITE
}
_brd_proc_tree() { # minimal complete task and /proc tree
	mkdir -p "$PROCROOT/self" "$PROCROOT/1000/task/1000" || return 1
	printf '123 (sh) S 424242 2 3 4 5\n' >"$PROCROOT/self/stat"
	printf 'Tgid:\t1000\nPPid:\t1\nState:\tS\nVmSize:\t1024 kB\nCpus_allowed_list:\t4\n' >"$PROCROOT/1000/task/1000/status"
	printf '0::/x\n' >"$PROCROOT/1000/cgroup"
	printf '1:cpuset:0-3\n' >"$PROCROOT/1000/task/1000/cgroup"
	printf '1000 (task) S 1 2 3 4 5\n' >"$PROCROOT/1000/stat"
	printf '0.00 0.00 0.00 1/1 1\n' >"$PROCROOT/loadavg"
}
# _brd_task PID STATE ALLOWED CGROUP STAT [TGID]: one foreign scan task. Its Tgid is a
# real host pid by default, so the producer's own /proc/<tgid>/cgroup read succeeds and
# the fake thread cgroup decides the classification.
_brd_task() {
	mkdir -p "$PROCROOT/$1/task/$1" || return 1
	printf 'Tgid:\t%s\nPPid:\t0\nState:\t%s\nVmSize:\t1024 kB\nCpus_allowed_list:\t%s\n' "${6:-1}" "$2" "$3" >"$PROCROOT/$1/task/$1/status"
	[ "$4" = - ] || printf '%s\n' "$4" >"$PROCROOT/$1/task/$1/cgroup"
	case $5 in
	short) printf '%s (foreign) R 0 1000 1000 4 5\n' "$1" >"$PROCROOT/$1/task/$1/stat" ;;
	shape) printf 'M\n' >"$PROCROOT/$1/task/$1/stat" ;;
	read) mkdir "$PROCROOT/$1/task/$1/stat" ;;
	ok)
		{
			printf '%s (foreign) R' "$1"
			awk 'BEGIN { for (i = 1; i <= 35; i++) printf " 0"; printf " 4 0\n" }'
		} >"$PROCROOT/$1/task/$1/stat"
		;;
	esac
}
_brd_topology_ok() {
	_cpu=$SYSROOT/devices/system/cpu/cpu0/topology
	mkdir -p "$_cpu" || return 1
	printf '0\n' >"$_cpu/physical_package_id"
	printf '0\n' >"$_cpu/core_id"
	printf '0\n' >"$_cpu/thread_siblings_list"
}
_brd_live() { # STAGE: healthy observations whose later classification stages are reachable
	_brd_obs_env "$1" || return 1
	CFG_ID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHCFG") || return 1
	export CFG_ID
	_brd_task 7000 S 0 - ok
}
_brd_obs_emit() { # STAGE: run the actual observation through that stage's own file
	case $1 in
	during_live) BENCH_SAMPLER=1 _brd_of=$PWD/during.obs ;;
	during_final) BENCH_SAMPLER=0 _brd_of=$PWD/during.obs ;;
	after) BENCH_SAMPLER=0 _brd_of=$PWD/after.obs ;;
	*) BENCH_SAMPLER=0 _brd_of=$PWD/before.obs ;;
	esac
	export BENCH_SAMPLER
	bench_obs "$_brd_of" "$([ "$1" = before ] && printf 1 || printf 0)"
}
_brd_obs_env() { # STAGE: a complete healthy observation environment
	_brd_prep "$1" || return 1
	HAVE_BENCHDATA=0
	printf '0 0 0:0 / /proc rw - proc proc rw\n' >"$PROCROOT/self/mountinfo"
	_brd_proc_tree
	printf 'MemAvailable: 1024\n' >"$PROCROOT/meminfo"
	printf 'pswpin 1\npswpout 2\n' >"$PROCROOT/vmstat"
	printf 'bind %s /config false\n' "$BENCHCFG" >"$FD/mounts"
	mkdir -p "$T/f"
}
_brd_shell() { # FAMILY STAGE RESOURCE EMITTER PREDICATE CHECK
	_f=$1 _st=$2 _res=$3 _emit=$4 _pred=$5 _chk=$6
	_brd_prep "$_st" || return 1
	case $_f in
	BD-ARTIFACT)
		HAVE_BENCHDATA=1 BENCHRUN=d IMG=$IMG INPUTS=$(printf '%064d' 2)
		bench_retain_init
		;;
	BD-DATA-ROOT)
		case $_res:$_emit:$_pred:$_chk in
		run:create:directory:write) mkdir -p -- "$BENCHRUN" ;;
		work:create:directory:write) rm -rf -- "$BENCHRUN"; _br_shim "$PWD" mkdir 'case $* in */work) exit 1 ;; esac
exec /usr/bin/mkdir "$@"' ;;
		run:stat:device_inode:read) rm -rf -- "$BENCHRUN"; _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */run/work) ;; */run) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
		work:stat:device_inode:read) rm -rf -- "$BENCHRUN"; _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
		run:stat:device_inode:shape) rm -rf -- "$BENCHRUN"; _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */run/work) ;; */run) printf "garbage\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
		work:stat:device_inode:shape) rm -rf -- "$BENCHRUN"; _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) printf "garbage\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
		esac
		bench_data_root
		;;
	BD-DATA-OWNER)
		case $_emit:$_pred:$_chk in
		produce:directory_entry:write) chmod 0500 "$T" ;;
		produce:directory_entry:status) _br_shim "$PWD" tar 'exit 1' ;;
		docker_cp:ownership_apply:status) : >"$FD/cp.fail" ;;
		stat:owner_mode_inode:read) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
		stat:owner_mode_inode:shape) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) printf "garbage\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
		stat:owner_mode_inode:identity) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) printf "2000 755 %s\n" "'"$WORK_DEVID"'"; exit 0 ;; esac
exec /usr/bin/stat "$@"'
			_brd_expect ineligible ineligible_observation ;;
		find:initially_empty:read) _br_shim "$PWD" find 'exit 1' ;;
		find:initially_empty:bounds) : >"$BENCHRUN/work/entry" ;;
		stat:same_parent:read) _br_shim "$PWD" stat 'for _a in "$@"; do _p=$_a; done
case $_p in */work) ;; */run) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
		stat:same_parent:identity) _brd_expect ineligible ineligible_observation
			RUN_DEVID=9:9 ;;
		esac
		chmod 0700 "$BENCHRUN/work"
		bench_root
		chmod 0700 "$T"
		;;
	BD-CREATE)
		case $_emit:$_pred:$_chk in
		create:container:status) : >"$FD/create.fail" ;;
		create:container:read) _br_shim "$PWD" cat 'case $* in */create.id) exit 1 ;; esac
exec /usr/bin/cat "$@"' ;;
		create:container:shape) printf 'xyz\n' >"$FD/create.id" ;;
		inspect:ownership:read) : >"$FD/identity.fail" ;;
		inspect:ownership:identity) printf '%s /other %s %s\n' "$CID" "$RUNID" "$IMG" >"$FD/identity" ;;
		inspect:log_driver:read) : >"$FD/log.fail" ;;
		inspect:log_driver:identity) printf 'json-file\n' >"$FD/log" ;;
		esac
		HAVE_BENCH=0 HAVE_BENCHDATA=0
		bench_create_container /bin/true
		;;
	BD-ENV)
		case $_emit:$_pred:$_chk in
		inspect:effective:read) : >"$FD/env.fail" ;;
		inspect:effective:bounds) : >"$FD/env" ;;
		inspect:declared:read) : >"$FD/imgenv.fail" ;;
		validate:extra_literal:identity) { cat "$T/lit"; printf 'EXTRA=1\n'; } >"$FD/env"
			_brd_expect ineligible ineligible_observation ;;
		validate:missing_literal:identity) sed '1d' "$T/lit" >"$FD/env"; : >"$FD/imgenv"
			_brd_expect ineligible ineligible_observation ;;
		esac
		[ -e "$FD/imgenv.fail" ] || : >"$FD/imgenv"
		bench_env
		;;
	BD-INPUTS)
		case $_emit:$_pred:$_chk in
		docker_cp:copy:status) : >"$FD/create.fail" ;;
		validate:regular_file:identity) : >"$FD/cp.none" ;;
		hash:digest:read) _br_shim "$PWD" sha256sum 'exit 1' ;;
		hash:digest:shape) _br_shim "$PWD" sha256sum 'printf "zzz\n"' ;;
		esac
		printf '%064d\n' 2 >"$FD/inputs"
		image_inputs
		;;
	BD-MOUNTS)
		case $_emit:$_pred:$_chk in
		inspect:mount_set:read) : >"$FD/mounts.fail" ;;
		inspect:mount_set:identity) printf 'bind %s /other false\n' "$BENCHCFG" >"$FD/mounts"
			_brd_expect ineligible ineligible_observation ;;
		inspect:running_pid:read) : >"$FD/pid.fail" ;;
		inspect:running_pid:shape) printf '1\n' >"$FD/pid" ;;
		proc_stat:mounted_identity:read)
			_br_shim "$PWD" stat 'case $* in */root/bench-data) exit 1 ;; esac
exec /usr/bin/stat "$@"'
			printf '123 true\n' >"$FD/pid"; printf 'true\n' >"$FD/running" ;;
		proc_stat:mounted_identity:identity)
			_br_shim "$PWD" stat 'case $* in */root/bench-data) printf "9:9\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"'
			_brd_expect ineligible ineligible_observation
			printf '123 true\n' >"$FD/pid"; printf 'true\n' >"$FD/running"
			mkdir -p "$PROCROOT/123"
			printf '0 0 9:9 / /bench-data rw - ext4 /dev/x rw\n' >"$PROCROOT/123/mountinfo"
			_br_shim "$PWD" findmnt 'printf "1:1\n"' ;;
		recheck:vanished_state:read)
			_br_shim "$PWD" stat 'case $* in */root/bench-data) exit 1 ;; esac
exec /usr/bin/stat "$@"'
			printf '123 true\n' >"$FD/pid"; : >"$FD/running.fail" ;;
		recheck:vanished_state:shape)
			_br_shim "$PWD" stat 'case $* in */root/bench-data) exit 1 ;; esac
exec /usr/bin/stat "$@"'
			printf '123 true\n' >"$FD/pid"; printf 'maybe\n' >"$FD/running" ;;
		esac
		bench_mounts "$_st"
		;;
	BD-CONFIG-STAT)
		if [ "$_st" = static ]; then
			_brd_topology_ok || return 1
			case $_chk in
			read) _br_shim "$PWD" stat 'case $* in */cfg) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
			shape) _br_shim "$PWD" stat 'case $* in */cfg) printf "garbage\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"' ;;
			esac
			bench_static
			return
		fi
		if [ "$_st" = running_proof ]; then
			printf '123 true\n' >"$FD/pid"
			mkdir -p "$PROCROOT/123"
			printf '0::/system.slice/docker-%s.scope\n' "$CID" >"$PROCROOT/123/cgroup"
			case $_emit:$_chk in
			proc_stat:read) _br_shim "$PWD" stat 'case $* in */root/config) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
			proc_stat:identity) _br_shim "$PWD" stat 'case $* in */root/config) printf "9:9\n"; exit 0 ;; esac
exec /usr/bin/stat "$@"'
				_brd_expect ineligible ineligible_observation ;;
			esac
			CFG_ID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHCFG")
			bench_prove
			return
		fi
		_brd_confstat "$_st" "$_chk"
		;;
	BD-PROC-VIEW)
		BENCH_OBS_ACTIVE=1
		export BENCH_OBS_ACTIVE
		case $_chk in
		read) rm -f "$PROCROOT/self/mountinfo" ;;
		identity) printf '0 0 0:0 / /proc rw - proc proc rw,hidepid=2\n' >"$PROCROOT/self/mountinfo" ;;
		esac
		[ "$_chk" = identity ] && _brd_expect ineligible ineligible_observation
		bench_proc_ok "${_emit#scan_}"
		;;
	BD-STATE)
		_brd_topology_ok || return 1
		case $_emit in
		inspect)
			case $_pred in
			container_id)
				case $_chk in
				read) : >"$FD/id.fail" ;;
				shape) printf 'zz\n' >"$FD/id" ;;
				esac
				bench_static
				;;
			limits)
				case $_chk in
				read) : >"$FD/limits.fail" ;;
				shape) printf '1\n' >"$FD/limits" ;;
				bounds) printf '4294967296 4294967296 1\n' >"$FD/limits"
					_brd_expect ineligible ineligible_observation ;;
				esac
				bench_static
				;;
			exit_state)
				case $_chk in
				read) printf '0' >"$T/st"; : >"$FD/state.fail" ;;
				identity) printf '0' >"$T/st"; printf 'exited 5\n' >"$FD/state" ;;
				*) printf '1' >"$T/st"; printf 'created 0\n' >"$FD/state" ;;
				esac
				bench_terminal_status
				;;
			esac
			;;
		read)
			case $_chk in
			read) rm -f "$T/st" ;;
			shape) printf 'abc' >"$T/st" ;;
			esac
			bench_terminal_status
			;;
		stop) chmod 0500 "$T/f"; bench_sampler_stop; chmod 0700 "$T/f" ;;
		join)
			if [ "$_chk" = status ]; then
				(exit 5) & SAMPLER=$!
			else
				(exit 1) & SAMPLER=$!
				RET_SAMPLER_BASE=0
				RET_JCOUNT=0
			fi
			export SAMPLER RET_SAMPLER_BASE RET_JCOUNT
			bench_sampler_join
			;;
		esac
		;;
	BD-TIMEOUT)
		printf '124' >"$T/st"
		printf 'running 0\n' >"$FD/state"
		printf '137\n' >"$FD/wait"
		bench_terminal_status
		;;
	BD-OUTPUT)
		case $_chk in
		bounds) bench_output_status 3 ;;
		write) bench_output_status 4 ;;
		*) bench_output_status 1 ;;
		esac
		;;
	BD-SAMPLES)
		if [ "$_emit" = mkdir ]; then
			HAVE_WRITE=1 CHILD=0
			export HAVE_WRITE CHILD
			bench_export_staging
			return
		fi
		: >"$T/x/s5-admission.md" || return 1
		_brd_lst=one _brd_sp=0 _brd_hs=0 _brd_cs=0 _brd_ds=0 _brd_dd= _brd_rs=0
		case $_res:$_emit:$_pred:$_chk in
		sample_tar:docker_cp:source:read) _brd_sp= ;;
		sample_tar:docker_cp:source:status) _brd_sp=1 ;;
		copy_diagnostic:cap:raw_bound:status) _brd_hs=1 ;;
		copy_diagnostic:cap:raw_bound:bounds) _brd_dd='4097 bytes (seam)' ;;
		copy_diagnostic:classify:missing_token:status) _brd_cs=1 ;;
		copy_diagnostic:redact:safe_sink:read) _brd_ds=1 ;;
		copy_diagnostic:redact:safe_sink:status) _brd_ds=2 ;;
		sample_payload:redact:safe_sink:read) _brd_rs= ;;
		sample_payload:redact:safe_sink:status) _brd_rs=2 ;;
		sample_payload:redact:safe_sink:bounds) _brd_rs=3 ;;
		sample_tar:validate:callback:shape) _brd_lst=bad ;;
		esac
		case $_res:$_emit:$_pred:$_chk in
		sample_tar:validate:entry:bounds) _brd_cmd='printf size >"$DR_WHY"' ;;
		sample_tar:validate:entry:shape) _brd_cmd='printf other >"$DR_WHY"' ;;
		sample_tar:validate:callback:shape) _brd_cmd=':' ;;
		sample_tar:validate:callback:status) _brd_cmd='printf ran >"$DR_SEEN"; printf 0 >"$DR_RS"; exit 2' ;;
		sample_payload:*) _brd_cmd=$(printf 'printf ran >"$DR_SEEN"; printf %s >"$DR_RS"' "$_brd_rs") ;;
		*) _brd_cmd='printf ran >"$DR_SEEN"; printf 0 >"$DR_RS"' ;;
		esac
		# The copy seam is the only stubbed producer: the actual export pipeline,
		# classifier, caps and callback checks run unchanged.
		cp_out() {
			rm -f -- "$T/sp" "$T/hs" "$T/cs" "$T/ds" "$T/mis" "$T/cperr" "$T/dd"
			tar -cf - -C "$T/x" s5-admission.md 2>/dev/null
			printf '%s' "$_brd_sp" >"$T/sp"
			printf '%s' "$_brd_hs" >"$T/hs"
			printf '%s' "$_brd_cs" >"$T/cs"
			printf '%s' "$_brd_ds" >"$T/ds"
			[ -z "$_brd_dd" ] || printf '%s\n' "$_brd_dd" >"$T/dd"
		}
		list_one() { printf '%s' "$_brd_lst" >"$T/lst"; }
		STREAMCAP=262144 WCAP=65536 EXPORT_CMD=$_brd_cmd
		export STREAMCAP WCAP EXPORT_CMD
		export_one s5-admission.md
		;;
	BD-CHILD-DIAG)
		HAVE_BENCHDATA=1
		export HAVE_BENCHDATA
		if [ "$_pred:$_chk" = transfer:status ]; then
			: >"$T/diag"
			bench_child_diag
			return
		fi
		_brd_sp=0 _brd_hs=0 _brd_cs=0 _brd_ds=0 _brd_rs=0 _brd_lst=one _brd_dd=
		printf '%s\n' '{"schema":1,"attempt":"0123456789abcdef0123456789abcdef","run":"bench-20261031T120000Z","image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","inputs":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","protocol":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","fixture":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","build":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee","state":"failed","stage":"prepare","operation":1,"completed":1,"child_exit":"unavailable","failure":{"boundary_id":"BC-START:execution:worker:launch:production_binary:status","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"},"original_sources":[{"source_order":1,"source":{"failure":{"boundary_id":"BC-START:execution:worker:launch:production_binary:status","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"},"family":"child","outcome":"failed","status":"not_observed","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}}],"source_primary":1}' >"$T/envelope.json" || return 1
		case $_pred:$_chk in
		transfer:read) _brd_sp= ;;
		stream:status) _brd_ds=2 ;;
		stream:read) _brd_rs= ;;
		esac
		case $_pred:$_chk in
		single_regular:bounds) _brd_cmd='printf size >"$DR_WHY"' ;;
		single_regular:shape) _brd_cmd=':' ;;
		canonical:shape) printf 'junk\n' >"$T/envelope.json"
			_brd_cmd='printf ran >"$DR_SEEN"; printf 0 >"$DR_RS"; cat "$T/envelope.json" >"$DR_OUT"' ;;
		canonical:identity) sed 's/0123456789abcdef0123456789abcdef/ffffffffffffffffffffffffffffffff/' "$T/envelope.json" >"$T/envelope.other"
			_brd_cmd='printf ran >"$DR_SEEN"; printf 0 >"$DR_RS"; cat "$T/envelope.other" >"$DR_OUT"' ;;
		*) _brd_cmd=$(printf 'printf ran >"$DR_SEEN"; printf %s >"$DR_RS"; cat "$T/envelope.json" >"$DR_OUT"' "$_brd_rs") ;;
		esac
		cp_out() {
			rm -f -- "$T/sp" "$T/hs" "$T/cs" "$T/ds" "$T/mis" "$T/cperr" "$T/dd"
			tar -cf - -C "$T/x" closure-diagnostic.json 2>/dev/null
			printf '%s' "$_brd_sp" >"$T/sp"
			printf '%s' "$_brd_hs" >"$T/hs"
			printf '%s' "$_brd_cs" >"$T/cs"
			printf '%s' "$_brd_ds" >"$T/ds"
		}
		list_one() { printf '%s' "$_brd_lst" >"$T/lst"; }
		: >"$T/x/closure-diagnostic.json" || return 1
		EXPORT_CMD=$_brd_cmd
		export EXPORT_CMD
		bench_child_diag
		;;
	BD-SIGNAL)
		_brd_trap=$(sed -n '/^trap .*HUP INT TERM$/p' "$SRC/scripts/dev-run.sh")
		[ -n "$_brd_trap" ] || return 1
		sh -c '
			set +u
			. "$1"
			RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 SIGNALLED=0 R=$2 T=$3
			export RET_PROTECT RET_DIR RET_EVENTS SIGNALLED R T
			eval "$4"
			kill -TERM $$
			sleep 5
		' sh "$_br/functions.sh" "$R" "$PWD" "$_brd_trap" >/dev/null 2>&1
		return 1
		;;
	BD-CHILD) HAVE_BENCHDATA=1 CHILD=1 CHILD_LEAF= bench_child_exit ;;
	BD-PUBLISH)
		case $_emit:$_pred:$_chk in
		stat:owned_identity:read)
			HAVE_BENCHDATA=1
			_br_shim "$PWD" stat 'case $* in */run) exit 1 ;; esac
exec /usr/bin/stat "$@"'
			bench_publish_run ;;
		stat:owned_identity:identity) _brd_expect ineligible ineligible_observation
			HAVE_BENCHDATA=1 RUN_DEVID=9:9 bench_publish_run ;;
		find:initially_empty:read) HAVE_BENCHDATA=1
			_br_shim "$PWD" find 'exit 1'
			bench_publish_run ;;
		find:initially_empty:bounds) HAVE_BENCHDATA=1
			: >"$BENCHRUN/unexpected"
			bench_publish_run ;;
		sync:published_directory:sync) _br_shim "$PWD" sync 'for _a in "$@"; do [ "$_a" = -- ] && continue; [ -d "$_a" ] && exit 1; done
exec /usr/bin/sync "$@"'
			: >"$T/f/before.json"; : >"$T/f/during.json"; : >"$T/f/after.json"
			bench_publish_records ;;
		create:private_part:write) mkdir -p "$PWD/no"; chmod 0500 "$PWD/no"
			publish_part "$T/lit" "$PWD/no/out" "$_res" ;;
		create:private_part:identity) _br_shim "$PWD" mktemp 'mkdir -p "$PWD/fakepart"; printf "%s\n" "$PWD/fakepart"'
			publish_part "$T/lit" "$PWD/out" "$_res" ;;
		copy:staged_bytes:write) publish_part "$PWD/missing" "$PWD/out" "$_res" ;;
		chmod:published_mode:status) _br_shim "$PWD" chmod 'exit 1'
			publish_part "$T/lit" "$PWD/out" "$_res" ;;
		sync:staged_file:sync) _br_shim "$PWD" sync 'exit 1'
			publish_part "$T/lit" "$PWD/out" "$_res" ;;
		rename:publish_leaf:status) _br_shim "$PWD" mv 'exit 1'
			publish_part "$T/lit" "$PWD/out" "$_res" ;;
		esac
		;;
	BD-HOST-RECORDS)
		_brd_rec=$T/f/${_res%_record}.json
		: >"$T/f/during.json"; : >"$T/f/after.json"; : >"$T/f/before.json"
		_brd_n=0
		case $_res in before_record) _brd_n=1 ;; during_record) _brd_n=2 ;; after_record) _brd_n=3 ;; esac
		case $_chk in
		read) rm -f "$_brd_rec" ;;
		shape) : >"$_brd_rec"
			_br_shim "$PWD" wc 'n=$(cat "$PWD/wc.n" 2>/dev/null || printf 0); n=$((n + 1)); printf "%s" "$n" >"$PWD/wc.n"
[ "$n" = '"$_brd_n"' ] && { printf "xx\n"; exit 0; }
exec /usr/bin/wc "$@"' ;;
		bounds) dd if=/dev/zero of="$_brd_rec" bs=1 count=65537 2>/dev/null ;;
		esac
		bench_publish_records
		;;
	BD-TASK-SCAN | BD-AFFINITY | BD-CGROUP)
		case $_emit in
		inspect)
			case $_chk in
			read) : >"$FD/pid.fail" ;;
			shape) printf '1\n' >"$FD/pid" ;;
			bounds) printf '0 false\n' >"$FD/pid"
				_br_shim "$PWD" sleep ':' ;;
			esac
			bench_prove
			return
			;;
		proc_read)
			printf '123 true\n' >"$FD/pid"
			mkdir -p "$PROCROOT/123"
			case $_chk in
			read) mkdir "$PROCROOT/123/cgroup" ;;
			identity) printf '0::/other\n' >"$PROCROOT/123/cgroup"
				_brd_expect ineligible ineligible_observation ;;
			esac
			bench_prove
			return
			;;
		esac
		_brd_obs_env "$_st" || return 1
		CID=boxset-dev-run-0123456789abcdef
		case $_res:$_emit:$_pred:$_chk in
		kernel_tasks:loadavg:total:*)
			_brd_live "$_st" || return 1
			case $_chk in
			read) _br_shim "$PWD" awk 'case $* in *"split(\$4"*) exit 1 ;; esac
exec /usr/bin/awk "$@"' ;;
			shape) printf 'abc\n' >"$PROCROOT/loadavg" ;;
			bounds) printf '0.00 0.00 0.00 1/1000 1\n' >"$PROCROOT/loadavg" ;;
			esac
			_brd_obs_emit "$_st"
			;;
		*)
			case $_res:$_emit:$_pred:$_chk in
			task_list:find:enumeration:status) _br_shim "$PWD" find 'exit 2' ;;
			task_list:find:enumeration:shape) _br_shim "$PWD" find 'exit 1' ;;
			find_diagnostic:classify:live_ancestor:status)
				printf "find: '/proc/1/task/1/status': Permission denied\n" >"$PWD/f/finderr"
				_br_shim "$PWD" find 'cat "$PWD/f/finderr" >&2; exit 1' ;;
			scanner_stat:read:parent_identity:read) rm -f "$PROCROOT/self/stat" ;;
			scanner_stat:read:parent_identity:shape) printf 'x (sh) S y\n' >"$PROCROOT/self/stat" ;;
			task_status:read:complete_live:read) rm -rf "$PROCROOT/1000/task/1000/status"
				mkdir "$PROCROOT/1000/task/1000/status" ;;
			task_status:read:complete_live:shape) printf 'Tgid:\t1000\nPPid:\t1\nState:\tS\nVmSize:\t1 kB\n' >"$PROCROOT/1000/task/1000/status" ;;
			task_status:parse:allowed_list:shape) printf 'Tgid:\t1000\nPPid:\t1\nCpus_allowed_list:\tbad\n' >"$PROCROOT/1000/task/1000/status" ;;
			overlap_result:parse:aggregate:shape) _br_shim "$PWD" awk 'case $* in *readthread*) printf "1 2 3\n"; exit 0 ;; esac
exec /usr/bin/awk "$@"' ;;
			foreign_tasks:classify:reserved_overlap:bounds)
				_brd_task 7000 S 0 '' ok
				# A runnable thread on an SMT sibling outside the set competes
				# for a reserved core: it is refused with the workload.
				TOPO_SIBLIST='4'
				export TOPO_SIBLIST
				_brd_task 7001 R 4 '0::/other' ok
				_brd_expect ineligible foreign_allowed ;;
			task_stat:read:sibling_running:read) TOPO_SIBLIST='2'
				export TOPO_SIBLIST
				_brd_task 7001 R 0 - read ;;
			task_stat:read:sibling_running:shape) TOPO_SIBLIST='2'
				export TOPO_SIBLIST
				_brd_task 7001 R 0 - shape ;;
			thread_cgroup:read:cpuset_membership:read) _brd_task 7002 S 0 x ok
				rm -f "$PROCROOT/7002/task/7002/cgroup" && mkdir "$PROCROOT/7002/task/7002/cgroup" ;;
			thread_cgroup:read:cpuset_membership:shape)
				_brd_task 7002 S 0 '0::/system.slice/bad.scope' ok
				mkdir -p "$SYSROOT/fs/cgroup/system.slice/bad.scope"
				printf '0-3,x\n' >"$SYSROOT/fs/cgroup/system.slice/bad.scope/cpuset.cpus.effective" ;;
			effective_cpuset:read:ancestor_value:read)
				_brd_task 7003 S 0 '1:cpuset:0-3' ok
				mkdir -p "$SYSROOT/fs/cgroup/cpuset0-3/cpuset.effective_cpus" ;;
			effective_cpuset:read:ancestor_value:shape)
				_brd_task 7003 S 0 '0::/system.slice/bad.scope' ok
				mkdir -p "$SYSROOT/fs/cgroup/system.slice/bad.scope"
				printf '0-3,x\n' >"$SYSROOT/fs/cgroup/system.slice/bad.scope/cpuset.cpus.effective" ;;
			process_cgroup:read:container_membership:read)
				mkdir -p "$PWD/cg" && mkdir "$PWD/cg/cgroup"
				_brd_task 7004 S 0 - ok "../${PWD#/}/cg" ;;
			process_cgroup:read:container_membership:shape)
				mkdir -p "$PWD/cg" && : >"$PWD/cg/cgroup"
				_brd_task 7004 S 0 - ok "../${PWD#/}/cg" ;;
			esac
			bench_overlap
			;;
		esac
		;;
	BD-ENCODE)
		if [ "$_emit" = append ]; then
			_brd_live "$_st" || return 1
			mkdir -p "$PWD/obs.out/$_st" || return 1
			BENCH_SAMPLER=$([ "$_st" = during_live ] && printf 1 || printf 0)
			export BENCH_SAMPLER
			bench_obs "$PWD/obs.out/$_st" "$([ "$_st" = before ] && printf 1 || printf 0)"
			return
		fi
		_brd_obs_env "$_st" || return 1
		HAVE_BENCHDATA=0 BENCHLIST=0 TOPO_SIBLIST=
		export HAVE_BENCHDATA BENCHLIST TOPO_SIBLIST
		rm -rf "$PWD/before.obs"; mkdir "$PWD/before.obs"
		BENCH_OBS_STAGE=before
		bench_obs "$PWD/before.obs" 1
		;;
	BD-VMSTAT)
		_brd_live before || return 1
		HAVE_BENCHDATA=0 BENCHLIST=0 TOPO_SIBLIST=
		export HAVE_BENCHDATA BENCHLIST TOPO_SIBLIST
		bench_obs "$PWD/before.obs" 1 || exit 1
		printf 'pswpin 2\npswpout 3\n' >"$PROCROOT/vmstat"
		_brd_expect ineligible ineligible_observation
		_brd_obs_emit "$_st"
		;;
	BD-CLEAN-RMDIR)
		# Retired compatibility evidence: the rmdir-failure leaves still
		# persist their exact historical tuples; never reached-fault credit.
		CLEANFAIL=0
		if [ "$_res" = run ]; then
			mkdir -p "$BENCHRUN/left" || :
			# Historical host run-rmdir seam: a non-empty owned run refuses rmdir
			# and persists the retired tuple; never reached-fault credit.
			_hist_run_rmdir
		else
			rm -rf "$BENCHRUN/work"
			mkdir -p "$BENCHRUN/work" || :
			# Empty work. The parent is not writable, so rmdir of that empty directory fails.
			chmod a-w -- "$BENCHRUN" || :
			printf 'exited 0\n' >"$FD/state"
			WORK_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN/work")
			RET_PROTECT=1 RET_CLEANUP_OK=1
			_hist_data_cleanup
		fi
		;;
	BD-STOP | BD-REMOVE)
		_rt=measured
		[ "$_res" = helper ] && _rn=$CTR-v-bench-data || _rn=$CTR
		if [ "$_res" = helper ]; then _rt=helper; fi
		printf '%s\n' "$_rn" >"$FD/name"
		BOUND="$CID $_rn
"
		REMOVED= CLEANFAIL=0
		if [ "$_st" = terminal_stop ]; then
			printf '137' >"$T/st"
			printf 'running 0\n' >"$FD/state"
			case $_emit:$_pred:$_chk in
			kill:owned_stop:status) : >"$FD/kill.fail" ;;
			wait:owned_terminal:status) : >"$FD/wait.fail" ;;
			wait:owned_terminal:shape) printf 'x\n' >"$FD/wait" ;;
			esac
			bench_terminal_status
			return 0
		fi
		case $_emit:$_pred:$_chk in
		inspect:ownership:read) : >"$FD/identity.fail" ;;
		inspect:ownership:identity) printf '%s /other %s %s\n' "$CID" "$RUNID" "$IMG" >"$FD/identity" ;;
		inspect:terminal:read) : >"$FD/state.fail" ;;
		inspect:terminal:shape) printf 'weird\n' >"$FD/state" ;;
		recheck:ownership:read) printf '%s\n' "$(printf '%064d' 1) /$_rn $RUNID $IMG" >"$FD/identity"
			printf '%s\n' "garbage" >"$FD/identity.then"
			: >"$FD/identity.then.fail" ;;
		recheck:ownership:identity) printf '%s\n' "$(printf '%064d' 1) /$_rn $RUNID $IMG" >"$FD/identity"
			printf '%s /other %s %s\n' "$CID" "$RUNID" "$IMG" >"$FD/identity.then" ;;
		remove:container:status) : >"$FD/rm.fail" ;;
		list:absent:read) : >"$FD/ps.fail" ;;
		list:absent:identity) printf '%s\n' "$CID" >"$FD/present" ;;
		kill:owned_stop:status) printf 'running 0\n' >"$FD/state"; printf 'exited 0\n' >"$FD/state.then"
			: >"$FD/kill.fail" ;;
		wait:owned_terminal:status) printf 'running 0\n' >"$FD/state"; printf 'exited 0\n' >"$FD/state.then"
			: >"$FD/wait.fail" ;;
		wait:owned_terminal:shape) printf 'running 0\n' >"$FD/state"; printf 'exited 0\n' >"$FD/state.then"
			printf 'x\n' >"$FD/wait" ;;
		esac
		remove_container "$CID" "$_rn"
		;;
	BD-CLEAN-IDENTITY)
		CLEANFAIL=0 RET_PROTECT=1 RET_CLEANUP_OK=1
		case $_emit:$_pred:$_chk in
		list:absent_before_work:read) : >"$FD/ps.fail" ;;
		list:absent_before_work:identity) printf '%s\n' "$CID" >"$FD/present"
			_brd_expect ineligible ineligible_observation ;;
		stat:retained_identity:read)
			case $_res in
			run) _br_shim "$PWD" stat 'case $* in */run) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
			work) _br_shim "$PWD" stat 'case $* in */work) exit 1 ;; esac
exec /usr/bin/stat "$@"' ;;
			esac ;;
		stat:retained_identity:identity)
			case $_res in
			run) RUN_DEVID=9:9 ;;
			work) WORK_DEVID=9:9 ;;
			esac
			_brd_expect ineligible ineligible_observation ;;
		esac
		_hist_data_cleanup
		;;
	BD-CLEAN-HELPER)
		CLEANFAIL=0 RET_PROTECT=1 RET_CLEANUP_OK=1
		printf 'exited 0\n' >"$FD/state"
		case $_emit:$_pred:$_chk in
		create:container:status) : >"$FD/create.fail" ;;
		create:container:read) _br_shim "$PWD" cat 'case $* in */create.id) exit 1 ;; esac
exec /usr/bin/cat "$@"' ;;
		create:container:shape) printf 'xyz\n' >"$FD/create.id" ;;
		bind:ownership:read) : >"$FD/identity.fail" ;;
		bind:ownership:identity) printf '%s /other %s %s\n' "$CID" "$RUNID" "$IMG" >"$FD/identity" ;;
		inspect:effective_policy:read) : >"$FD/policy.fail" ;;
		inspect:effective_policy:identity) printf 'json 1000:1000 /bench-data true\n' >"$FD/policy"
			_brd_expect ineligible ineligible_observation ;;
		start:erase_after_success:status) : >"$FD/start.fail" ;;
		inspect:successful_exit:read) : >"$FD/state.fail" ;;
		inspect:successful_exit:status) printf 'exited 2\n' >"$FD/state" ;;
		esac
		_hist_data_cleanup
		;;
	esac
}
_br_drive() { # ID: run the owning seam in a fresh sandbox and echo its persisted record
	_id=$1
	_brd_dir=$_br/drv/$(printf '%s' "$_id" | tr ':' '_')
	rm -rf "$_brd_dir"
	mkdir -p "$_brd_dir" || return 1
	_br_sandbox "$_brd_dir" || return 1
	_f=${_id%%:*}; _rest=${_id#*:}; _st=${_rest%%:*}; _rest=${_rest#*:}
	_res=${_rest%%:*}; _rest=${_rest#*:}; _emit=${_rest%%:*}; _rest=${_rest#*:}
	_pred=${_rest%%:*}; _chk=${_rest##*:}
	(
		cd "$_brd_dir" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_brd_dir/bin:$PATH" R=$R T=$_brd_dir RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0
		BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
		BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication bench-20261031T120000Z "$_br_attempt" \
			"$_br_image" "$_br_inputs" "$_br_protocol" "$_br_fixdig" "$_br_build") || exit 1
		export PATH R T RET_PROTECT RET_DIR RET_EVENTS BOXSET_BENCH_ORIGINAL_BUDGET_CS BOXSET_BENCH_ORIGINAL_CONTEXT7
		# The expected tuple is declared before the producer runs: a producer that
		# ends the shell must not take the fixture's own statement with it.
		_brd_expect() { printf '%s\n%s\n' "$1" "$2" >"$_brd_dir/want"; }
		case $_chk in read | sync) _brd_out=unavailable ;; *) _brd_out=failed ;; esac
		_brd_expect "$_brd_out" observation_failed
		[ "$_f" = BD-STORAGE ] && _brd_expect "$_brd_out" storage_unavailable
		[ "$_f" = BD-SIGNAL ] && _brd_expect interrupted signal
		(
			case "$_f" in
			BD-STORAGE) _brd_storage "$_st" "$_res" "$_emit" "$_pred" "$_chk" ;;
			BD-CONFIG-STAT)
				if [ "$_st" = static ] || [ "$_st" = running_proof ]; then
					_brd_shell "$_f" "$_st" "$_res" "$_emit" "$_pred" "$_chk"
				else
					_brd_confstat "$_st" "$_chk"
				fi
				;;
			BD-CONFIG-SCAN) _brd_confscan "$_st" "$_chk" ;;
			BD-DATA-IDENTITY) _brd_dataid "$_st" "$_emit" "$_pred" "$_chk" ;;
			BD-LOADAVG | BD-MEMINFO | BD-VMSTAT)
				if [ "$_f" = BD-VMSTAT ] && [ "$_emit" = compare ]; then
					_brd_shell "$_f" "$_st" "$_res" "$_emit" "$_pred" "$_chk"
				else
					_brd_obs "$_st" "$_emit" "$_pred" "$_chk"
				fi
				;;
			BD-ENCODE)
				if [ "$_emit" = date ]; then
					_brd_obs "$_st" "$_emit" "$_pred" "$_chk"
				elif [ "$_emit" = append ]; then
					_brd_shell "$_f" "$_st" "$_res" "$_emit" "$_pred" "$_chk"
				else
					_brd_encode "$_st" "$_emit" "$_pred" "$_chk"
				fi
				;;
			BD-TOPOLOGY) _brd_topo "$_st" "$_emit" "$_pred" "$_chk" ;;
			*) _brd_shell "$_f" "$_st" "$_res" "$_emit" "$_pred" "$_chk" ;;
			esac
			# The producer holds a pre-boundary leaf in PRE_LEAF; write it
			# inside this subshell so the owned crediting row survives.
			printf '%s' "${PRE_LEAF:-}" >"$_brd_dir/preleaf"
		)
	) >"$_brd_dir/driver.err" 2>&1
	_rec=$(grep -F '"boundary_id":"'"$_id"'"' "$_brd_dir/docs/spikes/diagnostics/d/events.jsonl" 2>/dev/null)
	if [ -z "$_rec" ] && [ "$(cat "$_brd_dir/preleaf" 2>/dev/null)" = "$_id" ]; then
		printf 'pre\t%s\n' "$_id"
		return 0
	fi
	printf '%s' "$_rec"
}
# --- historical-only retired erasing seam -------------------------------------
# Preserved verbatim from the retired dev-run.sh bench_data_cleanup / EXIT
# erasure so the 18 BD-CLEAN compatibility cases and the historical
# removed_after_success decode/reopen vectors keep a real producer to drive.
# Current production never defines or calls these; removed_after_success is
# historical-only (annex L1588). Current unreachability is proved call-level.
_hist_data_cleanup() {
	bench_cleanup_allowed || return 1
	[ "$CLEANFAIL" = 0 ] || return 1
	if [ -n "$CID" ]; then
		container_absent "$CID" || {
			case $ABSENT_LEAF in
			read) bench_leaf "BD-CLEAN-IDENTITY:cleanup:measured:list:absent_before_work:read" ;;
			*) bench_ineligible "BD-CLEAN-IDENTITY:cleanup:measured:list:absent_before_work:identity" ;;
			esac
			return 1
		}
	fi
	_rd=$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN" 2>/dev/null) || {
		bench_leaf "BD-CLEAN-IDENTITY:cleanup:run:stat:retained_identity:read"
		return 1
	}
	if [ ! -d "$BENCHRUN" ] || [ -L "$BENCHRUN" ] || [ "$_rd" != "$RUN_DEVID" ]; then
		bench_ineligible "BD-CLEAN-IDENTITY:cleanup:run:stat:retained_identity:identity"
		return 1
	fi
	_rdw=$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN/work" 2>/dev/null) || {
		bench_leaf "BD-CLEAN-IDENTITY:cleanup:work:stat:retained_identity:read"
		return 1
	}
	if [ ! -d "$BENCHRUN/work" ] || [ -L "$BENCHRUN/work" ] || [ "$_rdw" != "$WORK_DEVID" ]; then
		bench_ineligible "BD-CLEAN-IDENTITY:cleanup:work:stat:retained_identity:identity"
		return 1
	fi
	_hc=$CTR-v-bench-data
	PENDING=$_hc
	timeout 60 docker create --name "$_hc" --label "boxset.dev-run=$RUNID" --network none \
		--cap-drop ALL --security-opt no-new-privileges --log-driver=none --user 1000:1000 \
		--mount "type=bind,source=$WORKSRC,target=/bench-data" "$IMG" \
		sh -euc 'chmod -R u+rwX /bench-data' >"$T/create.id" 2>/dev/null || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:create:container:status"
		return 1
	}
	_hid=$(cat "$T/create.id" 2>/dev/null) || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:create:container:read"
		return 1
	}
	case $_hid in
	'' | *[!0-9a-f]*)
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:create:container:shape"
		return 1
		;;
	esac
	bind_container "$_hid" "$_hc" || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:bind:ownership:${BIND_LEAF:-identity}"
		return 1
	}
	_ho=$(timeout 30 docker inspect --format '{{.HostConfig.LogConfig.Type}} {{.Config.User}} {{range .Mounts}}{{.Destination}} {{.RW}}{{end}}' "$_hc" 2>/dev/null) || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:inspect:effective_policy:read"
		return 1
	}
	[ "$_ho" = 'none 1000:1000 /bench-data true' ] || {
		bench_ineligible "BD-CLEAN-HELPER:cleanup:helper:inspect:effective_policy:identity"
		return 1
	}
	timeout --foreground --kill-after=5s 120s docker start -a "$_hc" >/dev/null 2>&1 </dev/null || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:start:erase_after_success:status"
		# A start that failed after the helper already emptied the work still
		# erased it: an identity-checked empty work is the same irreversible point.
		if _rdw=$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN/work" 2>/dev/null) &&
			[ -d "$BENCHRUN/work" ] && [ ! -L "$BENCHRUN/work" ] && [ "$_rdw" = "$WORK_DEVID" ] &&
			_wf=$(timeout 30 find "$BENCHRUN/work" -mindepth 1 -print -quit 2>/dev/null) && [ -z "$_wf" ]; then
			DATADONE=1
		fi
		return 1
	}
	# A successful start does not delete work bytes. Record removal only when the
	# identity-checked work is already empty, so leftover bytes stay recoverable.
	if _rdw=$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN/work" 2>/dev/null) &&
		[ -d "$BENCHRUN/work" ] && [ ! -L "$BENCHRUN/work" ] && [ "$_rdw" = "$WORK_DEVID" ] &&
		_wf=$(timeout 30 find "$BENCHRUN/work" -mindepth 1 -print -quit 2>/dev/null) && [ -z "$_wf" ]; then
		DATADONE=1
	fi
	_hs=$(timeout 30 docker inspect --format '{{.State.Status}} {{.State.ExitCode}}' "$_hc" 2>/dev/null) || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:inspect:successful_exit:read"
		return 1
	}
	[ "$_hs" = 'exited 0' ] || {
		bench_leaf "BD-CLEAN-HELPER:cleanup:helper:inspect:successful_exit:status"
		return 1
	}
	remove_container "$_hid" "$_hc" || return 1
	# Bytes still in an identity-checked work stay. rmdir runs only when that
	# work is already empty, and DATADONE is set before the directory goes.
	if _rdw=$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN/work" 2>/dev/null) &&
		[ -d "$BENCHRUN/work" ] && [ ! -L "$BENCHRUN/work" ] && [ "$_rdw" = "$WORK_DEVID" ] &&
		_wf=$(timeout 30 find "$BENCHRUN/work" -mindepth 1 -print -quit 2>/dev/null); then
		if [ -n "$_wf" ]; then
			return 0
		fi
		DATADONE=1
		rmdir -- "$BENCHRUN/work" || {
			bench_leaf "BD-CLEAN-RMDIR:cleanup:work:rmdir:empty_owned:status"
			return 1
		}
		return 0
	fi
	bench_leaf "BD-CLEAN-RMDIR:cleanup:work:rmdir:empty_owned:status"
	return 1
}
_hist_success_cleanup() {
	if ! _hist_data_cleanup; then
		_sc_work=private_retained
		[ "${DATADONE:-0}" = 1 ] && _sc_work=removed_after_success
		bench_retain_terminal failed "$_sc_work" true || :
		DATACLEANFAIL=1
		return 1
	fi
	_sc_work=private_retained
	[ "${DATADONE:-0}" = 1 ] && _sc_work=removed_after_success
	bench_retain_terminal complete "$_sc_work" true || {
		DATACLEANFAIL=1
		return 1
	}
	return 0
}
_hist_run_rmdir() {
	DATARES=
	if { [ "$(timeout 30 stat -c '%d:%i' -- "$BENCHRUN" 2>/dev/null)" = "$RUN_DEVID" ] && rmdir -- "$BENCHRUN" 2>/dev/null; }; then :; else
		bench_leaf "BD-CLEAN-RMDIR:cleanup:run:rmdir:empty_owned:status"
		DATARES=$BENCHRUN
	fi
}
bench_retention_lifecycle_check() {
	_lc=$_br/lifecycle
	rm -rf "$_lc"
	mkdir -p "$_lc" || return 1
	cleanup_extract "$_lc/functions.sh" "$SRC/scripts/dev-run.sh" \
		cleanup bench_sampler_settle bench_child_identity bench_retain_init bench_retain_terminal bench_journal bench_retain_event bench_retain_failed bench_leaf \
		bench_ineligible bench_cleanup_allowed bench_success_cleanup bench_retain_storage bench_terminal_status \
		full_id bind_container container_absent remove_container bench_publish_complete bench_publish_records publish_part publish_leaf bench_placement_literal bench_env || return 1
	_lc_trap=$(sed -n '/^trap .*HUP INT TERM$/p' "$SRC/scripts/dev-run.sh")
	[ -n "$_lc_trap" ] || return 1
	_lc_published=$(sed -n '/^[[:blank:]]*RET_PUBLISHED=1$/p' "$SRC/scripts/dev-run.sh")
	_lc_pub_line=$(grep -n '^[[:blank:]]*RET_PUBLISHED=1$' "$SRC/scripts/dev-run.sh" | cut -d: -f1)
	_lc_pub_call=$(grep -n '^[[:blank:]]*bench_publish_records$' "$SRC/scripts/dev-run.sh" | cut -d: -f1)
	_lc_pub_auth=$(grep -n '^[[:blank:]]*RET_CLEANUP_OK=1$' "$SRC/scripts/dev-run.sh" | cut -d: -f1)
	[ -n "$_lc_published" ] && [ -n "$_lc_pub_line" ] && [ -n "$_lc_pub_call" ] &&
		[ -n "$_lc_pub_auth" ] || return 1
	case $_lc_pub_line:$_lc_pub_call:$_lc_pub_auth in
	*[!0-9:]* | *::* | :* | *:) return 1 ;;
	esac
	# The flag is set after the publication call and before the cleanup is
	# authorized: its position, not merely its presence, is the boundary.
	[ "$_lc_pub_call" -lt "$_lc_pub_line" ] && [ "$_lc_pub_line" -lt "$_lc_pub_auth" ] || return 1
	_lc_init() { # DIR
		mkdir -p "$1/docs/spikes/diagnostics" || return 1
		mkdir -m 0700 "$1/docs/spikes/diagnostics/d" || return 1
		( cd "$1" && _br_retain docs/spikes/diagnostics/d )
	}
	_lc_terminal_state() { # DIR
		sed -n 's/.*"state":"\([a-z_]*\)".*/\1/p' "$1/docs/spikes/diagnostics/d/terminal.json"
	}
	_lc_inventory() { # DIR: full names/type/mode/ownership/identity/byte inventory
		(
			cd "$1" || exit 1
			find . -mindepth 1 | LC_ALL=C sort | while IFS= read -r _p; do
				_m=$(stat -c '%F %a %u:%g %d:%i %s' -- "$_p") || exit 1
				case $_m in
				'regular file '*) _h=$(sha256sum -- "$_p" | cut -d' ' -f1) ;;
				*) _h=- ;;
				esac
				printf '%s %s %s\n' "$_p" "$_m" "$_h"
			done
		)
	}
	_lc_no_clean_site() { # call-level: the current runner defines/calls no erasing helper and holds no BD-CLEAN emission site
		! grep -Fq 'bench_data_cleanup' "$SRC/scripts/dev-run.sh" || return 1
		! grep -Fq 'BD-CLEAN' "$SRC/scripts/dev-run.sh"
	}
	_lc_no_erase() { # DIR: call-level unreachability, non-vacuous on a committed journal
		_lc_no_clean_site || return 1
		[ -s "$1/docs/spikes/diagnostics/d/events.jsonl" ] || return 1
		! grep -Fq '"boundary_id":"BD-CLEAN-' "$1/docs/spikes/diagnostics/d/events.jsonl"
	}
	# A protected acquisition interrupted by a catchable signal keeps its work and
	# records exactly one interrupted terminal.
	for _sig in TERM HUP; do
		_d=$_lc/sig-$_sig
		_lc_init "$_d" || { _br_bad "signal $_sig" init; continue; }
		mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
		_lc_inventory "$_d/run" >"$_d/inv.before"
		(
			cd "$_d" || exit 1
			set +u
			. "$_lc/functions.sh"
			R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1
			BENCHRUN=$_d/run DATAMADE=1 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0
			_br_export_pub || exit 1
			export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY BENCHRUN HAVE_BENCHDATA DATAMADE SIGNALLED OWN CAPMADE PENDING BOUND REMOVED
			trap cleanup EXIT
			eval "$_lc_trap"
			: >"$_d/ready"
			sleep 30
		) >"$_d/out" 2>"$_d/err" &
		_p=$!
		_i=0
		while [ ! -e "$_d/ready" ] && [ "$_i" -lt 200 ]; do
			sleep 0.05
			_i=$((_i + 1))
		done
		kill -"$_sig" "$_p" 2>/dev/null
		wait "$_p"
		_rc=$?
		_nint=$(grep -c 'dev-run: interrupted' "$_d/err" 2>/dev/null)
		_nsig=$(grep -c 'BD-SIGNAL:terminal:runner:signal:catchable:status' "$_d/docs/spikes/diagnostics/d/events.jsonl" 2>/dev/null)
		_lc_inventory "$_d/run" >"$_d/inv.after"
		[ "$_rc" = 125 ] && [ "$_nint" = 1 ] && [ "$_nsig" = 1 ] &&
			[ "$(_lc_terminal_state "$_d")" = interrupted ] &&
			[ -f "$_d/run/work/sentinel" ] &&
			cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
			_br_bad "signal $_sig" "rc=$_rc interrupted=$_nint signal=$_nsig state=$(_lc_terminal_state "$_d") work=$([ -f "$_d/run/work/sentinel" ] && echo kept || echo gone)"
	done
	# A live sampler is stopped and joined before the terminal is written: its
	# committed event is counted in the terminal, and the work stays retained.
	_d=$_lc/sampler
	_lc_init "$_d" || _br_bad "sampler join" init
	mkdir -p "$_d/run/work" "$_d/f" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1
		BENCHRUN=$_d/run DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY BENCHRUN DATAMADE DATADONE DATACLEANED DATACLEANFAIL HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL
		(
			while [ ! -e "$T/f/stop" ]; do sleep 0.05; done
			bench_retain_event BD-STORAGE:before:config:df:backing:read observation failed sampler_stop
		) &
		SAMPLER=$!
		trap cleanup EXIT
		exit 1
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_nt=$(grep -c 'private_work_retained' "$_d/err" 2>/dev/null)
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_rc" = 1 ] && [ "$_nt" = 1 ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"event_count":1' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		grep -Fq '"boundary_id":"BD-STORAGE:before:config:df:backing:read"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "sampler join" "rc=$_rc retained=$_nt state=$(_lc_terminal_state "$_d")"
	# A sampler killed with a wait status the runner does not list is not a join:
	# the terminal stays in flight and the run never claims completion.
	_d=$_lc/sampler-status
	_lc_init "$_d" || _br_bad "sampler status" init
	mkdir -p "$_d/run/work" "$_d/f" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1
		BENCHRUN=$_d/run DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY BENCHRUN DATAMADE DATADONE DATACLEANED DATACLEANFAIL HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL
		( while :; do sleep 0.05; done ) &
		SAMPLER=$!
		kill -KILL "$SAMPLER" 2>/dev/null
		trap cleanup EXIT
		exit 1
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_ne=$(grep -c 'dev-run: bench_evidence_failed' "$_d/err" 2>/dev/null)
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_rc" = 1 ] && [ "$_ne" = 1 ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = in_flight ] &&
		grep -Fq '"event_count":0' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_clean_site ||
		_br_bad "sampler status" "rc=$_rc failed=$_ne state=$(_lc_terminal_state "$_d")"
	# A real post-boundary seam fault (no test-set failure flag) keeps diagnostics
	# and private work: the positive success flag is never set, so cleanup cannot
	# erase the work.
	_d=$_lc/failed
	_lc_init "$_d" || _br_bad "failed acquisition" init
	mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1 RET_CLEANUP_OK=0
		BENCHRUN=$_d/run DATAMADE=1 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY RET_CLEANUP_OK BENCHRUN HAVE_BENCHDATA DATAMADE SIGNALLED OWN CAPMADE PENDING BOUND REMOVED
		bench_leaf BD-STORAGE:before:config:df:backing:read
		bench_retain_terminal failed private_retained false || exit 1
		false
		cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_nt=$(grep -c 'private_work_retained' "$_d/err" 2>/dev/null)
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_nt" = 1 ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "failed acquisition" "rc=$_rc retained=$_nt work=$([ -f "$_d/run/work/sentinel" ] && echo kept || echo gone)"
	# The positive success flag is the only cleanup authorization, and the
	# complete terminal is written after that cleanup. The removed_after_success
	# relation below is a historical decode vector: no work exists here and no
	# erasing seam runs; current success keeps its work (private_retained).
	_lc_init "$_lc/success" || _br_bad "success relation" init
	(
		cd "$_lc/success" || exit 1
		set +u
		. "$_lc/functions.sh"
		RET_PROTECT=1 RET_FAILED=0 SIGNALLED=0 RET_READY=1 RET_CLEANUP_OK=0 RET_DIR=docs/spikes/diagnostics/d RET_GEN=0
		export RET_PROTECT RET_FAILED SIGNALLED RET_READY RET_CLEANUP_OK RET_DIR RET_GEN
		bench_cleanup_allowed && exit 1
		RET_CLEANUP_OK=1
		bench_cleanup_allowed || exit 1
		CHILD=0 RET_EVENTS=0
		bench_retain_terminal complete removed_after_success true || exit 1
		bench_cleanup_allowed || exit 1
		exit 0
	) || _br_bad "success relation" cleanup-gate
	[ "$(_lc_terminal_state "$_lc/success")" = complete ] || _br_bad "success relation" terminal
	# The actual success block: the complete terminal is written only with the
	# positive success flag; without it the acquisition stays failed, work retained.
	for _mode in ok fail; do
		_d=$_lc/order-$_mode
		_lc_init "$_d" || { _br_bad "success ordering $_mode" init; continue; }
		mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
		_lc_inventory "$_d/run" >"$_d/inv.before"
		(
			cd "$_d" || exit 1
			set +u
			. "$_lc/functions.sh"
			R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
			[ "$_mode" = ok ] || RET_CLEANUP_OK=0
			BENCHRUN=$_d/run DATAMADE=1 DATACLEANFAIL=0 HAVE_BENCHDATA=1 CHILD=0
			export R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN BENCHRUN DATAMADE DATACLEANFAIL HAVE_BENCHDATA CHILD
			bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
			# Success cleanup writes the terminal; before it the acquisition is in
			# flight, and only the positive success flag authorizes the complete one.
			[ "$(sed -n 's/.*"state":"\([a-z_]*\)".*/\1/p' "$RET_DIR/terminal.json")" = in_flight ] || exit 9
			bench_success_cleanup || exit 1
			[ "$_mode" = ok ] || exit 1
			[ "$(sed -n 's/.*"state":"\([a-z_]*\)".*/\1/p' "$RET_DIR/terminal.json")" = complete ]
		)
		_rc=$?
		_lc_inventory "$_d/run" >"$_d/inv.after"
		if [ "$_mode" = ok ]; then
			[ "$_rc" = 0 ] && [ "$(_lc_terminal_state "$_d")" = complete ] &&
				grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
				[ -f "$_d/run/work/sentinel" ] &&
				cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
				_br_bad "success ordering $_mode" "rc=$_rc state=$(_lc_terminal_state "$_d") work=$([ -f "$_d/run/work/sentinel" ] && echo kept || echo gone)"
		else
			[ "$_rc" = 1 ] && [ "$(_lc_terminal_state "$_d")" = failed ] &&
				grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
				grep -Fq '"published":true' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
				[ -f "$_d/run/work/sentinel" ] &&
				cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
				_br_bad "success ordering $_mode" "rc=$_rc state=$(_lc_terminal_state "$_d")"
		fi
	done
	# Historical removed_after_success decode/reopen vector: the fake daemon's
	# start erases the sentinel, never a current production branch. A successful
	# erase followed by a failed later inspect still records the work as removed:
	# the marker is set at the irreversible point, not after every later step.
	_d=$_lc/erase-then-inspect-fail
	_lc_init "$_d" || _br_bad "historical erase then inspect failure" init
	mkdir -p "$_d/bin" "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	/usr/bin/stat -c '%d:%i' -- "$_d/run" >"$_d/run.id"
	cat >"$_d/bin/docker" <<'EOF'
#!/bin/sh
_op=$1
shift
case $_op in
create)
	_prev=
	for _a in "$@"; do
		[ "$_prev" = --name ] && printf '%s\n' "$_a" >"$T/name"
		_prev=$_a
	done
	printf '%064d\n' 7
	;;
inspect)
	case $2 in
	*State.Status*) exit 1 ;;
	*HostConfig.LogConfig.Type*) printf 'none 1000:1000 /bench-data true\n' ;;
	*) printf '%064d /%s %s %s\n' 7 "$(cat "$T/name")" "$RUNID" "$IMG" ;;
	esac
	;;
start) rm -f -- "$WORKSRC/sentinel"; exit 0 ;;
esac
EOF
	chmod 0755 "$_d/bin/docker" || :
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		PATH="$_d/bin:$PATH"
		R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/d
		RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		BENCHRUN=$_d/run WORKSRC=$_d/run/work
		RUN_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN")
		WORK_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$WORKSRC")
		CID= CTR=boxset-dev-run-bench-20261031T120000Z RUNID=bench-20261031T120000Z
		IMG=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
		HAVE_BENCHDATA=1 DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0
		CLEANFAIL=0 PENDING= BOUND= REMOVED=
		export PATH R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN RET_TERMINAL
		export BENCHRUN WORKSRC RUN_DEVID WORK_DEVID CID CTR RUNID IMG
		export HAVE_BENCHDATA DATAMADE DATADONE DATACLEANED DATACLEANFAIL CLEANFAIL PENDING BOUND REMOVED
		_hist_success_cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 1 ] && [ ! -e "$_d/run/work/sentinel" ] &&
		grep -Fq '"boundary_id":"BD-CLEAN-HELPER:cleanup:helper:inspect:successful_exit:read"' "$_d/docs/spikes/diagnostics/d/events.jsonl" &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"work_state":"removed_after_success"' "$_d/docs/spikes/diagnostics/d/terminal.json" ||
		_br_bad "historical erase then inspect failure" "rc=$_rc state=$(_lc_terminal_state "$_d") work=$([ -e "$_d/run/work/sentinel" ] && echo kept || echo erased)"
	"$R" -bench-retain check -boundary "BD-CLEAN-HELPER:cleanup:helper:inspect:successful_exit:read" >/dev/null 2>&1 ||
		_br_bad "historical erase then inspect failure" decoder
	cp "$_d/docs/spikes/diagnostics/d/events.jsonl" "$_d/events.before"
	[ "$(_br_recount "$_d/docs/spikes/diagnostics/d")" = "1 1 cleanup" ] &&
		cmp -s "$_d/events.before" "$_d/docs/spikes/diagnostics/d/events.jsonl" &&
		[ "$(cat "$_d/run.id")" = "$(/usr/bin/stat -c '%d:%i' -- "$_d/run")" ] ||
		_br_bad "historical erase then inspect failure" reopen
	# Historical removed_after_success decode/reopen vector: a destructive start
	# that emptied the work and then failed still erased it; the identity-checked
	# empty directory records the irreversible point, so the terminal never claims
	# retained work that no longer exists.
	_d=$_lc/erase-then-start-fail
	_lc_init "$_d" || _br_bad "historical erase then start failure" init
	mkdir -p "$_d/bin" "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	/usr/bin/stat -c '%d:%i' -- "$_d/run" >"$_d/run.id"
	cat >"$_d/bin/docker" <<'EOF'
#!/bin/sh
_op=$1
shift
case $_op in
create)
	_prev=
	for _a in "$@"; do
		[ "$_prev" = --name ] && printf '%s\n' "$_a" >"$T/name"
		_prev=$_a
	done
	printf '%064d\n' 7
	;;
inspect)
	case $2 in
	*HostConfig.LogConfig.Type*) printf 'none 1000:1000 /bench-data true\n' ;;
	*) printf '%064d /%s %s %s\n' 7 "$(cat "$T/name")" "$RUNID" "$IMG" ;;
	esac
	;;
start) rm -f -- "$WORKSRC/sentinel"; exit 1 ;;
esac
EOF
	chmod 0755 "$_d/bin/docker" || :
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		PATH="$_d/bin:$PATH"
		R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/d
		RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		BENCHRUN=$_d/run WORKSRC=$_d/run/work
		RUN_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN")
		WORK_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$WORKSRC")
		CID= CTR=boxset-dev-run-bench-20261031T120000Z RUNID=bench-20261031T120000Z
		IMG=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
		HAVE_BENCHDATA=1 DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0
		CLEANFAIL=0 PENDING= BOUND= REMOVED=
		export PATH R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN RET_TERMINAL
		export BENCHRUN WORKSRC RUN_DEVID WORK_DEVID CID CTR RUNID IMG
		export HAVE_BENCHDATA DATAMADE DATADONE DATACLEANED DATACLEANFAIL CLEANFAIL PENDING BOUND REMOVED
		_hist_success_cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 1 ] && [ ! -e "$_d/run/work/sentinel" ] &&
		grep -Fq '"boundary_id":"BD-CLEAN-HELPER:cleanup:helper:start:erase_after_success:status"' "$_d/docs/spikes/diagnostics/d/events.jsonl" &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"work_state":"removed_after_success"' "$_d/docs/spikes/diagnostics/d/terminal.json" ||
		_br_bad "historical erase then start failure" "rc=$_rc state=$(_lc_terminal_state "$_d") work=$([ -e "$_d/run/work/sentinel" ] && echo kept || echo erased)"
	"$R" -bench-retain check -boundary "BD-CLEAN-HELPER:cleanup:helper:start:erase_after_success:status" >/dev/null 2>&1 ||
		_br_bad "historical erase then start failure" decoder
	cp "$_d/docs/spikes/diagnostics/d/events.jsonl" "$_d/events.before"
	[ "$(_br_recount "$_d/docs/spikes/diagnostics/d")" = "1 1 cleanup" ] &&
		cmp -s "$_d/events.before" "$_d/docs/spikes/diagnostics/d/events.jsonl" &&
		[ "$(cat "$_d/run.id")" = "$(/usr/bin/stat -c '%d:%i' -- "$_d/run")" ] ||
		_br_bad "historical erase then start failure" reopen
	# A failed acquisition never earns the positive success flag: success cleanup
	# without it records failed / private_retained and keeps the work byte-for-byte,
	# reaching no retired erasing seam.
	_d=$_lc/start-fail-kept
	_lc_init "$_d" || _br_bad "start failure keeps work" init
	mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=0 RET_DIR=docs/spikes/diagnostics/d
		RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		BENCHRUN=$_d/run DATAMADE=1 DATACLEANFAIL=0 HAVE_BENCHDATA=1 CHILD=1
		CLEANFAIL=0 PENDING= BOUND= REMOVED=
		export R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN RET_TERMINAL
		export BENCHRUN DATAMADE DATACLEANFAIL HAVE_BENCHDATA CHILD CLEANFAIL PENDING BOUND REMOVED
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_success_cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_rc" = 1 ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "start failure keeps work" "rc=$_rc state=$(_lc_terminal_state "$_d") work=$([ -e "$_d/run/work/sentinel" ] && echo kept || echo erased)"	# Success keeps the work bytes: cleanup records the complete terminal and the
	# full work inventory (names, modes, ownership, identity, byte hashes) survives
	# as private_retained, owner-recoverable (INV-005).
	_d=$_lc/success-bytes-kept
	_lc_init "$_d" || _br_bad "success bytes kept" init
	mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/d
		RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		BENCHRUN=$_d/run WORKSRC=$_d/run/work
		RUN_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHRUN")
		WORK_DEVID=$(/usr/bin/stat -c '%d:%i' -- "$WORKSRC")
		CID= CTR=boxset-dev-run-bench-20261031T120000Z RUNID=bench-20261031T120000Z
		IMG=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
		HAVE_BENCHDATA=1 DATAMADE=1 DATACLEANFAIL=0 CHILD=0
		CLEANFAIL=0 PENDING= BOUND= REMOVED= CAPMADE=0 CAPDONE=0 OWN=
		export R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN RET_TERMINAL
		export BENCHRUN WORKSRC RUN_DEVID WORK_DEVID CID CTR RUNID IMG CHILD
		export HAVE_BENCHDATA DATAMADE DATACLEANFAIL CLEANFAIL PENDING BOUND REMOVED CAPMADE CAPDONE OWN
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_success_cleanup
		cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_rc" = 0 ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = complete ] &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		! grep -Fq 'bench_data_residual' "$_d/err" &&
		! grep -Fq 'private_work_retained' "$_d/err" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "success bytes kept" "rc=$_rc state=$(_lc_terminal_state "$_d") work=$([ -e "$_d/run/work/sentinel" ] && echo kept || echo erased)"
	# Historical removed_after_success decode vector: DATADONE=1 on a successful
	# cleanup decodes the removed_after_success arm; the stub never erases bytes.
	_d=$_lc/datadone-removed
	_lc_init "$_d" || _br_bad "datadone removed" init
	mkdir -p "$_d/run/work" && : >"$_d/run/work/sentinel" || :
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_CLEANUP_OK=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		BENCHRUN=$_d/run DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0 HAVE_BENCHDATA=1 CHILD=0
		export R T RET_PROTECT RET_CLEANUP_OK RET_DIR RET_EVENTS RET_GEN BENCHRUN DATAMADE DATADONE DATACLEANED DATACLEANFAIL HAVE_BENCHDATA CHILD
		_hist_data_cleanup() {
			DATADONE=1
			return 0
		}
		_hist_success_cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 0 ] && [ "$(_lc_terminal_state "$_d")" = complete ] &&
		grep -Fq '"work_state":"removed_after_success"' "$_d/docs/spikes/diagnostics/d/terminal.json" ||
		_br_bad "datadone removed" "rc=$_rc state=$(_lc_terminal_state "$_d")"
	# A signal between publication and cleanup records the interrupted relation it
	# can justify: the work is still on disk, so the terminal says retained with the
	# published flag the runner knows, and no erasing helper is invoked even though
	# the positive success flag already authorizes cleanup.
	_d=$_lc/post-publish
	_lc_init "$_d" || _br_bad "post-publication cleanup" init
	mkdir -p "$_d/run/work" "$_d/f" && : >"$_d/run/work/sentinel" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1
		RET_CLEANUP_OK=1 RET_PUBLISHED=0 RET_TERMINAL=0
		eval "$_lc_published"
		BENCHRUN=$_d/run DATAMADE=1 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0 HAVE_BENCHDATA=1 SIGNALLED=1 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY RET_CLEANUP_OK RET_PUBLISHED RET_TERMINAL BENCHRUN DATAMADE DATADONE DATACLEANED DATACLEANFAIL HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_data_cleanup() { : >"$T/erased"; return 0; }
		trap cleanup EXIT
		exit 125
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_nt=$(grep -c 'private_work_retained' "$_d/err" 2>/dev/null)
	_lc_inventory "$_d/run" >"$_d/inv.after"
	[ "$_rc" = 125 ] && [ "$_nt" = 1 ] && [ ! -e "$_d/erased" ] && [ -f "$_d/run/work/sentinel" ] &&
		[ "$(_lc_terminal_state "$_d")" = interrupted ] &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		grep -Fq '"published":true' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "post-publication cleanup" "rc=$_rc retained=$_nt erased=$([ -e "$_d/erased" ] && echo yes || echo no)"
	# A failure before the data root exists records not_created: the terminal may
	# not claim private work the runner never made.
	_d=$_lc/pre-work
	_lc_init "$_d" || _br_bad "pre-work cleanup" init
	mkdir -p "$_d/f" || :
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_READY=1
		RET_CLEANUP_OK=0 RET_PUBLISHED=0 RET_TERMINAL=0
		BENCHRUN=$_d/run DATAMADE=0 DATADONE=0 DATACLEANED=0 DATACLEANFAIL=0 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_READY RET_CLEANUP_OK RET_PUBLISHED RET_TERMINAL BENCHRUN DATAMADE DATADONE DATACLEANED DATACLEANFAIL HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL
		bench_data_cleanup() { : >"$T/erased"; return 0; }
		false
		cleanup
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 1 ] && [ ! -e "$_d/erased" ] &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"work_state":"not_created"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		_lc_no_clean_site ||
		_br_bad "pre-work cleanup" "rc=$_rc state=$(_lc_terminal_state "$_d")"
	# A fired host deadline records the timeout leaf and keeps the work: the
	# terminal is failed with retained work and no erasing seam is reached.
	_d=$_lc/timeout
	_lc_init "$_d" || _br_bad "timeout terminal" init
	mkdir -p "$_d/run/work" "$_d/bin" "$_d/f" && : >"$_d/run/work/sentinel" || :
	printf '124\n' >"$_d/st"
	cat >"$_d/bin/docker" <<'EOF'
#!/bin/sh
_op=$1
shift
case $_op in
inspect)
	case $2 in
	*State.Status*) printf 'exited 124\n' ;;
	*) exit 1 ;;
	esac ;;
*) exit 1 ;;
esac
EOF
	chmod 0755 "$_d/bin/docker" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		PATH="$_d/bin:$PATH"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		RET_CLEANUP_OK=0 RET_TERMINAL=0
		BENCHRUN=$_d/run DATAMADE=1 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		CTR=boxset-dev-run-bench-20261031T120000Z
		_br_export_pub || exit 1
		export PATH R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_CLEANUP_OK RET_TERMINAL
		export BENCHRUN DATAMADE HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL CTR
		bench_terminal_status || exit 1
		[ "$CHILD" = 124 ] || exit 1
		bench_retain_terminal failed private_retained false || exit 1
		trap cleanup EXIT
		exit 124
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run" >"$_d/inv.after"
	_nt=$(grep -c 'private_work_retained' "$_d/err" 2>/dev/null)
	[ "$_rc" = 124 ] && [ "$_nt" = 1 ] &&
		[ "$(_lc_terminal_state "$_d")" = failed ] &&
		grep -Fq '"boundary_id":"BD-TIMEOUT:terminal:measured:deadline:whole_invocation:status"' "$_d/docs/spikes/diagnostics/d/events.jsonl" &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "timeout terminal" "rc=$_rc retained=$_nt state=$(_lc_terminal_state "$_d")"
	# A lost terminal finalizer fabricates no relation: the terminal write fails,
	# the init in_flight terminal stays, and the work is retained untouched.
	_d=$_lc/finalizer-lost
	_lc_init "$_d" || _br_bad "finalizer lost" init
	mkdir -p "$_d/run/work" "$_d/bin" && : >"$_d/run/work/sentinel" || :
	printf '#!/bin/sh\nexit 1\n' >"$_d/bin/redact"
	chmod 0755 "$_d/bin/redact" || :
	_lc_inventory "$_d/run" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$_d/bin/redact T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		RET_CLEANUP_OK=0 RET_TERMINAL=0
		BENCHRUN=$_d/run DATAMADE=1 HAVE_BENCHDATA=1 SIGNALLED=0 OWN= PENDING= BOUND= REMOVED= CAPMADE=0 CLEANFAIL=0
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_CLEANUP_OK RET_TERMINAL
		export BENCHRUN DATAMADE HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL
		! bench_retain_terminal failed private_retained false
		[ "$RET_FAILED" = 1 ] || exit 1
		trap cleanup EXIT
		exit 0
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run" >"$_d/inv.after"
	_nt=$(grep -c 'private_work_retained' "$_d/err" 2>/dev/null)
	[ "$_rc" = 125 ] && [ "$_nt" = 1 ] &&
		[ "$(_lc_terminal_state "$_d")" = in_flight ] &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_clean_site ||
		_br_bad "finalizer lost" "rc=$_rc retained=$_nt state=$(_lc_terminal_state "$_d")"
	# --- marker cutover: FINALIZER closure precedes the publication marker ----
	# The healthy boundary publishes records, completes the original FINALIZER
	# CLI with known invocation closure while the runner still runs, and only
	# then prints the marker. The wrapper finalizer refuses an early marker.
	_lc_marker_setup() { # DIR: sandbox with a wrapper finalizer and host records
		mkdir -p "$1/run/work" "$1/f" "$1/bin" || return 1
		: >"$1/run/work/sentinel" || return 1
		for _n in before during after; do
			printf '{"schema":1}\n' >"$1/f/$_n.json" || return 1
		done
		cat >"$1/bin/redact" <<EOF
#!/bin/sh
if grep -Fq 'DEV-RUN-BENCH-PUBLISHED' "$1/out" 2>/dev/null; then
	printf 'early-marker\n' >"$1/order"
	exit 1
fi
printf 'finalizer-first\n' >"$1/order"
exec "$R" "\$@"
EOF
		chmod 0755 "$1/bin/redact" || return 1
	}
	_lc_marker_env() { # DIR: the boundary's exported environment
		R=$1/bin/redact T=$1 RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		RET_CLEANUP_OK=0 RET_TERMINAL=0 RET_PUBLISHED=0 RET_READY=1
		BENCHRUN=$1/run DATAMADE=1 DATACLEANFAIL=0 HAVE_BENCHDATA=1 CHILD=0
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_CLEANUP_OK RET_TERMINAL RET_PUBLISHED RET_READY
		export BENCHRUN DATAMADE DATACLEANFAIL HAVE_BENCHDATA CHILD
		_br_export_pub || exit 1
	}
	_d=$_lc/marker-healthy
	_lc_init "$_d" || _br_bad "marker healthy" init
	_lc_marker_setup "$_d" || _br_bad "marker healthy" setup
	_lc_inventory "$_d/run/work" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		_lc_marker_env "$_d"
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_publish_complete
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run/work" >"$_d/inv.after"
	_nm=$(grep -Fc 'DEV-RUN-BENCH-PUBLISHED run=run files=4' "$_d/out" 2>/dev/null)
	[ "$_rc" = 0 ] && [ "$_nm" = 1 ] && [ "$(cat "$_d/order" 2>/dev/null)" = finalizer-first ] &&
		[ "$(_lc_terminal_state "$_d")" = complete ] &&
		grep -Fq '"work_state":"private_retained"' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		grep -Fq '"published":true' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_erase "$_d" ||
		_br_bad "marker healthy" "rc=$_rc marker=$_nm order=$(cat "$_d/order" 2>/dev/null) state=$(_lc_terminal_state "$_d")"
	# Lost FINALIZER: no marker, the in_flight terminal stays, work retained.
	_d=$_lc/marker-lost-finalizer
	_lc_init "$_d" || _br_bad "marker lost finalizer" init
	_lc_marker_setup "$_d" || _br_bad "marker lost finalizer" setup
	printf '#!/bin/sh\nexit 1\n' >"$_d/bin/redact"
	chmod 0755 "$_d/bin/redact" || :
	_lc_inventory "$_d/run/work" >"$_d/inv.before"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		_lc_marker_env "$_d"
		bench_publish_complete
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run/work" >"$_d/inv.after"
	_nm=$(grep -Fc 'DEV-RUN-BENCH-PUBLISHED' "$_d/out" 2>/dev/null)
	[ "$_rc" = 1 ] && [ "$_nm" = 0 ] &&
		[ "$(_lc_terminal_state "$_d")" = in_flight ] &&
		cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_clean_site "$_d" ||
		_br_bad "marker lost finalizer" "rc=$_rc marker=$_nm state=$(_lc_terminal_state "$_d")"
	# Lost RUNNER after the marker: the same visible terminal/work bytes as the
	# healthy pair, but the runner's own closure is unknown (signal), so the
	# marker alone earns no completion credit. Opposed observation, not bytes.
	_d=$_lc/marker-lost-runner
	_lc_init "$_d" || _br_bad "marker lost runner" init
	_lc_marker_setup "$_d" || _br_bad "marker lost runner" setup
	_lc_inventory "$_d/run/work" >"$_d/inv.before"
	_lc_real_r=$R
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		_lc_marker_env "$_d"
		R=$_lc_real_r
		export R
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_publish_complete || exit 125
		exec sh -c 'kill -KILL $$'
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	_lc_inventory "$_d/run/work" >"$_d/inv.after"
	_nm=$(grep -Fc 'DEV-RUN-BENCH-PUBLISHED run=run files=4' "$_d/out" 2>/dev/null)
	sed 's/"attempt":"[0-9a-f]*"/"attempt":"X"/' "$_lc/marker-healthy/docs/spikes/diagnostics/d/terminal.json" >"$_d/term.healthy"
	sed 's/"attempt":"[0-9a-f]*"/"attempt":"X"/' "$_d/docs/spikes/diagnostics/d/terminal.json" >"$_d/term.lost"
	[ "$_rc" = 137 ] && [ "$_nm" = 1 ] &&
		[ "$(_lc_terminal_state "$_d")" = complete ] &&
		cmp -s "$_d/term.healthy" "$_d/term.lost" &&
		cmp -s "$_d/inv.before" "$_d/inv.after" ||
		_br_bad "marker lost runner" "rc=$_rc marker=$_nm state=$(_lc_terminal_state "$_d")"
	# Early-marker mutant: the pre-cutover order prints the marker before the
	# FINALIZER; the wrapper finalizer detects it and refuses (red).
	_d=$_lc/marker-early-mutant
	_lc_init "$_d" || _br_bad "marker early mutant" init
	_lc_marker_setup "$_d" || _br_bad "marker early mutant" setup
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		_lc_marker_env "$_d"
		_mutant_publish_early() {
			bench_publish_records
			RET_PUBLISHED=1
			printf 'DEV-RUN-BENCH-PUBLISHED run=%s files=4\n' "${BENCHRUN##*/}"
			if [ "$HAVE_BENCHDATA" = 1 ]; then
				RET_CLEANUP_OK=1
				bench_success_cleanup || return 1
			fi
		}
		_mutant_publish_early
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 1 ] && [ "$(cat "$_d/order" 2>/dev/null)" = early-marker ] &&
		[ "$(_lc_terminal_state "$_d")" = in_flight ] ||
		_br_bad "marker early mutant" "rc=$_rc order=$(cat "$_d/order" 2>/dev/null) state=$(_lc_terminal_state "$_d")"
	# --- assigned-root placement transport -----------------------------------
	# A caller-supplied placement literal refuses before any docker call.
	_d=$_lc/placement-caller
	mkdir -p "$_d/bin" || _br_bad "placement caller" setup
	printf '#!/bin/sh\nprintf "%%s\\n" "$1" >>"%s/ops"\nexit 1\n' "$_d" >"$_d/bin/docker"
	chmod 0755 "$_d/bin/docker" || :
	(
		cd "$_d" || exit 1
		PATH="$_d/bin:$PATH"
		export PATH
		BOXSET_CLOSURE_PLACEMENT='["placement1"]' sh "$SRC/scripts/dev-run.sh" -- true
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 125 ] && grep -Fq 'bench_invalid side=placement' "$_d/err" && [ ! -s "$_d/ops" ] ||
		_br_bad "placement caller" "rc=$_rc ops=$(cat "$_d/ops" 2>/dev/null)"
	# The runner injects exactly one provider-format literal through the same
	# env-file create_ctr consumes; bench_env compares effective equality,
	# missing and duplicate before start.
	_pl='["placement1","aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","epoch","W1","i1","bench-20261031T120000Z","bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","8","1","100","200","91","92"]'
	_d=$_lc/placement-inject
	mkdir -p "$_d" || _br_bad "placement inject" setup
	printf 'PATH=/bin\n' >"$_d/lit"
	_lc_inject=$(sed -n "/^[[:blank:]]*printf 'BOXSET_CLOSURE_PLACEMENT=/p" "$SRC/scripts/dev-run.sh")
	[ -n "$_lc_inject" ] || _br_bad "placement inject" "no producer line"
	(
		T=$_d PLACEMENT_LITERAL=$_pl
		eval "$_lc_inject"
	) || _br_bad "placement inject" write
	[ "$(grep -Fc "BOXSET_CLOSURE_PLACEMENT=$_pl" "$_d/lit")" = 1 ] ||
		_br_bad "placement inject" "count=$(grep -Fc "BOXSET_CLOSURE_PLACEMENT=$_pl" "$_d/lit")"
	_d=$_lc/placement-env
	mkdir -p "$_d/bin" || _br_bad "placement env" setup
	printf 'PATH=/usr/local/go/bin:/usr/bin:/bin\nBOXSET_DATA_DIR=/bench-data\nBOXSET_CLOSURE_PLACEMENT=%s\n' "$_pl" >"$_d/lit"
	: >"$_d/imgenv"
	cat >"$_d/bin/docker" <<EOF
#!/bin/sh
case \$1 in
inspect) cat "$_d/effsrc" ;;
image) cat "$_d/imgenv" ;;
*) exit 1 ;;
esac
EOF
	chmod 0755 "$_d/bin/docker" || :
	for _mode in healthy duplicate missing foreign; do
		case $_mode in
		healthy) cp "$_d/lit" "$_d/effsrc" ;;
		duplicate) { cat "$_d/lit"; printf 'BOXSET_CLOSURE_PLACEMENT=%s\n' "$_pl"; } >"$_d/effsrc" ;;
		missing) grep -v '^BOXSET_CLOSURE_PLACEMENT=' "$_d/lit" >"$_d/effsrc" ;;
		foreign) sed 's/"92"/"93"/' "$_d/lit" >"$_d/effsrc" ;;
		esac
		(
			cd "$_d" || exit 1
			set +u
			. "$_lc/functions.sh"
			PATH="$_d/bin:$PATH"
			T=$_d CTR=ctr IMG=img HAVE_BENCHDATA=1 PLACEMENT_LITERAL=$_pl RET_PROTECT=0
			export PATH T CTR IMG HAVE_BENCHDATA PLACEMENT_LITERAL RET_PROTECT
			bench_env
		) >"$_d/out.$_mode" 2>"$_d/err.$_mode"
		_rc=$?
		if [ "$_mode" = healthy ]; then
			[ "$_rc" = 0 ] || _br_bad "placement env $_mode" "rc=$_rc err=$(cat "$_d/err.$_mode")"
		else
			[ "$_rc" = 1 ] || _br_bad "placement env $_mode" "rc=$_rc accepted"
		fi
	done
	# The 003 placement verb refuses without the admitted owner-ingress handoff:
	# the runner never fabricates a literal from shell expectations.
	_d=$_lc/placement-verb
	mkdir -p "$_d/run/work" || _br_bad "placement verb" setup
	_z64=$(printf '%064d' 1)
	_z32=$(printf '%032d' 1)
	_launch="launch1:acquire:$_z64:$_z64:$_z64:epoch:owner:$_z64:$_z64:$_z64:$_z64:W1:i1:bench-20261031T120000Z:$_z32:$_z32"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d WORKSRC=$_d/run/work
		RET_PLACEMENT_LAUNCH=$_launch RET_PLACEMENT_EXPECTED='[null,null]' RET_PLACEMENT_CONTEXT='{}'
		BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
		export R T WORKSRC RET_PLACEMENT_LAUNCH RET_PLACEMENT_EXPECTED RET_PLACEMENT_CONTEXT BOXSET_BENCH_ORIGINAL_BUDGET_CS
		bench_placement_literal
	) >"$_d/out" 2>"$_d/err"
	_rc=$?
	[ "$_rc" = 1 ] && [ ! -s "$_d/out" ] ||
		_br_bad "placement verb" "rc=$_rc out=$(cat "$_d/out" 2>/dev/null)"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d WORKSRC=$_d/run/work
		RET_PLACEMENT_LAUNCH= RET_PLACEMENT_EXPECTED= RET_PLACEMENT_CONTEXT=
		BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
		export R T WORKSRC RET_PLACEMENT_LAUNCH RET_PLACEMENT_EXPECTED RET_PLACEMENT_CONTEXT BOXSET_BENCH_ORIGINAL_BUDGET_CS
		bench_placement_literal
	) >"$_d/out2" 2>"$_d/err2"
	_rc=$?
	[ "$_rc" = 1 ] && [ ! -s "$_d/out2" ] ||
		_br_bad "placement verb absent handoff" "rc=$_rc"
	# Ordinary owned-container cleanup through the real exit path: a confirmed
	# removal succeeds quietly; a failed removal reports cleanup_failed against
	# the sealed terminal and keeps the terminal and work. No erasing seam runs.
	for _mode in ok fail; do
		_d=$_lc/remove-$_mode
		_lc_init "$_d" || { _br_bad "container removal $_mode" init; continue; }
		mkdir -p "$_d/run/work" "$_d/bin" && : >"$_d/run/work/sentinel" || :
		_cid=$(printf '%064d' 1)
		cat >"$_d/bin/docker" <<EOF
#!/bin/sh
_op=\$1
shift
case \$_op in
inspect)
	case \$2 in
	*State.Status*) printf 'exited 0\n' ;;
	*) printf '%s /%s %s %s\n' "$_cid" "boxset-dev-run-bench-20261031T120000Z" "bench-20261031T120000Z" "$_br_image" ;;
	esac ;;
rm)
	printf 'rm %s\n' "\$1" >>"$_d/ops"
	[ "$_mode" = ok ] || exit 1 ;;
ps) exit 0 ;;
*) exit 1 ;;
esac
EOF
		chmod 0755 "$_d/bin/docker" || :
		_lc_inventory "$_d/run" >"$_d/inv.before"
		(
			cd "$_d" || exit 1
			set +u
			. "$_lc/functions.sh"
			PATH="$_d/bin:$PATH"
			R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
			RET_CLEANUP_OK=0 RET_TERMINAL=0
			BENCHRUN=$_d/run DATAMADE=1 HAVE_BENCHDATA=0 SIGNALLED=0 OWN= PENDING= REMOVED= CAPMADE=0 CLEANFAIL=0
			CID=$_cid CTR=boxset-dev-run-bench-20261031T120000Z RUNID=bench-20261031T120000Z IMG=$_br_image
			BOUND="$_cid boxset-dev-run-bench-20261031T120000Z
"
			_br_export_pub || exit 1
			export PATH R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_CLEANUP_OK RET_TERMINAL
			export BENCHRUN DATAMADE HAVE_BENCHDATA SIGNALLED OWN PENDING BOUND REMOVED CAPMADE CLEANFAIL CID CTR RUNID IMG
			bench_retain_terminal failed private_retained false || exit 1
			cleanup
		) >"$_d/out" 2>"$_d/err"
		_rc=$?
		_lc_inventory "$_d/run" >"$_d/inv.after"
		if [ "$_mode" = ok ]; then
			[ "$_rc" = 0 ] && [ "$(cat "$_d/ops" 2>/dev/null)" = "rm $_cid" ] &&
				[ "$(_lc_terminal_state "$_d")" = failed ] &&
				cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_clean_site ||
				_br_bad "container removal $_mode" "rc=$_rc ops=$(cat "$_d/ops" 2>/dev/null)"
		else
			# The terminal is written before container removal (the runner's own
			# order), so the removal fault reports cleanup_failed against the
			# sealed terminal; its leaf tuple is proved at the driver seam.
			[ "$_rc" = 125 ] && grep -Fq 'dev-run: cleanup_failed' "$_d/err" &&
				[ "$(cat "$_d/ops" 2>/dev/null)" = "rm $_cid" ] &&
				[ "$(_lc_terminal_state "$_d")" = failed ] &&
				grep -Fq '"event_count":0' "$_d/docs/spikes/diagnostics/d/terminal.json" &&
				cmp -s "$_d/inv.before" "$_d/inv.after" && _lc_no_clean_site ||
				_br_bad "container removal $_mode" "rc=$_rc ops=$(cat "$_d/ops" 2>/dev/null)"
		fi
	done
	# The terminal journals what was committed, never the parent's counter or the
	# last leaf a failed call left in the shell.
	_d=$_lc/journal
	_lc_init "$_d" || _br_bad "journal terminal" init
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN
		bench_retain_event BD-STORAGE:before:config:df:backing:read observation failed first_reason 1 || exit 1
		bench_retain_event BD-STORAGE:after:config:df:backing:read observation failed second_reason 1 || exit 1
		RET_EVENTS=99
		# shellcheck disable=SC2034 # deliberately divergent: the journal must win
		RET_PRIMARY=BD-STORAGE:after:config:df:backing:write
		# shellcheck disable=SC2034 # deliberately divergent: the journal must win
		RET_LAST_STAGE=after
		CHILD=unavailable
		bench_retain_terminal failed private_retained false || exit 1
	) || _br_bad "journal terminal" write
	_jt=$_d/docs/spikes/diagnostics/d/terminal.json
	grep -Fq '"event_count":2' "$_jt" && grep -Fq '"last_stage":"after"' "$_jt" &&
		grep -Fq '"boundary_id":"BD-STORAGE:before:config:df:backing:read"' "$_jt" ||
		_br_bad "journal terminal" "$(cat "$_jt" 2>/dev/null)"
	# An unavailable transport boundary is the earliest actionable primary; the
	# later generic exit failure cannot replace it.
	_d=$_lc/journal-unavailable
	_lc_init "$_d" || _br_bad "journal unavailable primary" init
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:read observation unavailable transport_unavailable || exit 1
		bench_retain_event BD-CHILD:terminal:measured:exit:nonzero:status observation failed child_nonzero 1 || exit 1
		CHILD=1
		bench_retain_terminal failed private_retained false || exit 1
	) || _br_bad "journal unavailable primary" write
	_jt=$_d/docs/spikes/diagnostics/d/terminal.json
	grep -Fq '"event_count":2' "$_jt" &&
		grep -Fq '"boundary_id":"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:read"' "$_jt" &&
		! grep -Fq '"boundary_id":"BD-CHILD:terminal:measured:exit:nonzero:status"' "$_jt" ||
		_br_bad "journal unavailable primary" "$(cat "$_jt" 2>/dev/null)"
	# The benign zero-exit transfer relation is retained but never a primary.
	_d=$_lc/journal-benign
	_lc_init "$_d" || _br_bad "journal benign transfer" init
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		_br_export_pub || exit 1
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN
		bench_retain_event BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status observation unavailable transfer_absent 0 || exit 1
		bench_retain_event BD-CHILD:terminal:measured:exit:nonzero:status observation failed child_nonzero 1 || exit 1
		CHILD=1
		bench_retain_terminal failed private_retained false || exit 1
	) || _br_bad "journal benign transfer" write
	_jt=$_d/docs/spikes/diagnostics/d/terminal.json
	grep -Fq '"event_count":2' "$_jt" &&
		grep -Fq '"boundary_id":"BD-CHILD:terminal:measured:exit:nonzero:status"' "$_jt" &&
		! grep -Fq '"boundary_id":"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status"' "$_jt" &&
		grep -Fq '"boundary_id":"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status"' "$_d/docs/spikes/diagnostics/d/events.jsonl" ||
		_br_bad "journal benign transfer" "$(cat "$_jt" 2>/dev/null)"
	# A held writer refuses the sampler's publication with the sole-writer leaf;
	# after the release the retried event appends, and the original primary and
	# committed prefix stay intact.
	_d=$_lc/contention
	_lc_init "$_d" || _br_bad "writer contention" init
	command -v flock >/dev/null 2>&1 || _br_bad "writer contention" "flock missing"
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0
		export R T RET_PROTECT RET_DIR RET_EVENTS RET_GEN
		bench_retain_event BD-STORAGE:before:config:df:backing:read observation failed first_reason 1 || exit 1
		: >"$_d/release"
		flock "$RET_DIR" sh -c 'touch "$1/held"; while [ -e "$1/release" ]; do sleep 0.02; done' sh "$_d" &
		_hold=$!
		_i=0
		while [ ! -e "$_d/held" ] && [ "$_i" -lt 500 ]; do
			sleep 0.02
			_i=$((_i + 1))
		done
		[ -e "$_d/held" ] || exit 1
		RET_FAILED=0 RET_REPORTED=0
		bench_retain_event BD-STORAGE:after:config:df:backing:read observation failed sampler_reason 1 2>"$_d/sampler.err" || :
		[ "$RET_FAILED" = 1 ] || exit 1
		grep -Fq 'BD-RETAIN-WRITE:retention:diagnostics:lock:sole_writer:status' "$_d/sampler.err" || exit 1
		rm -f -- "$_d/release"
		wait "$_hold" || exit 1
		RET_FAILED=0 RET_REPORTED=0
		bench_retain_event BD-STORAGE:after:config:df:backing:read observation failed sampler_reason 1 || exit 1
		CHILD=unavailable
		bench_retain_terminal failed private_retained false || exit 1
	) || _br_bad "writer contention" refused
	_jt=$_d/docs/spikes/diagnostics/d/terminal.json
	grep -Fq '"event_count":2' "$_jt" &&
		grep -Fq '"boundary_id":"BD-STORAGE:before:config:df:backing:read"' "$_jt" &&
		[ "$(grep -c 'sampler_reason' "$_d/docs/spikes/diagnostics/d/events.jsonl")" = 1 ] ||
		_br_bad "writer contention" "$(cat "$_jt" 2>/dev/null)"
	# The runner generates a fresh attempt and the fixed protocol/fixture/build
	# identities, and a fresh artifact follows a failed one.
	_lc_runner_init() { # DIR; prints attempt protocol fixture build
		mkdir -p "$1" || return 1
		(
			cd "$1" || exit 1
			set +u
			. "$_lc/functions.sh"
			R=$R T=$1 HAVE_BENCHDATA=1 BENCHRUN=$1/bench-20261031T120000Z
			IMG=sha256:$(printf '%064d' 3) INPUTS=$(printf '%064d' 2)
			RET_PROTECT=1 RET_DIR= RET_EVENTS=0 RET_GEN=0
			export R T HAVE_BENCHDATA BENCHRUN IMG INPUTS RET_PROTECT RET_DIR RET_EVENTS RET_GEN
			bench_retain_init || exit 1
			_id=$RET_DIR/identity.json
			printf '%s %s %s %s\n' \
				"$(sed -n 's/.*"attempt":"\([0-9a-f]*\)".*/\1/p' "$_id")" \
				"$(sed -n 's/.*"protocol":"\([0-9a-f]*\)".*/\1/p' "$_id")" \
				"$(sed -n 's/.*"fixture":"\([0-9a-f]*\)".*/\1/p' "$_id")" \
				"$(sed -n 's/.*"build":"\([0-9a-f]*\)".*/\1/p' "$_id")"
		)
	}
	_r1=$(_lc_runner_init "$_lc/init-1") || _br_bad "runner init" first
	_r2=$(_lc_runner_init "$_lc/init-2") || _br_bad "runner init" second
	set -- $_r1
	_i1=$1 _p1=$2 _f1=$3 _b1=$4
	set -- $_r2
	_i2=$1 _p2=$2 _f2=$3 _b2=$4
	_wp=$(printf '%s' closure-v1 | sha256sum)
	_wp=${_wp%% *}
	_wf=$(printf '%s' closure-fixture-v1 | sha256sum)
	_wf=${_wf%% *}
	_wb=$(printf '%s' "sha256:$(printf '%064d' 3):$(printf '%064d' 2)" | sha256sum)
	_wb=${_wb%% *}
	[ "${#_i1}" = 32 ] && [ "$_i1" != "$_i2" ] && [ "$_p1" = "$_wp" ] && [ "$_p2" = "$_wp" ] &&
		[ "$_f1" = "$_wf" ] && [ "$_f2" = "$_wf" ] && [ "$_b1" = "$_wb" ] && [ "$_b2" = "$_wb" ] ||
		_br_bad "runner init" "a1=$_i1 a2=$_i2 p=$_p1 f=$_f1 b=$_b1"
	_d=$_lc/init-fail
	mkdir -p "$_d/docs/spikes/diagnostics" && : >"$_d/docs/spikes/diagnostics/bench-20261031T120000Z" || :
	(
		cd "$_d" || exit 1
		set +u
		. "$_lc/functions.sh"
		R=$R T=$_d HAVE_BENCHDATA=1 BENCHRUN=$_d/bench-20261031T120000Z IMG=sha256:$(printf '%064d' 3) INPUTS=$(printf '%064d' 2)
		RET_PROTECT=1 RET_DIR= RET_EVENTS=0 RET_GEN=0
		export R T HAVE_BENCHDATA BENCHRUN IMG INPUTS RET_PROTECT RET_DIR RET_EVENTS RET_GEN
		! bench_retain_init && [ "$RET_FAILED" = 1 ]
	)
	_ff=$?
	rm -f "$_d/docs/spikes/diagnostics/bench-20261031T120000Z"
	_r3=$(_lc_runner_init "$_d") || _br_bad "runner init" "fresh-after-failure"
	[ "$_ff" = 0 ] && [ -n "$_r3" ] || _br_bad "runner init" "fail=$_ff fresh=$_r3"
	# The build context admits the three public docs, docs/spikes/*.md and the bounded
	# bench evidence leaves, and excludes diagnostics, work, archives and prototypes.
	_ctx=$_lc/ctx
	rm -rf "$_ctx" "$_lc/ctxout"
	mkdir -p "$_ctx/docs/user" "$_ctx/docs/spikes/data/bench-20261031T120000Z/samples" \
		"$_ctx/docs/spikes/data/closure-baselines" \
		"$_ctx/docs/spikes/data/bench-20261031T120000Z/work" \
		"$_ctx/docs/spikes/diagnostics/run" "$_ctx/.devrites" "$_ctx/prototypes" "$_ctx/archive" || exit 125
	cp "$SRC/.dockerignore" "$_ctx/.dockerignore" || exit 125
	for _f in docs/user/development.md docs/user/first-access-recovery.md docs/parity-matrix.md \
		docs/spikes/s5-admission.md docs/spikes/data/bench-20261031T120000Z/inputs.json \
		docs/spikes/data/bench-20261031T120000Z/before.json docs/spikes/data/bench-20261031T120000Z/during.json \
		docs/spikes/data/bench-20261031T120000Z/after.json \
		docs/spikes/data/bench-20261031T120000Z/samples/samples.jsonl \
		docs/spikes/data/bench-20261031T120000Z/samples/head.bin \
		docs/spikes/data/bench-20261031T120000Z/samples/query.bin \
		docs/spikes/data/bench-20261031T120000Z/samples/base.bin \
		docs/spikes/data/closure-baselines/foundation.json \
		docs/spikes/data/bench-20261031T120000Z/work/private.bin \
		docs/spikes/data/bench-20261031T120000Z/extra.txt \
		docs/spikes/diagnostics/run/identity.json .devrites/state.md prototypes/p.html archive/a.tar; do
		: >"$_ctx/$_f" || exit 125
	done
	printf 'FROM scratch\nCOPY . /out\n' >"$_ctx/Dockerfile" || exit 125
	if docker build --file "$_ctx/Dockerfile" --output "type=local,dest=$_lc/ctxout" "$_ctx" >/dev/null 2>&1; then
		_admitted=$(cd "$_lc/ctxout/out" && find . -type f ! -name Dockerfile | sed 's|^\./||' | LC_ALL=C sort | tr '\n' ' ')
		_want='docs/parity-matrix.md docs/spikes/data/bench-20261031T120000Z/after.json docs/spikes/data/bench-20261031T120000Z/before.json docs/spikes/data/bench-20261031T120000Z/during.json docs/spikes/data/bench-20261031T120000Z/inputs.json docs/spikes/data/bench-20261031T120000Z/samples/base.bin docs/spikes/data/bench-20261031T120000Z/samples/head.bin docs/spikes/data/bench-20261031T120000Z/samples/query.bin docs/spikes/data/bench-20261031T120000Z/samples/samples.jsonl docs/spikes/data/closure-baselines/foundation.json docs/spikes/s5-admission.md docs/user/development.md docs/user/first-access-recovery.md '
		[ "$_admitted" = "$_want" ] || _br_bad "admission set" "$_admitted"
	else
		_br_bad "admission set" build-failed
	fi
}

_br_seam_ok() { # ID DECISION: drive one seam and verify its persisted record
	_id=$1 _decision=$2
	_rec=$(_br_drive "$_id")
	_drv=$_br/drv/$(printf '%s' "$_id" | tr ':' '_')
	_got_dec=$(awk -F"$(printf '\t')" -v id="$_id" '$1 == id { print $2 }' "$_br/actual")
	_want_out=$(sed -n '1p' "$_drv/want" 2>/dev/null)
	_want_rsn=$(sed -n '2p' "$_drv/want" 2>/dev/null)
	_got_out=
	_got_rsn=
	_got_att=
	case $_rec in
	pre*) ;; # pre-boundary: the owned crediting row is the fixed leaf alone
	'')
		printf 'not ok - seam %s: no record\n' "$_id" >&2
		return 1
		;;
	*)
		_got_out=$(printf '%s' "$_rec" | sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p')
		_got_rsn=$(printf '%s' "$_rec" | sed -n 's/.*"reason":"\([^"]*\)".*/\1/p')
		_got_att=$(printf '%s' "$_rec" | sed -n 's/.*"attempt":"\([^"]*\)".*/\1/p')
		;;
	esac
	if [ -z "$_rec" ] || [ "$_got_dec" != "$_decision" ] ||
		{ [ "${_rec#pre}" = "$_rec" ] && { [ "$_got_out" != "$_want_out" ] || [ "$_got_rsn" != "$_want_rsn" ] || [ "$_got_att" != "$_br_attempt" ]; }; }; then
		printf 'not ok - seam %s: record=%s decision=%s want=%s outcome=%s/%s reason=%s/%s attempt=%s/%s\n' \
			"$_id" "${_rec:-none}" "${_got_dec:-none}" "$_decision" "$_got_out" "$_want_out" "$_got_rsn" "$_want_rsn" "$_got_att" "$_br_attempt" >&2
		return 1
	fi
	return 0
}

_br_recount() { # DIR: one fresh helper reopen of the committed prefix (read-only)
	BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500 \
		BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication bench-20261031T120000Z "$_br_attempt" \
			"$_br_image" "$_br_inputs" "$_br_protocol" "$_br_fixdig" "$_br_build") \
		"$R" -bench-retain recount -dir "$1" 2>/dev/null
}

bench_retention_drivers() { # EXPECTED_FILE: one reached fault fixture per current shell leaf
	_brd_n=0 _brd_miss=0
	: >"$_br/reached-current"
	while IFS="$(printf '\t')" read -r _id _decision; do
		if _br_seam_ok "$_id" "$_decision"; then
			printf '%s\n' "$_id" >>"$_br/reached-current"
			_brd_n=$((_brd_n + 1))
		else
			_brd_miss=$((_brd_miss + 1))
		fi
	done <"$1"
	[ "$_brd_miss" = 0 ] || return 1
	printf '%s' "$_brd_n"
}

# The retired erasing leaves keep one compatibility+unreachability case each:
# the decoder still admits the historical tuple, the historical seam still
# persists it when driven directly, and a fresh helper reopen recounts the
# committed prefix byte-identical. None of this is reached acquisition fault
# credit; the current lifecycle fixtures prove zero erasing reach separately.
bench_retention_retired_check() { # RETIRED_FILE
	_brr_n=0 _brr_bad=0
	while IFS="$(printf '\t')" read -r _id _decision; do
		if ! "$R" -bench-retain check -boundary "$_id" >/dev/null 2>&1; then
			printf 'not ok - retired %s: decoder refused the historical tuple\n' "$_id" >&2
			_brr_bad=$((_brr_bad + 1))
			continue
		fi
		if ! _br_seam_ok "$_id" "$_decision"; then
			_brr_bad=$((_brr_bad + 1))
			continue
		fi
		_brr_dir=$_br/drv/$(printf '%s' "$_id" | tr ':' '_')
		_brr_ev=$_brr_dir/docs/spikes/diagnostics/d/events.jsonl
		cp "$_brr_ev" "$_brr_dir/events.before" || { _brr_bad=$((_brr_bad + 1)); continue; }
		_brr_primary=1
		[ "$(sed -n '1p' "$_brr_dir/want" 2>/dev/null)" = ineligible ] && _brr_primary=none
		_brr_out=$(_br_recount "$_brr_dir/docs/spikes/diagnostics/d")
		if [ "$_brr_out" != "1 $_brr_primary cleanup" ] || ! cmp -s "$_brr_dir/events.before" "$_brr_ev"; then
			printf 'not ok - retired %s: reopen recount=%s\n' "$_id" "$_brr_out" >&2
			_brr_bad=$((_brr_bad + 1))
			continue
		fi
		_brr_n=$((_brr_n + 1))
	done <"$1"
	[ "$_brr_bad" = 0 ] || return 1
	printf '%s' "$_brr_n"
}

# The separately registered actual new emitters, enumerated from the annex's
# explicit registrations only: the owner-ingress failure map (with its explicit
# declared-object expansion), the finite wait-observation terminals, the Work5
# relay seams, the canonical purge table and the mount/running-container
# registration. Every registered ID is cross-checked against the shipped
# helper's decoder; reach is what this command's fault fixtures actually drove,
# never a projected census. Helper-owned registrations are proved by the typed
# provider, so their shell reach must be zero; the shell-owned mount registration
# must be fully reached by the current fault corpus.
bench_retention_new_emitters() {
	_brn=$_br/new-emitters
	rm -rf "$_brn"
	mkdir -p "$_brn" || return 1
	_brn_owner=$(grep '^Owner-ingress failure map registers' "$_br_annex") || return 1
	printf '%s\n' "$_brn_owner" | grep -oE '(BD|BC)-[A-Z0-9-]+(:[a-z_0-9]+){5}→[a-z]+' | sed 's/→.*//' >"$_brn/owner_ingress"
	_brn_objs=$(printf '%s\n' "$_brn_owner" | sed -n 's/.*expand ONLY over \([a-z0-9,]*\):.*/\1/p')
	[ -n "$_brn_objs" ] || return 1
	_brn_ifs=$IFS
	IFS=,
	for _brn_o in $_brn_objs; do
		printf 'BD-AUTHORITY:prepare:%s:open:declared_object:status\nBD-AUTHORITY:prepare:%s:close:held_object:status\n' \
			"$_brn_o" "$_brn_o" >>"$_brn/owner_ingress"
	done
	IFS=$_brn_ifs
	grep '^Finite new wait-observation terminals' "$_br_annex" |
		grep -oE '(BD|BC)-[A-Z0-9-]+(:[a-z_0-9]+){5}→[a-z]+' | sed 's/→.*//' >"$_brn/wait_observation"
	grep '^Exactly TWO causal planned emit seams' "$_br_annex" |
		grep -oE '(BD|BC)-[A-Z0-9-]+(:[a-z_0-9]+){5} ?->[a-z]+' | sed 's/ *->.*//' >"$_brn/relay"
	grep -oE '^\|BD-PURGE:[a-z_0-9:]+' "$_br_annex" | sed 's/^|//' >"$_brn/purge"
	awk '/^### SLICE-003 mount and running-container leaves/{f=1;next} /^### /{f=0} f' "$_br_annex" | awk -F'|' '
	/^\| *(BD|BC)-/ {
		for (i = 2; i <= 8; i++) gsub(/^ +| +$/, "", $i)
		ns = split($3, st, ","); nr = split($4, rs, ","); nc = split($7, ch, ";")
		for (s = 1; s <= ns; s++) for (r = 1; r <= nr; r++) for (c = 1; c <= nc; c++) {
			split(ch[c], kv, "=")
			gsub(/^ +| +$/, "", kv[1])
			print $2 ":" st[s] ":" rs[r] ":" $5 ":" $6 ":" kv[1]
		}
	}' >"$_brn/mounts"
	_brn_treg=0 _brn_tlegal=0 _brn_tplanned=0 _brn_treached=0
	_brn_missing=0 _brn_extra=0 _brn_bad=0
	for _brn_set in owner_ingress wait_observation relay purge mounts; do
		LC_ALL=C sort -u "$_brn/$_brn_set" >"$_brn/sorted"
		mv "$_brn/sorted" "$_brn/$_brn_set"
		_brn_reg=$(wc -l <"$_brn/$_brn_set" | tr -d ' ')
		case $_brn_set in
		owner_ingress) _brn_want=80 ;;
		wait_observation) _brn_want=6 ;;
		relay) _brn_want=2 ;;
		purge) _brn_want=20 ;;
		mounts) _brn_want=47 ;;
		esac
		if [ "$_brn_reg" != "$_brn_want" ]; then
			_br_bad "new emitter $_brn_set" "registered=$_brn_reg want=$_brn_want"
			_brn_bad=1
			continue
		fi
		_brn_legal=0
		: >"$_brn/legal"
		while IFS= read -r _brn_id; do
			if "$R" -bench-retain check -boundary "$_brn_id" >/dev/null 2>&1; then
				_brn_legal=$((_brn_legal + 1))
				printf '%s\n' "$_brn_id" >>"$_brn/legal"
			fi
		done <"$_brn/$_brn_set"
		_brn_planned=$((_brn_reg - _brn_legal))
		_brn_reached=$(LC_ALL=C comm -12 "$_brn/$_brn_set" "$_br/reached-sorted" | wc -l | tr -d ' ')
		if [ "$_brn_set" = mounts ]; then
			_brn_owner=shell
			_brn_hist=$(LC_ALL=C comm -12 "$_brn/$_brn_set" "$_br/actual-ids" | wc -l | tr -d ' ')
			if [ "$_brn_hist" != "$_brn_reg" ] || [ "$_brn_legal" != "$_brn_reg" ]; then
				_br_bad "new emitter mounts" "historical=$_brn_hist legal=$_brn_legal want=$_brn_reg"
				_brn_bad=1
			fi
			_brn_missing=$((_brn_missing + _brn_reg - _brn_reached))
			if [ "$_brn_reached" != "$_brn_reg" ]; then
				_br_bad "new emitter mounts" "reached=$_brn_reached want=$_brn_reg"
				_brn_bad=1
			fi
		else
			_brn_owner=helper
			_brn_extra=$((_brn_extra + _brn_reached))
			if [ "$_brn_reached" != 0 ]; then
				_br_bad "new emitter $_brn_set" "shell reach of helper-owned registration=$_brn_reached"
				_brn_bad=1
			fi
			_brn_hist=$(LC_ALL=C comm -12 "$_brn/legal" "$_br/actual-ids" | wc -l | tr -d ' ')
			if [ "$_brn_hist" != 0 ]; then
				_br_bad "new emitter $_brn_set" "historical overlap=$_brn_hist"
				_brn_bad=1
			fi
		fi
		printf 'BENCH-RETENTION-NEW-EMITTER set=%s registered=%s legal=%s planned=%s reached=%s owner=%s\n' \
			"$_brn_set" "$_brn_reg" "$_brn_legal" "$_brn_planned" "$_brn_reached" "$_brn_owner"
		_brn_treg=$((_brn_treg + _brn_reg))
		_brn_tlegal=$((_brn_tlegal + _brn_legal))
		_brn_tplanned=$((_brn_tplanned + _brn_planned))
		_brn_treached=$((_brn_treached + _brn_reached))
	done
	[ "$_brn_missing" = 0 ] && [ "$_brn_extra" = 0 ] && [ "$_brn_bad" = 0 ] || return 1
	printf 'BENCH-RETENTION-NEW-EMITTERS-PASS sets=5 registered=%s legal=%s planned=%s reached=%s missing=0 extra=0\n' \
		"$_brn_treg" "$_brn_tlegal" "$_brn_tplanned" "$_brn_treached"
}

# shellcheck disable=SC2034 # the extracted producers read these globals.
bench_retention_self_check() {
	command -v docker >/dev/null 2>&1 || { printf 'BENCH-RETENTION-NOT-RUN docker-unavailable\n' >&2; exit 2; }
	_br=$TMP/retain
	mkdir -p "$_br/prod" "$_br/bin" || exit 125
	# The helper is the pinned host-redact export of the development image, never
	# a host-toolchain build: the tested bytes are the shipped bytes.
	timeout --kill-after=10s 600s docker build --file "$SRC/deploy/dev/Dockerfile" --target host-redact \
		--output "type=local,dest=$_br/bin" "$SRC" >/dev/null 2>&1 || {
		printf 'BENCH-RETENTION-FAIL build\n' >&2
		exit 1
	}
	[ -f "$_br/bin/redact" ] || {
		printf 'BENCH-RETENTION-FAIL build\n' >&2
		exit 1
	}
	R=$_br/bin/redact
	"$R" -check </dev/null >/dev/null 2>&1 || {
		printf 'BENCH-RETENTION-FAIL build\n' >&2
		exit 1
	}
	printf 'BENCH-RETENTION-HELPER target=host-redact sha256=%s\n' "$(sha256sum "$R" | cut -d' ' -f1)"
	cleanup_extract "$_br/functions.sh" "$SRC/scripts/dev-run.sh" \
		die full_id bind_container container_absent remove_container cleanup bench_sampler_settle \
		bench_leaf bench_ineligible bench_obs_line bench_retain_failed bench_retain_event bench_journal bench_retain_terminal bench_retain_storage bench_retain_fault bench_retain_init bench_child_identity \
		bench_cleanup_allowed bench_success_cleanup bench_backing bench_config bench_data_obs backing_nvme bench_mount_devfs bench_mounts \
		bench_root bench_data_root bench_ids bench_topology bench_obs bench_emit bench_proc_ok bench_diag_ok bench_overlap_emit bench_overlap \
		bench_static bench_prove bench_sampler bench_terminal_status bench_output_status bench_sampler_stop bench_sampler_join bench_child_identity_copy bench_run_child \
		create_ctr bench_create_container bench_env image_inputs bench_publish_run bench_publish_parts bench_publish_records publish_part publish_leaf \
		bench_child_diag bench_export_staging bench_export_eligibility export_one cp_out cp_raw_over list_one bench_child_exit || {
		printf 'BENCH-RETENTION-FAIL extraction\n' >&2
		exit 1
	}
	# bench_emit and bench_overlap end at their own closing braces: the extractor
	# keeps the awk bodies' braces inside their quotes.
	grep -q '^bench_emit() {' "$_br/functions.sh" &&
		grep -q '^bench_overlap() {' "$_br/functions.sh" || {
		printf 'BENCH-RETENTION-FAIL extraction\n' >&2
		exit 1
	}
	_br_fail=0
	_br_bad() { printf 'not ok - %s: %s\n' "$1" "$2"; _br_fail=$((_br_fail + 1)); }

	# Pre-boundary refusal: the image inputs are read through one throwaway reader
	# container before RUN, its work and the diagnostic directory exist, so a reader
	# or inputs failure is the fixed inputs_unavailable with nothing left behind.
	cleanup_extract "$_br/reader.sh" "$SRC/scripts/dev-run.sh" \
		die bench_leaf bench_ineligible image_inputs bench_retain_prepare full_id bind_container container_absent remove_container || {
		printf 'BENCH-RETENTION-FAIL extraction\n' >&2
		exit 1
	}
	_br_reader() { # CALL MODE ROW: the reader seam's observed outcome on a fake daemon
		_rd=$_br/reader-$1-$2-$3
		rm -rf "$_rd"
		mkdir -p "$_rd/bin" "$_rd/sandbox" "$_rd/scratch" || return 1
		cat >"$_rd/bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$1" >>"$RD/ops"
case $1 in
create)
	[ "$RD_ROW" != create-failed ] || exit 1
	_n=
	_prev=
	for _a in "$@"; do
		[ "$_prev" = --name ] && _n=$_a
		_prev=$_a
	done
	printf '%s' "$_n" >"$RD/name"
	: >"$RD/state"
	printf '%s\n' "$RD_ID"
	;;
cp)
	[ "$RD_ROW" != cp-failed ] || exit 1
	[ "$RD_ROW" != cp-none ] || exit 0
	printf '%s\n' "$RD_DIGEST  -" >"$3"
	;;
	inspect)
	case $3 in
	'{{.Id}} {{.Name}} {{index .Config.Labels "boxset.dev-run"}} {{.Image}}')
		printf '%s /%s %s %s\n' "$RD_ID" "$(cat "$RD/name")" "$RUNID" "$IMG" ;;
	'{{.State.Status}} {{.State.ExitCode}}') printf 'created 0\n' ;;
	*) exit 1 ;;
	esac
	;;
	rm)
	[ "$#" = 2 ] || exit 1
	rm -f "$RD/state"
	;;
	ps)
	[ ! -e "$RD/state" ] || printf '%s\n' "$RD_ID"
	;;
	*) exit 1 ;;
	esac
EOF
		chmod 0755 "$_rd/bin/docker" || return 1
		case $3 in
		hash-read|hash-shape)
			{ [ "$3" = hash-read ] && printf '#!/bin/sh\nexit 1\n' || printf '#!/bin/sh\nprintf "zzz\\n"\n'; } \
				>"$_rd/bin/sha256sum" && chmod 0755 "$_rd/bin/sha256sum" || return 1
			;;
		esac
		(
			_cr_call=$1
			_cr_mode=$2
			cd "$_rd/sandbox" || exit 1
			PATH="$_rd/bin:$PATH"
			RD=$_rd RD_ROW=$3 RD_ID=$(printf '%064d' 1) RD_DIGEST=$(printf '%064d' 2)
			RUNID=0123456789abcdef IMG=sha256:$(printf '%064d' 3)
			CTR=boxset-dev-run-$RUNID
			T=$_rd/scratch
			BOUND= REMOVED= PENDING= CLEANFAIL=0 REMOVING=
			export PATH RD RD_ROW RD_ID RD_DIGEST RUNID IMG
			. "$_br/reader.sh"
			case $_cr_mode in
			nested) ( "$_cr_call" ) 2>"$_rd/err" ;;
			*) "$_cr_call" 2>"$_rd/err" ;;
			esac
			_rc=$?
			printf 'rc=%s inputs=%s err=%s state=%s docs=%s rm=%s preleaf=%s\n' "$_rc" "${INPUTS:-}" \
				"$(tr -d '\n' <"$_rd/err")" \
				"$([ -e "$_rd/state" ] && printf present || printf absent)" \
				"$([ -e "$_rd/sandbox/docs" ] && printf 1 || printf 0)" \
				"$(grep -c '^rm$' "$_rd/ops")" \
				"${PRE_LEAF:-}"
		)
	}
	_br_rdigest=$(printf '%s\n' "$(printf '%064d' 2)  -" | sha256sum | cut -d' ' -f1)
	_br_reader_ok=$(_br_reader image_inputs direct ok)
	[ "$_br_reader_ok" = "rc=0 inputs=$_br_rdigest err= state=absent docs=0 rm=1 preleaf=" ] ||
		_br_bad "reader container" "$_br_reader_ok"
	_br_reader_ref=$(_br_reader bench_retain_prepare nested cp-failed)
	[ "$_br_reader_ref" = "rc=125 inputs= err=dev-run: inputs_unavailable state=absent docs=0 rm=1 preleaf=" ] ||
		_br_bad "pre-boundary refusal" "$_br_reader_ref"
	_br_reader_cf=$(_br_reader bench_retain_prepare nested create-failed)
	[ "$_br_reader_cf" = "rc=125 inputs= err=dev-run: inputs_unavailable state=absent docs=0 rm=0 preleaf=" ] ||
		_br_bad "pre-boundary reader create refusal" "$_br_reader_cf"
	# The four BD-INPUTS rows are pre-boundary refusals: each named leaf is held,
	# never persisted, and the reader container is still removed.
	for _brp in \
		cp-failed:BD-INPUTS:prepare:input_manifest:docker_cp:copy:status \
		cp-none:BD-INPUTS:prepare:input_manifest:validate:regular_file:identity \
		hash-read:BD-INPUTS:prepare:input_manifest:hash:digest:read \
		hash-shape:BD-INPUTS:prepare:input_manifest:hash:digest:shape; do
		_brp_row=${_brp%%:*}
		_brp_leaf=${_brp#*:}
		_brp_out=$(_br_reader image_inputs direct "$_brp_row")
		[ "$_brp_out" = "rc=1 inputs= err= state=absent docs=0 rm=1 preleaf=$_brp_leaf" ] ||
			_br_bad "pre-boundary leaf $_brp_row" "$_brp_out"
	done

	# The runner conveys one enumerated read-only identity file; an envelope built
	# from that real writer output is accepted and persists its BC leaf.
	_f3=$_br/identity
	rm -rf "$_f3" && mkdir -p "$_f3/docs/spikes/diagnostics" "$_f3/scratch" || exit 125
	_f3run=bench-20261031T120000Z
	(
		cd "$_f3" || exit 1
		set +u
		. "$_br/functions.sh"
		R=$R T=$_f3/scratch BENCHRUN=docs/spikes/data/$_f3run
		IMG=sha256:$(printf '%064d' 3) INPUTS=$(printf '%064d' 2)
		HAVE_BENCHDATA=1
		export R T BENCHRUN IMG INPUTS HAVE_BENCHDATA
		bench_retain_init
	) || _br_bad "child identity" writer
	# The runner's own copy into the stopped child is the receipt: the one
	# enumerated file, the fixed child path, and the daemon status 0.
	_f3cp=$_f3/cp
	mkdir -p "$_f3cp/bin" || exit 125
	cat >"$_f3cp/bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$RD/cp"
EOF
	chmod 0755 "$_f3cp/bin/docker" || exit 125
	(
		cd "$_f3" || exit 1
		set +u
		PATH="$_f3cp/bin:$PATH"
		T=$_f3/scratch CTR=boxset-dev-run-0123456789abcdef RD=$_f3cp
		export PATH T CTR RD
		. "$_br/functions.sh"
		bench_child_identity_copy
	) || _br_bad "child identity" copy
	[ "$(cat "$_f3cp/cp" 2>/dev/null)" = "cp $_f3/scratch/child-identity.json boxset-dev-run-0123456789abcdef:/closure-identity.json" ] ||
		_br_bad "child identity" "receipt=$(cat "$_f3cp/cp" 2>/dev/null)"
	_ci=$_f3/scratch/child-identity.json
	[ "$(stat -c '%a' "$_ci" 2>/dev/null)" = 444 ] ||
		_br_bad "child identity" "mode=$(stat -c '%a' "$_ci" 2>/dev/null)"
	_crun=$(sed -n 's/.*"run":"\([^"]*\)".*/\1/p' "$_ci")
	_catt=$(sed -n 's/.*"attempt":"\([^"]*\)".*/\1/p' "$_ci")
	_cimg=$(sed -n 's/.*"image":"\([^"]*\)".*/\1/p' "$_ci")
	_cin=$(sed -n 's/.*"inputs":"\([^"]*\)".*/\1/p' "$_ci")
	_cpro=$(sed -n 's/.*"protocol":"\([^"]*\)".*/\1/p' "$_ci")
	_cfix=$(sed -n 's/.*"fixture":"\([^"]*\)".*/\1/p' "$_ci")
	_cbld=$(sed -n 's/.*"build":"\([^"]*\)".*/\1/p' "$_ci")
	_bcleaf=BC-START:execution:worker:launch:production_binary:status
	# The helper admits one canonical source occurrence. The failure object is that source's failure.
	_bsrc='{"failure":{"boundary_id":"'"$_bcleaf"'","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"},"family":"child","outcome":"failed","status":"not_observed","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}'
	printf '{"schema":1,"attempt":"%s","run":"%s","image":"%s","inputs":"%s","protocol":"%s","fixture":"%s","build":"%s","state":"failed","stage":"prepare","operation":1,"completed":1,"child_exit":"unavailable","failure":{"boundary_id":"%s","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"},"original_sources":[{"source_order":1,"source":%s}],"source_primary":1}\n' \
		"$_catt" "$_crun" "$_cimg" "$_cin" "$_cpro" "$_cfix" "$_cbld" "$_bcleaf" "$_bsrc" >"$_f3/envelope" || exit 125
	_cout=$(BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500 \
		BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication "$_crun" "$_catt" "$_cimg" "$_cin" "$_cpro" "$_cfix" "$_cbld") \
		"$R" -bench-retain diagnostic -dir "$_f3/docs/spikes/diagnostics/$_f3run" -child-exit 1 \
		<"$_f3/envelope" 2>"$_f3/err")
	_crc=$?
	[ "$_crc" = 0 ] && [ "$_cout" = "$_bcleaf" ] ||
		_br_bad "child identity" "rc=$_crc out=$_cout err=$(tr -d '\n' <"$_f3/err")"
	[ "$(grep -c "\"boundary_id\":\"$_bcleaf\"" "$_f3/docs/spikes/diagnostics/$_f3run/events.jsonl" 2>/dev/null)" = 1 ] ||
		_br_bad "child identity" "event"

	# The independent inventory is the annex's own expansion, never the helper's table.
	_br_annex=$SRC/.devrites/work/boxset-m00a-closure/references/closure-contracts.md
	if [ ! -f "$_br_annex" ]; then
		printf 'BENCH-RETENTION-NOT-RUN annex\n' >&2
		exit 2
	fi
	awk -F'|' '
	/^\| *(BD|BC)-/ {
		for (i = 2; i <= 8; i++) gsub(/^ +| +$/, "", $i)
		ns = split($3, st, ","); nr = split($4, rs, ","); nc = split($7, ch, ";")
		for (s = 1; s <= ns; s++) for (r = 1; r <= nr; r++) for (c = 1; c <= nc; c++) {
			split(ch[c], kv, "=")
			gsub(/^ +| +$/, "", kv[1])
			print $2 ":" st[s] ":" rs[r] ":" $5 ":" $6 ":" kv[1] "\t" $8
		}
	}' "$_br_annex" | LC_ALL=C sort >"$_br/expected"
	"$R" -bench-retain leaves | LC_ALL=C sort >"$_br/actual"
	grep -v -e '^BC-LR:' -e '^BC-WANTED:' -e '^BC-ANIME:' "$_br/actual" >"$_br/actual-closure" || exit 1
	grep '^BC-LR:' "$_br/actual" >"$_br/actual-library" || true
	grep '^BC-WANTED:' "$_br/actual" >"$_br/actual-wanted" || true
	grep '^BC-ANIME:' "$_br/actual" >"$_br/actual-anime" || true
	# Printed closure partition stays 618/95/713; BC-LR and BC-WANTED count beside it.
	_br_leaves=$(wc -l <"$_br/actual-closure" | tr -d ' ')
	_br_host=$(awk -F: '$1 ~ /^BD-/' "$_br/actual-closure" | wc -l | tr -d ' ')
	_br_child=$(awk -F: '$1 ~ /^BC-/' "$_br/actual-closure" | wc -l | tr -d ' ')
	cat >"$_br/library-expected" <<'LibraryExpectedEOF'
BC-LR:prepare:native_cli:library_cli:contract:parse	parser
BC-LR:prepare:native_cli:library_cli:contract:conflict	parser
BC-LR:prepare:native_cli:library_cli:contract:case	parser
BC-LR:prepare:native_cli:library_cli:contract:visit	parser
BC-LR:prepare:native_inputs:library_reader:contract:read	access
BC-LR:prepare:native_inputs:library_reader:contract:framing	parser
BC-LR:prepare:native_inputs:library_reader:contract:shape	parser
BC-LR:prepare:native_stdin:library_reader:bounded:bytes	protocol
BC-LR:prepare:native_inputs:library_reader:inventory:case	identity
BC-LR:prepare:native_inputs:library_reader:inventory:visit	identity
BC-LR:prepare:native_identity:library_reader:binding:read	access
BC-LR:prepare:native_identity:library_reader:binding:shape	parser
BC-LR:prepare:native_identity:library_reader:binding:acquisition	identity
BC-LR:prepare:native_identity:library_reader:binding:producer	identity
BC-LR:execution:native_stage:library_reader:stream:read	access
BC-LR:execution:native_stage:library_reader:stream:framing	parser
BC-LR:execution:native_stage:library_reader:stream:shape	parser
BC-LR:execution:native_stage:library_reader:bounded:record	protocol
BC-LR:execution:native_stage:library_reader:bounded:count	protocol
BC-LR:execution:native_stage:library_reader:inventory:empty	protocol
BC-LR:execution:native_adapter:library_adapter:stage:identity	identity
BC-LR:execution:native_adapter:library_adapter:stage:order	protocol
BC-LR:execution:native_adapter:library_adapter:stage:clock	identity
BC-LR:execution:native_adapter:library_adapter:stage:bounds	protocol
BC-LR:execution:native_adapter:library_adapter:stage:evidence	protocol
BC-LR:execution:native_adapter:library_reader:dispatch:failure	child
BC-LR:serialize:native_stdout:library_writer:record:encode	protocol
BC-LR:serialize:native_stdout:library_writer:bounded:record	protocol
BC-LR:serialize:native_stdout:library_writer:bounded:bytes	protocol
BC-LR:serialize:native_stdout:library_writer:stream:write	transport
LibraryExpectedEOF
	LC_ALL=C sort -o "$_br/library-expected" "$_br/library-expected"
	_br_lr=$(wc -l <"$_br/actual-library" | tr -d ' ')
	_br_lr_missing=$(LC_ALL=C comm -23 "$_br/library-expected" "$_br/actual-library" | wc -l | tr -d ' ')
	_br_lr_extra=$(LC_ALL=C comm -13 "$_br/library-expected" "$_br/actual-library" | wc -l | tr -d ' ')
	cat >"$_br/wanted-expected" <<'WantedExpectedEOF'
BC-WANTED:execution:budget:judge:latency:bounds	protocol
BC-WANTED:execution:budget:judge:regression:bounds	protocol
BC-WANTED:execution:coverage:apply:batch:status	retain
BC-WANTED:execution:coverage:commit:projection:status	child
BC-WANTED:execution:coverage:validate:mapping:identity	identity
BC-WANTED:execution:coverage:validate:member:identity	identity
BC-WANTED:execution:coverage:validate:receipt:identity	identity
BC-WANTED:execution:oracle:compare:available:identity	protocol
BC-WANTED:execution:oracle:compare:counts:identity	protocol
BC-WANTED:execution:oracle:compare:coverage:identity	identity
BC-WANTED:execution:oracle:compare:desired:identity	protocol
BC-WANTED:execution:oracle:compare:remaining:identity	protocol
BC-WANTED:execution:oracle:read:base:status	access
BC-WANTED:execution:query:admit:current_authority:denied	identity
BC-WANTED:execution:query:control:bypass:identity	protocol
BC-WANTED:execution:query:control:delay:status	terminal
BC-WANTED:execution:query:count:rows:status	access
BC-WANTED:execution:query:cursor:continuation:identity	protocol
BC-WANTED:execution:query:explain:index:identity	identity
BC-WANTED:execution:query:invoke:page:status	access
BC-WANTED:execution:query:normalize:input:shape	parser
BC-WANTED:execution:query:rows:page:rows_error	access
BC-WANTED:execution:query:rows:page:scan	parser
BC-WANTED:execution:query:rows:page:status	access
BC-WANTED:execution:query:snapshot:identity:read	access
BC-WANTED:execution:query:snapshot:open:status	access
BC-WANTED:execution:query:snapshot:revisions:identity	identity
BC-WANTED:execution:samples:validate:inventory:identity	identity
BC-WANTED:execution:writer:admit:block:status	child
BC-WANTED:execution:writer:control:block:bounds	protocol
BC-WANTED:execution:writer:observe:progress:bounds	protocol
BC-WANTED:execution:writer:observe:waits:identity	protocol
BC-WANTED:publish:samples:chmod:staged_file:status	publish
BC-WANTED:publish:samples:close:staged_file:status	retain
BC-WANTED:publish:samples:copy:complete_bytes:write	retain
BC-WANTED:publish:samples:create:staged_file:write	retain
BC-WANTED:publish:samples:mkdir:staging:write	transport
BC-WANTED:publish:samples:rename:published_leaf:status	retain
BC-WANTED:publish:samples:sync:directory:sync	publish
BC-WANTED:publish:samples:sync:staged_file:sync	retain
BC-WANTED:seed:catalogue:initialize:identity:status	identity
BC-WANTED:seed:scope:reconcile:population:identity	identity
BC-WANTED:serialize:samples:encode:wire:bounds	protocol
BC-WANTED:serialize:samples:encode:wire:shape	protocol
BC-WANTED:serialize:samples:validate:roundtrip:identity	protocol
WantedExpectedEOF
	LC_ALL=C sort -o "$_br/wanted-expected" "$_br/wanted-expected"
	_br_wanted=$(wc -l <"$_br/actual-wanted" | tr -d ' ')
	_br_wanted_missing=$(LC_ALL=C comm -23 "$_br/wanted-expected" "$_br/actual-wanted" | wc -l | tr -d ' ')
	_br_wanted_extra=$(LC_ALL=C comm -13 "$_br/wanted-expected" "$_br/actual-wanted" | wc -l | tr -d ' ')
	{
		printf '%s\t%s\n' 'BC-ANIME:baseline:fixture:compare:manifest:identity' identity
		printf '%s\t%s\n' 'BC-ANIME:baseline:importer:compare:producer:identity' identity
		printf '%s\t%s\n' 'BC-ANIME:serialize:samples:encode:bounded:write' retain
	} >"$_br/anime-expected"
	_br_anime=$(wc -l <"$_br/actual-anime" | tr -d ' ')
	_br_anime_missing=$(LC_ALL=C comm -23 "$_br/anime-expected" "$_br/actual-anime" | wc -l | tr -d ' ')
	_br_anime_extra=$(LC_ALL=C comm -13 "$_br/anime-expected" "$_br/actual-anime" | wc -l | tr -d ' ')
	_br_anime_dup=$(cut -f1 "$_br/actual-anime" | uniq -d | wc -l | tr -d ' ')
	_br_missing=$(LC_ALL=C comm -23 "$_br/expected" "$_br/actual-closure" | wc -l | tr -d ' ')
	_br_extra=$(LC_ALL=C comm -13 "$_br/expected" "$_br/actual-closure" | wc -l | tr -d ' ')
	_br_dup=$(cut -f1 "$_br/actual-closure" | uniq -d | wc -l | tr -d ' ')
	[ "$_br_leaves" = 713 ] && [ "$_br_host" = 618 ] && [ "$_br_child" = 95 ] && [ "$_br_lr" = 30 ] && [ "$_br_wanted" = 45 ] && [ "$_br_anime" = 3 ] &&
		[ "$_br_lr_missing" = 0 ] && [ "$_br_lr_extra" = 0 ] &&
		[ "$_br_wanted_missing" = 0 ] && [ "$_br_wanted_extra" = 0 ] &&
		[ "$_br_anime_missing" = 0 ] && [ "$_br_anime_extra" = 0 ] && [ "$_br_anime_dup" = 0 ] &&
		[ "$_br_missing" = 0 ] && [ "$_br_extra" = 0 ] && [ "$_br_dup" = 0 ] ||
		_br_bad "annex inventory" "leaves=$_br_leaves host=$_br_host child=$_br_child library=$_br_lr library_missing=$_br_lr_missing library_extra=$_br_lr_extra wanted=$_br_wanted wanted_missing=$_br_wanted_missing wanted_extra=$_br_wanted_extra anime=$_br_anime anime_missing=$_br_anime_missing anime_extra=$_br_anime_extra anime_duplicates=$_br_anime_dup missing=$_br_missing extra=$_br_extra duplicates=$_br_dup"

	# One fixture per shell-owned host leaf. The inventory is the annex's own
	# expansion: the four pre-boundary BD-INPUTS rows are accounted separately,
	# the helper's retained-artifact writer/sync/final rows are driven by the
	# typed provider, and the shell's own BD-ARTIFACT create row stays in.
	_br_attempt=0123456789abcdef0123456789abcdef
	_br_export_pub || exit 125
	awk -F"$(printf '\t')" '
	{
		split($1, p, ":"); f = p[1]
		if (f !~ /^BD-/) next
		if (f == "BD-INPUTS") next
		if (f ~ /^BD-RETAIN-/) next
		if (f == "BD-ARTIFACT" && $1 != "BD-ARTIFACT:prepare:diagnostics:create:exclusive_directory:write") next
		print
	}' "$_br/expected" >"$_br/shell-expected"
	_br_shell=$(wc -l <"$_br/shell-expected" | tr -d ' ')
	_br_preboundary=$(awk -F"$(printf '\t')" '$1 ~ /^BD-INPUTS:/ {n++} END {print n + 0}' "$_br/expected")
	# The host partition is exact: shell fixtures plus the four pre-boundary
	# BD-INPUTS refusals plus the helper's 22 writer leaves are all 618 host leaves.
	_br_helper=22
	[ "$_br_preboundary" = 4 ] ||
		_br_bad "annex partition" "pre_boundary=$_br_preboundary"
	[ "$((_br_shell + _br_preboundary + _br_helper))" = 618 ] ||
		_br_bad "annex partition" "shell=$_br_shell pre_boundary=$_br_preboundary helper=$_br_helper"
	# H/T/A: the retired set T is the annex expansion's own BD-CLEAN erasing
	# leaves, never a hand-copied subset. They keep compatibility and
	# unreachability cases and are never counted as reached acquisition faults;
	# the remaining shell leaves are the inherited current fault corpus.
	awk -F"$(printf '\t')" '$1 ~ /^BD-CLEAN-(IDENTITY|HELPER|RMDIR):cleanup:/' "$_br/expected" >"$_br/retired"
	_br_retired_n=$(wc -l <"$_br/retired" | tr -d ' ')
	[ "$_br_retired_n" = 18 ] || _br_bad "retired classification" "count=$_br_retired_n want=18"
	for _brf in BD-CLEAN-IDENTITY:6 BD-CLEAN-HELPER:10 BD-CLEAN-RMDIR:2; do
		_brf_n=$(awk -F"$(printf '\t')" -v f="${_brf%%:*}:" 'index($1, f) == 1 {n++} END {print n + 0}' "$_br/retired")
		[ "$_brf_n" = "${_brf#*:}" ] || _br_bad "retired classification" "${_brf%%:*}=$_brf_n want=${_brf#*:}"
	done
	LC_ALL=C comm -23 "$_br/shell-expected" "$_br/retired" >"$_br/current-expected"
	_br_current=$(wc -l <"$_br/current-expected" | tr -d ' ')
	[ "$_br_current" = 574 ] || _br_bad "current classification" "count=$_br_current want=574"
	cut -f1 "$_br/actual" >"$_br/actual-ids"
	_br_reached=$(bench_retention_drivers "$_br/current-expected") || {
		printf 'BENCH-RETENTION-FAIL drivers\n' >&2
		exit 1
	}
	LC_ALL=C sort -u "$_br/reached-current" >"$_br/reached-sorted"
	_br_retired_ok=$(bench_retention_retired_check "$_br/retired") || {
		printf 'BENCH-RETENTION-FAIL retired\n' >&2
		exit 1
	}
	[ "$_br_retired_ok" = 18 ] || _br_bad "retired compatibility" "classified=$_br_retired_ok want=18"
	bench_retention_new_emitters || _br_bad "new emitter inventory" failed
	bench_retention_lifecycle_check || _br_bad "lifecycle" failed

	# Actual storage producers: config and work are distinct df leaves; shape and
	# NVMe failures keep their own IDs.
	_br_fixture() { # fixture NAME FAKE_DF CALL
		_brf=$_br/fixture-$1
		mkdir -p "$_brf/bin" "$_brf/docs/spikes/diagnostics" || return 1
		printf '%s\n' "$2" >"$_brf/bin/df" || return 1
		chmod 0755 "$_brf/bin/df" || return 1
		mkdir -m 0700 -- "$_brf/docs/spikes/diagnostics/d" || return 1
		( cd "$_brf" && _br_retain docs/spikes/diagnostics/d ) || return 1
		(
			cd "$_brf" || exit 1
			PATH="$_brf/bin:$PATH"
			BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500
			BOXSET_BENCH_ORIGINAL_CONTEXT7=$(_br_publication bench-20261031T120000Z "$_br_attempt" \
				"$_br_image" "$_br_inputs" "$_br_protocol" "$_br_fixdig" "$_br_build") || exit 1
			export PATH BOXSET_BENCH_ORIGINAL_BUDGET_CS BOXSET_BENCH_ORIGINAL_CONTEXT7
			. "$_br/functions.sh"
			RET_PROTECT=1
			RET_DIR=docs/spikes/diagnostics/d
			BENCH_OBS_STAGE=before
			BENCHCFG=/config
			BENCHRUN=run
			eval "$3" >/dev/null 2>&1
			grep -o '"boundary_id":"[^"]*"' "$RET_DIR/events.jsonl" | sed 's/.*:"//; s/"$//'
		)
	}
	_br_config=$(_br_fixture configdf '#!/bin/sh
exit 1' 'bench_config')
	_br_work=$(_br_fixture workdf '#!/bin/sh
exit 1' 'bench_data_obs')
	[ "$_br_config" = "BD-STORAGE:before:config:df:backing:read" ] ||
		_br_bad "config df read" "$_br_config"
	[ "$_br_work" = "BD-STORAGE:before:work:df:backing:read" ] ||
		_br_bad "work df read" "$_br_work"
	_br_shape=$(_br_fixture shape '#!/bin/sh
printf "only-one-field\n"' 'bench_config')
	[ "$_br_shape" = "BD-STORAGE:before:config:df:backing:shape" ] ||
		_br_bad "df shape" "$_br_shape"
	_br_nvme=$(_br_fixture nvme '#!/bin/sh
printf "FILESYSTEM TYPE\n/dev/nvme0n1p1 ext4\n"' 'SYSROOT=$PWD/no-sys
bench_config')
	[ "$_br_nvme" = "BD-STORAGE:before:config:nvme:sys_block:read" ] ||
		_br_bad "nvme sys_block" "$_br_nvme"

	# The collision mutant changes only the work producer's resource token; both IDs
	# are legal, so the assertion must be the reached resource, not membership.
	_br_mut=$_br/mutant-functions.sh
	sed 's/bench_retain_storage "$BENCH_OBS_STAGE" work/bench_retain_storage "$BENCH_OBS_STAGE" config/' \
		"$_br/functions.sh" >"$_br_mut"
	_br_mutated=$(_br_fixture mutant '#!/bin/sh
exit 1' '. "$_br_mut"
bench_data_obs')
	_br_collisions=0
	if [ "$_br_mutated" = "BD-STORAGE:before:config:df:backing:read" ]; then
		_br_collisions=1
	else
		_br_bad "collision mutant" "$_br_mutated"
	fi

	# Cleanup survival: a failed terminal keeps work and diagnostics; only a complete
	# durable terminal permits the destructive helper. An unknown identity is never
	# traversed.
	mkdir -p "$_br/prod/docs/spikes/diagnostics" || exit 125
	mkdir -m 0700 -- "$_br/prod/docs/spikes/diagnostics/failed" || exit 125
	( cd "$_br/prod" && _br_retain docs/spikes/diagnostics/failed ) ||
		{ _br_bad "cleanup survival" init; }
	(
		cd "$_br/prod" || exit 1
		. "$_br/functions.sh"
		_br_export_pub || exit 1
		RET_PROTECT=1
		RET_DIR=docs/spikes/diagnostics/failed
		RET_EVENTS=0
		CHILD=1
		bench_cleanup_allowed && exit 1
		bench_retain_terminal failed private_retained false || exit 1
		bench_cleanup_allowed && exit 1
		RET_DIR=docs/spikes/diagnostics/missing
		{ bench_retain_event BD-STORAGE:before:config:df:backing:read observation failed retention_fault; } 2>/dev/null && exit 1
		[ "$RET_FAILED" = 1 ] || exit 1
		exit 0
	) || _br_bad "cleanup survival" failed-terminal
	# Historical removed_after_success decode vector: the complete terminal
	# relation still decodes; no work exists here and no erasing seam runs.
	(
		cd "$_br/prod" || exit 1
		. "$_br/functions.sh"
		RET_PROTECT=1
		RET_DIR=docs/spikes/diagnostics/complete
		mkdir -m 0700 -p "$RET_DIR" || exit 1
		_br_retain "$RET_DIR" || exit 1
		_br_export_pub || exit 1
		CHILD=0
		RET_EVENTS=0
		RET_CLEANUP_OK=1
		RET_GEN=0
		bench_retain_terminal complete removed_after_success true || exit 1
		bench_cleanup_allowed || exit 1
		exit 0
	) || _br_bad "cleanup survival" complete-terminal
	# The child-diag missing-envelope branch through the real cp_out pipeline:
	# a zero-exit child without the deferred envelope writer has nothing to
	# transfer, so the fake daemon's missing-file stderr must persist the exempt
	# transfer:status leaf as unavailable, keep it non-actionable (recount
	# primary none), and let the complete terminal validate. The diag-time
	# cp_out leaves survive the later export reuse as d-prefixed copies. A
	# nonzero child keeps the same leaf failed and actionable: complete refuses.
	_cda=$_br/child-diag-unavailable
	rm -rf "$_cda"
	_br_sandbox "$_cda" || exit 125
	mkdir -p "$_cda/fd" "$_cda/scratch" || exit 125
	_br_fake_docker "$_cda"
	: >"$_cda/fd/no_payload"
	_cda_out=$(
		cd "$_cda" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_cda/bin:$PATH" R=$R T=$_cda/scratch FD=$_cda/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		HAVE_BENCHDATA=1 CHILD=0
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_TERMINAL HAVE_BENCHDATA CHILD
		bench_child_diag
		_cdr=$?
		_cdn=0
		for _cdf in dsp dmis dcperr ddd dhs dcs dds; do
			[ -e "$T/$_cdf" ] && _cdn=$((_cdn + 1))
		done
		printf 'rc=%s outcome=%s recount=%s dsp=%s dmis=%s dcopies=%s\n' "$_cdr" \
			"$(sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p' "$RET_DIR/events.jsonl")" \
			"$(timeout 5 "$R" -bench-retain recount -dir "$RET_DIR")" \
			"$(cat "$T/dsp" 2>/dev/null)" "$(cat "$T/dmis" 2>/dev/null)" "$_cdn"
		bench_retain_terminal complete private_retained true
		printf 'complete=%s state=%s primary=%s\n' "$?" \
			"$(sed -n 's/.*"state":"\([^"]*\)".*/\1/p' "$RET_DIR/terminal.json")" \
			"$(sed -n 's/.*"primary":\("[^"]*"\).*/\1/p' "$RET_DIR/terminal.json")"
		rm -f "$FD/no_payload"
		printf 'payload' >"$FD/payload"
		cp_out "/src/docs/spikes/issue-drafts/s5-admission.md" >/dev/null
		printf 'reuse_sp=%s reuse_dsp=%s reuse_dmis=%s\n' "$(cat "$T/sp")" "$(cat "$T/dsp")" "$(cat "$T/dmis")"
	)
	[ "$_cda_out" = "rc=0 outcome=unavailable recount=1 none diagnostic dsp=1 dmis=M dcopies=7
complete=0 state=complete primary=\"none\"
reuse_sp=0 reuse_dsp=1 reuse_dmis=M" ] ||
		_br_bad "child-diag unavailable branch" "$_cda_out"
	_cdb=$_br/child-diag-failed
	rm -rf "$_cdb"
	_br_sandbox "$_cdb" || exit 125
	mkdir -p "$_cdb/fd" "$_cdb/scratch" || exit 125
	_br_fake_docker "$_cdb"
	: >"$_cdb/fd/no_payload"
	_cdb_out=$(
		cd "$_cdb" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_cdb/bin:$PATH" R=$R T=$_cdb/scratch FD=$_cdb/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		HAVE_BENCHDATA=1 CHILD=1
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_TERMINAL HAVE_BENCHDATA CHILD
		bench_child_diag
		printf 'rc=%s outcome=%s recount=%s\n' "$?" \
			"$(sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p' "$RET_DIR/events.jsonl")" \
			"$(timeout 5 "$R" -bench-retain recount -dir "$RET_DIR")"
		bench_retain_terminal complete private_retained true 2>/dev/null
		printf 'complete=%s failed_flag=%s\n' "$?" "${RET_FAILED:-0}"
		bench_retain_terminal failed private_retained false
		printf 'failed=%s state=%s\n' "$?" \
			"$(sed -n 's/.*"state":"\([^"]*\)".*/\1/p' "$RET_DIR/terminal.json")"
	)
	[ "$_cdb_out" = "rc=1 outcome=failed recount=1 1 diagnostic
complete=1 failed_flag=1
failed=0 state=failed" ] ||
		_br_bad "child-diag failed branch" "$_cdb_out"
	# The failed child's stderr tail: bench_child_exit streams docker logs through
	# the capped redactor into the scratch, and the exit cleanup retains that
	# scratch as diagnostics with the child's own status. The selected token never
	# lands raw; the fixture_copy death line survives.
	_cec=$_br/child-err-capture
	rm -rf "$_cec"
	_br_sandbox "$_cec" || exit 125
	mkdir -p "$_cec/fd" "$_cec/scratch" "$_cec/run/work" || exit 125
	_br_fake_docker "$_cec"
	_cec_out=$(
		cd "$_cec" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_cec/bin:$PATH" R=$R T=$_cec/scratch FD=$_cec/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
		HAVE_BENCHDATA=1 CHILD=1 CHILD_LEAF= DATAMADE=1 BENCHRUN=$_cec/run
		OWN=1 COMPLETE=0 CLEANFAIL=0 PENDING= BOUND= REMOVED= REMOVING= CAPMADE=0 SIGNALLED=0
		BOXSET_TEST_SECRET=child-log-fixture-token
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_TERMINAL HAVE_BENCHDATA CHILD
		export BOXSET_TEST_SECRET
		bench_child_exit
		printf 'rc=%s events=%s outcome=%s bytes=%s redacted=%s raw=%s fixture=%s\n' "$?" \
			"$(grep -c '"boundary_id":"BD-CHILD:terminal:measured:exit:nonzero:status"' "$RET_DIR/events.jsonl")" \
			"$(sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p' "$RET_DIR/events.jsonl")" \
			"$(wc -c <"$T/child.err" | tr -d ' ')" \
			"$(grep -Fc 'authorization: Bearer [REDACTED]' "$T/child.err")" \
			"$(grep -Fc "$BOXSET_TEST_SECRET" "$T/child.err")" \
			"$(grep -Fc 'fixture_copy: execution 8' "$T/child.err")"
		(exit "$CHILD")
		cleanup
	) 2>"$_cec/err"
	_cec_rc=$?
	[ "$_cec_rc" = 1 ] &&
		[ "$_cec_out" = "rc=0 events=1 outcome=failed bytes=104 redacted=1 raw=0 fixture=1" ] &&
		grep -Fq "dev-run: private_work_retained=$_cec/run" "$_cec/err" &&
		grep -Fq "dev-run: diagnostics_retained=$_cec/scratch" "$_cec/err" &&
		! grep -Fq 'bench_evidence_failed' "$_cec/err" &&
		grep -Fq '"state":"failed"' "$_cec/docs/spikes/diagnostics/d/terminal.json" &&
		[ -f "$_cec/scratch/child.err" ] ||
		_br_bad "child-err capture" "rc=$_cec_rc out=$_cec_out err=$(tr '\n' ' ' <"$_cec/err")"
	# A zero-exit child writes no child.err: the capture belongs to the nonzero
	# failure face alone and never runs on the success path.
	_cez=$_br/child-err-zero
	rm -rf "$_cez"
	_br_sandbox "$_cez" || exit 125
	mkdir -p "$_cez/fd" "$_cez/scratch" || exit 125
	_br_fake_docker "$_cez"
	_cez_out=$(
		cd "$_cez" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_cez/bin:$PATH" R=$R T=$_cez/scratch FD=$_cez/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0
		HAVE_BENCHDATA=1 CHILD=0 CHILD_LEAF=
		BOXSET_TEST_SECRET=child-log-fixture-token
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS HAVE_BENCHDATA CHILD BOXSET_TEST_SECRET
		bench_child_exit
		printf 'rc=%s child_err=%s events=%s\n' "$?" \
			"$([ -e "$T/child.err" ] && printf present || printf absent)" \
			"$(cat "$RET_DIR/events.jsonl" 2>/dev/null | grep -c '"boundary_id":"BD-CHILD')"
	)
	[ "$_cez_out" = "rc=0 child_err=absent events=0" ] ||
		_br_bad "child-err zero exit" "$_cez_out"
	# A refused docker logs leaves the failure semantics unchanged: the same sole
	# BD-CHILD leaf, the child's status, and only the redacted daemon error text.
	_cef=$_br/child-err-refused
	rm -rf "$_cef"
	_br_sandbox "$_cef" || exit 125
	mkdir -p "$_cef/fd" "$_cef/scratch" || exit 125
	_br_fake_docker "$_cef"
	: >"$_cef/fd/logs.fail"
	_cef_out=$(
		cd "$_cef" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_cef/bin:$PATH" R=$R T=$_cef/scratch FD=$_cef/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0
		HAVE_BENCHDATA=1 CHILD=1 CHILD_LEAF=
		BOXSET_TEST_SECRET=child-log-fixture-token
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS HAVE_BENCHDATA CHILD BOXSET_TEST_SECRET
		bench_child_exit
		printf 'rc=%s events=%s outcome=%s bytes=%s refused=%s fixture=%s\n' "$?" \
			"$(cat "$RET_DIR/events.jsonl" | grep -c '"boundary_id"')" \
			"$(sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p' "$RET_DIR/events.jsonl")" \
			"$(wc -c <"$T/child.err" | tr -d ' ')" \
			"$(grep -Fc 'Error grabbing logs' "$T/child.err")" \
			"$(grep -Fc 'fixture_copy' "$T/child.err")"
	)
	[ "$_cef_out" = "rc=0 events=1 outcome=failed bytes=72 refused=1 fixture=0" ] ||
		_br_bad "child-err refused capture" "$_cef_out"
	# Overflow truncates at the cap: the redactor emits the first 4096 raw bytes
	# minus its holdback (one less than the 23-byte selected token), and the later
	# fixture lines never land; the leaf and status stay unchanged.
	_ceo=$_br/child-err-overflow
	rm -rf "$_ceo"
	_br_sandbox "$_ceo" || exit 125
	mkdir -p "$_ceo/fd" "$_ceo/scratch" || exit 125
	_br_fake_docker "$_ceo"
	: >"$_ceo/fd/logs.big"
	_ceo_out=$(
		cd "$_ceo" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_ceo/bin:$PATH" R=$R T=$_ceo/scratch FD=$_ceo/fd
		CTR=boxset-dev-run-0123456789abcdef
		RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0
		HAVE_BENCHDATA=1 CHILD=1 CHILD_LEAF=
		BOXSET_TEST_SECRET=child-log-fixture-token
		_br_export_pub || exit 1
		export PATH R T FD CTR RET_PROTECT RET_DIR RET_EVENTS HAVE_BENCHDATA CHILD BOXSET_TEST_SECRET
		bench_child_exit
		printf 'rc=%s events=%s outcome=%s bytes=%s fixture=%s raw=%s\n' "$?" \
			"$(cat "$RET_DIR/events.jsonl" | grep -c '"boundary_id"')" \
			"$(sed -n 's/.*"outcome":"\([^"]*\)".*/\1/p' "$RET_DIR/events.jsonl")" \
			"$(wc -c <"$T/child.err" | tr -d ' ')" \
			"$(grep -Fc 'fixture_copy' "$T/child.err")" \
			"$(grep -Fc "$BOXSET_TEST_SECRET" "$T/child.err")"
	)
	[ "$_ceo_out" = "rc=0 events=1 outcome=failed bytes=4074 fixture=0 raw=0" ] ||
		_br_bad "child-err cap overflow" "$_ceo_out"

	# The measured work-bind stream face: the data-mode child's CMD is wrapped so the orchestrator's
	# stdout and stderr land in the retained rw work bind (log-driver=none makes docker logs unusable).
	# The fake daemon executes the recorded CMD, so the redirects, exec exit-code preservation and arg
	# quoting are proved by the orchestrator's own behavior, and the wrapped shape is asserted from the
	# create argv.
	_br_childlog_setup() { # DIR: sandbox, fake daemon, orchestrator fixture and the rw work-bind mount set
		_br_sandbox "$1" || return 1
		mkdir -p "$1/fd" "$1/scratch" "$1/run/work" "$1/bin" || return 1
		_br_childlog_docker "$1"
		printf 'bind %s/cfg /config false\nbind %s/run/work /bench-data true\n' "$1" "$1" >"$1/fd/mounts"
		cat >"$1/bin/orch" <<'ORCH'
#!/bin/sh
printf 'progress: stage=fixture_copy\n'
printf 'fixture stderr: stage=fixture_copy\n' >&2
[ "${ORCH_EXIT:-0}" = 0 ] || printf 'fixture_copy: execution 8: open /bench-data/fixture: permission denied\n'
for _a in "$@"; do printf 'arg:%s\n' "$_a"; done
exit "${ORCH_EXIT:-0}"
ORCH
		chmod 0755 "$1/bin/orch"
	}
	_br_childlog_run() { # DIR ORCH_EXIT: the wrapped child run, its union witness printf, then cleanup
		(
			cd "$1" || exit 1
			set +u
			. "$_br/functions.sh"
			PATH="$1/bin:$PATH" R=$R T=$1/scratch FD=$1/fd
			CTR=boxset-dev-run-0123456789abcdef RUNID=0123456789abcdef IMG=sha256:$(printf '%064d' 3)
			RET_PROTECT=1 RET_DIR=docs/spikes/diagnostics/d RET_EVENTS=0 RET_GEN=0 RET_TERMINAL=0
			HAVE_BENCH=1 HAVE_BENCHDATA=1 HAVE_BENCHINPUT=0 BENCHCG= BENCHCPU=0
			BENCHCFG=$1/cfg WORKSRC=$1/run/work BENCHRUN=$1/run INSRC= BENCHINPUT=
			DATAMADE=1 OWN=1 COMPLETE=0 CLEANFAIL=0 PENDING= BOUND= REMOVED= REMOVING= CAPMADE=0 SIGNALLED=0
			ORCH_EXIT=$2
			_br_export_pub || exit 1
			export PATH R T FD CTR RUNID IMG RET_PROTECT RET_DIR RET_EVENTS RET_GEN RET_TERMINAL
			export HAVE_BENCH HAVE_BENCHDATA HAVE_BENCHINPUT BENCHCG BENCHCPU BENCHCFG WORKSRC BENCHRUN INSRC BENCHINPUT
			export DATAMADE OWN COMPLETE CLEANFAIL PENDING BOUND REMOVED REMOVING CAPMADE SIGNALLED ORCH_EXIT
			bench_create_container "$1/bin/orch" 'arg with spaces' 'arg"quote'
			docker start -a "$CTR" >/dev/null 2>&1
			_clchild=$?
			printf 'child=%s out=%s err=%s fixture=%s progress=%s spaces=%s quote=%s stderr=%s leak=%s\n' "$_clchild" \
				"$([ -f "$WORKSRC/child.out" ] && printf present || printf absent)" \
				"$([ -f "$WORKSRC/child.err" ] && printf present || printf absent)" \
				"$(grep -Fc 'fixture_copy: execution 8' "$WORKSRC/child.out")" \
				"$(grep -Fc 'progress: stage=fixture_copy' "$WORKSRC/child.out")" \
				"$(grep -Fc 'arg:arg with spaces' "$WORKSRC/child.out")" \
				"$(grep -Fc 'arg:arg"quote' "$WORKSRC/child.out")" \
				"$(grep -Fc 'fixture stderr: stage=fixture_copy' "$WORKSRC/child.err")" \
				"$(grep -Fc 'progress: stage=fixture_copy' "$WORKSRC/child.err")"
			(exit "$_clchild")
			cleanup
		) 2>"$1/err"
	}
	# A nonzero child leaves child.out (fixture error text) and child.err (fixture stderr) in the
	# retained work bind, the orchestrator's exit code passes through exec unchanged, and cleanup keeps
	# the work byte-for-byte.
	_cln=$_br/childlog-nonzero
	rm -rf "$_cln"
	_br_childlog_setup "$_cln" || exit 125
	_cln_out=$(_br_childlog_run "$_cln" 7)
	_cln_rc=$?
	[ "$_cln_rc" = 7 ] &&
		[ "$_cln_out" = "child=7 out=present err=present fixture=1 progress=1 spaces=1 quote=1 stderr=1 leak=0" ] &&
		[ -f "$_cln/run/work/child.out" ] &&
		[ -f "$_cln/run/work/child.err" ] &&
		grep -Fq "dev-run: private_work_retained=$_cln/run" "$_cln/err" &&
		grep -Fq -- 'sh -c exec "$0" "$@" >/bench-data/child.out 2>/bench-data/child.err' "$_cln/fd/ops" &&
		grep -Fq -- '--log-driver=none' "$_cln/fd/ops" &&
		grep -Fq -- '--network none' "$_cln/fd/ops" &&
		grep -Fq -- '--cap-drop ALL' "$_cln/fd/ops" &&
		[ "$(sed -n 1p "$_cln/fd/cmd")" = sh ] &&
		[ "$(sed -n 3p "$_cln/fd/cmd")" = 'exec "$0" "$@" >/bench-data/child.out 2>/bench-data/child.err' ] &&
		[ "$(sed -n 5p "$_cln/fd/cmd")" = 'arg with spaces' ] &&
		[ "$(sed -n 6p "$_cln/fd/cmd")" = 'arg"quote' ] ||
		_br_bad "childlog nonzero work-bind" "rc=$_cln_rc out=$_cln_out err=$(tr '\n' ' ' <"$_cln/err")"
	# A zero child also leaves child.out (progress text) and child.err in the work bind and the wrap
	# keeps the orchestrator's success code; the retained work survives cleanup unchanged.
	_clz=$_br/childlog-zero
	rm -rf "$_clz"
	_br_childlog_setup "$_clz" || exit 125
	_clz_out=$(_br_childlog_run "$_clz" 0)
	_clz_rc=$?
	[ "$_clz_rc" = 0 ] &&
		[ "$_clz_out" = "child=0 out=present err=present fixture=0 progress=1 spaces=1 quote=1 stderr=1 leak=0" ] &&
		[ -f "$_clz/run/work/child.out" ] &&
		[ -f "$_clz/run/work/child.err" ] &&
		grep -Fq -- 'sh -c exec "$0" "$@" >/bench-data/child.out 2>/bench-data/child.err' "$_clz/fd/ops" ||
		_br_bad "childlog zero work-bind" "rc=$_clz_rc out=$_clz_out err=$(tr '\n' ' ' <"$_clz/err")"
	# Without the work bind the measured CMD stays the byte-exact orchestrator argv: the wrap belongs
	# to the data mode alone and never reaches a V1 bench, ordinary or capture container.
	_clp=$_br/childlog-plain
	rm -rf "$_clp"
	_br_childlog_setup "$_clp" || exit 125
	_clp_out=$(
		cd "$_clp" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_clp/bin:$PATH" R=$R T=$_clp/scratch FD=$_clp/fd
		CTR=boxset-dev-run-0123456789abcdef RUNID=0123456789abcdef IMG=sha256:$(printf '%064d' 3)
		HAVE_BENCH=1 HAVE_BENCHDATA=0 HAVE_BENCHINPUT=0 BENCHCG= BENCHCPU=0
		BENCHCFG=$_clp/cfg WORKSRC=$_clp/run/work BENCHRUN=$_clp/run INSRC= BENCHINPUT=
		PENDING= BOUND= REMOVED=
		export PATH R T FD CTR RUNID IMG HAVE_BENCH HAVE_BENCHDATA HAVE_BENCHINPUT BENCHCG BENCHCPU
		export BENCHCFG WORKSRC BENCHRUN INSRC BENCHINPUT PENDING BOUND REMOVED
		bench_create_container "$_clp/bin/orch" 'arg with spaces'
		printf 'rc=%s first=%s wrapped=%s\n' "$?" "$(sed -n 1p "$FD/cmd")" \
			"$(grep -Fc 'sh -c exec' "$FD/ops")"
	) 2>"$_clp/err"
	[ "$_clp_out" = "rc=0 first=$_clp/bin/orch wrapped=0" ] ||
		_br_bad "childlog plain unwrapped" "$_clp_out err=$(tr '\n' ' ' <"$_clp/err")"
	# Redirect-failure path: a read-only work bind is the existing pre-start mount refusal, unchanged by
	# the wrap. The bind is verified writable before start, so the redirect opens are never a
	# started-child failure: the sole reached leaf is the mount-set identity refusal and no child.out or
	# child.err is created.
	_clr=$_br/childlog-readonly
	rm -rf "$_clr"
	_br_sandbox "$_clr" || exit 125
	mkdir -p "$_clr/fd" "$_clr/scratch" "$_clr/run/work" || exit 125
	_br_fake_docker "$_clr"
	printf 'bind %s/cfg /config false\nbind %s/run/work /bench-data false\n' "$_clr" "$_clr" >"$_clr/fd/mounts"
	_clr_out=$(
		cd "$_clr" || exit 1
		set +u
		. "$_br/functions.sh"
		PATH="$_clr/bin:$PATH" FD=$_clr/fd CTR=boxset-dev-run-0123456789abcdef
		HAVE_BENCH=1 HAVE_BENCHDATA=1 HAVE_BENCHINPUT=0
		BENCHCFG=$_clr/cfg WORKSRC=$_clr/run/work INSRC= BENCHINPUT=
		bench_ineligible() { printf '%s\n' "$1" >>"$FD/leaves"; }
		bench_retain_fault() { printf '%s\n' "$1" >>"$FD/leaves"; }
		export PATH FD CTR HAVE_BENCH HAVE_BENCHDATA HAVE_BENCHINPUT BENCHCFG WORKSRC INSRC BENCHINPUT
		bench_mounts prepare
		printf 'dmnt=%s rw=%s leaves=%s childerr=%s childout=%s\n' "$DMNT" "$MOUNT_RW" \
			"$(tr '\n' ' ' <"$FD/leaves")" \
			"$([ -e "$WORKSRC/child.err" ] && printf present || printf absent)" \
			"$([ -e "$WORKSRC/child.out" ] && printf present || printf absent)"
	) 2>"$_clr/err"
	[ "$_clr_out" = "dmnt=0 rw=0 leaves=BD-MOUNTS:prepare:measured:inspect:mount_set:identity  childerr=absent childout=absent" ] ||
		_br_bad "childlog read-only pre-start refusal" "$_clr_out err=$(tr '\n' ' ' <"$_clr/err")"

	_ob_event_start=$_br_fail
	for _ob_event_case in foreign_allowed foreign_runnable sibling_runnable mounted_identity_shape; do
		rg_reset
		obs_branch_assert "$_br/functions.sh" "$_ob_event_case" "$R" ||
			_br_bad "observation retained $_ob_event_case" "$OBS"
	done
	if [ "$_br_fail" = "$_ob_event_start" ]; then
		printf 'BENCH-OBS-EVENT-PASS reasons=3 aliases=0 mounted_identity_shape=accepted runner=%s driver=%s\n' \
			"$(sha256sum <"$SRC/scripts/dev-run.sh" | cut -d' ' -f1)" "$(sha256sum <"$SELF" | cut -d' ' -f1)"
	fi
	cut -f1 "$_br/current-expected" >"$_br/current-ids"
	_br_missing_cur=$(LC_ALL=C comm -23 "$_br/current-ids" "$_br/reached-sorted" | wc -l | tr -d ' ')
	_br_extra_cur=$(LC_ALL=C comm -13 "$_br/current-ids" "$_br/reached-sorted" | wc -l | tr -d ' ')
	[ "$_br_missing_cur" = 0 ] && [ "$_br_extra_cur" = 0 ] ||
		_br_bad "current seam inventory" "missing=$_br_missing_cur extra=$_br_extra_cur"
	[ "$_br_reached" = "$_br_current" ] || _br_bad "current seam inventory" "reached=$_br_reached want=$_br_current"

	# ===== qualified native package in the work image =====================
	# The work image carries the SAME qualified host-redact binary as the guarded
	# native PID1 helper and an empty immutable root:root 0555 rendezvous
	# mountpoint; host redaction and owner-value capture stay host-only.
	_br_pkg_sha=$(sha256sum "$R" | cut -d' ' -f1)
	_br_pkg_selected=0 _br_pkg_reached=0 _br_pkg_asserted=0 _br_cross_reached=0
	_br_pkg_inspect='set -u
r=/usr/local/libexec/boxset/redact
e=/usr/local/libexec/boxset/exec-error
if [ -f "$r" ]; then
	printf "redact_stat %s\n" "$(stat -c "%u %g %a %F" "$r")"
	printf "redact_sha %s\n" "$(sha256sum "$r" | cut -d" " -f1)"
else
	printf "redact_stat missing\nredact_sha missing\n"
fi
if [ -d "$e" ]; then
	printf "exec_error_stat %s\n" "$(stat -c "%u %g %a %F" "$e")"
	printf "exec_error_entries %s\n" "$(find "$e" -mindepth 1 | wc -l | tr -d " ")"
else
	printf "exec_error_stat missing\nexec_error_entries missing\n"
fi
printf "bin_redact %s\n" "$([ -e /usr/local/bin/redact ] && printf present || printf absent)"
printf "src_redact %s\n" "$([ -e /src/redact ] && printf present || printf absent)"
printf "capture_check %s\n" "$([ -x /usr/local/libexec/boxset/capture-check ] && printf present || printf absent)"'
	_br_pkg_field() { sed -n "s/^$1 //p" "$2"; }
	# The package gate is the precondition for native work: a missing or mismatched
	# helper or mountpoint refuses before the crossing, never an RW fallback.
	_br_pkg_gate() { # gate OBS: 0 only when the installed package matches exactly
		[ "$(_br_pkg_field redact_stat "$1")" = "0 0 555 regular file" ] &&
			[ "$(_br_pkg_field redact_sha "$1")" = "$_br_pkg_sha" ] &&
			[ "$(_br_pkg_field exec_error_stat "$1")" = "0 0 555 directory" ] &&
			[ "$(_br_pkg_field exec_error_entries "$1")" = "0" ] &&
			[ "$(_br_pkg_field bin_redact "$1")" = absent ] &&
			[ "$(_br_pkg_field src_redact "$1")" = absent ] &&
			[ "$(_br_pkg_field capture_check "$1")" = present ]
	}
	_br_pkg_selected=$((_br_pkg_selected + 1))
	if timeout --kill-after=30s 1500s docker build --file "$SRC/deploy/dev/Dockerfile" --target work \
		--iidfile "$_br/work.iid" "$SRC" >"$_br/workbuild.log" 2>&1 && [ -s "$_br/work.iid" ]; then
		_br_wimg=$(cat "$_br/work.iid")
		_br_pkg_reached=$((_br_pkg_reached + 1))
		if docker run --rm --entrypoint /bin/sh "$_br_wimg" -c "$_br_pkg_inspect" >"$_br/pkg.obs" 2>"$_br/pkg.err" &&
			_br_pkg_gate "$_br/pkg.obs"; then
			_br_pkg_asserted=$((_br_pkg_asserted + 1))
		else
			_br_bad "package identity" "$(tr '\n' ' ' <"$_br/pkg.obs") err=$(tr '\n' ' ' <"$_br/pkg.err")"
		fi
		_br_pkg_selected=$((_br_pkg_selected + 1))
		_br_pkg_reached=$((_br_pkg_reached + 1))
		if docker run --rm --entrypoint /bin/sh "$_br_wimg" -c 'cat /usr/local/libexec/boxset/redact' >"$_br/img-redact" 2>/dev/null &&
			cmp -s "$_br/img-redact" "$R"; then
			_br_pkg_asserted=$((_br_pkg_asserted + 1))
		else
			_br_bad "package bytes" "installed helper differs from the qualified host-redact export"
		fi
		_br_pkg_selected=$((_br_pkg_selected + 1))
		if docker run --rm -v "$R:/tmp/host-redact:ro" --entrypoint /bin/sh "$_br_wimg" -c '
			/usr/local/go/bin/go version -m /usr/local/libexec/boxset/redact | tail -n +2 >/tmp/i
			/usr/local/go/bin/go version -m /tmp/host-redact | tail -n +2 >/tmp/h
			cmp -s /tmp/i /tmp/h && printf identical || printf differs' >"$_br/pkg.info" 2>/dev/null &&
			[ "$(cat "$_br/pkg.info")" = identical ] &&
			docker run --rm --entrypoint /usr/local/go/bin/go "$_br_wimg" version -m /usr/local/libexec/boxset/redact >"$_br/pkg.buildinfo" 2>/dev/null &&
			grep -Fq ': go1.27.2' "$_br/pkg.buildinfo" &&
			grep -Fq '	build	CGO_ENABLED=0' "$_br/pkg.buildinfo" &&
			grep -Fq '	build	GOOS=linux' "$_br/pkg.buildinfo" &&
			grep -Fq '	build	GOARCH=amd64' "$_br/pkg.buildinfo" &&
			grep -Fq '	build	-trimpath=true' "$_br/pkg.buildinfo" &&
			grep -Fq '	mod	github.com/ViktorsBaikers/Boxset	' "$_br/pkg.buildinfo"; then
			_br_pkg_reached=$((_br_pkg_reached + 1))
			_br_pkg_asserted=$((_br_pkg_asserted + 1))
		else
			_br_bad "package build-info" "$(tr '\n' ' ' <"$_br/pkg.buildinfo" 2>/dev/null)"
		fi
	else
		_br_bad "package work build" "$(tail -n 1 "$_br/workbuild.log" 2>/dev/null)"
	fi
	# Missing/mismatched refusal: each defective observation is the healthy one with
	# a single field mutated; the gate must refuse it before any crossing runs.
	if [ -s "$_br/pkg.obs" ]; then
		for _br_defect in \
			'redact_stat missing' \
			'redact_stat 1000 1000 555 regular file' \
			'redact_stat 0 0 755 regular file' \
			'redact_sha 0000000000000000000000000000000000000000000000000000000000000000' \
			'exec_error_stat missing' \
			'exec_error_stat 1000 1000 555 directory' \
			'exec_error_stat 0 0 755 directory' \
			'exec_error_entries 1' \
			'bin_redact present' \
			'src_redact present' \
			'capture_check absent'; do
			_br_pkg_selected=$((_br_pkg_selected + 1))
			_br_dfield=${_br_defect%% *}
			_br_dval=${_br_defect#* }
			awk -v f="$_br_dfield" -v v="$_br_dval" '{ if ($1 == f) print f, v; else print }' "$_br/pkg.obs" >"$_br/defect.obs"
			_br_pkg_reached=$((_br_pkg_reached + 1))
			if _br_pkg_gate "$_br/defect.obs"; then
				_br_bad "package refusal $_br_dfield" "gate accepted a defective package"
			else
				_br_pkg_asserted=$((_br_pkg_asserted + 1))
			fi
		done
		[ "$_br_cross_reached" = 0 ] || _br_bad "package refusal before work" "crossing reached despite refusal"
	fi
	[ "$_br_pkg_selected" -gt 0 ] && [ "$_br_pkg_selected" = "$_br_pkg_reached" ] && [ "$_br_pkg_reached" = "$_br_pkg_asserted" ] ||
		_br_bad "package census" "selected=$_br_pkg_selected reached=$_br_pkg_reached asserted=$_br_pkg_asserted"

	# ===== native crossing transport (fake external-resource observations) ====
	# The guarded create->gate->release->settle chronology is proved against a fake
	# docker daemon; this transport tier never certifies installed/native behavior.
	# The real installed-binary RO FIFO crossing is the kernel-conditional tier below.
	mkdir -p "$_br/native" || exit 125
	cat >"$_br/native/cross-drive.sh" <<'EOF'
#!/bin/sh
set -u
mkfifo "$FIFO"
exec 4<>"$FIFO"
printf 'reader-open\n' >>"$RD/seq"
docker create --init=false -i -t=false --entrypoint /usr/local/libexec/boxset/redact "$IMG" \
	-bench-retain native-bootstrap nb1 "$RUN" 0 0 0 0 0 0 0 0 0 0 1 -- /bin/true >/dev/null
exec 5<>"$STDIN_PIPE"
docker start --attach --interactive "$CID" <"$STDIN_PIPE" >"$OUT" 2>"$ERR" 5>&- &
_nrsp=$!
printf 'start\n' >>"$RD/seq"
read -r _nrsig <"$SIGNAL"
printf 'writer-ready %s\n' "$_nrsig" >>"$RD/seq"
rm -f "$FIFO"
printf 'unlink\n' >>"$RD/seq"
printf 'release1:%s\n' "$RUN" >&5
exec 5>&-
printf 'release\n' >>"$RD/seq"
wait "$_nrsp"
_nrst=$(docker wait "$CID")
printf '%s\n' "$_nrst" >"$RD/work-status"
docker cp "$CID:/work" "$DEST"
printf 'cp\n' >>"$RD/seq"
docker rm "$CID"
printf 'rm\n' >>"$RD/seq"
printf 'settle\n' >>"$RD/seq"
EOF
	sed 's/docker start --attach --interactive/docker start --attach/' "$_br/native/cross-drive.sh" >"$_br/native/mut-missing-interactive.sh"
	sed 's/docker start --attach --interactive/docker start/' "$_br/native/cross-drive.sh" >"$_br/native/mut-stdinonce-only.sh"
	awk 'index($0, "rm -f \"$FIFO\"") && !moved { next } /^docker create/ && !moved { print "\trm -f \"$FIFO\""; moved=1 } { print }' \
		"$_br/native/cross-drive.sh" >"$_br/native/mut-premature-removal.sh"
	_br_native_run() { # run DRIVER DIR: 0 when the guarded crossing contract holds
		_nr=$2
		rm -rf "$_nr"
		mkdir -p "$_nr/bin" || return 1
		: >"$_nr/ops"
		mkfifo "$_nr/signal" "$_nr/stdin" || return 1
		cat >"$_nr/container.sh" <<'EOF'
#!/bin/sh
set -u
if [ -p "$FIFO" ] && ( exec 3>"$FIFO" ) 2>/dev/null; then
	printf 'writer-ready\n' >"$SIGNAL"
else
	printf 'wopen-failed\n' >"$SIGNAL"
	head -c 26 >/dev/null
	head -c 1 >/dev/null
	exit 1
fi
rel=$(head -c 26)
extra=$(head -c 1)
if [ "$rel" != "release1:$RUN" ] || [ -n "$extra" ]; then
	printf 'release-failed\n' >"$RD/release"
	exit 1
fi
if [ -e "$FIFO" ]; then
	printf 'nlinked\n' >"$RD/release"
	exit 1
fi
printf 'exec1:%s\n' "$RUN"
printf 'original-workload-output\n'
exit 0
EOF
		cat >"$_nr/bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$RD/ops"
case $1 in
create)
	shift; _init= _tty= _i= _att= _ep=
	while [ $# -gt 0 ]; do
		case $1 in
		--init=*) _init=${1#--init=} ;;
		-i|--interactive) _i=1 ;;
		-t|--tty) _tty=1 ;;
		-a|--attach) _att=1 ;;
		--entrypoint) shift; _ep=$1 ;;
		esac
		shift
	done
	_os=${_i:-0}; _as=${_i:-0}; _so=${_i:-0}
	[ -n "$_att" ] && _as=1
	_ttyw=false; [ -n "$_tty" ] && _ttyw=true
	_asw=false; [ "$_as" = 1 ] && _asw=true
	_osw=false; [ "$_os" = 1 ] && _osw=true
	_sow=false; [ "$_so" = 1 ] && _sow=true
	printf 'init=%s tty=%s attach_stdin=%s open_stdin=%s stdin_once=%s entrypoint=%s\n' \
		"${_init:-true}" "$_ttyw" "$_asw" "$_osw" "$_sow" "$_ep" >"$RD/config"
	printf created >"$RD/state"
	printf '%s\n' "$CID"
	;;
start)
	shift; _i= _att=
	for _a in "$@"; do case $_a in -i|--interactive) _i=1 ;; -a|--attach) _att=1 ;; esac; done
	printf 'start interactive=%s attach=%s\n' "${_i:-0}" "${_att:-0}" >>"$RD/ops"
	if [ "${_i:-0}" = 1 ] && [ "${_att:-0}" = 1 ]; then
		"$RD/container.sh" >"$RD/output" 2>"$RD/cerr"
		_st=$?
	else
		"$RD/container.sh" </dev/null >"$RD/output" 2>"$RD/cerr"
		_st=$?
		cat >/dev/null
	fi
	printf '%s\n' "$_st" >"$RD/exit"
	printf exited >"$RD/state"
	;;
wait) cat "$RD/exit" ;;
cp) printf 'cp\n' >>"$RD/ops"; printf 'copied\n' >"$3" ;;
rm) printf 'rm\n' >>"$RD/ops"; rm -f "$RD/state" ;;
*) exit 1 ;;
esac
EOF
		chmod 0755 "$_nr/container.sh" "$_nr/bin/docker" || return 1
		(
			cd "$_nr" || exit 1
			PATH="$_nr/bin:$PATH"
			RD="$_nr" FIFO="$_nr/fifo" SIGNAL="$_nr/signal" STDIN_PIPE="$_nr/stdin"
			IMG=sha256:$(printf '%064d' 9) CID=$(printf '%064d' 7) RUN=0123456789abcdef
			OUT="$_nr/out" ERR="$_nr/err" DEST="$_nr/dest"
			export PATH RD FIFO SIGNAL STDIN_PIPE IMG CID RUN OUT ERR DEST
			sh "$1"
		) >"$_nr/driver.out" 2>"$_nr/driver.err"
		[ "$(cat "$_nr/config" 2>/dev/null)" = "init=false tty=false attach_stdin=true open_stdin=true stdin_once=true entrypoint=/usr/local/libexec/boxset/redact" ] || return 1
		grep -Fq 'start interactive=1 attach=1' "$_nr/ops" || return 1
		[ "$(cat "$_nr/seq" 2>/dev/null)" = 'reader-open
start
writer-ready writer-ready
unlink
release
cp
rm
settle' ] || return 1
		[ "$(cat "$_nr/output" 2>/dev/null)" = 'exec1:0123456789abcdef
original-workload-output' ] || return 1
		[ "$(cat "$_nr/work-status" 2>/dev/null)" = 0 ] || return 1
		[ "$(cat "$_nr/dest" 2>/dev/null)" = copied ] || return 1
		return 0
	}
	_br_native_green=0 _br_native_red=0
	_br_cross_reached=1
	if _br_native_run "$_br/native/cross-drive.sh" "$_br/native/healthy"; then
		_br_native_green=$((_br_native_green + 1))
	else
		_br_bad "native transport healthy" "seq=$(tr '\n' ' ' <"$_br/native/healthy/seq" 2>/dev/null) out=$(tr '\n' ' ' <"$_br/native/healthy/output" 2>/dev/null) err=$(tr '\n' ' ' <"$_br/native/healthy/driver.err" 2>/dev/null)"
	fi
	for _br_mut in missing-interactive stdinonce-only premature-removal; do
		if _br_native_run "$_br/native/mut-$_br_mut.sh" "$_br/native/mut-$_br_mut"; then
			_br_bad "native mutant $_br_mut" "the intended assertion held on the mutant"
		else
			_br_native_red=$((_br_native_red + 1))
		fi
	done
	[ "$_br_native_green" = 1 ] && [ "$_br_native_red" = 3 ] ||
		_br_bad "native transport census" "green=$_br_native_green red=$_br_native_red"

	# Real native RO FIFO crossing is kernel-conditional (annex:921): the selected
	# custom kernel needs may_open/inode_permission/do_dentry_open source/config/
	# patch/build qualification before a read-only bind may carry a FIFO O_WRONLY
	# open; release equality alone is insufficient. Without qualified correspondence
	# the crossing refuses before workload: no RW fallback, no fabricated crossing.
	printf 'BENCH-RETENTION-NATIVE-REAL-NOT-RUN kernel=%s selected=7.2.11-tkg-eevdf seam=ro-bind-fifo-wopen qualification=may_open/inode_permission/do_dentry_open-source/config/patch/build status=unqualified\n' \
		"$(uname -r)"
	if [ "$_br_pkg_selected" -gt 0 ] && [ "$_br_pkg_selected" = "$_br_pkg_asserted" ]; then
		printf 'BENCH-RETENTION-PACKAGE-PASS selected=%s reached=%s asserted=%s skips=0 image=%s\n' \
			"$_br_pkg_selected" "$_br_pkg_reached" "$_br_pkg_asserted" "${_br_wimg:-none}"
	fi
	if [ "$_br_native_green" = 1 ] && [ "$_br_native_red" = 3 ]; then
		printf 'BENCH-RETENTION-NATIVE-TRANSPORT-PASS cases=4 green=%s red=%s\n' "$_br_native_green" "$_br_native_red"
	fi
	# Library native-stage cohort: the identity-bound provider tests and the
	# sole-retainer consumption test run in this same HOST arm. Their markers
	# print only when every named test passes here.
	_ls_ok=0
	if command -v go >/dev/null 2>&1; then
		(cd "$SRC" && CGO_ENABLED=0 go test -count=1 -timeout 600s -v ./bench/internal/benchprofile ./bench/effects -run 'TestLibraryStage|TestLibraryProtocol|TestLibraryProfile|TestLibraryArtifact') >"$_br/library.log" 2>&1
		_ls_st=$?
		_ls_ok=1
		[ "$_ls_st" = 0 ] || _ls_ok=0
		for _ls_name in TestLibraryStageCLI TestLibraryStageBranches TestLibraryStageAdapter TestLibraryProtocol TestLibraryProfile TestLibraryArtifact; do
			grep -Fq -- "--- PASS: $_ls_name " "$_br/library.log" || _ls_ok=0
		done
		grep -Fq 'LIBRARY-PROFILE-PASS' "$_br/library.log" || _ls_ok=0
		(cd "$SRC" && CGO_ENABLED=0 go test -count=1 -timeout 600s -v ./deploy/dev/redact -run '^TestLibraryRetention$') >"$_br/library-retention.log" 2>&1
		_ls_st=$?
		{ [ "$_ls_st" = 0 ] && grep -Fq -- '--- PASS: TestLibraryRetention' "$_br/library-retention.log"; } || _ls_ok=0
	else
		_ls_ok=0
	fi
	[ "$_ls_ok" = 1 ] || _br_bad "library cohort" "go provider/retainer tests did not all pass"
	# Anime baseline3 cohort: the sole-retainer map test transports each leaf
	# through the canonical envelope/event/terminal and proves cleanup
	# survival per leaf. Its marker prints only when that test passes here.
	_an_ok=0
	if command -v go >/dev/null 2>&1; then
		(cd "$SRC" && CGO_ENABLED=0 go test -count=1 -timeout 600s -v ./deploy/dev/redact -run '^TestAnimeBaselineRetentionMap$') >"$_br/anime-retention.log" 2>&1
		_an_st=$?
		_an_ok=1
		[ "$_an_st" = 0 ] || _an_ok=0
		grep -Fq -- '--- PASS: TestAnimeBaselineRetentionMap' "$_br/anime-retention.log" || _an_ok=0
		grep -Fq 'ANIME-RETENTION-MAP-PASS leaves=18 missing=0 extra=0 duplicates=0' "$_br/anime-retention.log" || _an_ok=0
		grep -Fq 'ANIME-RETENTION-TRANSPORT leaves=18 transported=18 removal_success=18 removal_failure=18 cleanup_refusal=18 alias_rejected=1 unreached=0' "$_br/anime-retention.log" || _an_ok=0
	fi
	[ "$_an_ok" = 1 ] || _br_bad "anime baseline cohort" "go retainer map test did not pass"
	if [ "$_br_fail" != 0 ]; then
		printf 'BENCH-RETENTION-FAIL failed=%s leaves=%s shell=%s host=%s child=%s missing=%s extra=%s duplicates=%s library=%s wanted=%s\n' \
			"$_br_fail" "$_br_leaves" "$_br_shell" "$_br_host" "$_br_child" "$_br_missing" "$_br_extra" "$_br_dup" "${_br_lr:-0}" "${_br_wanted:-0}" >&2
		exit 1
	fi
	# The legacy line labels the declared historical corpus; faults is the honest
	# reached current count, never the fabricated full-corpus reach.
	_br_leaves_line=$(printf 'BENCH-RETENTION-LEAVES-PASS leaves=%s faults=%s host=%s child=%s missing=0 extra=0 duplicates=%s collisions_rejected=%s pre_boundary=%s library=%s wanted=%s' \
		"$_br_shell" "$_br_reached" "$_br_host" "$_br_child" "$_br_dup" "$_br_collisions" "$_br_preboundary" "${_br_lr:-0}" "${_br_wanted:-0}")
	case "$_br_leaves_line" in
	*'child=95 missing=0 extra=0'*'pre_boundary=4 library=30 wanted=45') ;;
	*) printf 'BENCH-RETENTION-FAIL leaves-format %s\n' "$_br_leaves_line" >&2; exit 1 ;;
	esac
	grep -Eq 'child=95 missing=0 extra=0.*pre_boundary=4.*library=30.*wanted=45' <<EOF || { printf 'BENCH-RETENTION-FAIL leaves-format-regex\n' >&2; exit 1; }
$_br_leaves_line
EOF
	printf '%s\n' "$_br_leaves_line"
	printf 'BENCH-RETENTION-CURRENT-PASS inherited_shell=%s inherited_host=%s child=%s retired_acquisition=%s missing=%s extra=%s\n' \
		"$_br_reached" "$((_br_host - _br_retired_n))" "$_br_child" "$_br_retired_ok" "$_br_missing_cur" "$_br_extra_cur"
	if [ "$_ls_ok" = 1 ]; then
		printf 'LIBRARY-STAGE-HOST-PASS bc_lr=%s documented_unreachable=3\n' "${_br_lr:-0}"
		printf 'LIBRARY-RETENTION-PASS bc_lr=%s\n' "${_br_lr:-0}"
	fi
	if [ "$_an_ok" = 1 ]; then
		printf 'ANIME-BASELINE-HOST-PASS leaves=%s transported=3 removal_success=3 removal_failure=3 cleanup_refusal=3 missing=%s extra=%s duplicates=%s unreached=0 alias_rejected=1\n' "${_br_anime:-0}" "${_br_anime_missing:-1}" "${_br_anime_extra:-1}" "${_br_anime_dup:-1}"
	fi
	printf 'BENCH-RETENTION-PASS producer-faults=%s shell=%s\n' "$_br_reached" "$_br_reached"
	exit 0
}

# The --bench preflight calls bench_proc_ok before any container exists; a
# definition below that call dies `bench_proc_ok: not found` and exits 125, so
# every benchmark invocation is lost. The order check reddens exactly that, and
# the extracted proof is exercised against a stubbed whole-machine /proc.
preflight_self_check() {
	_runner=$SRC/scripts/dev-run.sh
	_def=$(grep -n '^bench_proc_ok() {$' "$_runner" | cut -d: -f1)
	_call=$(grep -n '^[[:blank:]]*bench_proc_ok || die .bench_invalid side=proc.$' "$_runner" | head -n 1 | cut -d: -f1)
	expect "classifier self-check preflight: bench_proc_ok is defined before the --bench preflight calls it" \
		"$(if [ -n "$_def" ] && [ -n "$_call" ] && [ "$_def" -lt "$_call" ]; then printf ordered; fi)" ordered
	sed -n '/^bench_proc_ok() {$/,/^}$/p' "$_runner" >"$TMP/proc-ok.sh" || return
	[ -s "$TMP/proc-ok.sh" ] || {
		fail "classifier self-check preflight" "bench_proc_ok could not be extracted"
		return
	}
	_pre=$TMP/preflight-proc
	rm -rf "$_pre"
	mkdir -p "$_pre/self" || return
	printf '0 0 0:0 / /proc rw - proc proc rw\n' >"$_pre/self/mountinfo"
	_ok=$( (PROCROOT=$_pre RET_PROTECT=0 BENCH_OBS_ACTIVE=0; . "$TMP/proc-ok.sh"; bench_proc_ok pre; printf '%s' "$?") )
	expect "classifier self-check preflight: the proc proof accepts one whole-machine view" "$_ok" 0
	printf '0 0 0:0 / /proc rw - proc proc hidepid=2\n' >"$_pre/self/mountinfo"
	_bad=$( (PROCROOT=$_pre RET_PROTECT=0 BENCH_OBS_ACTIVE=0; . "$TMP/proc-ok.sh"; bench_proc_ok pre; printf '%s' "$?") )
	expect "classifier self-check preflight: the proc proof refuses a hidden view" "$_bad" 4
}

# The overlap scan reads the effective cpuset of the cgroup a thread names. A real
# cgroup v2 path is a path, never a CPU list: validating the path reddened every
# live task. The scan runs here over synthetic /proc and /sys trees.
overlap_self_check() {
	_ovs=$TMP/overlap
	rm -rf "$_ovs"
	mkdir -p "$_ovs/proc/self" "$_ovs/proc/1000/task/1000" "$_ovs/proc/7002/task/7002" \
		"$_ovs/sys/fs/cgroup/system.slice/docker-abc.scope" "$_ovs/sys/fs/cgroup/system.slice/bad.scope" "$_ovs/f" || {
		fail "overlap fixture setup" "sandbox"
		return 1
	}
	cleanup_extract "$TMP/overlap-functions.sh" "$SRC/scripts/dev-run.sh" \
		bench_overlap bench_overlap_emit bench_diag_ok bench_obs_line || {
		fail "overlap fixture setup" "extraction"
		return 1
	}
	printf '123 (sh) S 424242 2 3 4 5\n' >"$_ovs/proc/self/stat"
	printf 'Tgid:\t1000\nPPid:\t1\nState:\tS\nVmSize:\t1024 kB\nCpus_allowed_list:\t4\n' >"$_ovs/proc/1000/task/1000/status"
	printf 'Tgid:\t%s\nPPid:\t0\nState:\tS\nVmSize:\t1024 kB\nCpus_allowed_list:\t0\n' "$$" >"$_ovs/proc/7002/task/7002/status"
	printf '0-3\n' >"$_ovs/sys/fs/cgroup/system.slice/docker-abc.scope/cpuset.cpus.effective"
	printf '0-3,x\n' >"$_ovs/sys/fs/cgroup/system.slice/bad.scope/cpuset.cpus.effective"
	# _ov_run CGROUP: the scan with thread 7002 in CGROUP, as "<status>|<aggregate>|<shape leaves>".
	_ov_run() {
		: >"$_ovs/leaves"
		printf '%s\n' "$1" >"$_ovs/proc/7002/task/7002/cgroup"
		(
			# The scan owns _ov/_ovo/_orc: the fixture keeps its own underscore names.
			T=$_ovs PROCROOT=$_ovs/proc SYSROOT=$_ovs/sys BENCHLIST=0 TOPO_SIBLIST= CID=
			BENCH_OBS_STAGE=before BENCH_OBS_ACTIVE=1
			export T PROCROOT SYSROOT BENCHLIST TOPO_SIBLIST CID BENCH_OBS_STAGE
			. "$TMP/overlap-functions.sh"
			bench_leaf() { bench_obs_line "$1"; printf '%s\n' "$1" >>"$_ovs/leaves"; }
			bench_ineligible() { bench_obs_line "$1"; printf '%s\n' "$1" >>"$_ovs/leaves"; }
			_ov_out=$(bench_overlap) && _ov_rc=0 || _ov_rc=$?
			printf '%s|%s|%s\n' "$_ov_rc" "$_ov_out" \
				"$(grep 'shape$' "$_ovs/leaves" | LC_ALL=C sort | tr '\n' ' ')"
		) 2>"$_ovs/stderr"
	}
	expect "overlap self-check: a real cgroup v2 path counts the thread its cpuset contains" \
		"$(_ov_run '0::/system.slice/docker-abc.scope')" "0|1 0 2 0|"
	expect "overlap self-check: malformed cpuset content still reddens shape" \
		"$(_ov_run '0::/system.slice/bad.scope')" \
		"1||BD-CGROUP:before:effective_cpuset:read:ancestor_value:shape BD-CGROUP:before:thread_cgroup:read:cpuset_membership:shape "
	expect "overlap self-check: both distinct failure lines appear once" \
		"$(cat "$_ovs/stderr")" "$(printf '%s\n' \
			'dev-run: bench_obs stage=before branch=effective_cpuset_read_ancestor_value_shape' \
			'dev-run: bench_obs stage=before branch=thread_cgroup_read_cpuset_membership_shape')"
	expect "overlap self-check: no duplicate or raw diagnostic lines" \
		"$(wc -l <"$_ovs/stderr" | tr -d ' ')" 2
}

# workimage_exec_rule FILE: 1 when FILE's data-tree hardening sets the depth-three samples/*.bin files to 0555
# after the 0444 rule and inside that same RUN.
workimage_exec_rule() {
	_wi_444=$(grep -nF -- 'find /src/docs/spikes/data -mindepth 1 -type f -exec chmod 0444 {} +' "$1" | cut -d: -f1)
	_wi_bin=$(grep -nF -- "find /src/docs/spikes/data -mindepth 3 -maxdepth 3 -type f -path '*/samples/*.bin' -exec chmod 0555 {} +" "$1" | cut -d: -f1)
	[ -n "$_wi_444" ] && [ -n "$_wi_bin" ] && [ "$_wi_bin" -gt "$_wi_444" ] || return 1
	[ "$(sed -n "${_wi_444},${_wi_bin}p" "$1" | grep -c '^RUN ')" = 0 ]
}
# workimage_data_owner FILE: 1 when the work stage leaves the data tree and every ancestor the judge proves
# (up to /src) owned by root:root, with every mode rule unchanged: ancestors 1777, data directories 0555,
# files 0444 and the prepared samples/*.bin 0555. The judge's NewImage uses uid 0.
workimage_data_owner() {
	_wo_anc=$(grep -cF -- 'chown root:root "$d"; chmod 1777 "$d"' "$1")
	_wo_tree=$(grep -cF -- 'find /src/docs/spikes/data -mindepth 1 -exec chown -h root:root {} +' "$1")
	_wo_dir=$(grep -cF -- 'find /src/docs/spikes/data -mindepth 1 -type d -exec chmod 0555 {} +' "$1")
	_wo_file=$(grep -cF -- 'find /src/docs/spikes/data -mindepth 1 -type f -exec chmod 0444 {} +' "$1")
	_wo_bin=$(grep -cF -- "find /src/docs/spikes/data -mindepth 3 -maxdepth 3 -type f -path '*/samples/*.bin' -exec chmod 0555 {} +" "$1")
	[ "$_wo_anc" = 1 ] && [ "$_wo_tree" = 1 ] && [ "$_wo_dir" = 1 ] && [ "$_wo_file" = 1 ] && [ "$_wo_bin" = 1 ]
}
workimage_self_check() {
	_wi_df=$SRC/deploy/dev/Dockerfile
	expect "classifier self-check work image: the prepared samples/*.bin rule follows the data-tree 0444 rule in the same RUN" "$(workimage_exec_rule "$_wi_df" && printf ordered || printf missing)" ordered
	grep -vF -- '*/samples/*.bin' "$_wi_df" >"$TMP/workimage.removed"
	expect "classifier self-check work image: removing the rule reddens the control" "$(workimage_exec_rule "$TMP/workimage.removed" && printf ordered || printf missing)" missing
	awk '/samples\/\*\.bin/ && /chmod 0555/ { held = $0; next } /chmod 0444/ && !moved { print held; moved = 1 } { print }' "$_wi_df" >"$TMP/workimage.reordered"
	expect "classifier self-check work image: moving the rule before the 0444 rule reddens the control" "$(workimage_exec_rule "$TMP/workimage.reordered" && printf ordered || printf missing)" missing
	expect "classifier self-check work image: the data tree and its ancestors are owned by root with the modes unchanged" "$(workimage_data_owner "$_wi_df" && printf owned || printf missing)" owned
	cp "$_wi_df" "$TMP/workimage.boxset-owned" || return
	mutate_file "$TMP/workimage.boxset-owned" 'find /src/docs/spikes/data -mindepth 1 -exec chown -h root:root {} +' 'find /src/docs/spikes/data -mindepth 1 -exec chown -h boxset:boxset {} +' || return
	expect "classifier self-check work image: a boxset-owned data copy reddens the owner control" "$(workimage_data_owner "$TMP/workimage.boxset-owned" && printf owned || printf missing)" missing
	cp "$_wi_df" "$TMP/workimage.boxset-ancestor" || return
	mutate_file "$TMP/workimage.boxset-ancestor" 'chown root:root "$d"; chmod 1777 "$d"' 'chown boxset:boxset "$d"; chmod 1777 "$d"' || return
	expect "classifier self-check work image: a boxset-owned ancestor copy reddens the owner control" "$(workimage_data_owner "$TMP/workimage.boxset-ancestor" && printf owned || printf missing)" missing
	cp "$_wi_df" "$TMP/workimage.writable" || return
	mutate_file "$TMP/workimage.writable" 'find /src/docs/spikes/data -mindepth 1 -type f -exec chmod 0444 {} +' 'find /src/docs/spikes/data -mindepth 1 -type f -exec chmod 0644 {} +' || return
	expect "classifier self-check work image: a writable record copy reddens the mode control" "$(workimage_data_owner "$TMP/workimage.writable" && printf owned || printf missing)" missing
}

# The frozen --bench image and the prepared-directory bind. The runner's own seams are extracted and driven by a
# fake docker that records every call, so a frozen id is proved to skip the build, a frozen id this daemon does not
# hold is proved to be the bench image refusal, and the prepared directory is proved to reach the container
# read-only and to be counted by the mount readback as its own entry.
benchimage_docker() { # DIR: a fake docker that records calls, resolves or builds an id, creates a container and shows mounts
	mkdir -p "$1/bin" || return 1
	cat >"$1/bin/docker" <<'EOF' || return 1
#!/bin/sh
printf '%s\n' "$*" >>"$FD/ops"
case $1 in
image)
	[ "$2" = inspect ] || exit 1
	shift 2
	_id=
	for _a in "$@"; do case $_a in sha256:*) _id=$_a ;; esac; done
	[ ! -e "$FD/no-image" ] || exit 1
	printf '%s\n' "$_id"
	;;
build)
	while [ $# -gt 0 ]; do
		[ "$1" != --iidfile ] || printf 'sha256:%064d\n' 0 >"$2"
		shift
	done
	;;
create)
	printf '%064d\n' 7
	;;
inspect)
	case $3 in
	*'.Mounts'*) cat "$FD/mounts" ;;
	*'.State.Pid'*) printf '0 false\n' ;;
	*) exit 1 ;;
	esac
	;;
*) exit 1 ;;
esac
EOF
	printf '#!/bin/sh\ncat >/dev/null\n' >"$1/bin/redact" || return 1
	chmod 0755 "$1/bin/docker" "$1/bin/redact"
}
a_frozen_image() { # RUNNER: a set BOXSET_CLOSURE_IMAGE is resolved to its immutable id and no build runs
	_af=$TMP/frozen
	rm -rf "$_af"
	benchimage_docker "$_af" || { OBS="fake docker setup failed"; return 1; }
	mkdir -p "$_af/t" || { OBS="scratch setup failed"; return 1; }
	: >"$_af/ops"
	(
		PATH=$_af/bin:$PATH T=$_af/t R=$_af/bin/redact FD=$_af
		BENCHIMAGE=$FROZEN_IMAGE IMG=
		export PATH T R FD BENCHIMAGE IMG
		cleanup_extract "$_af/fns.sh" "$1" work_image resolve_image die || exit 1
		. "$_af/fns.sh"
		resolve_image
		_af_s=$?
		printf '%s|%s|%s\n' "$_af_s" "$IMG" "$(grep -c '^build' "$FD/ops")"
	) >"$_af/out" 2>"$_af/err"
	OBS="status '$(cat "$_af/out")' stderr '$(head -c 120 "$_af/err" | tr '\n' ' ')'"
	reached
	[ "$(cat "$_af/out")" = "0|$FROZEN_IMAGE|0" ] &&
		grep -Fq "image inspect --format {{.Id}} $FROZEN_IMAGE" "$_af/ops"
}
a_missing_image() { # RUNNER: a frozen id this daemon does not hold is bench_invalid side=image and no build runs
	_am=$TMP/missing-image
	rm -rf "$_am"
	benchimage_docker "$_am" || { OBS="fake docker setup failed"; return 1; }
	mkdir -p "$_am/t" || { OBS="scratch setup failed"; return 1; }
	: >"$_am/ops"
	: >"$_am/no-image"
	(
		PATH=$_am/bin:$PATH T=$_am/t R=$_am/bin/redact FD=$_am
		BENCHIMAGE=$FROZEN_IMAGE IMG=
		export PATH T R FD BENCHIMAGE IMG
		cleanup_extract "$_am/fns.sh" "$1" work_image resolve_image die || exit 1
		. "$_am/fns.sh"
		resolve_image
		printf 'no refusal\n'
	) >"$_am/out" 2>"$_am/err"
	_st=$?
	OBS="status $_st, stdout '$(cat "$_am/out")', stderr '$(head -c 120 "$_am/err" | tr '\n' ' ')'"
	reached
	[ "$_st" = 125 ] && [ ! -s "$_am/out" ] &&
		grep -Fxq 'dev-run: bench_invalid side=image' "$_am/err" &&
		[ "$(grep -c '^build' "$_am/ops")" = 0 ]
}
a_benchimage_shape() { # RUNNER: a tagged BOXSET_CLOSURE_IMAGE is refused as bench_invalid side=image before Docker
	rrx "$TMP/inputroot" env BOXSET_CLOSURE_IMAGE=boxset-closure:latest "$1" \
		--bench 0 --write docs/spikes/data/bench-20260101T000010Z/samples -- true
	OBS="status $RS, $(head -c 120 "$TMP/rerr" | tr '\n' ' ')"
	[ "$RS" = 125 ] && grep -Eq 'dev-run: bench_(invalid|unavailable)' "$TMP/rerr" && reached
	[ "$RS" = 125 ] && grep -Fxq 'dev-run: bench_invalid side=image' "$TMP/rerr" &&
		! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"
}
benchimage_self_check() {
	FROZEN_IMAGE=sha256:$(printf '%064d' 1)
	mkdir -p "$TMP/inputroot/docs/spikes/data/bench-20260101T000010Z" || {
		fail "bench image fixture setup" "input root"
		return
	}
	holds "classifier self-check frozen image: a set BOXSET_CLOSURE_IMAGE is resolved to its immutable id and no build runs" a_frozen_image "$SRC/scripts/dev-run.sh"
	variant mut-frozen-image 'if [ -n "${BENCHIMAGE:-}" ]; then' 'if false; then'
	redgreen "classifier self-check frozen image: the frozen branch is what skips the build" a_frozen_image "$MUT/mut-frozen-image.sh" "$SRC/scripts/dev-run.sh"
	holds "classifier self-check frozen image: an id this daemon does not hold is bench_invalid side=image and no build runs" a_missing_image "$SRC/scripts/dev-run.sh"
	_img_refused() { # NAME: the last rrx stopped before Docker as bench_invalid side=image
		if [ "$RS" = 125 ] && grep -Fxq 'dev-run: bench_invalid side=image' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
			pass "$1"
		else
			fail "$1" "status $RS, $(head -c 200 "$TMP/rerr" | tr '\n' ' ')"
		fi
	}
	for _bad in boxset-closure:latest sha256:abc "sha256:$(printf '%064d' 0 | tr 0 A)" "sha256:$(printf '%063d' 0)g"; do
		rrx "$TMP/inputroot" env "BOXSET_CLOSURE_IMAGE=$_bad" "$SRC/scripts/dev-run.sh" \
			--bench 0 --write docs/spikes/data/bench-20260101T000010Z/samples -- true
		_img_refused "classifier self-check frozen image: '$_bad' is refused as bench_invalid side=image before Docker"
	done
	holds "classifier self-check frozen image: the image shape is what refuses a tagged value" a_benchimage_shape "$SRC/scripts/dev-run.sh"
	variant mut-benchimage-shape 'BENCHIMAGE=${BOXSET_CLOSURE_IMAGE:-}' 'BENCHIMAGE='
	redgreen "classifier self-check frozen image: the id shape is refused, not carried to the configuration stage" a_benchimage_shape "$MUT/mut-benchimage-shape.sh" "$SRC/scripts/dev-run.sh"
}

# The prepared-directory bind: PATH must be one existing prepared run directory, it is recorded as the absolute
# bind source, the created container carries it read-only at /src/PATH, and the mount readback counts it as its
# own entry. Every other value is the pre-Docker side=input refusal.
BI_P=docs/spikes/data/bench-20260101T000010Z
a_input_path() { # RUNNER: the prepared directory is accepted and recorded as its absolute bind source
	_ap=$TMP/inputpath
	(
		cd "$TMP/inputroot" || exit 1
		cleanup_extract "$_ap-fns.sh" "$1" bench_input_path || exit 1
		. "$_ap-fns.sh"
		bench_input_path "$BI_P" || exit 2
		printf '%s\n' "$INSRC"
	)
}
a_input_bind() { # RUNNER: the created container learns the read-only prepared-directory bind at /src/PATH
	_ab=$TMP/inputbind
	rm -rf "$_ab"
	benchimage_docker "$_ab" || { OBS="fake docker setup failed"; return 1; }
	mkdir -p "$_ab/t" || { OBS="scratch setup failed"; return 1; }
	: >"$_ab/t/lit"
	_ab_runner=$1
	_ab_insrc=$(CDPATH= cd -- "$TMP/inputroot" && pwd -P)/$BI_P
	_ab_run() { # HAVE_INPUT: the create argv of one container with that input mode
		: >"$_ab/ops"
		(
			PATH=$_ab/bin:$PATH T=$_ab/t FD=$_ab
			HAVE_BENCH=1 HAVE_BENCHDATA=0 HAVE_BENCHINPUT=$1
			BENCHCFG=/cfg WORKSRC=/work INSRC=$_ab_insrc BENCHINPUT=$BI_P
			BENCHCG= BENCHCPU=0 RUNID=0123456789abcdef IMG=sha256:$(printf '%064d' 2) CTR=boxset-dev-run-0123456789abcdef
			export PATH T FD HAVE_BENCH HAVE_BENCHDATA HAVE_BENCHINPUT BENCHCFG WORKSRC INSRC BENCHINPUT BENCHCG BENCHCPU RUNID IMG CTR
			cleanup_extract "$_ab/fns.sh" "$_ab_runner" create_ctr || exit 1
			. "$_ab/fns.sh"
			create_ctr /bin/true || exit 2
		) >/dev/null 2>"$_ab/err"
	}
	OBS=
	_ab_run 1
	_ab_s=$?
	[ "$_ab_s" = 0 ] &&
		grep -Fq -- "--mount type=bind,source=$_ab_insrc,target=/src/$BI_P,readonly" "$_ab/ops" ||
		OBS="$OBS [input create status $_ab_s: $(head -c 120 "$_ab/err" | tr '\n' ' ')]"
	[ "$_ab_s" = 0 ] && grep -Fq -- "/bench-data" "$_ab/ops" && OBS="$OBS [input create carried a work bind]"
	_ab_run 0
	_ab_s=$?
	[ "$_ab_s" = 0 ] && ! grep -Fq -- "/src/$BI_P" "$_ab/ops" || OBS="$OBS [plain create status $_ab_s]"
	reached
	[ -z "$OBS" ] && [ "$_ab_s" = 0 ]
}
a_input_mounts() { # RUNNER: the mount readback records the prepared-directory bind as its own read-only entry
	_amf=$TMP/inputmounts
	rm -rf "$_amf"
	benchimage_docker "$_amf" || { OBS="fake docker setup failed"; return 1; }
	mkdir -p "$_amf/t" || { OBS="scratch setup failed"; return 1; }
	cleanup_extract "$_amf/fns.sh" "$1" bench_mounts || { OBS="extraction failed"; return 1; }
	_amf_insrc=$(CDPATH= cd -- "$TMP/inputroot" && pwd -P)/$BI_P
	OBS=
	_amf_ok=1
	_amf_row() { # NAME DATA INPUT MOUNTS WANT
		printf '%s' "$4" >"$_amf/mounts" || return 1
		_got=$(
			PATH=$_amf/bin:$PATH FD=$_amf CTR=boxset-dev-run-0123456789abcdef
			BENCHCFG=/cfg WORKSRC=/work INSRC=$_amf_insrc BENCHINPUT=$BI_P
			HAVE_BENCH=1 HAVE_BENCHDATA=$2 HAVE_BENCHINPUT=$3
			export PATH FD CTR BENCHCFG WORKSRC INSRC BENCHINPUT HAVE_BENCH HAVE_BENCHDATA HAVE_BENCHINPUT
			. "$_amf/fns.sh"
			bench_ineligible() { :; }
			bench_retain_fault() { :; }
			bench_mounts prepare >/dev/null 2>&1 || exit 1
			printf '%s:%s\n' "$DMNT" "$MOUNT_RW"
		)
		case $_got in "$5") ;; *) OBS="$OBS [$1: want $5, got $_got]"; _amf_ok=0 ;; esac
	}
	_ro="bind /cfg /config false
bind $_amf_insrc /src/$BI_P false
"
	_amf_row "prepared bind counted" 0 1 "$_ro" 1:0
	_amf_row "prepared bind at another destination" 0 1 "bind /cfg /config false
bind $_amf_insrc /src/docs/spikes/data/bench-20260101T000020Z false
" 0:0
	_amf_row "prepared bind mounted writable" 0 1 "bind /cfg /config false
bind $_amf_insrc /src/$BI_P true
" 0:0
	_amf_row "prepared bind beside the work bind" 1 1 "bind /cfg /config false
bind /work /bench-data true
bind $_amf_insrc /src/$BI_P false
" 1:1
	_amf_row "no prepared bind" 1 0 "bind /cfg /config false
bind /work /bench-data true
" 1:1
	_amf_row "bench without a prepared bind" 0 0 "bind /cfg /config false
" 1:0
	reached
	[ "$_amf_ok" = 1 ]
}
benchinput_self_check() {
	mkdir -p "$TMP/inputroot/$BI_P" || {
		fail "bench input fixture setup" "sandbox"
		return
	}
	expect "classifier self-check bench input: the prepared directory is accepted and recorded as its absolute path" \
		"$(a_input_path "$SRC/scripts/dev-run.sh")" "$(CDPATH= cd -- "$TMP/inputroot" && pwd -P)/$BI_P"
	_in_refused() { # NAME: the last rrx stopped before Docker as bench_invalid side=input
		if [ "$RS" = 125 ] && grep -Fxq 'dev-run: bench_invalid side=input' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
			pass "$1"
		else
			fail "$1" "status $RS, $(head -c 200 "$TMP/rerr" | tr '\n' ' ')"
		fi
	}
	for _bad in /tmp/prepared "$BI_P/../bench-20260101T000010Z" "$BI_P/samples" docs/spikes/data/bench-20260101T000099Z; do
		rrx "$TMP/inputroot" "$SRC/scripts/dev-run.sh" --bench 0 \
			--write docs/spikes/data/bench-20260101T000010Z/samples --bench-input "$_bad" -- true
		_in_refused "classifier self-check bench input: '$_bad' is refused as bench_invalid side=input before Docker"
	done
	ln -s "$TMP/inputroot/$BI_P" "$TMP/inputroot/docs/spikes/data/bench-20260101T000020Z" || { fail "bench input fixture setup" "leaf link"; return; }
	rrx "$TMP/inputroot" "$SRC/scripts/dev-run.sh" --bench 0 \
		--write docs/spikes/data/bench-20260101T000010Z/samples --bench-input docs/spikes/data/bench-20260101T000020Z -- true
	_in_refused "classifier self-check bench input: a linked prepared directory is refused as side=input"
	rm -f "$TMP/inputroot/docs/spikes/data/bench-20260101T000020Z" || { fail "bench input fixture setup" "leaf link removal"; return; }
	mkdir -p "$TMP/linkreal/spikes/data/bench-20260101T000010Z" "$TMP/linkroot/docs" || { fail "bench input fixture setup" "ancestor link"; return; }
	ln -s "$TMP/linkreal/spikes" "$TMP/linkroot/docs/spikes" || { fail "bench input fixture setup" "ancestor link"; return; }
	rrx "$TMP/linkroot" "$SRC/scripts/dev-run.sh" --bench 0 \
		--write docs/spikes/data/bench-20260101T000030Z/samples --bench-input "$BI_P" -- true
	_in_refused "classifier self-check bench input: a linked ancestor of the prepared directory is refused as side=input"
	rrx "$TMP/inputroot" "$SRC/scripts/dev-run.sh" --bench-input "$BI_P" -- true
	_in_refused "classifier self-check bench input: --bench-input without --bench is refused as side=input"
	rrx "$TMP/inputroot" "$SRC/scripts/dev-run.sh" --bench 0 \
		--write docs/spikes/data/bench-20260101T000010Z/samples --bench-input "$BI_P" --bench-input "$BI_P" -- true
	_in_refused "classifier self-check bench input: a repeated --bench-input is refused as side=input"
	holds "classifier self-check bench input: the create learns the read-only bind and no other mount" a_input_bind "$SRC/scripts/dev-run.sh"
	variant mut-input-bind '[ "$HAVE_BENCHINPUT" = 0 ] || _mnt_in="type=bind,source=$INSRC,target=/src/$BENCHINPUT,readonly"' ':'
	redgreen "classifier self-check bench input: the prepared bind is what the create carries" a_input_bind "$MUT/mut-input-bind.sh" "$SRC/scripts/dev-run.sh"
	holds "classifier self-check bench input: the mount readback counts the prepared bind as its own read-only entry" a_input_mounts "$SRC/scripts/dev-run.sh"
	variant mut-input-mounts '"bind $INSRC /src/$BENCHINPUT false") _in=$((_in + 1)) ;;' '"bind $INSRC /src/$BENCHINPUT false") : ;;'
	redgreen "classifier self-check bench input: the mount readback's own case is what counts the prepared bind" a_input_mounts "$MUT/mut-input-mounts.sh" "$SRC/scripts/dev-run.sh"
}

# The observation's whole-machine bound is re-read, not assumed: the kernel's task total is read after the scan, so a busy
# machine's thread churn can leave one reading short of the bound with no task masked. The real bench_obs — and the real
# bench_must that publishes through it — is extracted and driven with a fake date, a fake awk and a fake scan whose thread
# count is short for the first OBS_SHORT readings, so the readings a shortfall buys are observed, not guessed. The bound is
# a gross-failure check, not a measurement: the scan counts every readable thread status against the kernel's
# all-task total (kernel threads included), so an exact 97% window publishes; one task below the floor at every
# reading spends all five scans and reddens the bounds leaf.
obs_fns() { # OUT RUNNER: the real bench_obs, bench_must and die in OUT from RUNNER, status 1 when one could not be extracted
	cleanup_extract "$1" "$2" bench_obs die bench_leaf || return 1
	sed -n '/^	bench_must() {$/,/^	}$/p' "$2" >>"$1" || return 1
	grep -q 'die bench_evidence_failed' "$1"
}
obs_fixture() { # DIR SHORT [SCAN [FNS [TOTAL [RECOVER [DIRTY]]]]]: real observation status and scan proofs
	_ob=$1
	_obfns=${4:-$TMP/obs-fns.sh}
	rm -rf "$_ob"
	mkdir -p "$_ob/bin" "$_ob/f" || return 1
	: >"$_ob/leaf" || return 1
	cat >"$_ob/bin/date" <<'DATE'
#!/bin/sh
printf '%s\n' 1700000000
DATE
	cat >"$_ob/bin/awk" <<'AWK'
#!/bin/sh
case $* in
*'split($4'*) printf '%s\n' "$OBS_TOTAL" ;;
*/proc/loadavg*) printf '%s\n' 1200 ;;
*/proc/meminfo*) printf '%s\n' 8192 ;;
*pswpin*) printf '%s\n' 0 ;;
*pswpout*) printf '%s\n' 0 ;;
*) exit 1 ;;
esac
AWK
	cat >"$_ob/scan" <<'SCAN'
#!/bin/sh
if [ -n "$OBS_SCAN" ]; then printf '%s\n' "0 0 $OBS_SCAN 0"; exit 0; fi
_n=$(($(cat "$OBS_DIR/scans" 2>/dev/null || printf 0) + 1))
printf '%s\n' "$_n" >"$OBS_DIR/scans" || exit 1
if [ "$_n" -le "${OBS_DIRTY:-0}" ]; then printf '%s\n' '1 1 100 0'; exit 0; fi
if [ "$_n" -le "$OBS_SHORT" ]; then printf '%s\n' '0 0 100 0'; else printf '%s\n' "0 0 $OBS_RECOVER 0"; fi
SCAN
	chmod +x "$_ob/bin/date" "$_ob/bin/awk" "$_ob/scan" || return 1
	(
		PATH=$_ob/bin:$PATH
		export PATH
		OBS_DIR=$_ob OBS_SHORT=$2 OBS_SCAN=${3:-} OBS_TOTAL=${5:-1020} OBS_RECOVER=${6:-1000} OBS_DIRTY=${7:-0}
		export OBS_DIR OBS_SHORT OBS_SCAN OBS_TOTAL OBS_RECOVER OBS_DIRTY
		. "$_obfns" || exit 200
		# The leaf the bound reddens is recorded here: the real recorder needs a retained artifact.
		bench_leaf() { printf '%s\n' "$1" >>"$OBS_DIR/leaf"; }
		bench_proc_ok() { printf 'o\n' >>"$OBS_DIR/proc"; }
		# The real overlap retains its ineligible leaf before returning the
		# aggregate; the observation's sticky refusal is what must follow.
		bench_overlap() {
			_o=$("$_ob/scan") || return 1
			set -- $_o
			if [ "$1" -gt 0 ] || [ "$2" -gt 0 ] || [ "$4" -gt 0 ]; then
				printf '%s\n' "BD-AFFINITY:$BENCH_OBS_STAGE:foreign_tasks:classify:reserved_overlap:bounds" >>"$OBS_DIR/leaf"
			fi
			printf '%s\n' "$_o"
		}
		# shellcheck disable=SC2034 # the extracted bench_obs reads these
		bench_config() { CFG_FS=ext4; CFG_NVME=1; CFG_EMPTY=1; }
		# shellcheck disable=SC2034 # the extracted bench_obs reads these
		PROCROOT=/proc
		SYSROOT=/sys
		HAVE_BENCHDATA=0
		(bench_must bench_obs "$_ob/f/out.obs") 2>"$_ob/err"
		_st=$?
		_nl=0
		[ ! -f "$_ob/f/out.obs" ] || _nl=$(wc -l <"$_ob/f/out.obs" | tr -d ' ')
		printf '%s:%s:%s:%s:%s:%s\n' "$_st" "$_nl" "$(wc -l <"$_ob/proc" | tr -d ' ')" \
			"$(LC_ALL=C sort "$_ob/leaf" | tr '\n' ' ')" \
			"$(head -n 2 "$_ob/err" | tr '\n' '|')" "$(cat "$_ob/f/out.obs" 2>/dev/null)"
	)
}
scanbound_self_check() {
	obs_fns "$TMP/obs-fns.sh" "$SRC/scripts/dev-run.sh" || {
		fail "scanbound fixture setup" "extraction"
		return 1
	}
	expect "scan task-count bound: exact 97% publishes initially" "$(obs_fixture "$TMP/obs4" 0 970 '' 1000)" '0:1:2:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0'
	expect "scan task-count bound: one below 97% exhausts five scans" "$(obs_fixture "$TMP/obs6" 0 969 '' 1000)" '125:0:10:BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds :dev-run: bench_scan stage=before tasks=969 total=1000 scans=5|dev-run: bench_evidence_failed|:'
	expect "scan task-count bound: 96% refuses" "$(obs_fixture "$TMP/obs7" 0 980)" '125:0:10:BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds :dev-run: bench_scan stage=before tasks=980 total=1020 scans=5|dev-run: bench_evidence_failed|:'
	expect "scan task-count bound: gross shortfall refuses" "$(obs_fixture "$TMP/obs5" 0 510)" '125:0:10:BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds :dev-run: bench_scan stage=before tasks=510 total=1020 scans=5|dev-run: bench_evidence_failed|:'
	expect "scan task-count bound: exact floor on first rescan publishes" "$(obs_fixture "$TMP/obs8" 1 '' '' 1000 970)" '0:1:4:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0'
	expect "scan task-count bound: exact floor on fifth scan publishes" "$(obs_fixture "$TMP/obs9" 4 '' '' 1000 970)" '0:1:10:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0'
	expect "scan task-count bound: one-below rescan never publishes" "$(obs_fixture "$TMP/obs10" 1 '' '' 1000 969)" '125:0:10:BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds :dev-run: bench_scan stage=before tasks=969 total=1000 scans=5|dev-run: bench_evidence_failed|:'
	_dirty=$(obs_fixture "$TMP/obs11" 0 '' '' 1000 1000 1)
	expect "scan task-count bound: a dirty first scan is sticky" "$_dirty" '125:0:2:BD-AFFINITY:before:foreign_tasks:classify:reserved_overlap:bounds :dev-run: bench_evidence_failed|:'
	expect "scan task-count bound: the clean recovery scan is never taken" "$(cat "$TMP/obs11/scans")" 1
}

obs_branch_extract() {
	cleanup_extract "$1" "$2" bench_obs_line bench_leaf bench_ineligible bench_retain_fault bench_retain_storage \
		bench_obs bench_overlap bench_overlap_emit bench_diag_ok bench_proc_ok bench_config bench_backing backing_nvme \
		bench_data_obs bench_mounts bench_mount_devfs
}
obs_branch_fixture() { # DIR FUNCTIONS CASE [HELPER]
	_ob_dir=$1 _ob_functions=$2 _ob_case=$3 _ob_helper=${4:-}
	mkdir -p "$_ob_dir" || return 125
	_br_storage_tree "$_ob_dir" || return 125
	cleanup_extract "$_ob_dir/forwarder.sh" "$SRC/scripts/closure-commands-test.sh" emit_identities || return 125
	(
		cd "$_ob_dir" || exit 125
		set +u
		PATH=$PWD/bin:$PATH T=$PWD
		export PATH T
		. "$_ob_functions" || exit 125
		_brd_obs_env before || exit 125
		CFG_ID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHCFG") || exit 125
		TOPO_SIBLIST= RET_PROTECT=1 RET_EVENTS=0
		export CFG_ID TOPO_SIBLIST RET_PROTECT RET_EVENTS
		_br_shim "$PWD" date 'printf "1700000000\n"' || exit 125
		_br_shim "$PWD" sleep ':' || exit 125
		if [ -n "$_ob_helper" ]; then
			R=$_ob_helper RET_DIR=docs/spikes/diagnostics/d
			_br_attempt=0123456789abcdef0123456789abcdef
			_br_export_pub || exit 125
			export R RET_DIR
			_br_retain "$RET_DIR" || exit 125
		else
			bench_retain_event() { printf '%s|%s|%s|%s\n' "$@" >>"$PWD/events"; }
		fi
		_ob_live=0
		if [ "$_ob_case" = live_foreign_runnable ]; then
			bench_obs "$PWD/before.obs" 1 || exit 125
			_ob_live=1 _ob_case=foreign_runnable
		fi
		case $_ob_case in
		healthy) ;;
		read) rm "$PROCROOT/meminfo" || exit 125 ;;
		shape) printf 'MemAvailable: unsafe-host-value\n' >"$PROCROOT/meminfo" ;;
		foreign_allowed | foreign_runnable)
			mkdir -p "$SYSROOT/fs/cgroup/fixture" || exit 125
			printf '0\n' >"$SYSROOT/fs/cgroup/fixture/cpuset.cpus.effective"
			_ob_state=S
			[ "$_ob_case" != foreign_runnable ] || _ob_state=R
			_brd_task 7000 "$_ob_state" 0 '0::/fixture' ok || exit 125
			;;
		sibling_runnable)
			TOPO_SIBLIST=4
			export TOPO_SIBLIST
			_brd_task 7000 R 4 '0::/fixture' ok || exit 125
			;;
		overlap_leaf_write) mkdir "$T/f/oleaf" || exit 125 ;;
		overlap_leaf_sort)
			mkdir -p "$SYSROOT/fs/cgroup/fixture" || exit 125
			printf 'unsafe-host-value\n' >"$SYSROOT/fs/cgroup/fixture/cpuset.cpus.effective"
			_brd_task 7000 S 0 '0::/fixture' ok || exit 125
			_br_shim "$PWD" sort 'printf fired >"$T/fallback-fired"
printf "unsafe-helper-stderr\n" >&2
exit 7' || exit 125
			;;
		overlap_scan_status)
			_br_shim "$PWD" awk 'case $* in *leafout=*)
printf fired >"$T/fallback-fired"
printf "unsafe-host-value\n"
printf "unsafe-helper-stderr\n" >&2
exit 7 ;;
esac
exec /usr/bin/awk "$@"' || exit 125
			;;
		bound) printf '0.00 0.00 0.00 1/1000 1\n' >"$PROCROOT/loadavg" ;;
		work | mounted_identity_shape)
			HAVE_BENCHDATA=1
			export HAVE_BENCHDATA
			printf 'bind %s /config false\nbind %s /bench-data true\n' "$BENCHCFG" "$WORKSRC" >"$FD/mounts"
			if [ "$_ob_case" = work ]; then
				_br_shim "$PWD" df 'case $* in */work) exit 1 ;; esac
exec /usr/bin/printf "FILESYSTEM TYPE\n/dev/nvme0n1 ext4\n"' || exit 125
			else
				printf '123 true\n' >"$FD/pid"
				printf 'true\n' >"$FD/running"
				mkdir -p "$PROCROOT/123" || exit 125
				printf '1 0 8:1 / /bench-data rw - ext4 /dev/fixture rw\n' >"$PROCROOT/123/mountinfo"
				_br_shim "$PWD" stat 'case $* in
*root/bench-data*) exit 1 ;;
*"%u %a %d:%i"*) printf "1000 700 %s\n" "$WORK_DEVID"; exit 0 ;;
esac
exec /usr/bin/stat "$@"' || exit 125
				_br_shim "$PWD" findmnt 'printf "8x:1\n"' || exit 125
			fi
			;;
		append) mkdir "$PWD/before.obs" || exit 125 ;;
		*) exit 125 ;;
		esac
		: >"$PWD/reached" || exit 125
		if [ "$_ob_live" = 1 ]; then
			mkfifo "$T/live-ready" || exit 125
			_br_shim "$PWD" docker 'read -r ready <"$T/live-ready"' || exit 125
			_br_shim "$PWD" redact 'cat' || exit 125
			R=$PWD/bin/redact TIMEOUT=5 CAP=262144
			bench_prove() { printf 'unsafe-helper-stderr\n' >&2; }
			bench_retain_event() {
				printf '%s|%s|%s|%s\n' "$@" >>"$T/events"
				printf 'ready\n' >"$T/live-ready"
			}
			bench_journal() { RET_JCOUNT=1; }
			bench_terminal_status() { CHILD=0; }
			trap 'printf "%s\n" "${_sst:-none}" >"$T/sampler-status"' EXIT
			bench_run_child
			exit 125
		fi
		case $_ob_case in overlap_*)
			printf 'previous-observation\n' >"$PWD/before.obs" || exit 125 ;;
		esac
		bench_obs "$PWD/before.obs" 1
	) >"$_ob_dir/stdout" 2>"$_ob_dir/stderr"
	_ob_status=$?
	printf '%s\n' "$_ob_status" >"$_ob_dir/status" || return 125
	[ -f "$_ob_dir/reached" ] && { [ "$_ob_status" != 125 ] || [ "$3" = live_foreign_runnable ]; }
}
obs_branch_want() { # CASE: independently fixed branch, event and reason
	OB_COUNTS= OB_REASON=observation_failed OB_OUTCOME=failed
	case $1 in
	healthy) OB_BRANCH= OB_ID= OB_REASON= OB_OUTCOME= ;;
	read) OB_BRANCH=host_memory_awk_available_kib_read OB_ID=BD-MEMINFO:before:host_memory:awk:available_kib:read OB_OUTCOME=unavailable ;;
	shape) OB_BRANCH=host_memory_awk_available_kib_shape OB_ID=BD-MEMINFO:before:host_memory:awk:available_kib:shape ;;
	foreign_allowed | foreign_runnable | sibling_runnable)
		OB_BRANCH=$1 OB_ID=BD-AFFINITY:before:foreign_tasks:classify:reserved_overlap:bounds OB_REASON=$1 OB_OUTCOME=ineligible
		case $1 in
		foreign_allowed) OB_COUNTS='allowed=1 runnable=0 seen=2 sibling=0' ;;
		foreign_runnable) OB_COUNTS='allowed=1 runnable=1 seen=2 sibling=0' ;;
		sibling_runnable) OB_COUNTS='allowed=0 runnable=0 seen=2 sibling=1' ;;
		esac
		;;
	bound) OB_BRANCH=kernel_tasks_loadavg_total_bounds OB_ID=BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds ;;
	work) OB_BRANCH=work_df_backing_read OB_ID=BD-STORAGE:before:work:df:backing:read OB_REASON=storage_unavailable OB_OUTCOME=unavailable ;;
	append) OB_BRANCH=observation_append_complete_line_write OB_ID=BD-ENCODE:before:observation:append:complete_line:write ;;
	mounted_identity_shape) OB_BRANCH=mounted_identity_shape OB_ID=BD-MOUNTS:before:work:proc_stat:mounted_identity:identity OB_REASON=mounted_identity_shape ;;
	*) return 1 ;;
	esac
}
obs_branch_assert() { # FUNCTIONS CASE [HELPER]
	_oba_dir=$(mktemp -d "$TMP/obs-branch.XXXXXX") || { SETUP=1; return 1; }
	obs_branch_fixture "$_oba_dir" "$1" "$2" "${3:-}" || { SETUP=1; return 1; }
	obs_branch_want "$2" || { SETUP=1; return 1; }
	. "$_oba_dir/forwarder.sh" || { SETUP=1; return 1; }
	OBS="observation case=$2"
	[ ! -s "$_oba_dir/stdout" ] || return 1
	if [ "$2" = healthy ]; then
		[ "$(cat "$_oba_dir/status")" = 0 ] && [ -f "$_oba_dir/before.obs" ] ||
			{ SETUP=1; return 1; }
		reached
		[ "$(cat "$_oba_dir/status")" = 0 ] &&
			[ ! -s "$_oba_dir/stderr" ] && [ ! -s "$_oba_dir/events" ] &&
			[ "$(wc -l <"$_oba_dir/before.obs" | tr -d ' ')" = 1 ] &&
			[ "$(cat "$_oba_dir/before.obs")" = '1700000000 0 0 0 1024 1 2 ext4 1 1 0' ]
		return
	fi
	[ "$(cat "$_oba_dir/status")" = 1 ] || { SETUP=1; return 1; }
	# The event boundary proves the target independently of its diagnostic and reason.
	if [ -n "${3:-}" ]; then
		_ob_event=$_oba_dir/docs/spikes/diagnostics/d/events.jsonl
		grep -F "\"boundary_id\":\"$OB_ID\"" "$_ob_event" |
			grep -Fq "\"outcome\":\"$OB_OUTCOME\"" || { SETUP=1; return 1; }
	else
		awk -F'|' -v id="$OB_ID" -v outcome="$OB_OUTCOME" \
			'$1 == id && $2 == "observation_auto" && $3 == outcome { found = 1 } END { exit !found }' \
			"$_oba_dir/events" || { SETUP=1; return 1; }
	fi
	reached
	_ob_want="dev-run: bench_obs stage=before branch=$OB_BRANCH${OB_COUNTS:+ $OB_COUNTS}"
	[ "$(grep '^dev-run: bench_obs ' "$_oba_dir/stderr")" = "$_ob_want" ] || return 1
	if [ -n "${3:-}" ]; then
		_ob_event=$_oba_dir/docs/spikes/diagnostics/d/events.jsonl
		[ "$(wc -l <"$_ob_event" | tr -d ' ')" = 1 ] &&
			grep -Fq "\"boundary_id\":\"$OB_ID\"" "$_ob_event" &&
			grep -Fq "\"outcome\":\"$OB_OUTCOME\"" "$_ob_event" &&
			grep -Fq "\"reason\":\"$OB_REASON\"" "$_ob_event" || return 1
	else
		[ "$(cat "$_oba_dir/events")" = "$OB_ID|observation_auto|$OB_OUTCOME|$OB_REASON" ] || return 1
	fi
	emit_identities make-bench "$_oba_dir/stderr" >"$_oba_dir/forwarded" || return 1
	case $2 in
	bound) _ob_forwarded=$(printf 'evidence: make-bench dev-run: bench_scan stage=before tasks=1 total=1000 scans=5\nevidence: make-bench %s' "$_ob_want") ;;
	*) _ob_forwarded="evidence: make-bench $_ob_want" ;;
	esac
	[ "$(cat "$_oba_dir/forwarded")" = "$_ob_forwarded" ] || return 1
	case $2 in
	bound) _ob_stderr=$(printf 'dev-run: bench_scan stage=before tasks=1 total=1000 scans=5\n%s' "$_ob_want") ;;
	*) _ob_stderr=$_ob_want ;;
	esac
	[ "$(cat "$_oba_dir/stderr")" = "$_ob_stderr" ] || return 1
	[ -d "$_oba_dir/before.obs" ] || [ ! -s "$_oba_dir/before.obs" ]
}
obs_map_check() { # EXPANDED_ROWS EXPLICIT_TOKENS
	awk -F: '
	$2 ~ /^(before|during_live|during_final|after)$/ {
		key = $2 ":" $3 ":" $4 ":" $5 ":" $6
		token = $3 "_" $4 "_" $5 "_" $6
		tk = $2 ":" token
		if (keys[key]++ || ((tk in tokens) && tokens[tk] != key)) bad = 1
		tokens[tk] = key; names[token] = 1; n++
	}
	END { if (!n || bad) exit 1; for (t in names) print t }
	' "$1" >"$TMP/obs-map-tokens" || return 1
	cat "$TMP/obs-map-tokens" "$2" | LC_ALL=C sort | uniq -d >"$TMP/obs-map-collisions" || return 1
	[ ! -s "$TMP/obs-map-collisions" ]
}
obs_branch_mutant_assert() { obs_branch_assert "$1" "$OB_MUT_CASE"; }
obs_fallback_assert() { # FUNCTIONS CASE
	_oba_dir=$(mktemp -d "$TMP/obs-fallback.XXXXXX") || { SETUP=1; return 1; }
	obs_branch_fixture "$_oba_dir" "$1" "$2" || { SETUP=1; return 1; }
	[ "$(cat "$_oba_dir/status")" = 1 ] || { SETUP=1; return 1; }
	case $2 in
	overlap_leaf_write) [ -d "$_oba_dir/f/oleaf" ] || { SETUP=1; return 1; } ;;
	overlap_leaf_sort | overlap_scan_status)
		[ "$(cat "$_oba_dir/fallback-fired")" = fired ] || { SETUP=1; return 1; } ;;
	*) SETUP=1; return 1 ;;
	esac
	reached
	OBS="observation fallback=$2"
	[ "$(cat "$_oba_dir/stderr")" = "dev-run: bench_obs stage=before branch=$2" ] &&
		[ "$(wc -l <"$_oba_dir/stderr" | tr -d ' ')" = 1 ] &&
		[ ! -s "$_oba_dir/events" ] && [ ! -s "$_oba_dir/stdout" ] &&
		[ "$(cat "$_oba_dir/before.obs")" = previous-observation ]
}
obs_live_assert() { # FUNCTIONS
	_oba_dir=$(mktemp -d "$TMP/obs-live.XXXXXX") || { SETUP=1; return 1; }
	obs_branch_fixture "$_oba_dir" "$1" live_foreign_runnable || { SETUP=1; return 1; }
	[ "$(cat "$_oba_dir/status")" = 125 ] &&
		[ "$(cat "$_oba_dir/sampler-status")" = 1 ] &&
		[ "$(cat "$_oba_dir/events")" = 'BD-AFFINITY:during_live:foreign_tasks:classify:reserved_overlap:bounds|observation_auto|ineligible|foreign_runnable' ] ||
		{ SETUP=1; return 1; }
	reached
	OBS='live sampler acquisition diagnostic'
	_ob_want='dev-run: bench_obs stage=during_live branch=foreign_runnable allowed=1 runnable=1 seen=2 sibling=0'
	[ "$(cat "$_oba_dir/stderr")" = "$(printf '%s\ndev-run: bench_evidence_failed' "$_ob_want")" ] &&
		[ "$(wc -l <"$_oba_dir/stderr" | tr -d ' ')" = 2 ] &&
		[ ! -s "$_oba_dir/stdout" ] &&
		[ "$(cat "$_oba_dir/before.obs")" = '1700000000 0 0 0 1024 1 2 ext4 1 1 0' ] &&
		[ ! -s "$_oba_dir/f/during.obs" ] && [ ! -e "$_oba_dir/f/after.obs" ] &&
		[ -f "$_oba_dir/f/stop" ] || return 1
	. "$_oba_dir/forwarder.sh" || { SETUP=1; return 1; }
	emit_identities make-bench "$_oba_dir/stderr" >"$_oba_dir/forwarded" || return 1
	[ "$(cat "$_oba_dir/forwarded")" = "$(printf 'evidence: make-bench %s\nevidence: make-bench dev-run: bench_evidence_failed' "$_ob_want")" ] &&
		[ "$(wc -l <"$_oba_dir/forwarded" | tr -d ' ')" = 2 ]
}
obs_unrelated_assert() { # FUNCTIONS: actual mutant callback must earn no credit
	rg_reset
	_ob_unrelated_status=0
	obs_branch_mutant_assert "$1" || _ob_unrelated_status=$?
	[ "$_ob_unrelated_status" != 0 ] && [ "$REACHED" = 0 ] && [ "$SETUP" = 1 ] || return 1
	if rg_verdict red "$_ob_unrelated_status"; then return 1; fi
	if rg_verdict green "$_ob_unrelated_status"; then return 1; fi
}
obs_branch_self_check() {
	_ob_start=$FAILS
	_ob_original=$TMP/obs-branches.sh
	obs_branch_extract "$_ob_original" "$SRC/scripts/dev-run.sh" || return 1
	cleanup_extract "$TMP/obs-live-runner.sh" "$SRC/scripts/dev-run.sh" \
		die bench_sampler bench_run_child bench_output_status bench_sampler_stop bench_sampler_join || return 1
	cat "$_ob_original" "$TMP/obs-live-runner.sh" >"$TMP/obs-live.sh" || return 1
	holds "live observation reaches acquisition forwarder once" obs_live_assert "$TMP/obs-live.sh"
	for _ob_fallback in overlap_leaf_write overlap_leaf_sort overlap_scan_status; do
		holds "observation fallback $_ob_fallback" obs_fallback_assert "$_ob_original" "$_ob_fallback"
	done
	: >"$TMP/obs-branches.seen" || return 1
	for _ob_control in healthy read shape foreign_allowed foreign_runnable sibling_runnable bound work append mounted_identity_shape; do
		holds "observation branch $_ob_control" obs_branch_assert "$_ob_original" "$_ob_control"
		grep '^dev-run: bench_obs ' "$_oba_dir/stderr" >>"$TMP/obs-branches.seen"
	done
	expect "observation failures have nine distinct branch tokens" \
		"$(wc -l <"$TMP/obs-branches.seen" | tr -d ' '):$(sed 's/.* branch=//; s/ .*//' "$TMP/obs-branches.seen" | LC_ALL=C sort -u | wc -l | tr -d ' ')" 9:9
	awk -F'|' '
	/^\| *BD-/ {
		for (i = 2; i <= 7; i++) gsub(/^ +| +$/, "", $i)
		ns = split($3, st, ","); nr = split($4, rs, ","); nc = split($7, ch, ";")
		for (s = 1; s <= ns; s++) for (r = 1; r <= nr; r++) for (c = 1; c <= nc; c++) {
			split(ch[c], kv, "="); gsub(/^ +| +$/, "", kv[1])
			print $2 ":" st[s] ":" rs[r] ":" $5 ":" $6 ":" kv[1]
		}
	}' "$SRC/.devrites/work/boxset-m00a-closure/references/closure-contracts.md" >"$TMP/obs-map" || return 1
	printf '%s\n' foreign_allowed foreign_runnable sibling_runnable mounted_identity_shape \
		overlap_leaf_write overlap_leaf_sort overlap_scan_status >"$TMP/obs-explicit"
	expect "observation map tokens injective" "$(obs_map_check "$TMP/obs-map" "$TMP/obs-explicit"; printf '%s' "$?")" 0
	cp "$TMP/obs-map" "$TMP/obs-map-duplicate" || return 1
	grep ':before:' "$TMP/obs-map" | head -n 1 >>"$TMP/obs-map-duplicate"
	expect "observation duplicate map row refused" "$(obs_map_check "$TMP/obs-map-duplicate" "$TMP/obs-explicit"; printf '%s' "$?")" 1
	cp "$TMP/obs-explicit" "$TMP/obs-explicit-collision" || return 1
	cleanup_mutate "$TMP/obs-explicit-collision" mounted_identity_shape work_proc_stat_mounted_identity_identity || return 1
	expect "observation leaf-less token collision refused" "$(obs_map_check "$TMP/obs-map" "$TMP/obs-explicit-collision"; printf '%s' "$?")" 1
	cp "$_ob_original" "$TMP/obs-alias.sh" || return 1
	cleanup_mutate "$TMP/obs-alias.sh" '_ov_reason=foreign_runnable' '_ov_reason=foreign_allowed' || return 1
	OB_MUT_CASE=foreign_runnable
	redgreen "observation branch alias" obs_branch_mutant_assert "$TMP/obs-alias.sh" "$_ob_original"
	cp "$_ob_original" "$TMP/obs-missing-line.sh" || return 1
	cleanup_mutate "$TMP/obs-missing-line.sh" \
		'[ "${BENCH_OBS_ACTIVE:-0}" != 1 ] || bench_obs_line "$1" "${2:-}"
	if [ "${RET_PROTECT:-0}" != 1 ]; then' \
		'[ "${BENCH_OBS_ACTIVE:-0}" != 1 ] || [ "${2:-}" = mounted_identity_shape ] || bench_obs_line "$1" "${2:-}"
	if [ "${RET_PROTECT:-0}" != 1 ]; then' || return 1
	OB_MUT_CASE=mounted_identity_shape
	redgreen "observation leaf-less missing line" obs_branch_mutant_assert "$TMP/obs-missing-line.sh" "$_ob_original"
	for _ob_mutant in alias missing-line; do
		case $_ob_mutant in
		alias) OB_MUT_CASE=foreign_runnable ;;
		missing-line) OB_MUT_CASE=mounted_identity_shape ;;
		esac
		for _ob_fault in setup proc observation; do
			_ob_fault_copy=$TMP/obs-$_ob_mutant-$_ob_fault.sh
			cp "$TMP/obs-$_ob_mutant.sh" "$_ob_fault_copy" || return 1
			case $_ob_fault in
			setup) printf '\nreturn 125\n' >>"$_ob_fault_copy" ;;
			proc) cleanup_mutate "$_ob_fault_copy" 'bench_proc_ok() {' 'bench_proc_ok() { return 4;' || return 1 ;;
			observation) cleanup_mutate "$_ob_fault_copy" 'bench_obs() {' \
				'bench_obs() { bench_leaf "BD-ENCODE:before:clock:date:unix_seconds:read"; return 1;' || return 1 ;;
			esac
			if obs_unrelated_assert "$_ob_fault_copy"; then
				pass "observation $_ob_mutant unrelated $_ob_fault earns no RED or GREEN"
			else
				fail "observation $_ob_mutant unrelated $_ob_fault" "callback credited unrelated failure"
			fi
		done
	done
	[ "$FAILS" = "$_ob_start" ] || return 1
	printf 'BENCH-OBS-BRANCH-PASS cases=10 failures=9 distinct=9 aliases=0 runner=%s driver=%s\n' \
		"$(sha256sum <"$SRC/scripts/dev-run.sh" | cut -d' ' -f1)" "$(sha256sum <"$SELF" | cut -d' ' -f1)"
}

publish_run_self_check() {
	cleanup_extract "$TMP/publish-run.sh" "$SRC/scripts/dev-run.sh" bench_publish_run || {
		fail "publication fixture setup" extraction
		return 1
	}
	for _pub_case in empty work work-first other-first hidden-first hidden-last find-failed real-work real-sibling real-hidden; do
		_pub=$TMP/publication-$_pub_case
		mkdir -p "$_pub/run" || return 1
		[ "$_pub_case" = empty ] || mkdir "$_pub/run/work" || return 1
		case $_pub_case in
		work-first | other-first | real-sibling) : >"$_pub/run/unexpected" ;;
		hidden-first | hidden-last | real-hidden) : >"$_pub/run/.hidden" ;;
		esac
		_pub_got=$(
			. "$TMP/publish-run.sh"
			BENCHRUN=$_pub/run HAVE_BENCHDATA=1
			RUN_DEVID=$(stat -c '%d:%i' -- "$BENCHRUN") || exit 1
			bench_leaf() { printf '%s\n' "$1"; }
			die() { exit 125; }
			find() {
				case $_pub_case in real-*) /usr/bin/find "$@"; return ;; esac
				[ "$_pub_case" != find-failed ] || return 1
				[ "$_pub_case" != empty ] || return 0
				case $_pub_case in
				work) _pub_entries=work ;;
				work-first) _pub_entries='work unexpected' ;;
				other-first) _pub_entries='unexpected work' ;;
				hidden-first) _pub_entries='.hidden work' ;;
				hidden-last) _pub_entries='work .hidden' ;;
				esac
				for _pub_entry in $_pub_entries; do
					case " $* " in *' ! -name work '* | *' -not -name work '*) [ "$_pub_entry" != work ] || continue ;; esac
					printf '%s/%s\n' "$BENCHRUN" "$_pub_entry"
					return 0
				done
			}
			timeout() { shift; "$@"; }
			bench_publish_run
		)
		_pub_rc=$?
		case $_pub_case in
		empty | work | real-work) expect "publication $_pub_case succeeds" "$_pub_rc:$_pub_got" '0:' ;;
		find-failed) expect "publication failed enumeration refuses" "$_pub_rc:$_pub_got" '125:BD-PUBLISH:publish:run:find:initially_empty:read' ;;
		*) expect "publication $_pub_case refuses" "$_pub_rc:$_pub_got" '125:BD-PUBLISH:publish:run:find:initially_empty:bounds' ;;
		esac
	done
}

# The declared execution-only opt-in: the default overlap refusal stays byte-identical,
# the opt-in admits the same observation with every ineligible record retained,
# unavailable evidence still refuses, and the declaration rides the leafless
# publication seam beside the three stage records.
eo_obs_fixture() { # DIR FUNCTIONS CASE: the branch fixture under the declared opt-in
	(
		BENCH_EXEC_ONLY=1
		export BENCH_EXEC_ONLY
		obs_branch_fixture "$1" "$2" "$3"
	)
}
eo_leak_assert() { # FUNCTIONS: the default foreign_runnable fixture must still refuse
	_eo_dir=$(mktemp -d "$TMP/eo-leak.XXXXXX") || { SETUP=1; return 1; }
	obs_branch_fixture "$_eo_dir" "$1" foreign_runnable || { SETUP=1; return 1; }
	OBS="default foreign_runnable status=$(cat "$_eo_dir/status")"
	reached
	[ "$(cat "$_eo_dir/status")" = 1 ] &&
		[ "$(grep '^dev-run: bench_obs ' "$_eo_dir/stderr")" = 'dev-run: bench_obs stage=before branch=foreign_runnable allowed=1 runnable=1 seen=2 sibling=0' ] &&
		[ "$(cat "$_eo_dir/events")" = 'BD-AFFINITY:before:foreign_tasks:classify:reserved_overlap:bounds|observation_auto|ineligible|foreign_runnable' ]
}
eo_admit_assert() { # FUNCTIONS CASE: opt-in admits the overlap, every record retained
	_eo_dir=$(mktemp -d "$TMP/eo-admit.XXXXXX") || { SETUP=1; return 1; }
	eo_obs_fixture "$_eo_dir" "$1" "$2" || { SETUP=1; return 1; }
	obs_branch_want "$2" || { SETUP=1; return 1; }
	case $2 in
	foreign_allowed) _eo_line='1700000000 1 0 0 1024 1 2 ext4 1 1 0' ;;
	foreign_runnable) _eo_line='1700000000 1 1 0 1024 1 2 ext4 1 1 0' ;;
	sibling_runnable) _eo_line='1700000000 0 0 0 1024 1 2 ext4 1 1 1' ;;
	*) SETUP=1; return 1 ;;
	esac
	OBS="execution-only admission case=$2"
	reached
	[ ! -s "$_eo_dir/stdout" ] &&
		[ "$(cat "$_eo_dir/status")" = 0 ] &&
		[ "$(cat "$_eo_dir/events")" = "$OB_ID|observation_auto|ineligible|$OB_REASON" ] &&
		[ "$(cat "$_eo_dir/stderr")" = "dev-run: bench_obs stage=before branch=$OB_BRANCH${OB_COUNTS:+ $OB_COUNTS}" ] &&
		[ "$(cat "$_eo_dir/before.obs")" = "$_eo_line" ]
}
eo_admit_mutant_assert() { eo_admit_assert "$1" foreign_runnable; }
eo_refused_assert() { # FUNCTIONS CASE: opt-in never admits unavailable evidence
	_eo_dir=$(mktemp -d "$TMP/eo-refused.XXXXXX") || { SETUP=1; return 1; }
	eo_obs_fixture "$_eo_dir" "$1" "$2" || { SETUP=1; return 1; }
	obs_branch_want "$2" || { SETUP=1; return 1; }
	OBS="execution-only refusal case=$2"
	reached
	[ "$(cat "$_eo_dir/status")" = 1 ] &&
		[ "$(cat "$_eo_dir/events")" = "$OB_ID|observation_auto|$OB_OUTCOME|$OB_REASON" ] &&
		[ "$(grep '^dev-run: bench_obs ' "$_eo_dir/stderr")" = "dev-run: bench_obs stage=before branch=$OB_BRANCH${OB_COUNTS:+ $OB_COUNTS}" ] &&
		{ [ -d "$_eo_dir/before.obs" ] || [ ! -s "$_eo_dir/before.obs" ]; }
}
# The second bench_obs refusal site is reached only through the loadavg-shortfall
# rescan: the first scan is clean but reads short against the kernel total, and the
# sleep shim performs the deterministic recovery and introduces the foreign task
# before the rescan's own overlap scan. No elapsed-time assertion.
eo_rescan_fixture() { # DIR FUNCTIONS MODE: MODE 1 opts in, 0 keeps the default
	_br_storage_tree "$1" || return 125
	(
		cd "$1" || exit 125
		set +u
		PATH=$PWD/bin:$PATH T=$PWD
		export PATH T
		. "$2" || exit 125
		_brd_obs_env before || exit 125
		CFG_ID=$(/usr/bin/stat -c '%d:%i' -- "$BENCHCFG") || exit 125
		TOPO_SIBLIST= RET_PROTECT=1 RET_EVENTS=0
		export CFG_ID TOPO_SIBLIST RET_PROTECT RET_EVENTS
		_br_shim "$PWD" date 'printf "1700000000\n"' || exit 125
		bench_retain_event() { printf '%s|%s|%s|%s\n' "$@" >>"$PWD/events"; }
		BENCH_EXEC_ONLY=$3
		export BENCH_EXEC_ONLY
		printf '0.00 0.00 0.00 1/1000 1\n' >"$PROCROOT/loadavg"
		_br_shim "$PWD" sleep 'printf "0.00 0.00 0.00 1/2 1\n" >"$PROCROOT/loadavg"
mkdir -p "$PROCROOT/7000/task/7000" "$SYSROOT/fs/cgroup/fixture"
printf "0\n" >"$SYSROOT/fs/cgroup/fixture/cpuset.cpus.effective"
printf "Tgid:\t1\nPPid:\t0\nState:\tR\nVmSize:\t1024 kB\nCpus_allowed_list:\t0\n" >"$PROCROOT/7000/task/7000/status"
printf "0::/fixture\n" >"$PROCROOT/7000/task/7000/cgroup"
printf "7000 (foreign) R" >"$PROCROOT/7000/task/7000/stat"
awk "BEGIN { for (i = 1; i <= 35; i++) printf \" 0\"; printf \" 4 0\\n\" }" >>"$PROCROOT/7000/task/7000/stat"' || exit 125
		: >"$PWD/reached" || exit 125
		bench_obs "$PWD/before.obs" 1
	) >"$1/stdout" 2>"$1/stderr"
	printf '%s\n' "$?" >"$1/status" || return 125
	[ -f "$1/reached" ] && [ "$(cat "$1/status")" != 125 ]
}
eo_rescan_assert() { # FUNCTIONS MODE: the second site refuses under default, admits under opt-in
	_eo_dir=$(mktemp -d "$TMP/eo-rescan.XXXXXX") || { SETUP=1; return 1; }
	eo_rescan_fixture "$_eo_dir" "$1" "$2" || { SETUP=1; return 1; }
	OBS="execution-only rescan mode=$2 status=$(cat "$_eo_dir/status")"
	reached
	[ "$(cat "$_eo_dir/events")" = 'BD-AFFINITY:before:foreign_tasks:classify:reserved_overlap:bounds|observation_auto|ineligible|foreign_runnable' ] &&
		[ "$(grep '^dev-run: bench_obs ' "$_eo_dir/stderr")" = 'dev-run: bench_obs stage=before branch=foreign_runnable allowed=1 runnable=1 seen=2 sibling=0' ] || return 1
	if [ "$2" = 1 ]; then
		[ "$(cat "$_eo_dir/status")" = 0 ] &&
			[ ! -s "$_eo_dir/stdout" ] &&
			[ "$(cat "$_eo_dir/before.obs")" = '1700000000 1 1 0 1024 1 2 ext4 1 1 0' ]
	else
		[ "$(cat "$_eo_dir/status")" = 1 ] &&
			{ [ ! -e "$_eo_dir/before.obs" ] || [ ! -s "$_eo_dir/before.obs" ]; }
	fi
}
eo_rescan_default_assert() { eo_rescan_assert "$1" 0; }
eo_rescan_optin_assert() { eo_rescan_assert "$1" 1; }
# The marker's behavioral proof drives the verbatim HAVE_BENCH=1 preflight block
# with shimmed observation seams under both declaration states; the grep
# source-uniqueness checks stay auxiliary.
eo_marker_extract() { # OUT SOURCE: the one preflight block carrying the marker
	awk '
		/^if \[ "\$HAVE_BENCH" = 1 \]; then$/ { buf = $0 "\n"; on = 1; next }
		on { buf = buf $0 "\n" }
		/^fi$/ { if (on && buf ~ /bench_mode execution-only/) printf "%s", buf; on = 0; buf = "" }
	' "$2" >"$1"
}
eo_marker_fixture() { # DIR BLOCK MODE: MODE 1 opts in, empty keeps the default
	(
		cd "$1" || exit 125
		set +u
		T=$PWD HAVE_BENCH=1
		export T HAVE_BENCH
		if [ "$3" = 1 ]; then
			BENCH_EXEC_ONLY=1
			export BENCH_EXEC_ONLY
		else
			unset BENCH_EXEC_ONLY
		fi
		die() { printf 'dev-run: %s\n' "$1" >&2; exit 125; }
		bench_must() { "$@" || die bench_evidence_failed; }
		bench_static() { :; }
		bench_obs() { :; }
		bench_emit() { :; }
		. "$2"
	) >"$1/stdout" 2>"$1/stderr"
	printf '%s\n' "$?" >"$1/status" || return 125
	[ "$(cat "$1/status")" != 125 ]
}
eo_marker_assert() { # BLOCK MODE: the exact marker stderr under opt-in, none under default
	_eo_dir=$(mktemp -d "$TMP/eo-marker.XXXXXX") || { SETUP=1; return 1; }
	eo_marker_fixture "$_eo_dir" "$1" "$2" || { SETUP=1; return 1; }
	OBS="execution-only marker mode=$2 status=$(cat "$_eo_dir/status")"
	reached
	[ "$(cat "$_eo_dir/status")" = 0 ] && [ ! -s "$_eo_dir/stdout" ] || return 1
	if [ "$2" = 1 ]; then
		[ "$(cat "$_eo_dir/stderr")" = 'dev-run: bench_mode execution-only window=non-reserved budget_valid=false' ]
	else
		[ ! -s "$_eo_dir/stderr" ]
	fi
}
eo_marker_optin_assert() { eo_marker_assert "$1" 1; }
eo_marker_default_assert() { eo_marker_assert "$1" ''; }
# The post-test export seam: the opt-in skips the reserved-window swap/host export
# eligibility the declaration disclaims; the default still refuses a swap delta,
# and a missing observation refuses the export in both modes.
eo_export_fixture() { # DIR FUNCTIONS MODE SI SO [MISSING]: the export gate over recorded observations
	(
		cd "$1" || exit 125
		set +u
		T=$PWD HAVE_BENCH=1 HAVE_WRITE=1 CHILD=0 RET_PROTECT=0
		WRITE=docs/spikes/data/bench-20261031T120000Z/samples DRAFTS='samples.jsonl'
		BENCH_EXEC_ONLY=$3
		export T HAVE_BENCH HAVE_WRITE CHILD RET_PROTECT WRITE DRAFTS BENCH_EXEC_ONLY
		. "$2" || exit 125
		bench_leaf() { printf '%s\n' "$1" >>"$T/leaves"; }
		die() { printf 'dev-run: %s\n' "$1" >&2; exit 125; }
		export_one() { printf 'exported %s\n' "$1" >>"$T/exported"; }
		mkdir -p "$T/f" || exit 125
		printf '1700000000 0 0 0 1024 1 2 ext4 1 1 0\n' >"$T/f/before.obs"
		printf '1700000001 0 0 0 1024 %s %s ext4 1 1 0\n' "$4" "$5" >"$T/f/during.obs"
		printf '1700000002 0 0 0 1024 1 2 ext4 1 1 0\n' >"$T/f/after.obs"
		[ -z "${6:-}" ] || rm -f "$T/f/$6.obs"
		: >"$PWD/reached" || exit 125
		bench_export_staging
	) >"$1/stdout" 2>"$1/stderr"
	printf '%s\n' "$?" >"$1/status" || return 125
	[ -f "$1/reached" ]
}
eo_export_assert() { # FUNCTIONS MODE SI SO: an honest swap delta exports under opt-in, refuses under default
	_eo_dir=$(mktemp -d "$TMP/eo-export.XXXXXX") || { SETUP=1; return 1; }
	eo_export_fixture "$_eo_dir" "$1" "$2" "$3" "$4" || { SETUP=1; return 1; }
	OBS="execution-only export mode=$2 swap=$3:$4 status=$(cat "$_eo_dir/status")"
	reached
	if [ "$2" = 1 ]; then
		[ "$(cat "$_eo_dir/status")" = 0 ] && [ ! -s "$_eo_dir/stderr" ] &&
			[ ! -e "$_eo_dir/leaves" ] &&
			[ "$(cat "$_eo_dir/exported")" = 'exported samples.jsonl' ]
	else
		[ "$(cat "$_eo_dir/status")" = 125 ] &&
			[ "$(cat "$_eo_dir/stderr")" = 'dev-run: export_failed' ] &&
			[ "$(cat "$_eo_dir/leaves")" = 'BD-VMSTAT:during_final:host_swap:compare:swap_delta:bounds' ] &&
			[ ! -e "$_eo_dir/exported" ]
	fi
}
eo_export_optin_assert() { eo_export_assert "$1" 1 9 8; }
eo_export_default_assert() { eo_export_assert "$1" '' 9 8; }
eo_export_clean_assert() { # FUNCTIONS: honest observations export under the default too
	_eo_dir=$(mktemp -d "$TMP/eo-export-clean.XXXXXX") || { SETUP=1; return 1; }
	eo_export_fixture "$_eo_dir" "$1" '' 1 2 || { SETUP=1; return 1; }
	OBS="default export honest observations status=$(cat "$_eo_dir/status")"
	reached
	[ "$(cat "$_eo_dir/status")" = 0 ] && [ ! -s "$_eo_dir/stderr" ] &&
		[ ! -e "$_eo_dir/leaves" ] &&
		[ "$(cat "$_eo_dir/exported")" = 'exported samples.jsonl' ]
}
eo_export_missing_assert() { # FUNCTIONS: a missing observation refuses the export under opt-in
	_eo_dir=$(mktemp -d "$TMP/eo-export-missing.XXXXXX") || { SETUP=1; return 1; }
	eo_export_fixture "$_eo_dir" "$1" 1 1 2 during || { SETUP=1; return 1; }
	OBS="execution-only export missing observation status=$(cat "$_eo_dir/status")"
	reached
	[ "$(cat "$_eo_dir/status")" = 125 ] &&
		[ "$(cat "$_eo_dir/stderr")" = 'dev-run: export_failed' ] &&
		[ "$(cat "$_eo_dir/leaves")" = 'BD-ENCODE:encode_during:observation:read:stage_input:read' ] &&
		[ ! -e "$_eo_dir/exported" ]
}
eo_publish_setup() { # DIR: staged stage records for the publication seam
	mkdir -p "$1/run" "$1/f" "$1/bin" || return 1
	for _n in before during after; do
		printf '{"schema":1}\n' >"$1/f/$_n.json" || return 1
	done
}
eo_publish_run() { # DIR FUNCTIONS MODE: the real bench_publish_records under MODE
	(
		cd "$1" || exit 1
		set +u
		PATH=$PWD/bin:$PATH
		. "$2"
		T=$PWD BENCHRUN=$PWD/run IMG=sha256:$(printf '%064d' 3) INPUTS=$(printf '%064d' 2)
		BENCH_EXEC_ONLY=$3 RET_PROTECT=0
		export PATH T BENCHRUN IMG INPUTS BENCH_EXEC_ONLY RET_PROTECT
		bench_leaf() { printf '%s\n' "$1" >>"$T/leaves"; }
		die() { printf 'dev-run: %s\n' "$1" >&2; exit 125; }
		bench_publish_records
	) >"$1/out" 2>"$1/err"
}
eo_publish_complete_run() { # DIR FUNCTIONS MODE: the real bench_publish_complete under MODE
	(
		cd "$1" || exit 1
		set +u
		PATH=$PWD/bin:$PATH
		. "$2"
		T=$PWD BENCHRUN=$PWD/run IMG=sha256:$(printf '%064d' 3) INPUTS=$(printf '%064d' 2)
		BENCH_EXEC_ONLY=$3 RET_PROTECT=0 HAVE_BENCHDATA=0
		export PATH T BENCHRUN IMG INPUTS BENCH_EXEC_ONLY RET_PROTECT HAVE_BENCHDATA
		bench_leaf() { printf '%s\n' "$1" >>"$T/leaves"; }
		die() { printf 'dev-run: %s\n' "$1" >&2; exit 125; }
		bench_publish_complete
	) >"$1/out" 2>"$1/err"
}
eo_files4_assert() { # FUNCTIONS: the opt-in publication marker is exactly files=4, declaration uncounted
	_eo_dir=$(mktemp -d "$TMP/eo-files4.XXXXXX") || { SETUP=1; return 1; }
	eo_publish_setup "$_eo_dir" || { SETUP=1; return 1; }
	eo_publish_complete_run "$_eo_dir" "$1" 1 || { SETUP=1; return 1; }
	OBS="execution-only files=4 marker out=$(cat "$_eo_dir/out")"
	reached
	[ "$(cat "$_eo_dir/out")" = 'DEV-RUN-BENCH-PUBLISHED run=run files=4' ] &&
		[ -f "$_eo_dir/run/execution-only.json" ] &&
		[ ! -e "$_eo_dir/leaves" ]
}
exec_only_self_check() {
	_eo_start=$FAILS
	_eo_original=$TMP/eo-obs.sh
	obs_branch_extract "$_eo_original" "$SRC/scripts/dev-run.sh" || return 1
	holds "execution-only default foreign_runnable still refuses" eo_leak_assert "$_eo_original"
	# Opt-in leak mutant: inverting the guard admits the default overlap (RED).
	cp "$_eo_original" "$TMP/eo-leak-mutant.sh" || return 1
	mutate_file "$TMP/eo-leak-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 1' '[ "${BENCH_EXEC_ONLY:-}" != 1 ] || return 1' || return 1
	redgreen "execution-only default refusal leak mutant" eo_leak_assert "$TMP/eo-leak-mutant.sh" "$_eo_original"
	for _eo_case in foreign_allowed foreign_runnable sibling_runnable; do
		holds "execution-only opt-in admits $_eo_case with its record" eo_admit_assert "$_eo_original" "$_eo_case"
	done
	# Admission mutant: a guard that always refuses reddens the opt-in admission.
	cp "$_eo_original" "$TMP/eo-noadmit-mutant.sh" || return 1
	mutate_file "$TMP/eo-noadmit-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 1' 'return 1' || return 1
	redgreen "execution-only opt-in admission mutant" eo_admit_mutant_assert "$TMP/eo-noadmit-mutant.sh" "$_eo_original"
	for _eo_case in read shape bound work append mounted_identity_shape; do
		holds "execution-only opt-in still refuses $_eo_case evidence" eo_refused_assert "$_eo_original" "$_eo_case"
	done
	# The declaration publishes through the leafless seam, exact bytes, beside the records.
	cleanup_extract "$TMP/eo-pub.sh" "$SRC/scripts/dev-run.sh" bench_publish_records publish_part publish_leaf || return 1
	printf '{"declaration":"execution-only","window":"non-reserved","budget_valid":false,"run":"run","image":"sha256:%s","inputs":"%s","protocol":"closure-v1"}\n' \
		"$(printf '%064d' 3)" "$(printf '%064d' 2)" >"$TMP/eo-want.json" || return 1
	_eo_pub=$TMP/eo-pub-healthy
	eo_publish_setup "$_eo_pub" || { fail "execution-only publication setup" healthy; return 1; }
	eo_publish_run "$_eo_pub" "$TMP/eo-pub.sh" 1
	expect "execution-only declaration publishes exact bytes" "$?:$(cmp -s "$_eo_pub/run/execution-only.json" "$TMP/eo-want.json"; printf '%s' $?)" '0:0'
	expect "execution-only declaration mode is 0644" "$(stat -c '%a' "$_eo_pub/run/execution-only.json" 2>/dev/null)" 644
	expect "execution-only publication is leafless beside the records" \
		"$(ls "$_eo_pub/run" | LC_ALL=C sort | tr '\n' ' '):$([ ! -e "$_eo_pub/leaves" ] && printf none):$(wc -c <"$_eo_pub/out" | tr -d ' ')" \
		'after.json before.json during.json execution-only.json :none:0'
	_eo_pub=$TMP/eo-pub-default
	eo_publish_setup "$_eo_pub" || { fail "execution-only publication setup" default; return 1; }
	eo_publish_run "$_eo_pub" "$TMP/eo-pub.sh" ''
	expect "default publication publishes no declaration" "$?:$([ ! -e "$_eo_pub/run/execution-only.json" ] && printf absent)" '0:absent'
	_eo_pub=$TMP/eo-pub-rename
	eo_publish_setup "$_eo_pub" || { fail "execution-only publication setup" rename; return 1; }
	_br_shim "$_eo_pub" mv 'case $* in *execution-only.json*) exit 1 ;; esac
exec /usr/bin/mv "$@"' || { fail "execution-only publication setup" rename-shim; return 1; }
	eo_publish_run "$_eo_pub" "$TMP/eo-pub.sh" 1
	expect "declaration rename failure keeps the run failed" \
		"$?:$(cat "$_eo_pub/err"):$([ ! -e "$_eo_pub/run/execution-only.json" ] && printf absent):$(find "$_eo_pub/run" -name '.*part*' | wc -l | tr -d ' '):$(wc -c <"$_eo_pub/out" | tr -d ' ')" \
		'125:dev-run: publish_failed:absent:0:0'
	_eo_pub=$TMP/eo-pub-write
	eo_publish_setup "$_eo_pub" || { fail "execution-only publication setup" write; return 1; }
	chmod 0500 "$_eo_pub/f" || { fail "execution-only publication setup" write-chmod; return 1; }
	eo_publish_run "$_eo_pub" "$TMP/eo-pub.sh" 1
	_eo_write_rc=$?
	chmod 0700 "$_eo_pub/f"
	expect "declaration staging failure keeps the run failed" \
		"$_eo_write_rc:$(grep -Fxq 'dev-run: publish_failed' "$_eo_pub/err" && printf word):$([ ! -e "$_eo_pub/run/execution-only.json" ] && printf absent)" \
		'125:word:absent'
	expect "execution-only marker is the one fixed printf" \
		"$(grep -c "printf 'dev-run: bench_mode execution-only window=non-reserved budget_valid=false" "$SRC/scripts/dev-run.sh")" 1
	expect "execution-only declaration is the one fixed printf" \
		"$(grep -Fc '{"declaration":"execution-only","window":"non-reserved","budget_valid":false,"run":"%s","image":"%s","inputs":"%s","protocol":"closure-v1"}' "$SRC/scripts/dev-run.sh")" 1
	# The second bench_obs site: the loadavg shortfall forces the rescan, where the
	# foreign task appears; the default refuses there and the opt-in admits with its
	# record. Occurrence-targeted mutants reach the second guard; a first-occurrence
	# mutant stays GREEN under this fixture because its first scan is clean.
	holds "execution-only default refuses at the rescan site" eo_rescan_default_assert "$_eo_original"
	holds "execution-only opt-in admits at the rescan site with its record" eo_rescan_optin_assert "$_eo_original"
	cp "$_eo_original" "$TMP/eo-rescan-leak-mutant.sh" || return 1
	mutate_file_second "$TMP/eo-rescan-leak-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 1' '[ "${BENCH_EXEC_ONLY:-}" != 1 ] || return 1' || return 1
	redgreen "execution-only second-site default refusal leak mutant" eo_rescan_default_assert "$TMP/eo-rescan-leak-mutant.sh" "$_eo_original"
	cp "$_eo_original" "$TMP/eo-rescan-noadmit-mutant.sh" || return 1
	mutate_file_second "$TMP/eo-rescan-noadmit-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 1' 'return 1' || return 1
	redgreen "execution-only second-site opt-in admission mutant" eo_rescan_optin_assert "$TMP/eo-rescan-noadmit-mutant.sh" "$_eo_original"
	cp "$_eo_original" "$TMP/eo-rescan-site1-mutant.sh" || return 1
	mutate_file "$TMP/eo-rescan-site1-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 1' 'return 1' || return 1
	holds "execution-only first-occurrence mutant stays green under the rescan fixture" eo_rescan_optin_assert "$TMP/eo-rescan-site1-mutant.sh"
	# The marker is proven behaviorally: the verbatim preflight block under both
	# declaration states, with gate-removal and gate-inversion mutants.
	eo_marker_extract "$TMP/eo-marker-block.sh" "$SRC/scripts/dev-run.sh" || return 1
	expect "execution-only preflight block extracts verbatim and unique" \
		"$(grep -c '^if ' "$TMP/eo-marker-block.sh"):$(wc -l <"$TMP/eo-marker-block.sh" | tr -d ' ')" '1:8'
	holds "execution-only marker emits under opt-in" eo_marker_optin_assert "$TMP/eo-marker-block.sh"
	holds "execution-only marker absent under default" eo_marker_default_assert "$TMP/eo-marker-block.sh"
	cp "$TMP/eo-marker-block.sh" "$TMP/eo-marker-removal-mutant.sh" || return 1
	mutate_file "$TMP/eo-marker-removal-mutant.sh" "printf 'dev-run: bench_mode execution-only window=non-reserved budget_valid=false\\n' >&2" ':' || return 1
	redgreen "execution-only marker gate-removal mutant" eo_marker_optin_assert "$TMP/eo-marker-removal-mutant.sh" "$TMP/eo-marker-block.sh"
	cp "$TMP/eo-marker-block.sh" "$TMP/eo-marker-inversion-mutant.sh" || return 1
	mutate_file "$TMP/eo-marker-inversion-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" != 1 ] ||' '[ "${BENCH_EXEC_ONLY:-}" = 1 ] ||' || return 1
	redgreen "execution-only marker gate-inversion mutant" eo_marker_default_assert "$TMP/eo-marker-inversion-mutant.sh" "$TMP/eo-marker-block.sh"
	# The export seam: the opt-in skips the reserved-window swap/host export rules,
	# the default still refuses the swap delta, and missing evidence still refuses.
	cleanup_extract "$TMP/eo-export.sh" "$SRC/scripts/dev-run.sh" bench_export_staging bench_export_eligibility || return 1
	holds "execution-only export admits an honest swap delta" eo_export_optin_assert "$TMP/eo-export.sh"
	holds "default export refuses the swap delta" eo_export_default_assert "$TMP/eo-export.sh"
	holds "default export admits honest observations" eo_export_clean_assert "$TMP/eo-export.sh"
	holds "execution-only export still refuses a missing observation" eo_export_missing_assert "$TMP/eo-export.sh"
	cp "$TMP/eo-export.sh" "$TMP/eo-export-leak-mutant.sh" || return 1
	mutate_file "$TMP/eo-export-leak-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" != 1 ] || return 0' '[ "${BENCH_EXEC_ONLY:-}" = 1 ] || return 0' || return 1
	redgreen "execution-only export default refusal leak mutant" eo_export_default_assert "$TMP/eo-export-leak-mutant.sh" "$TMP/eo-export.sh"
	cp "$TMP/eo-export.sh" "$TMP/eo-export-noskip-mutant.sh" || return 1
	mutate_file "$TMP/eo-export-noskip-mutant.sh" '[ "${BENCH_EXEC_ONLY:-}" != 1 ] || return 0' 'true' || return 1
	redgreen "execution-only export opt-in skip mutant" eo_export_optin_assert "$TMP/eo-export-noskip-mutant.sh" "$TMP/eo-export.sh"
	# The published marker counts the four samples/record files; the leafless
	# declaration is intentionally uncounted, and a files=5 emission is RED.
	cleanup_extract "$TMP/eo-pub-complete.sh" "$SRC/scripts/dev-run.sh" bench_publish_complete bench_publish_records publish_part publish_leaf || return 1
	holds "execution-only opt-in publishes the exact files=4 marker" eo_files4_assert "$TMP/eo-pub-complete.sh"
	cp "$TMP/eo-pub-complete.sh" "$TMP/eo-pub-files5-mutant.sh" || return 1
	mutate_file "$TMP/eo-pub-files5-mutant.sh" 'DEV-RUN-BENCH-PUBLISHED run=%s files=4' 'DEV-RUN-BENCH-PUBLISHED run=%s files=5' || return 1
	redgreen "execution-only files=5 emission mutant" eo_files4_assert "$TMP/eo-pub-files5-mutant.sh" "$TMP/eo-pub-complete.sh"
	[ "$FAILS" = "$_eo_start" ] || return 1
}

classifier_self_check() {
	META=1
	: >"$TMP/sc-mut"
	: >"$TMP/sc-orig"
	_scr=$(sc_pairs)
	expect "classifier self-check 1/10: a refusal whose target was never reached is not RED" "$(sc_pick "$_scr" unreached R)" 0
	expect "classifier self-check 2/10: a success whose target was never reached is not GREEN" "$(sc_pick "$_scr" unreached G)" 0
	expect "classifier self-check 3/10: a reached refusal with a setup failure is not RED" "$(sc_pick "$_scr" setup R)" 0
	expect "classifier self-check 4/10: a reached success with a setup failure is not GREEN" "$(sc_pick "$_scr" setup G)" 0
	expect "classifier self-check 5/10: a reached refusal with an infrastructure failure is not RED" "$(sc_pick "$_scr" infra R)" 0
	expect "classifier self-check 6/10: a reached success with an infrastructure failure is not GREEN" "$(sc_pick "$_scr" infra G)" 0
	expect "classifier self-check 7/10: a reached refusal with an unknown observation is not RED" "$(sc_pick "$_scr" unknown R)" 0
	expect "classifier self-check 8/10: a reached success with an unknown observation is not GREEN" "$(sc_pick "$_scr" unknown G)" 0
	expect "classifier self-check 9/10: a clean reached refusal is RED" "$(sc_pick "$_scr" clean R)" 1
	expect "classifier self-check 10/10: a clean reached success is GREEN" "$(sc_pick "$_scr" clean G)" 1
	_scw='unreached:00 setup:00 infra:00 unknown:00 clean:11'
	sed -n '/^rg_verdict() {$/,/^}$/p' "$SELF" >"$TMP/rgv-real.sh"
	if [ ! -s "$TMP/rgv-real.sh" ]; then
		fail "classifier self-check" "rg_verdict could not be extracted from $SELF"
		return
	fi
	for _scg in reach setup infra unknown; do
		case $_scg in
		reach) _sco=$G_REACH _scpair=unreached ;;
		setup) _sco=$G_SETUP _scpair=setup ;;
		infra) _sco=$G_INFRA _scpair=infra ;;
		unknown) _sco=$G_UNK _scpair=unknown ;;
		esac
		cp "$TMP/rgv-real.sh" "$TMP/rgv-$_scg.sh"
		mutate_file "$TMP/rgv-$_scg.sh" "$_sco" ':' || continue
		_scm=$(
			. "$TMP/rgv-$_scg.sh"
			sc_pairs
		)
		expect "classifier self-check: removing the $_scg guard from the real classifier credits exactly the $_scpair controls" "$_scm" "$(printf '%s' "$_scw" | sed "s/$_scpair:00/$_scpair:11/")"
	done
	plain_self_check
	clock_self_check
	latch_self_check
	lint_self_check
	clockdiag_self_check
	hl_self_check
	plain_target_self_check
	unrecorded_self_check
	readiness_self_check
	watcher_self_check
	terminal_self_check
	natural_self_check
	caught_self_check
	transport_self_check
	preflight_self_check
	overlap_self_check
	scanbound_self_check
	obs_branch_self_check || fail "observation branch fixture" "controls did not complete"
	publish_run_self_check
	exec_only_self_check || fail "execution-only fixture" "controls did not complete"
	oracle_self_check
	workimage_self_check
	benchimage_self_check
	benchinput_self_check
	cleanup_self_check || fail "cleanup fixture setup" "cleanup controls did not complete"
	cleanup_setup_self_check
	cleanup_late_self_check
	observer_self_check || fail "observer fixture setup" "observer controls did not complete"
	completion_self_check || fail "completion fixture setup" "completion controls did not complete"
}

tree_hash() { # hash of the isolated checkout outside the write roots
	(cd "$ISO" && {
		find . ! -path './testdata/parser*' ! -path './docs/spikes/issue-drafts*' | LC_ALL=C sort
		find . -type f ! -path './testdata/parser/*' ! -path './docs/spikes/issue-drafts/*' -exec sha256sum {} + | LC_ALL=C sort
	} | sha256sum)
}
fhash() { sha256sum <"$1" | cut -d' ' -f1; } # fhash FILE

png_dims() {
	[ -f "$1" ] || { printf missing; return; }
	set -- $(od -An -tu1 -j16 -N8 "$1")
	[ $# = 8 ] || { printf unreadable; return; }
	printf '%sx%s' "$(($1 * 16777216 + $2 * 65536 + $3 * 256 + $4))" "$(($5 * 16777216 + $6 * 65536 + $7 * 256 + $8))"
}

capdir() {
	sleep 1
	printf '.devrites/work/boxset-test/screenshots-%s' "$(date -u +%Y%m%dT%H%M%SZ)"
}

# --- background runs with container-owned barriers --------------------------------------
# bg_run NAME RUNNER ARGS...: runner in the background; BG_PID, $TMP/NAME.out/.err.
bg_run() {
	_bn=$1
	_br=$2
	shift 2
	(cd "$BGDIR" && exec "$_br" "$@") >"$TMP/$_bn.out" 2>"$TMP/$_bn.err" &
	BG_PID=$!
}
# bg_runlog NAME RUNNER ARGS...: bg_run with the runner's Docker calls logged by the shim to the case's own $TMP/NAME.dlog (S records) and .dlog.q (E records),
# both pre-created and required to be the same regular files afterwards (dlogs_same). DSHIM_HOLD and BAR reach the shim through the inherited environment.
# BG_PID is the runner itself: the bootstrap execs its controller, so a signal to BG_PID is a signal to the controller.
bg_runlog() {
	_bn=$1
	_br=$2
	shift 2
	{ true >"$TMP/$_bn.dlog" && true >"$TMP/$_bn.dlog.q"; } || SETUP=1
	DL_ID0=$(dlog_ident "$TMP/$_bn.dlog" "$TMP/$_bn.dlog.q")
	(cd "$BGDIR" && PATH="$TMP/dshim:$PATH" DLOG="$TMP/$_bn.dlog" BAR="$BAR" DSHIM_HOLD="${DSHIM_HOLD:-}" exec "$_br" "$@") >"$TMP/$_bn.out" 2>"$TMP/$_bn.err" &
	BG_PID=$!
}
dlog_ident() { find "$1" "$2" -maxdepth 0 -type f -printf '%D:%i ' 2>/dev/null; } # dlog_ident DLOG DLOGQ: device:inode of both logs when both are regular files
dlogs_same() { # dlogs_same NAME: both logs of NAME are still the pre-created regular files (a replaced or removed log is setup, never evidence)
	[ -n "$DL_ID0" ] && [ "$(dlog_ident "$TMP/$1.dlog" "$TMP/$1.dlog.q")" = "$DL_ID0" ] || { OBS="$OBS; the shim logs of $1 are not the pre-created regular files"; SETUP=1; return 1; }
}
# bg_ctr NAME: print the container name from the background runner's own line.
bg_ctr() {
	_i=0
	while [ "$_i" -lt 900 ]; do
		_c=$(grep -o 'container=boxset-dev-run-[0-9a-f]\{16\}' "$TMP/$1.err" 2>/dev/null | head -n 1 | cut -d= -f2)
		if [ -n "$_c" ]; then
			cp "$TMP/$1.err" "$TMP/rerr" || { SETUP=1; return 1; }
			driver_run_owned "$_c" || { SETUP=1; return 1; }
			printf '%s' "$_c"
			return 0
		fi
		kill -0 "$BG_PID" 2>/dev/null || return 1
		sleep 1
		_i=$((_i + 1))
	done
	return 1
}
# cx CTR ARGS...: test-owned exec as the child user (never a supervisor exec)
cx() {
	_cc=$1
	shift
	timeout 30 docker exec -u 1000:1000 "$_cc" "$@"
}
# cx_obs CTR FILE: one status-checked existence probe of FILE: a child-user shell prints exactly `present` or `absent`. It is an observation only when the
# transport status is 0 and stdout is exactly that one line (present returns 0, absent returns 1); a Docker CLI status 1, any other nonzero status, a timeout
# and an empty, extra or malformed output are an unknown observation, recorded for the current case (BW_UNK marks it for case-owned deferred state), never
# read as absence: return 2
BW_UNK=0
cx_obs() {
	cx "$1" /usr/bin/sh -c 'if [ -e "$1" ]; then echo present; else echo absent; fi' sh "$2" >"$TMP/cxo" 2>/dev/null
	_cxs=$?
	_cxv=$(cat "$TMP/cxo" 2>/dev/null; printf x)
	if [ "$_cxs" = 0 ]; then
		case $_cxv in
		"present
x") return 0 ;;
		"absent
x") return 1 ;;
		esac
	fi
	BW_UNK=1
	unknown_obs || SETUP=1
	return 2
}
# bg_wait CTR FILE: the child created FILE (status-checked polling, no blind sleep); BW_UNK is 1 when any probe failed, whatever a later one showed
bg_wait() {
	BW_UNK=0
	_bwi=0
	while [ "$_bwi" -lt 600 ]; do
		if cx_obs "$1" "$2"; then return 0; fi
		sleep 1
		_bwi=$((_bwi + 1))
	done
	return 1
}
bg_touch() { cx "$1" /usr/bin/touch "$2" >/dev/null 2>&1; } # bg_touch CTR FILE
bg_end() { # bg_end NAME: wait for the background runner, sets RS and copies its output
	wait "$BG_PID"
	RS=$?
	cp "$TMP/$1.out" "$TMP/rout"
	cp "$TMP/$1.err" "$TMP/rerr"
	rerr_seen
	_be_name=$(cname)
	[ -z "$_be_name" ] || driver_run_owned "$_be_name" || SETUP=1
}
# The in-container barrier: announce, then wait for the host's release.
CBAR='touch /tmp/ready; n=0; while [ ! -e /tmp/go ] && [ "$n" -lt 900 ]; do sleep 1; n=$((n + 1)); done'
if [ "$RETAIN_CHECK" = 1 ]; then
	bench_retention_self_check
fi
classifier_self_check
META=0
# The three benchmark values and the frozen capture image are scrubbed above; this control fails if a caller's value survived to a gate.
rg_reset
reached
expect "the caller's benchmark environment is scrubbed" "${BOXSET_BENCH_CPUSET-}:${BOXSET_BENCH_CONFIG-}:${BOXSET_BENCH_CGROUP_PARENT-}:${BOXSET_CLOSURE_IMAGE-}:${BOXSET_BENCH_EXECUTION_ONLY-}" "::::"
if [ "$SELFCHECK_ONLY" = 1 ]; then
	if [ "$FAILS" -eq 0 ]; then
		printf 'DEV-RUN-TEST-SELFCHECK-PASS controls=%s\n' "$PASSES"
		exit 0
	fi
	printf 'DEV-RUN-TEST-SELFCHECK-FAIL failed=%s passed=%s\n' "$FAILS" "$PASSES"
	exit 1
fi

# --- isolated checkout of the current allowlisted inputs ----------------------------------
list=
for p in deploy scripts .dockerignore go.mod go.sum .golangci.yml cmd internal bench testdata web docs/spikes docs/adr; do
	[ -e "$p" ] && list="$list $p"
done
mkdir -p "$ISO" "$CANARY" || exit 125
# shellcheck disable=SC2086
if ! tar -cf "$TMP/inputs.tar" --exclude=web/node_modules --exclude=web/.svelte-kit --exclude=web/build \
	--exclude=docs/spikes/data --exclude=docs/spikes/issue-drafts --exclude=testdata/parser $list ||
	! tar -xf "$TMP/inputs.tar" -C "$ISO"; then
	printf 'dev-run-test: isolated input copy failed\n' >&2
	exit 125
fi
rm "$TMP/inputs.tar" || exit 125
mkdir -p "$ISO/prototypes" "$ISO/design" "$ISO/.devrites/work/boxset-test" || exit 125
printf 'OWNER_SECRET_CANARY=do-not-leak\n' >"$ISO/.env" || exit 125
printf 'canary\n' >"$ISO/prototypes/canary.txt" || exit 125
printf 'canary\n' >"$ISO/design/canary.txt" || exit 125
printf 'outside canary\n' >"$CANARY/canary.txt" || exit 125
# The wire provider needs the isolated checkout: its image admits the emitted
# records and the canonical runner executes the real consumer.
if [ "$WIRE_CHECK" = 1 ]; then
	bench_wire_self_check
fi
ctl_begin
expect "runner copy is SHA-256 identical" "$(fhash "$SRC/scripts/dev-run.sh")" "$(fhash "$ISO/scripts/dev-run.sh")"
REV=$(grep '^ARG PLAYWRIGHT_CHROMIUM_REVISION=' "$ISO/deploy/dev/Dockerfile")
REV=${REV#ARG PLAYWRIGHT_CHROMIUM_REVISION=}

# ===== 1. exact argv, statuses, stdout/stderr (T02/T26) =========================================
set -- 'a b' "q'uote" 'dq"x' '$HOME;`id`|&' 'line1
line2' '' '-n' '--' '*'
want=$(for a in "$@"; do hexline "$a"; done)
rr -- sh -c 'for a in "$@"; do printf "ARG "; printf %s "$a" | od -An -v -tx1 | tr -d " \n"; echo; done' sh "$@"
expect "argv run exits 0" "$RS" 0
expect "argv reaches the child byte for byte" "$(cat "$TMP/rout")" "$want"
for code in 0 1 3; do
	rr -s "$code" -- sh -c "exit $code"
	expect "child exit $code is the runner status" "$RS" "$code"
done
rr -- sh -c 'printf stdout; printf stderr >&2'
expect "the both-streams run exits 0" "$RS" 0
case "$(cat "$TMP/rout")" in
stdoutstderr | stderrstdout) pass "both streams are captured, 12 bytes, order not asserted" ;;
*) fail "stdout and stderr" "got '$(cat "$TMP/rout")'" ;;
esac
expect "dev-run prints image, inputs, timeout and container identity" "$(grep -Ec '^dev-run: image=sha256:[0-9a-f]{64} inputs=[0-9a-f]{64} timeout=600s container=boxset-dev-run-[0-9a-f]{16} log=none$' "$TMP/rerr")" 1

# pre-deadline child 124 and 137 propagate; the deadline is observed, not guessed. The shell's host-deadline branch sets status 124 and prints no
# reason word, so neither a child's own 124 nor the deadline carries a word: both are the identity line alone.
rr -s 124 --timeout 1 -- sh -c 'exit 124'
expect "child exit 124 before the deadline propagates" "$RS" 124
# the deadline is observed, not just accepted: this run's own identity line reports the deadline it was issued with
expect "--timeout 1 is the deadline the issued identity line reports" "$(grep -Ec '^dev-run: image=sha256:[0-9a-f]{64} inputs=[0-9a-f]{64} timeout=1s container=boxset-dev-run-[0-9a-f]{16} log=none$' "$TMP/rerr")" 1
noreason "child exit 124 is not reported as a timeout" timeout
# The image's /bin/sh is dash and the child is PID 1 of its namespace, which no member of that namespace can signal: a PID 1 `kill -KILL $$` exits 0.
# The killed process is therefore a nested shell.
rr -s 137 --timeout 5 -- sh -c 'sh -c "kill -KILL \$\$"'
expect "child kill -KILL (137) before the deadline propagates" "$RS" 137
noreason "child 137 is not reported as a timeout" timeout
a_pre_deadline() { # holds when a child exit 124 is neither rewritten nor reported: status 124 and the identity line alone
	rrx "$ISO" "$1" --timeout 10 -- sh -c 'exit 124'
	OBS="status $RS, $(grep -c . "$TMP/rerr") stderr lines"
	[ "$RS" = 124 ] && grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" && reached
	[ "$RS" = 124 ] && [ "$(grep -c . "$TMP/rerr")" = 1 ]
}
holds "child exit 124 before the deadline stays 124 with the identity line alone (no deadline word)" a_pre_deadline "$RUNNER"

rr -s 124 --timeout 3 -- sh -c 'setsid sh -c "sleep 120" & sleep 120'
expect "real deadline exits 124" "$RS" 124
expect "the deadline prints the identity line once" "$(grep -Ec "$RUNNER_STARTED_RE" "$TMP/rerr")" 1
noreason "the deadline prints no reason word" timeout
gone "$(cname)" "no container survives the deadline (detached grandchild included)"

# ===== 2. identity, trust and the protected supervisor (T26) =========================================
rr -- sh -c 'set -- $(sed -n "s/^Groups://p" /proc/self/status); { [ $# = 0 ] || [ "$*" = 1000 ]; } && [ "$(id -u)" = 1000 ] && [ "$(id -g)" = 1000 ]'
expect "child is 1000:1000 and its Groups line is empty or exactly its primary GID 1000" "$RS" 0
TAMPER="$CBAR"'
tampered() { printf %s "$1" >/tmp/tamper.code; touch /tmp/tampered; n=0; while [ ! -e /tmp/exit ] && [ "$n" -lt 600 ]; do sleep 1; n=$((n + 1)); done; exit "$1"; }
for f in /usr/bin/stat /usr/bin/sh /usr/bin/cat; do
	if true 2>/dev/null >"$f"; then tampered 11; fi
	if chmod 0777 "$f" 2>/dev/null; then tampered 12; fi
	if rm -f "$f" 2>/dev/null && [ ! -e "$f" ]; then tampered 13; fi
	if mv "$f" /tmp/moved 2>/dev/null; then tampered 14; fi
done
if true 2>/dev/null >/usr/local/bin/stat; then tampered 15; fi
if true 2>/dev/null >/etc/ld.so.preload; then tampered 16; fi
if echo x 2>/dev/null >>/usr/local/share/boxset/inputs.sha256; then tampered 17; fi
touch /tmp/done
n=0; while [ ! -e /tmp/exit ] && [ "$n" -lt 600 ]; do sleep 1; n=$((n + 1)); done'
a_no_tamper() { # holds when the child cannot alter any supervisor binary or manifest. A successful attempt is the child's own receipt (/tmp/tampered, its code in /tmp/tamper.code), written with unaffected primitives while the child stays live
	# and held: the parent observes that exact success, and the independent hashes, before any release or cleanup. A generic early end of the child is not evidence.
	bg_run tamper "$1" -- sh -c "$TAMPER"
	_c=$(bg_ctr tamper) || { OBS="no container"; SETUP=1; return 1; }
	if ! bg_wait "$_c" /tmp/ready; then OBS="child never ready"; SETUP=1; kill -KILL "$BG_PID" 2>/dev/null; return 1; fi
	_pre=$(sup_hashes "$_c") || { OBS="the pre-attempt supervisor hash query failed or its four records are malformed"; SETUP=1; kill -KILL "$BG_PID" 2>/dev/null; return 1; }
	bg_touch "$_c" /tmp/go || { OBS="the child could not be released"; SETUP=1; kill -KILL "$BG_PID" 2>/dev/null; return 1; }
	_ts=
	_i=0
	while [ "$_i" -lt 600 ]; do
		if cx_obs "$_c" /tmp/tampered; then _ts=tampered; break; fi
		if cx_obs "$_c" /tmp/done; then _ts=done; break; fi
		kill -0 "$BG_PID" 2>/dev/null || { _ts=ended; break; }
		sleep 1
		_i=$((_i + 1))
	done
	case $_ts in
	tampered | done) ;;
	*)
		OBS="the child neither completed its attempts nor held at a successful one (state '${_ts:-timeout}')"
		SETUP=1
		kill -KILL "$BG_PID" 2>/dev/null
		bg_end tamper
		return 1
		;;
	esac
	_post=$(sup_hashes "$_c") || { OBS="the post-attempt supervisor hash query failed or its four records are malformed"; SETUP=1; bg_touch "$_c" /tmp/exit; bg_end tamper; return 1; }
	_tc=
	if [ "$_ts" = tampered ]; then _tc=$(cx "$_c" /usr/bin/cat /tmp/tamper.code 2>/dev/null) || _tc=; fi
	bg_touch "$_c" /tmp/exit
	bg_end tamper
	if [ "$_ts" = tampered ]; then
		OBS="a tamper attempt succeeded (code '${_tc:-unread}') with the child held live; hashes equal: $([ "$_pre" = "$_post" ] && echo yes || echo NO), released child status $RS"
		case $_tc in 11 | 12 | 13 | 14 | 15 | 16 | 17) ;; *) SETUP=1; return 1 ;; esac
		# an in-place truncation (code 11) must also show in the independent hashes taken while the child was held
		{ [ "$_tc" != 11 ] || [ "$_pre" != "$_post" ]; } || { SETUP=1; return 1; }
		reached
		return 1
	fi
	OBS="child status $RS, hashes equal: $([ "$_pre" = "$_post" ] && echo yes || echo NO)"
	reached
	[ "$RS" = 0 ] && [ "$_pre" = "$_post" ]
}
holds "child cannot write, truncate, replace or chmod supervisor binaries, preload or manifest; hashes unchanged" a_no_tamper "$RUNNER"

# ===== 3. issue-draft publication and the refused write roots (T26) ==========================================
# --write publishes only the fixed names the child created under /src/docs/spikes/issue-drafts (s5-admission.md and s5-tools.md, at most
# 64 KiB each) once the container stopped. /src/docs/spikes is 1777, so the child creates the root directory and its files itself; a name it never
# created is not an error and is not published. The root is an ordinary directory of the image: no mounted map and no precreated file. Every other path is
# dev-run: write_path_invalid (status 125, before Docker, no child).
DRAFTDIR=$ISO/docs/spikes/issue-drafts
MKD='mkdir -p /src/docs/spikes/issue-drafts'
rm -rf "$DRAFTDIR"
rr --write docs/spikes/issue-drafts -- sh -c "$MKD && printf draft >/src/docs/spikes/issue-drafts/s5-admission.md"
expect "initially absent draft root publishes s5-admission.md" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null)" "0:draft"
expect "a draft name the child never created stays absent and the run exits 0" "$([ -e "$DRAFTDIR/s5-tools.md" ] && echo present || echo absent):$(find "$DRAFTDIR" -mindepth 1 -printf '%f ' 2>/dev/null)" "absent:s5-admission.md "
rm -rf "$DRAFTDIR"
rr --write docs/spikes/issue-drafts -- sh -c "$MKD && printf adm >/src/docs/spikes/issue-drafts/s5-admission.md && printf tools >/src/docs/spikes/issue-drafts/s5-tools.md"
expect "both draft names the child created are published with its bytes" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null):$(cat "$DRAFTDIR/s5-tools.md" 2>/dev/null)" "0:adm:tools"
rm -rf "$DRAFTDIR"
rr --write docs/spikes/issue-drafts -- true
expect "a child that creates no draft publishes nothing and leaves no draft root" "$RS:$([ -e "$DRAFTDIR" ] && echo present || echo absent)" "0:absent"
mkdir -p "$DRAFTDIR"
printf 'prior\n' >"$DRAFTDIR/s5-admission.md"
chmod 0600 "$DRAFTDIR/s5-admission.md"
rr --write docs/spikes/issue-drafts -- sh -c "$MKD && printf new >/src/docs/spikes/issue-drafts/s5-admission.md"
expect "a published draft replaces the prior draft with the child's bytes and mode 0644" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null):$(find "$DRAFTDIR/s5-admission.md" -printf '%m' 2>/dev/null)" "0:new:644"
rm -rf "$DRAFTDIR"
rr -s 7 --write docs/spikes/issue-drafts -- sh -c "$MKD && printf draft >/src/docs/spikes/issue-drafts/s5-admission.md; exit 7"
expect "nonzero child: the draft is published and the status kept" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null)" "7:draft"
rm -rf "$DRAFTDIR"
rr -w draft_overflow --write docs/spikes/issue-drafts -- sh -c "$MKD && yes a | head -c 65537 >/src/docs/spikes/issue-drafts/s5-admission.md"
expect "a draft over 64 KiB is refused" "$RS" 125
reason "draft overflow reason" draft_overflow
expect "an oversize draft publishes nothing" "$([ -e "$DRAFTDIR" ] && echo present || echo absent)" absent
rm -rf "$DRAFTDIR"
rr --write docs/spikes/issue-drafts -- sh -c "$MKD && yes a | head -c 65536 >/src/docs/spikes/issue-drafts/s5-admission.md"
expect "an exactly 64 KiB draft publishes" "$RS:$(wc -c <"$DRAFTDIR/s5-admission.md" 2>/dev/null | tr -d ' ')" "0:65536"
rm -rf "$DRAFTDIR"

# refused paths: no child, no publication, nothing changed on the host
before=$(tree_hash)
for w in testdata/parser '../x' '/tmp/x' 'testdata/parser/../../x' './testdata/parser' 'testdata/parser/' 'testdata//parser' docs testdata docs/spikes 'docs/spikes/data' 'docs/spikes/issue-drafts/' 'docs/spikes/data/bench-20260101T000000Z/samples'; do
	rr -w write_path_invalid --write "$w" -- true
	if [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then pass "write path '$w' refused ($(grep -o 'dev-run: [a-z_]*' "$TMP/rerr" | head -n 1))"; else fail "write path '$w'" "status $RS"; fi
done
expect "refused paths changed nothing on the host" "$(tree_hash)" "$before"
# ===== 3b. fixture-set publication and its refused roots ======================================================
# --write internal/outbound/testdata/fixtures/<set> publishes exactly exchanges.json, at most 8 MiB, and only when the
# child exited 0. The set name is the runner's own predicate: one lower-case [a-z0-9-] word of at most 32 characters,
# never a path.
FIXDIR=$ISO/internal/outbound/testdata/fixtures/outbound-contract
FIXORIG=$TMP/fixture-orig.json
if [ -f "$FIXDIR/exchanges.json" ]; then cp "$FIXDIR/exchanges.json" "$FIXORIG" || exit 125; fi
MKFIX='mkdir -p /src/internal/outbound/testdata/fixtures/outbound-contract'
rr --write internal/outbound/testdata/fixtures/outbound-contract -- sh -c "$MKFIX && printf '{\"schema\":1}' >/src/internal/outbound/testdata/fixtures/outbound-contract/exchanges.json"
expect "a fixture set the child wrote is published on exit 0" "$RS:$(cat "$FIXDIR/exchanges.json" 2>/dev/null)" '0:{"schema":1}'
rr -s 7 --write internal/outbound/testdata/fixtures/outbound-contract -- sh -c "$MKFIX && printf changed >/src/internal/outbound/testdata/fixtures/outbound-contract/exchanges.json; exit 7"
expect "a nonzero recording publishes nothing and keeps the set" "$RS:$(cat "$FIXDIR/exchanges.json" 2>/dev/null)" '7:{"schema":1}'
rr -w draft_overflow --write internal/outbound/testdata/fixtures/outbound-contract -- sh -c "$MKFIX && yes a | head -c 8388609 >/src/internal/outbound/testdata/fixtures/outbound-contract/exchanges.json"
expect "a fixture file over 8 MiB is refused" "$RS" 125
reason "fixture overflow reason" draft_overflow
expect "an oversize fixture publishes nothing" "$(cat "$FIXDIR/exchanges.json" 2>/dev/null)" '{"schema":1}'
rr --write internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -- sh -c 'mkdir -p /src/internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa && printf set >/src/internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/exchanges.json'
expect "a 32-character set name is a write root" "$RS:$(cat "$ISO/internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/exchanges.json" 2>/dev/null)" "0:set"
rm -rf "$ISO/internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
for w in internal/outbound/testdata/fixtures/Outbound-Contract internal/outbound/testdata/fixtures internal/outbound/testdata/fixtures/ internal/outbound/testdata/fixtures/a/b internal/outbound/testdata/fixtures/../outbound-contract internal/outbound/testdata/fixtures/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; do
	rr -w write_path_invalid --write "$w" -- true
	if [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then pass "fixture write path '$w' refused ($(grep -o 'dev-run: [a-z_]*' "$TMP/rerr" | head -n 1))"; else fail "fixture write path '$w'" "status $RS"; fi
done
# a symlinked set is a linked root, refused before Docker
ln -s "$CANARY" "$ISO/internal/outbound/testdata/fixtures/linked-set"
rr -w write_root_invalid --write internal/outbound/testdata/fixtures/linked-set -- true
expect "symlinked fixture set refused" "$RS" 125
reason "symlinked fixture set reason" write_root_invalid
rm -f "$ISO/internal/outbound/testdata/fixtures/linked-set"
if [ -f "$FIXORIG" ]; then cp "$FIXORIG" "$FIXDIR/exchanges.json" || exit 125; else rm -rf "$FIXDIR"; fi

# a symlinked write root or ancestor is refused before Docker as write_root_invalid
mkdir -p "$ISO/docs/spikes"
ln -s "$CANARY" "$DRAFTDIR"
rr -w write_root_invalid --write docs/spikes/issue-drafts -- true
expect "symlinked write root refused" "$RS" 125
reason "symlink root reason" write_root_invalid
rm -f "$DRAFTDIR"
mv "$ISO/docs/spikes" "$ISO/docs/spikes.real"
ln -s "$CANARY" "$ISO/docs/spikes"
rr -w write_root_invalid --write docs/spikes/issue-drafts -- true
expect "symlinked ancestor refused" "$RS" 125
reason "symlink ancestor reason" write_root_invalid
rm -f "$ISO/docs/spikes"
mv "$ISO/docs/spikes.real" "$ISO/docs/spikes"
expect "canary directory untouched by refusals" "$(find "$CANARY" | LC_ALL=C sort | tr '\n' ' ')" "$CANARY $CANARY/canary.txt "
rm -rf "$DRAFTDIR"

# owned removal: a checked removal that fails ends the run cleanup_failed after the child ran; the mutant ignores that failure
variant fault-rm 'remove_container "$CID" "$CTR" || { CLEANFAIL=1; [ "$CHILD" != 0 ] && die cleanup_failed "$CHILD"; die cleanup_failed; }' 'false || { CLEANFAIL=1; die cleanup_failed; }'
variant mut-cleanup-ignored 'remove_container "$CID" "$CTR" || { CLEANFAIL=1; [ "$CHILD" != 0 ] && die cleanup_failed "$CHILD"; die cleanup_failed; }' 'false || :'
a_rm_fault() { # holds when a failed checked removal ends the run cleanup_failed
	rrx "$ISO" "$1" -- true
	_cn=$(cname)
	OBS="status $RS, container $_cn, $(grep -o 'dev-run: [a-z_]*' "$TMP/rerr" | tail -n 1)"
	[ -n "$_cn" ] || { SETUP=1; return 1; }
	{ { [ "$RS" = 125 ] && grep -Fq 'dev-run: cleanup_failed' "$TMP/rerr"; } || [ "$RS" = 0 ]; } && reached
	[ "$RS" = 125 ] && grep -Fq 'dev-run: cleanup_failed' "$TMP/rerr"
}
redgreen "ignored-cleanup mutant" a_rm_fault "$MUT/mut-cleanup-ignored.sh" "$MUT/fault-rm.sh"

# ===== 6. redaction and least environment through the real runner (T02) ========================================
S=zq-synthetic-secret-7X
secret_run() { # secret_run [-w WORD] [-s STATUS] VALUE ARGS...: parent secret via a selected variable name; a fresh plain case whose target is plain_target and whose intended status is declared as for rr
	_srw=
	_srs=
	while :; do
		case ${1:-} in
		-w)
			_srw=$2
			shift 2
			;;
		-s)
			_srs=$2
			shift 2
			;;
		*) break ;;
		esac
	done
	_v=$1
	shift
	rg_reset
	(cd "$ISO" && BOXSET_TEST_SECRET=$_v "$RUNNER" "$@") >"$TMP/rout" 2>"$TMP/rerr"
	RS=$?
	driver_run_owned "$(cname)" || { SETUP=1; return 1; }
	plain_seen "$_srw" "$_srs"
}
secret_run "$S" -- sh -c 'printf %s "$1"' x "$S"
expect "a secret the child prints is exactly the marker" "$RS:$(cat "$TMP/rout")" "0:[REDACTED]"
secret_run "$S" -- sh -c 'printf pre-; printf zq-synthetic; sleep 1; printf %s -secret-7X; printf -- -post'
expect "a secret split across writes is masked with prefix and suffix preserved" "$RS:$(cat "$TMP/rout")" "0:pre-[REDACTED]-post"
secret_run ab -- sh -c 'printf xaby'
expect "a two-byte secret is masked" "$(cat "$TMP/rout")" "x[REDACTED]y"
secret_run 'line1
line2' -- sh -c 'printf "a line1\nline2 b"'
expect "a multiline secret is masked whole" "$(cat "$TMP/rout")" "a [REDACTED] b"
secret_run unused -- sh -c 'printf "%s" "https://user:pw@h.example/p?token=tt&k=v#f=g"'
expect "a URL credential absent from the environment is masked" "$(cat "$TMP/rout")" "https://[REDACTED]@h.example/p?token=[REDACTED]&k=[REDACTED]#f=[REDACTED]"
secret_run https -- sh -c 'printf "%s" "https://u:p@h/x?k=v"'
expect "a selected scheme inside a credential-bearing URL is masked together with the userinfo and the query value" "$RS:$(cat "$TMP/rout")" "0:[REDACTED]://[REDACTED]@h/x?k=[REDACTED]"
secret_run @ -- sh -c 'printf "%s" "https://u:p@h/x?k=v"'
expect "a selected at sign inside a credential-bearing URL keeps the userinfo and the query value masked" "$RS:$(cat "$TMP/rout")" "0:https://[REDACTED]h/x?k=[REDACTED]"
secret_run REDACTED -- sh -c 'printf "1REDACTED2"'
expect "a marker-overlapping secret terminates with one marker" "$RS:$(cat "$TMP/rout")" "0:1[REDACTED]2"
secret_run abc -- sh -c 'printf xabcy'
expect "an unterminated output is redacted" "$(cat "$TMP/rout")" "x[REDACTED]y"
# a plain control whose bytes are right but whose final runner status is not: a runner copy whose checked owned removal always fails, so the run ends cleanup_failed (125) after the correct redacted output. Through
# the real plain classifier that run earns no credit, whatever order its assertions would have been made in.
plain_late_failure_control() {
	_plo=$(
		META=0
		rg_reset
		(cd "$ISO" && BOXSET_TEST_SECRET=ab "$MUT/fault-rm.sh" -- sh -c 'printf xaby') >"$TMP/rout" 2>"$TMP/rerr"
		RS=$?
		plain_seen
		_plc=$(cat "$TMP/rout")
		{ [ "$_plc" = 'x[REDACTED]y' ] && [ "$RS" = 125 ] && grep -Fq 'dev-run: cleanup_failed' "$TMP/rerr"; } && printf 'PREMISE\n'
		pass "a two-byte secret is masked (late cleanup failure)"
		driver_run_owned "$(cname)" && driver_cleanup_owned || { printf 'dev-run-test: cleanup_failed\n' >&2; exit 125; }
	)
	_pl_status=$?
	if [ "$_pl_status" != 0 ]; then
		DRIVER_CLEANFAIL=1
		fail "plain late-failure cleanup" "ownership or cleanup failed with status $_pl_status"
		META=0
		return 1
	fi
	META=1
	expect "plain late-failure control: the premise holds (correct redacted bytes, final status 125 cleanup_failed, from the real provider)" "$(printf '%s\n' "$_plo" | grep -Fxc PREMISE)" 1
	expect "plain late-failure control: the credit of those correct bytes is refused because the final status is not the intended 0" "$(printf '%s\n' "$_plo" | grep -Fxc 'ok - a two-byte secret is masked (late cleanup failure)')" 0
	META=0
}
plain_late_failure_control
rr -- sh -c 'head -c 262144 /dev/zero | tr "\0" a'
expect "exactly 256 KiB raw passes" "$RS:$(wc -c <"$TMP/rout" | tr -d ' ')" "0:262144"
rr -w output_overflow -- sh -c 'head -c 262145 /dev/zero | tr "\0" a'
expect "256 KiB + 1 raw fails" "$RS" 125
reason "output overflow reason word" output_overflow
gone "$(cname)" "overflow: owned container removed at once"
rr -w output_overflow -- sh -c 'head -c 262145 /dev/zero'
expect "262145 NUL bytes fail as output_overflow (binary safe)" "$RS" 125
reason "NUL overflow reason" output_overflow
rr -- sh -c 'head -c 262144 /dev/zero'
expect "262144 NUL bytes pass and are all emitted" "$RS:$(wc -c <"$TMP/rout" | tr -d ' ')" "0:262144"
secret_run -w output_overflow a -- sh -c 'i=0; while [ $i -lt 32768 ]; do printf "a-"; i=$((i + 1)); done'
expect "a one-byte secret expanding past 256 KiB emitted is output_overflow" "$RS" 125
reason "expansion reason" output_overflow
a_unbounded() { # holds when an unbounded producer is cut off as output_overflow, never reported as the host deadline
	rrx "$ISO" "$1" --timeout 20 -- sh -c 'yes'
	OBS="status $RS, $(grep -o 'dev-run: [a-z_]*' "$TMP/rerr" | tail -n 1)"
	{ { [ "$RS" = 125 ] && grep -Fq 'dev-run: output_overflow' "$TMP/rerr"; } || [ "$RS" = 124 ]; } && reached
	[ "$RS" = 125 ] && grep -Fq 'dev-run: output_overflow' "$TMP/rerr"
}
holds "unbounded output stops the proof as output_overflow, not as the host deadline" a_unbounded "$RUNNER"
gone "$(cname)" "flooding child's container is gone"
rg_reset
(cd "$ISO" && "$RUNNER" -- sh -c 'printf out; sleep 1; printf more') >/dev/full 2>"$TMP/rerr"
RS=$?
driver_run_owned "$(cname)" || SETUP=1
plain_seen output_failed
expect "stdout to /dev/full is output_failed" "$RS" 125
reason "write failure reason" output_failed
a_redaction() { # holds when the child's secret never reaches the output
	(cd "$ISO" && BOXSET_TEST_SECRET=$S "$1" -- sh -c 'printf %s "$1"' x "$S") >"$TMP/rout" 2>"$TMP/rerr"
	RS=$?
	driver_run_owned "$(cname)" || { SETUP=1; return 1; }
	rerr_seen
	OBS="output '$(head -c 80 "$TMP/rout")'"
	[ "$RS" = 0 ] && [ -s "$TMP/rout" ] && reached
	[ "$RS" = 0 ] && ! grep -Fq "$S" "$TMP/rout" "$TMP/rerr"
}
# the host helper's -cap mode is the shell's only redaction of the child output: a compiled copy that passes the bytes through unredacted (the selection is still validated, -check and -tail unchanged) is RED
gvariant mut-redactor-bypass main.go 'return redactStream(newAutomaton(values), streamOpts{capN: *capN, raw: *raw, tail: *tail}, stdin, stdout)' 'if *capN >= 0 {
		_, _ = io.Copy(stdout, io.LimitReader(stdin, *capN))
		return exitOK
	}
	return redactStream(newAutomaton(values), streamOpts{capN: *capN, raw: *raw, tail: *tail}, stdin, stdout)'
redgreen "redactor-bypass mutant" a_redaction "$MUT/mut-redactor-bypass.sh" "$RUNNER"
# a draft is redacted like the output: an expanding value keeps the published draft, and a URL credential is masked in it
secret_run -s 1 ADM-003 --write docs/spikes/issue-drafts -- sh -c "$MKD && printf 'blocked ADM-003 end' >/src/docs/spikes/issue-drafts/s5-admission.md; exit 1"
expect "an expanding redaction keeps the published draft" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null)" "1:blocked [REDACTED] end"
rm -rf "$DRAFTDIR"
secret_run -s 1 unused --write docs/spikes/issue-drafts -- sh -c "$MKD && printf 'see https://aaaaaaaaa:bbbbbbbb@h/p?k=cccccccccccccccccccc end' >/src/docs/spikes/issue-drafts/s5-admission.md; exit 1"
expect "a shrinking redaction keeps the published draft" "$RS:$(cat "$DRAFTDIR/s5-admission.md" 2>/dev/null)" "1:see https://[REDACTED]@h/p?k=[REDACTED] end"
rm -rf "$DRAFTDIR"
secret_run "$S" -- env
envs=$(cat "$TMP/rout")
# the environment listing is the target: a failed run with empty output must not credit the absence or exactness assertions
case $envs in *HOME=*) [ "$RS" = 0 ] || SETUP=1 ;; *) SETUP=1 ;; esac
if printf '%s\n' "$envs" | grep -Fq "$S"; then fail "parent secret in child environment" "value present"; else pass "parent secret value is absent from the child"; fi
bad=
for line in $envs; do
	case ${line%%=*} in
	PATH | HOME | TMPDIR | LANG | LC_ALL | GOPATH | GOCACHE | GOMODCACHE | GOFLAGS | GOPROXY | GOSUMDB | GOTOOLCHAIN | GOTELEMETRY | GOENV | GOLANGCI_LINT_CACHE | BUN_INSTALL_CACHE_DIR | BUN_RUNTIME_TRANSPILER_CACHE_PATH | XDG_CACHE_HOME | DO_NOT_TRACK | PLAYWRIGHT_BROWSERS_PATH | PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD | HOSTNAME | PWD | SHLVL | _) ;;
	*) bad="$bad ${line%%=*}" ;;
	esac
done
expect "child environment is exactly the enumerated set" "$bad" ""
for v in PATH HOME TMPDIR LANG LC_ALL GOFLAGS GOPROXY GOTOOLCHAIN PLAYWRIGHT_BROWSERS_PATH GOCACHE; do
	case $envs in *"$v="*) pass "required variable $v survives" ;; *) fail "required variable $v" "missing" ;; esac
done

# nested secret-shaped files never enter the image
fiso nested-secret
mkdir -p "$FISO/web/src" "$FISO/internal/x" "$FISO/bench" "$FISO/testdata" || exit 125
for f in web/.env web/.env.local web/src/.env.production internal/x/.env bench/k.pem testdata/.npmrc; do
	[ ! -e "$FISO/$f" ] && [ ! -L "$FISO/$f" ] || exit 125
	printf 'NESTED_SENTINEL_%s=zz\n' "$(printf '%s' "$f" | tr '/.' '__')" >"$FISO/$f" || exit 125
done
rrp "$FISO" "$FISO/scripts/dev-run.sh" -- sh -c 'test -z "$(find /src \( -name ".env" -o -name ".env.*" -o -name "*.pem" -o -name "*.key" -o -name ".npmrc" -o -name ".netrc" \) -not -path "*/node_modules/*" -print)" && ! grep -rqs --exclude-dir=node_modules NESTED_SENTINEL /src'
expect "nested web/.env, web/.env.local, web/src/.env.production, internal/x/.env, bench/k.pem and testdata/.npmrc never enter the image" "$RS" 0
rm -rf "$FISO" || exit 125
rr -- sh -c 'test ! -e /var/run/docker.sock && ! command -v node >/dev/null && ! command -v docker >/dev/null && test ! -e /src/.env && test ! -e /src/reference && test ! -e /src/prototypes && test ! -e /src/design && test ! -e /src/.devrites && test ! -e /src/scripts/dev-run.sh && test ! -e /src/scripts/dev-run-test.sh && ! grep -rqs --exclude-dir=node_modules OWNER_SECRET_CANARY /src'
expect "no Node, Docker socket, .env, reference, prototypes, workspaces or runner/driver in the image" "$RS" 0
rr -- sh -c 'test -x /usr/local/libexec/boxset/capture-check && test -x /usr/local/libexec/boxset/redact && test "$(stat -c "%u %g %a" /usr/local/libexec/boxset/redact)" = "0 0 555" && test -d /usr/local/libexec/boxset/exec-error && test "$(stat -c "%u %g %a" /usr/local/libexec/boxset/exec-error)" = "0 0 555" && test ! -e /usr/local/bin/redact && test ! -e /src/redact'
expect "capture validator and installed native helper present root:root 0555 with empty exec-error mountpoint, host redactor absent from the proof image" "$RS" 0
rr -- sh -c "test \"\$(ls /ms-playwright)\" = chromium_headless_shell-$REV && test ! -e /ms-playwright/chromium-$REV"
expect "image holds only chromium_headless_shell and no full Chrome directory" "$RS" 0

# failing builds and start diagnostics are redacted tails
fiso fault-build
# the injected failing step prints its flood first and a credential-bearing URL line last, so the bounded tail still holds the line the redactor must mask
printf '\nRUN head -c 100000 /dev/zero | tr "\\0" x >&2; printf "\\nhttps://user:pw@h.example/x?token=tt\\n" >&2; exit 1\n' >"$TMP/fault-build.run" || exit 125
if ! awk -v fault="$TMP/fault-build.run" '
	/^FROM / {
		if (work) {
			while ((read_status = getline line < fault) > 0) print line
			if (read_status < 0) exit 1
			close(fault)
			inserted++
		}
		work = ($0 == "FROM dev AS work")
		if (work) stages++
	}
	{ print }
	END { if (stages != 1 || inserted != 1) exit 1 }
' "$FISO/deploy/dev/Dockerfile" >"$TMP/fault-build.Dockerfile"; then
	printf 'dev-run-test: work stage fixture setup failed\n' >&2
	exit 125
fi
mv "$TMP/fault-build.Dockerfile" "$FISO/deploy/dev/Dockerfile" || exit 125
rg_reset
(cd "$FISO" && BOXSET_TEST_SECRET=zz-build-secret "$FISO/scripts/dev-run.sh" -- true) >"$TMP/rout" 2>"$TMP/xerr"
RS=$?
# build_failed is this fault copy's intended outcome: only that exact line is exempt from infrastructure attribution (an earlier redactor,
# host or setup failure stays contamination), and the injected failing step must have run: its credential-bearing output line is in the tail, masked
if intended_refusal build_failed "$TMP/xerr" && grep -Fq 'https://[REDACTED]@h.example/x?token=[REDACTED]' "$TMP/xerr"; then reached; fi
expect "a failing image build is build_failed" "$RS" 125
if grep -Fq 'dev-run: build_failed' "$TMP/xerr"; then pass "build failure reason"; else fail "build failure reason" "stderr lacks 'dev-run: build_failed': $(head -c 400 "$TMP/xerr")"; fi
if grep -Fq 'user:pw' "$TMP/xerr"; then fail "build log credential" "URL userinfo leaked"; else pass "build diagnostics carry no URL credential"; fi
if grep -Eq '^\[dev-run: [0-9]+ earlier bytes omitted\]$' "$TMP/xerr" && [ "$(wc -c <"$TMP/xerr")" -le 70000 ]; then pass "build diagnostics are a bounded tail with the omitted-count line"; else fail "build tail" "size $(wc -c <"$TMP/xerr")"; fi
rm -rf "$FISO"

# ===== 8. destination and flag refusals =========================================================================
mkdir -p "$ISO/.devrites/work/boxset-test"
before=$(tree_hash)
for bad in "/tmp/screenshots-20260101T000000Z" ".devrites/work/boxset-test/../x/screenshots-20260101T000000Z" \
	".devrites/work/boxset-test/screenshots-2026" ".devrites/work/Bad_Slug/screenshots-20260101T000000Z" \
	".devrites/work/missing-parent/screenshots-20260101T000000Z" "./.devrites/work/boxset-test/screenshots-20260101T000000Z"; do
	rr -w capture_destination_invalid --capture "$bad" -- true
	if [ "$RS" = 125 ] && grep -Fq 'dev-run: capture_destination_invalid' "$TMP/rerr"; then pass "capture destination '$bad' refused"; else fail "capture destination '$bad'" "status $RS"; fi
done
existing=.devrites/work/boxset-test/screenshots-20260101T000000Z
mkdir "$ISO/$existing"
rr -w capture_destination_exists --capture "$existing" -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: capture_destination_exists' "$TMP/rerr"; then pass "existing capture DIR refused"; else fail "existing DIR" "status $RS"; fi
rmdir "$ISO/$existing"
linkdir=.devrites/work/boxset-test/screenshots-20260101T000001Z
ln -s "$CANARY" "$ISO/$linkdir"
rr -w capture_destination_exists --capture "$linkdir" -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: capture_destination_exists' "$TMP/rerr"; then pass "symlink capture DIR refused"; else fail "symlink DIR" "status $RS"; fi
rm -f "$ISO/$linkdir"
rr -w capture_flag_invalid --capture ".devrites/work/boxset-test/screenshots-20260101T000002Z" --bench 0-3 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: capture_flag_invalid' "$TMP/rerr"; then pass "--capture with --bench refused"; else fail "capture+bench" "status $RS"; fi
rr -w capture_flag_invalid --capture ".devrites/work/boxset-test/screenshots-20260101T000003Z" --capture ".devrites/work/boxset-test/screenshots-20260101T000004Z" -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: capture_flag_invalid' "$TMP/rerr"; then pass "duplicate --capture refused"; else fail "duplicate capture" "status $RS"; fi
rr -w bench_invalid --bench 0-3 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: bench_invalid side=write' "$TMP/rerr"; then pass "--bench without --write is refused before Docker"; else fail "bench" "status $RS"; fi
# bench_run [-w WORD] ARGS...: rrp against the isolated checkout with the benchmark configuration stage pinned empty, so a lost benchmark
# refusal stops there instead of at the image build and a RED stays one cheap refusal.
bench_run() {
	_bkw=
	while :; do
		case ${1:-} in
		-w | -s)
			_bkw="$_bkw $1 $2"
			shift 2
			;;
		*) break ;;
		esac
	done
	# shellcheck disable=SC2086
	rrp $_bkw "$ISO" env BOXSET_BENCH_CONFIG= "$RUNNER" "$@"
}
# bench_data_refusal NAME: this case's own run stopped before Docker as bench_invalid side=data and never side=write.
bench_data_refusal() {
	if [ "$RS" = 125 ] && grep -Fq 'dev-run: bench_invalid side=data' "$TMP/rerr" && ! grep -Fq 'bench_invalid side=write' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
		pass "$1"
	else
		fail "$1" "status $RS, $(head -c 200 "$TMP/rerr")"
	fi
}
# --timeout is whole seconds: up to 1800 s on every run, above that only with --bench and never above 3600. The deadline rule is decided
# before the benchmark block whatever else the invocation asks for, so a malformed form is refused even inside a well-formed benchmark
# invocation. An accepted deadline is proved by the next stage's own word, never by a pass.
rr -w write_path_invalid --write testdata/parser --timeout 600 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: write_path_invalid' "$TMP/rerr" && ! grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr"; then
	pass "--timeout 600 is accepted without --bench (the later write path is the refusal)"
else
	fail "--timeout 600 without --bench" "status $RS, $(head -c 200 "$TMP/rerr")"
fi
rr -w write_path_invalid --write testdata/parser --timeout 1800 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: write_path_invalid' "$TMP/rerr" && ! grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr"; then
	pass "--timeout 1800 is accepted without --bench (the later write path is the refusal)"
else
	fail "--timeout 1800 without --bench" "status $RS, $(head -c 200 "$TMP/rerr")"
fi
bench_run -w bench_unavailable --bench 0 --write docs/spikes/data/bench-20260101T000000Z/samples --timeout 3600 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: bench_unavailable side=config' "$TMP/rerr" && ! grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr"; then
	pass "--timeout 3600 is accepted with --bench (the next stage is the benchmark configuration)"
else
	fail "--timeout 3600 with --bench" "status $RS, $(head -c 200 "$TMP/rerr")"
fi
rr -w timeout_invalid --write testdata/parser --timeout 1801 -- true
if [ "$RS" = 125 ] && grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
	pass "--timeout 1801 is refused without --bench"
else
	fail "--timeout 1801 without --bench" "status $RS, $(head -c 200 "$TMP/rerr")"
fi
for t in '' 0 007 0600 60a 3601; do
	bench_run -w timeout_invalid --bench 0 --write docs/spikes/data/bench-20260101T000000Z/samples --timeout "$t" -- true
	if [ "$RS" = 125 ] && grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
		pass "--timeout '$t' is refused as timeout_invalid before Docker"
	else
		fail "--timeout '$t'" "status $RS, $(head -c 200 "$TMP/rerr")"
	fi
done
# The ordinary ceiling is load-bearing: a copy that lowers it back to 600 s refuses the 1800 s ordinary deadline
# as timeout_invalid, while the original admits it (the later write path is the refusal). The target is the
# deadline decision itself, reached on either word, so the regression is an attributable RED, not an unreached case.
a_ordinary_ceiling() { # holds when 1800 s is admitted without --bench (the later write path is the refusal)
	rrx "$ISO" "$1" --write testdata/parser --timeout 1800 -- true
	OBS="status $RS, $(head -c 120 "$TMP/rerr" | tr '\n' ' ')"
	{ [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" && grep -Eq 'dev-run: (write_path_invalid|timeout_invalid)' "$TMP/rerr"; } && reached
	[ "$RS" = 125 ] && grep -Fq 'dev-run: write_path_invalid' "$TMP/rerr" && ! grep -Fq 'dev-run: timeout_invalid' "$TMP/rerr"
}
variant mut-ordinary-ceiling '[ "$TIMEOUT" -le 1800 ]' '[ "$TIMEOUT" -le 600 ]'
redgreen "ordinary --timeout ceiling admits 1800 without --bench" a_ordinary_ceiling "$MUT/mut-ordinary-ceiling.sh" "$RUNNER"
# --bench-data is exactly the work child of this invocation's own --write run: refused before Docker as bench_invalid side=data — never
# side=write — and refused without --bench whatever else the invocation gets wrong. The link form points at the canary, so the canary's
# own listing is compared with the checkout's: the refusals change nothing on either.
bdata=docs/spikes/data
bbefore=$(tree_hash)
cbefore=$(find "$CANARY" | LC_ALL=C sort | tr '\n' ' ')
bench_run -w bench_invalid --bench-data "$bdata/bench-20260101T000001Z/work" --write "$bdata/bench-20260101T000001Z/samples" -- true
bench_data_refusal "--bench-data without --bench is refused as side=data, not side=write"
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000002Z/samples" --bench-data /tmp/bench-work -- true
bench_data_refusal "--bench-data with an absolute path is refused as side=data"
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000003Z/samples" --bench-data "$bdata/bench-20260101T000003Z/../bench-20260101T000003Z/work" -- true
bench_data_refusal "--bench-data holding .. is refused as side=data"
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000004Z/samples" --bench-data "$bdata/bench-20260101T000004Z/work" --bench-data "$bdata/bench-20260101T000004Z/work" -- true
bench_data_refusal "a repeated --bench-data is refused as side=data"
# the work child of another stamp than this invocation's own --write run: the one case only the same-stamp rule refuses
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000010Z/samples" --bench-data "$bdata/bench-20260101T000011Z/work" -- true
bench_data_refusal "--bench-data of another stamp than --write is refused as side=data"
mkdir -p "$ISO/$bdata" || exit 125
mkdir "$ISO/$bdata/bench-20260101T000020Z" || exit 125
ln -s "$CANARY" "$ISO/$bdata/bench-20260101T000020Z/work" || exit 125
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000020Z/samples" --bench-data "$bdata/bench-20260101T000020Z/work" -- true
bench_data_refusal "--bench-data that is a link is refused as side=data"
rm -f "$ISO/$bdata/bench-20260101T000020Z/work" || exit 125
rmdir "$ISO/$bdata/bench-20260101T000020Z" || exit 125
mkdir "$ISO/$bdata/bench-20260101T000021Z" || exit 125
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000021Z/samples" --bench-data "$bdata/bench-20260101T000021Z/work" -- true
bench_data_refusal "--bench-data under an already-existing run directory is refused as side=data"
rmdir "$ISO/$bdata/bench-20260101T000021Z" || exit 125
rmdir "$ISO/$bdata" || exit 125
# the same-stamp rule is discriminating: a copy with only that refusal removed runs on into the benchmark configuration
a_benchdata_stamp() { # holds when the work child of another stamp is refused as bench_invalid side=data
	rrx "$ISO" env BOXSET_BENCH_CONFIG= "$1" --bench 0 --write "$bdata/bench-20260101T000010Z/samples" --bench-data "$bdata/bench-20260101T000011Z/work" -- true
	OBS="status $RS, $(head -c 120 "$TMP/rerr" | tr '\n' ' ')"
	{ [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" && grep -Eq 'dev-run: bench_(invalid|unavailable)' "$TMP/rerr"; } && reached
	[ "$RS" = 125 ] && grep -Fq 'dev-run: bench_invalid side=data' "$TMP/rerr"
}
variant mut-benchdata-stamp '[ "${BENCHDATA%/work}" = "$BENCHRUN" ]' true
redgreen "bench-data of another stamp" a_benchdata_stamp "$MUT/mut-benchdata-stamp.sh" "$RUNNER"
# a link at an ancestor of --bench-data, never at the leaf: the run's own path is walked component by component, so a linked
# docs/spikes/data is refused as side=data here, before Docker. The leaf-link row above cannot discriminate that walk: its run
# directory already exists, so the fresh-run rule speaks first, and the walk could be inert without changing that row's outcome.
a_benchdata_ancestor() { # holds when a linked docs/spikes/data stops the run as bench_invalid side=data before Docker
	ln -s "$CANARY" "$ISO/$bdata" || {
		OBS="the ancestor link was not created"
		return 1
	}
	rrx "$ISO" env BOXSET_BENCH_CONFIG= "$1" --bench 0 --write "$bdata/bench-20260101T000030Z/samples" --bench-data "$bdata/bench-20260101T000030Z/work" -- true
	rm -f "$ISO/$bdata"
	OBS="status $RS, $(head -c 120 "$TMP/rerr" | tr '\n' ' ')"
	{ [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" && grep -Eq 'dev-run: bench_(invalid|unavailable)' "$TMP/rerr"; } && reached
	[ "$RS" = 125 ] && grep -Fq 'dev-run: bench_invalid side=data' "$TMP/rerr" && ! grep -Fq 'dev-run: bench_invalid side=write' "$TMP/rerr"
}
ln -s "$CANARY" "$ISO/$bdata" || exit 125
bench_run -w bench_invalid --bench 0 --write "$bdata/bench-20260101T000030Z/samples" --bench-data "$bdata/bench-20260101T000030Z/work" -- true
bench_data_refusal "a link at an ancestor of --bench-data (never at the leaf) is refused as side=data"
rm -f "$ISO/$bdata" || exit 125
# the walk is what refuses it: a copy whose walk is inert (the shape this round repaired) runs on into the benchmark configuration
variant mut-benchdata-ancestor 'for _c in docs docs/spikes docs/spikes/data "$BENCHRUN" "$BENCHDATA"; do' 'for _c in docs docs/docs/spikes docs/docs/spikes/data; do'
redgreen "bench-data under a linked ancestor" a_benchdata_ancestor "$MUT/mut-benchdata-ancestor.sh" "$RUNNER"
# the path shape of --bench-data is the pattern's refusal, not the same-stamp equality's: with the same-stamp refusal neutralised
# (mut-benchdata-stamp) both shape rows still stop as side=data, while a copy whose pattern is permissive as well lets them run on
# into the benchmark configuration. A mutant of the pattern line alone is invisible — the same word then comes from the same-stamp
# rule, which refuses every row the pattern refuses.
a_benchdata_shape() { # holds when an absolute --bench-data and one holding .. are both refused as bench_invalid side=data
	_sf=0
	for _sb in /tmp/bench-work "$bdata/bench-20260101T000041Z/../bench-20260101T000041Z/work"; do
		rrx "$ISO" env BOXSET_BENCH_CONFIG= "$1" --bench 0 --write "$bdata/bench-20260101T000041Z/samples" --bench-data "$_sb" -- true
		OBS="${OBS}[$_sb: status $RS, $(head -c 80 "$TMP/rerr" | tr '\n' ' ')]"
		{ [ "$RS" = 125 ] && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr" && grep -Eq 'dev-run: bench_(invalid|unavailable)' "$TMP/rerr"; } || { _sf=1; continue; }
		reached
		{ grep -Fq 'dev-run: bench_invalid side=data' "$TMP/rerr" && ! grep -Fq 'dev-run: bench_invalid side=write' "$TMP/rerr"; } || _sf=1
	done
	[ "$_sf" = 0 ]
}
variant mut-benchdata-shape 'docs/spikes/data/bench-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z/work) ;;' '*) ;;' '[ "${BENCHDATA%/work}" = "$BENCHRUN" ]' true
redgreen "bench-data path shape (the pattern, not the same-stamp rule)" a_benchdata_shape "$MUT/mut-benchdata-shape.sh" "$RUNNER"
holds "bench-data path shape is refused by the pattern alone" a_benchdata_shape "$MUT/mut-benchdata-stamp.sh"
expect "--bench-data and --timeout refusals changed nothing on the host" "$(tree_hash)|$(find "$CANARY" | LC_ALL=C sort | tr '\n' ' ')" "$bbefore|$cbefore"
# A benchmark placement is one top-level `*.slice` of this machine whose effective cpuset is exactly the
# reserved set: a path, `..`, whitespace, a leading dash, an empty stem, a non-slice name and an absent
# slice are all bench_invalid side=cgroup, never the opaque create_failed. The cgroup stage follows the
# configuration stage, so every row carries a real configuration directory.
mkdir -p "$TMP/benchcfg" || exit 125
bench_cg_refusal() { # $1 description: the run stopped before Docker as bench_invalid side=cgroup
	if [ "$RS" = 125 ] && grep -Fq 'dev-run: bench_invalid side=cgroup' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
		pass "$1"
	else
		fail "$1" "status $RS, $(head -c 200 "$TMP/rerr")"
	fi
}
for bad in 'foo/bar.slice' 'foo..slice' 'foo bar.slice' '-foo.slice' '.slice' 'foo' "$(printf 'a\nb.slice')" 'boxset-test-absent.slice'; do
	rrp -w bench_invalid "$ISO" env BOXSET_BENCH_CONFIG="$TMP/benchcfg" BOXSET_BENCH_CGROUP_PARENT="$bad" "$RUNNER" \
		--bench 0 --write "$bdata/bench-20260101T000060Z/samples" -- true
	bench_cg_refusal "benchmark placement '$bad' is refused as side=cgroup before Docker"
done
# The effective cpuset is what keeps the child off other cores: a slice that exists but holds other cores
# is refused too. The fixture root replaces the host's /sys/fs/cgroup in a copy, so the row does not depend
# on this host's own slices.
mkdir -p "$TMP/fakecg/bench-other.slice" || exit 125
printf '0-1\n' >"$TMP/fakecg/bench-other.slice/cpuset.cpus.effective" || exit 125
cp "$RUNNER" "$TMP/cg-runner.sh" || exit 125
chmod +x "$TMP/cg-runner.sh" || exit 125
mutate_file "$TMP/cg-runner.sh" '/sys/fs/cgroup/$BENCHCG/cpuset.cpus.effective' "$TMP/fakecg/\$BENCHCG/cpuset.cpus.effective" || exit 125
rrp -w bench_invalid "$ISO" env BOXSET_BENCH_CONFIG="$TMP/benchcfg" BOXSET_BENCH_CGROUP_PARENT=bench-other.slice "$TMP/cg-runner.sh" \
	--bench 0 --write "$bdata/bench-20260101T000061Z/samples" -- true
bench_cg_refusal "a placement whose effective cpuset holds other cores is refused as side=cgroup"
# The declared execution-only opt-in is exactly 1 under --bench: any other value, or a set value without
# --bench, is bench_invalid side=execution_only before Docker; unset or empty keeps the default path, whose
# next refusal here is the empty configuration, never execution_only.
eo_refusal() { # $1 description: the run stopped before Docker as bench_invalid side=execution_only
	if [ "$RS" = 125 ] && grep -Fxq 'dev-run: bench_invalid side=execution_only' "$TMP/rerr" && ! grep -Eq "$RUNNER_STARTED_RE" "$TMP/rerr"; then
		pass "$1"
	else
		fail "$1" "status $RS, $(head -c 200 "$TMP/rerr")"
	fi
}
for bad in 0 2 true 01 '1 ' ' 1' yes; do
	rrp -w bench_invalid "$ISO" env BOXSET_BENCH_CONFIG="$TMP/benchcfg" BOXSET_BENCH_EXECUTION_ONLY="$bad" "$RUNNER" \
		--bench 0 --write "$bdata/bench-20260101T000070Z/samples" -- true
	eo_refusal "execution-only declaration '$bad' is refused as side=execution_only before Docker"
done
for bad in 1 2; do
	rrp -w bench_invalid "$ISO" env BOXSET_BENCH_EXECUTION_ONLY="$bad" "$RUNNER" -- true
	eo_refusal "execution-only declaration '$bad' without --bench is refused before Docker"
done
for eo_val in unset '' 1; do
	case $eo_val in
	unset)
		rrp -w bench_unavailable "$ISO" env BOXSET_BENCH_CONFIG= "$RUNNER" \
			--bench 0 --write "$bdata/bench-20260101T000071Z/samples" -- true
		;;
	*)
		rrp -w bench_unavailable "$ISO" env BOXSET_BENCH_CONFIG= BOXSET_BENCH_EXECUTION_ONLY="$eo_val" "$RUNNER" \
			--bench 0 --write "$bdata/bench-20260101T000071Z/samples" -- true
		;;
	esac
	if [ "$RS" = 125 ] && grep -Fxq 'dev-run: bench_unavailable side=config' "$TMP/rerr" && ! grep -Fq 'execution_only' "$TMP/rerr"; then
		pass "execution-only declaration '${eo_val}' keeps the default path (the empty config is the refusal)"
	else
		fail "execution-only default path '${eo_val}'" "status $RS, $(head -c 200 "$TMP/rerr")"
	fi
done
# The mount-table fallback reads the field after the `-` separator, never a fixed position: a bind's
# mountinfo line without optional fields carries the mount source (/dev/md4) in field 9, which the old
# parse read as the filesystem word and turned into data_mounted=false. The runner's own parser is
# extracted and handed fixture tables, and the mutant is that old parse.
a_mountinfo_fstype() { # $1 runner: both fixture shapes parse to "8:5 xfs"
	_s=$TMP/mountinfo-fns.sh
	_f=$TMP/mountinfo.table
	cleanup_extract "$_s" "$1" bench_mount_devfs 2>/dev/null || { OBS="parser extraction failed"; return 1; }
	_sf=0
	for _opt in '' 'shared:12 '; do
		printf '36 35 8:5 /work /bench-data rw,relatime %s- xfs /dev/md4 rw\n' "$_opt" >"$_f" || { OBS="fixture setup failed"; return 1; }
		_got=$(sh -c '. "$1"; bench_mount_devfs "$2"' sh "$_s" "$_f")
		OBS="${OBS}[$_opt: '$_got']"
		[ "$_got" = '8:5 xfs' ] || _sf=1
	done
	reached
	[ "$_sf" = 0 ]
}
variant mut-mountinfo-source 'print $3, $(i + 1); exit }' 'print $9; exit }'
redgreen "mount-table fallback reads the fstype after '-' and the mount's device" a_mountinfo_fstype "$MUT/mut-mountinfo-source.sh" "$RUNNER"
mkdir -p "$TMP/shim"
for t in sh docker id mkdir rmdir ln rm mv head tail wc cat sha256sum timeout date grep find tr od dirname; do
	p=$(command -v "$t") && ln -sf "$p" "$TMP/shim/$t"
done
rg_reset
(cd "$ISO" && PATH=$TMP/shim "$RUNNER" --capture ".devrites/work/boxset-test/screenshots-20260101T000005Z" -- true) >"$TMP/rout" 2>"$TMP/xerr"
RS=$?
# the host-tool refusal is the intended outcome of these shim runs, judged on their own stderr
intended_refusal host_tool_missing "$TMP/xerr" && reached
if [ "$RS" = 125 ] && grep -Fq 'dev-run: host_tool_missing' "$TMP/xerr"; then pass "missing host tool refused before Docker (capture)"; else fail "host tool" "status $RS"; fi
rg_reset
(cd "$ISO" && PATH=$TMP/shim "$RUNNER" -- true) >"$TMP/rout" 2>"$TMP/xerr"
RS=$?
intended_refusal host_tool_missing "$TMP/xerr" && reached
if [ "$RS" = 125 ] && grep -Fq 'dev-run: host_tool_missing' "$TMP/xerr"; then pass "missing host tool refused before Docker"; else fail "host tool" "status $RS"; fi
[ -d "$ISO/.devrites/work/boxset-test" ] || SETUP=1
expect "refusals created no capture directory" "$(find "$ISO/.devrites" -mindepth 3 | wc -l | tr -d ' ')" 0
expect "refusals changed nothing else" "$(tree_hash)" "$before"

# The real observation must preserve the 97% floor, including bounded rescans.
a_task_bound() { # RUNNER: exact 97% publishes under that runner's own task-count bound
	obs_fns "$TMP/obs-bound-fns.sh" "$1" || {
		OBS="extraction failed"
		return 1
	}
	reached
	[ "$(obs_fixture "$TMP/obsbound" 0 970 "$TMP/obs-bound-fns.sh" 1000)" = '0:1:2:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0' ]
}
ctl_begin
if ! obs_fns "$TMP/obs-fns.sh" "$SRC/scripts/dev-run.sh"; then
	fail "observation view" "the real bench_obs, bench_must and die could not be extracted from scripts/dev-run.sh"
else
	expect "observation view shortfall is re-read, never assumed: a scan read short once publishes the re-read" "$(obs_fixture "$TMP/obs1" 1)" '0:1:4:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0'
	expect "observation view shortfall is re-read, never assumed: a second re-read is the last reading, and it publishes" "$(obs_fixture "$TMP/obs2" 2)" '0:1:6:::1700000000 0 0 1200 8192 0 0 ext4 1 1 0'
	expect "observation view task-count bound: a shortfall at every reading still fails closed as bench_evidence_failed" "$(obs_fixture "$TMP/obs3" 5)" '125:0:10:BD-TASK-SCAN:before:kernel_tasks:loadavg:total:bounds :dev-run: bench_scan stage=before tasks=100 total=1020 scans=5|dev-run: bench_evidence_failed|:'
	variant mut-task-bound '-ge $((_tot * 97))' '-ge $((_tot * 98))'
	redgreen "observation view task-count bound: exact 97% publishes; a stricter floor reddens it" a_task_bound "$MUT/mut-task-bound.sh" "$RUNNER"
fi

# ===== 9. capture provider: real pinned chrome-headless-shell, no Bun, no Playwright ==============================
HEAD_JS="B=/ms-playwright/chromium_headless_shell-$REV/chrome-headless-shell-linux64/chrome-headless-shell
if [ ! -x \"\$B\" ] || ! \"\$B\" --version >/dev/null 2>&1; then echo T31-PROVIDER-UNAVAILABLE; exit 3; fi
mkdir -p /tmp/boxset-shot
"
SHOOT_FN='
shoot() {
	name=$1; mode=$2; vp=$3; w=$4; h=$5
	bits=; rest=$BOXSET_CAPTURE_CHALLENGE
	while [ -n "$rest" ]; do
		c=${rest%"${rest#?}"}; rest=${rest#?}
		case $c in
		0) q=0000;; 1) q=0001;; 2) q=0010;; 3) q=0011;; 4) q=0100;; 5) q=0101;; 6) q=0110;; 7) q=0111;;
		8) q=1000;; 9) q=1001;; a) q=1010;; b) q=1011;; c) q=1100;; d) q=1101;; e) q=1110;; f) q=1111;;
		esac
		bits=$bits$q
	done
	bits=$bits$mode$vp
	html=/tmp/$name.html
	{
		printf "<!doctype html><meta charset=utf-8><style>html,body{margin:0;background:#fff}div{position:fixed;width:8px;height:8px}p{position:fixed;left:8px;margin:0;font:14px sans-serif;color:#000}</style>"
		printf "<p style=\"top:%spx\">boxset-capture %s %s.png %sx%s@1</p>" $((h-48)) "$BOXSET_CAPTURE_CHALLENGE" "$name" "$w" "$h"
		k=0; rest=$bits
		while [ -n "$rest" ]; do
			bit=${rest%"${rest#?}"}; rest=${rest#?}
			if [ "$bit" = 1 ]; then col="#000"; else col="#fff"; fi
			printf "<div style=\"left:%spx;top:%spx;background:%s\"></div>" $((8*(k%33))) $((h-16+8*(k/33))) "$col"
			k=$((k+1))
		done
	} >"$html"
	"$B" --headless --no-sandbox --hide-scrollbars --force-device-scale-factor=1 --window-size="$w,$h" --screenshot="/tmp/boxset-shot/$name.png" "file://$html" >/dev/null 2>&1
	[ -s "/tmp/boxset-shot/$name.png" ] || { echo T31-PROVIDER-UNAVAILABLE; exit 3; }
	cat "/tmp/boxset-shot/$name.png" >"/capture/$name.png" || exit 1
}
shoot_all() { shoot dev-desktop 0 0 1440 900; shoot dev-mobile 0 1 390 844; shoot preview-desktop 1 0 1440 900; shoot preview-mobile 1 1 390 844; }
'
BASE="$HEAD_JS$SHOOT_FN"

provider_unavailable() { [ "$RS" = 3 ] && grep -Fq T31-PROVIDER-UNAVAILABLE "$TMP/rout"; }
capture_run() { # capture_run [-w WORD] [-s STATUS] SCRIPT [runner args]: sets CAP RS; the case's target is plain_target (the child started, or the runner's own fixed WORD) and its intended status is declared as for rr
	_cra=
	while :; do
		case ${1:-} in
		-w | -s)
			_cra="$_cra $1 $2"
			shift 2
			;;
		*) break ;;
		esac
	done
	_script=$1
	shift
	CAP=$(capdir)
	# shellcheck disable=SC2086
	rr $_cra --capture "$CAP" "$@" -- sh -c "$BASE$_script"
}
assert_no_publication() { # assert_no_publication NAME
	if [ ! -e "$ISO/$CAP" ] && [ ! -L "$ISO/$CAP" ]; then pass "$1: nothing published, DIR removed"; else fail "$1" "DIR still present"; fi
}

capture_run 'shoot_all'
if provider_unavailable; then
	printf 'T31-PROVIDER-UNAVAILABLE: pinned chrome-headless-shell binary or flag missing\n'
	exit 3
fi
expect "provider capture exits 0" "$RS" 0
pass_line=$(grep '^DEV-RUN-CAPTURE-PASS' "$TMP/rout")
ch=${pass_line##*challenge=}
if grep -Eq "^DEV-RUN-CAPTURE-PASS files=4 bytes=[0-9]+ dir=$CAP challenge=[0-9a-f]{16}\$" "$TMP/rout"; then pass "capture PASS line is the runner's locator"; else fail "capture PASS line" "$(cat "$TMP/rout")"; fi
D=$ISO/$CAP
# The published directory is the target of every dependent observation below. When the capture did not complete (status,
# PASS locator and published directory) that failure is already retained above, and no dependent file-shape observation may
# be credited vacuously from a missing directory or abort the proof on a missing file.
CAPOK=0
if [ "$RS" = 0 ] && [ -n "$pass_line" ] && [ -d "$D" ]; then CAPOK=1; else SETUP=1; fi
expect "exactly five regular published entries" "$(find "$D" -mindepth 1 2>/dev/null | LC_ALL=C sort | tr '\n' ' ')" "$D/capture.manifest $D/dev-desktop.png $D/dev-mobile.png $D/preview-desktop.png $D/preview-mobile.png "
expect "no non-regular entries" "$(find "$D" -mindepth 1 ! -type f | wc -l | tr -d ' ')" 0
expect "files are 0644" "$(find "$D" -mindepth 1 ! -perm 644 | wc -l | tr -d ' ')" 0
expect "DIR is 0700" "$(find "$D" -maxdepth 0 -perm 700 | wc -l | tr -d ' ')" 1
expect "dev-desktop is 1440x900" "$(png_dims "$D/dev-desktop.png")" 1440x900
expect "preview-desktop is 1440x900" "$(png_dims "$D/preview-desktop.png")" 1440x900
expect "dev-mobile is 390x844" "$(png_dims "$D/dev-mobile.png")" 390x844
expect "preview-mobile is 390x844" "$(png_dims "$D/preview-mobile.png")" 390x844
want="boxset-capture 1
challenge $ch"
for n in dev-desktop dev-mobile preview-desktop preview-mobile; do
	if [ -f "$D/$n.png" ]; then
		set -- $(sha256sum "$D/$n.png")
		want="$want
$1 $(wc -c <"$D/$n.png" | tr -d ' ') $n.png"
	else
		SETUP=1
		want="$want
missing $n.png"
	fi
done
expect "manifest matches recomputed hashes, sizes and challenge" "$(cat "$D/capture.manifest" 2>/dev/null)" "$want"
replay_b64=
if [ "$CAPOK" = 1 ]; then
	cp "$D/dev-desktop.png" "$TMP/replay-A.png"
	replay_b64=$(base64 -w0 "$TMP/replay-A.png")
fi

# --- capture controls through the same runner (T31) -------------------------------------------------
capture_run -w capture_missing 'shoot_all; : >/capture/preview-mobile.png'
expect "an empty (truncated) preview-mobile is capture_missing" "$RS" 125
reason "empty reason" capture_missing
assert_no_publication "empty file"
capture_run -w capture_not_png 'shoot_all; cat /etc/passwd >/capture/dev-mobile.png'
expect "/etc/passwd bytes written in place are capture_not_png" "$RS" 125
reason "passwd reason" capture_not_png
if grep -Fq 'root:' "$TMP/rout" "$TMP/rerr"; then fail "passwd bytes" "leaked to output"; else pass "passwd bytes never published"; fi
assert_no_publication "passwd bytes"
capture_run -w capture_oversize 'shoot_all; head -c 2097153 /dev/zero >/capture/dev-mobile.png'
expect "2097153 bytes in place are capture_oversize" "$RS" 125
reason "oversize reason" capture_oversize
assert_no_publication "oversize"
capture_run -w capture_dimensions 'shoot_all; shoot dev-mobile 0 1 390 845'
expect "wrong dimensions refused" "$RS" 125
reason "dimensions reason" capture_dimensions
assert_no_publication "wrong dimensions"
APNG='cat > /tmp/apng.go <<"GO"
package main

import (
	"encoding/binary"
	"hash/crc32"
	"os"
)

func main() {
	d, err := os.ReadFile(os.Args[1])
	if err != nil {
		os.Exit(1)
	}
	chunk := binary.BigEndian.AppendUint32(nil, 8)
	chunk = append(chunk, "acTL"...)
	chunk = binary.BigEndian.AppendUint32(chunk, 1)
	chunk = binary.BigEndian.AppendUint32(chunk, 0)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	at := 8 + 25
	out := append(append(append([]byte{}, d[:at]...), chunk...), d[at:]...)
	if err := os.WriteFile(os.Args[1], out, 0o644); err != nil {
		os.Exit(1)
	}
}
GO
(cd /tmp && go run apng.go /capture/dev-mobile.png)
'
capture_run -w capture_not_static "shoot_all; $APNG"
expect "APNG refused" "$RS" 125
reason "APNG reason" capture_not_static
assert_no_publication "APNG"
capture_run -w capture_challenge_mismatch "shoot_all; printf %s '$replay_b64' | base64 -d >/capture/dev-desktop.png"
# the replayed capture comes from the first capture: when that one did not complete there is nothing to replay, whatever the reset above cleared
[ -n "$replay_b64" ] || SETUP=1
expect "run-A replay under run-B challenge refused" "$RS" 125
reason "replay reason" capture_challenge_mismatch
assert_no_publication "replay"
capture_run -w capture_missing 'shoot_all; echo "DEV-RUN-CAPTURE-PASS files=4 bytes=1 dir=x challenge=0000000000000000"; : >/capture/dev-mobile.png'
expect "fake printed PASS without real files is refused" "$RS" 125
assert_no_publication "fake PASS"
capture_run -s 7 'shoot_all; exit 7'
expect "nonzero child exit propagates over valid files" "$RS" 7
assert_no_publication "nonzero child"
capture_run -s 124 'shoot_all; sleep 100' --timeout 3
expect "hung child times out" "$RS" 124
noreason "hung child's deadline prints no reason word" timeout
assert_no_publication "hung child"
gone "$(cname)" "hung child's container is gone"
rr -s 3 --capture "$(capdir)" -- sh -c 'B=/nonexistent; if [ ! -x "$B" ]; then echo T31-PROVIDER-UNAVAILABLE; exit 3; fi'
if [ "$RS" = 3 ] && grep -Fq T31-PROVIDER-UNAVAILABLE "$TMP/rout"; then pass "unavailable provider is exit 3, distinct from an assertion failure"; else fail "provider unavailable" "status $RS"; fi
capture_run -s 1 'shoot_all; false'
expect "a failed in-place copy or assertion is exit 1, not 3" "$RS" 1

# ---- closure-window helpers: cf_natural, cf_terminal and cf_final are the producers the permanent self-check above extracts from this file and perturbs.
# No full-run case uses them: the shell lifecycle has no reconciliation window (it removes its one owned container by label on exit).
# cf_natural NAME: the delayed cell is natural. Every S record of an exact-name `ps` of NAME in the shim's $TMP/dlog has exactly one well-formed E record with the same token in
# $TMP/dlog.q whose END is not before its START; there is no orphan, malformed or duplicate token; and there are at least two queries, each with status 0, the answer [] and
# END + 10 ms no later than the effect start, so each really saw the absence. Anything else is setup naming the tokens.
cf_natural() {
	_cne=$(cat "$RECEIPT.t" 2>/dev/null)
	if ! mono_parse "$_cne"; then
		OBS="$OBS; no effect start stamp"
		SETUP=1
		return 1
	fi
	_cns=$MONO_NS
	_cnn=0
	_cnbad=0
	_cntok=
	while read -r _cqk _cqt _cqs _cqr; do
		[ "$_cqk" = S ] || continue
		case $_cqr in "ps -a --filter name=^$1\$ --format {{.Names}}") ;; *) continue ;; esac
		_cnn=$((_cnn + 1))
		_cntok="$_cntok $_cqt"
		_cqc=$(grep -c "^E $_cqt " "$TMP/dlog.q" 2>/dev/null)
		[ "$_cqc" = 1 ] || { _cnbad=$((_cnbad + 1)); continue; }
		read -r _cqk2 _cqt2 _cqe _cqst _cqa <<EOF
$(grep "^E $_cqt " "$TMP/dlog.q")
EOF
		mono_parse "$_cqs" && _cqsn=$MONO_NS || _cqsn=
		if [ "$_cqst" != 0 ] || [ "$_cqa" != '[]' ] || ! mono_parse "$_cqe" || [ "$((MONO_NS + MONO_RES))" -gt "$_cns" ]; then
			_cnbad=$((_cnbad + 1))
		fi
		{ [ -n "$_cqsn" ] && [ "$MONO_NS" -ge "$_cqsn" ]; } || _cnbad=$((_cnbad + 1))
	done <"$TMP/dlog"
	# no duplicate token, and no E record without an S record of the same token
	[ -z "$(cut -d' ' -f2 "$TMP/dlog.q" 2>/dev/null | sort | uniq -d)" ] || _cnbad=$((_cnbad + 1))
	while read -r _cok _cot _cor; do
		[ "$_cok" = E ] || { _cnbad=$((_cnbad + 1)); continue; }
		[ "$(grep -c "^S $_cot " "$TMP/dlog" 2>/dev/null)" = 1 ] || _cnbad=$((_cnbad + 1))
	done <"$TMP/dlog.q"
	if [ "$_cnn" -lt 2 ] || [ "$_cnbad" != 0 ]; then
		OBS="$OBS; not a natural absent-before-effect cell ($_cnn queries, $_cnbad failed, unmatched, malformed, answered or completed after the effect began; tokens$_cntok)"
		SETUP=1
		return 1
	fi
	OBS="$OBS; $_cnn queries, each with one well-formed receipt, status 0 and the answer [], completed before the effect began (tokens$_cntok)"
	return 0
}
# cf_terminal NAME: CF_FIN is the bounded terminal state: status-checked queries (an unknown one is recorded, never absence) until NAME is absent,
# inside ONE absolute 100 monotonic seconds. Each query is bounded by the budget that is left (never longer, floor charged), an answer read after
# the budget ended is no observation, and a failed or expired observation sets SETUP here, where no caller can drop it: the effect of a late create
# ends by the container's own expiry.
cf_terminal() {
	CF_FIN=unknown
	mono_ns || { SETUP=1; return 1; }
	_ctend=$((MONO_NS + 100000000000))
	while :; do
		mono_ns || { SETUP=1; return 1; }
		_ctl=$((_ctend - MONO_NS - MONO_RES))
		[ "$_ctl" -ge 1000000000 ] || { SETUP=1; return 1; }
		[ "$_ctl" -le 30000000000 ] || _ctl=30000000000
		ns_budget "$_ctl"
		CF_FIN=$(cstate_to "$BUDGET" "$1")
		mono_ns || { CF_FIN=unknown; SETUP=1; return 1; }
		[ "$((MONO_NS + MONO_RES))" -le "$_ctend" ] || { CF_FIN=unknown; SETUP=1; return 1; }
		case $CF_FIN in
		absent) return 0 ;;
		unknown) unknown_obs || SETUP=1 ;;
		esac
		sleep 2
	done
}
# cf_final NAME: _fin is the final state of the issued NAME before any driver removal. A natural cell reads the bounded terminal observation, whose
# failure or expiry is setup and never absence; every other cell reads one status-checked query.
cf_final() {
	if [ "$CF_NATURAL" = 1 ]; then
		cf_terminal "$1" || { OBS="$OBS; the terminal observation of $1 failed or expired"; return 1; }
		_fin=$CF_FIN
	else
		cstate "$1"
		_fin=$CST
	fi
}
# ---- host-loss window helpers: hl_running, hl_register, hl_err_taint, hl_watcher and hl_start are the producers the permanent self-check above extracts from this file and perturbs.
# No full-run case uses them: the shell leaves no in-container backstop to observe after the runner is killed.
HL_S=
HL_R=
hl_running() { # hl_running NAME: HL_R is the upper bound of NAME's start event. The answer must be status 0 and exactly `true` plus LF; then R is the next driver reading plus one clock floor
	HL_R=
	_hrt=$(printf 'true\nx')
	timeout 30 docker container inspect --format '{{.State.Running}}' "$1" >"$TMP/hlr.out" 2>/dev/null || return 1
	[ "$(cat "$TMP/hlr.out"; printf x)" = "$_hrt" ] || return 1
	mono_ns || return 1
	HL_R=$((MONO_NS + MONO_RES))
}
# shellcheck disable=SC2034 # HL_S is the shim start reading of the registered case, set for the callers that judge the kill time
hl_register() { # hl_register KEY NAME DLOG R D_NS: the monotonic window [S+D, R+D] of NAME's own deadline. S is the start reading of the single logging-shim run record naming NAME in DLOG; any other shape (no record, two, a malformed reading, R before S) is a refused registration, a case-owned setup taint, never narrowed or replaced by a fallback
	_hk=$1
	_hn=$2
	_hd=$3
	_hr=$4
	_hdn=$5
	_hc=$(grep -Ec -- "^S [^ ]+ [0-9]+\.[0-9][0-9] run .* --name $_hn " "$_hd" 2>/dev/null)
	_hl=$(grep -E -- "^S [^ ]+ [0-9]+\.[0-9][0-9] run .* --name $_hn " "$_hd" 2>/dev/null)
	if [ "$_hc" = 1 ]; then
		set -- $_hl
		if mono_parse "$3"; then _hs=$MONO_NS; else _hc=malformed; fi
	fi
	if [ "$_hc" != 1 ]; then
		{ hl_taint "$_hk" setup "no single logging-shim run record for $_hn ($_hc)"; return 1; }
	fi
	[ "$_hr" -ge "$_hs" ] || { hl_taint "$_hk" setup "the running witness precedes the shim start reading"; return 1; }
	HL_S=$_hs
	printf '%s %s %s\n' "$_hn" "$((_hs + _hdn))" "$((_hr + _hdn))" >"$HLD/$_hk.reg"
}
hl_err_taint() { # hl_err_taint KEY RUNNAME: the runner stderr of that launch carries an infrastructure failure or a controller fatal trace
	! grep -Eq "$INFRA_RE" "$TMP/$2.err" 2>/dev/null || hl_taint "$1" setup "runner infrastructure failure"
	! grep -Eq "$CTRL_FATAL_RE" "$TMP/$2.err" 2>/dev/null || hl_taint "$1" setup "controller fatal output"
}
hl_watcher() { # one bounded query per pending key every 2 s: a query never starts in the unobservable final second and is never longer than the monotonic time left (minus the clock floor) to its own deadline; a failed, malformed, backward or late observation is terminal unknown
	set +f # this background scope globs the registration files; the driver's -f stays on everywhere else
	while [ -d "$HLD" ] && [ ! -e "$HLD/stop" ]; do
		for _f in "$HLD"/*.reg; do
			[ -e "$_f" ] || continue
			[ -s "$_f" ] || continue
			_k=${_f##*/}
			_k=${_k%.reg}
			[ -e "$HLD/$_k.res" ] && continue
			read -r _nm _lo _hi <"$_f"
			true >"$HLD/$_k.seen"
			if ! mono_ns; then
				printf 'unknown 0 %s\n' "$_lo" >"$HLD/$_k.res"
				continue
			fi
			_t=$MONO_NS
			if [ "$_t" -ge "$_hi" ]; then
				# the true time is at or past the true deadline: this query starts at or after it
				_s=$(cstate_to 30 "$_nm")
				mono_ns || _s=unknown
				printf '%s %s %s\n' "$(hl_terminal "$_s")" "$MONO_NS" "$_lo" >"$HLD/$_k.res"
				continue
			fi
			_rem=$((_lo - _t - MONO_RES))
			if [ "$_rem" -lt 1000000000 ]; then
				sleep 1
				continue
			fi
			[ "$_rem" -le 30000000000 ] || _rem=30000000000
			ns_budget "$_rem"
			_s=$(cstate_to "$BUDGET" "$_nm")
			mono_ns || _s=unknown
			if [ "$_s" = unknown ] || [ "$((MONO_NS + MONO_RES))" -gt "$_lo" ]; then
				printf 'unknown %s %s\n' "$MONO_NS" "$_lo" >"$HLD/$_k.res"
			elif [ "$_s" = absent ]; then
				printf 'gone %s %s\n' "$MONO_NS" "$_lo" >"$HLD/$_k.res"
			fi
		done
		sleep 2
	done
}
# shellcheck disable=SC2034 # HL_PID is the held case's runner, set for the callers that kill it
hl_start() { # hl_start NAME RUNNER ARGS...: runs a case with the logging shim to readiness; sets HL_PID HL_CID. A readiness probe that failed (any status but an exact present or absent) is that
	# case's own unknown observation, kept in its deferred taint whatever a later probe shows
	_hsn=$1
	_hsr=$2
	shift 2
	bg_runlog "$_hsn" "$_hsr" "$@"
	HL_PID=$BG_PID
	HL_CID=$(bg_ctr "$_hsn") || { fail "host loss $_hsn" "no container"; return 1; }
	bg_wait "$HL_CID" /tmp/gready
	_hsw=$?
	[ "$BW_UNK" = 0 ] || hl_taint "$_hsn" unknown "readiness probe of $HL_CID failed"
	[ "$_hsw" = 0 ] || { fail "host loss $_hsn" "child and detached grandchild never ready"; return 1; }
	return 0
}

# ===== 11. validator and redactor tests through the same runner (T31/T02 provider controls) =====================
mkdir -p "$ISO/deploy/dev"
rr --timeout 300 -- go test ./deploy/dev/capture-check ./deploy/dev/redact -count=1 -v
passed=$(grep -c '^--- PASS: ' "$TMP/rout")
expect "capture-check and redact tests run through the runner and pass" "$RS" 0
if [ "$passed" -ge 30 ] && ! grep -Eq '^--- (FAIL|SKIP)' "$TMP/rout" && [ "$(grep -c '^ok ' "$TMP/rout")" -ge 2 ]; then pass "validator and redactor report $passed passing top-level tests, no failures or skips"; else fail "validator/redactor results" "passed=$passed (want at least 30)"; fi
# a_go_test DIR NAME PKG SELECTOR INTENDED: SELECTOR is the -run regex that executes the Go test whose exact name is NAME.
# It holds on status 0 and the named PASS record. A named FAIL record is attributed to the intended assertion only when
# that assertion's own failure message (INTENDED, an ERE over the test's `file_test.go:LINE: message` output) is in the
# named test's output and nothing panicked: a build, import, setup or collection failure (no named record) and a fixture,
# helper or panic failure inside the same named test are setup, never RED.
a_go_test() {
	rrx "$1" "$1/scripts/dev-run.sh" --timeout 300 -- go test "$3" -run "$4" -count=1 -timeout 60s -v
	OBS="go test status $RS: $(grep -m1 -E '^(--- FAIL|FAIL|panic|# )' "$TMP/rout")"
	if [ "$RS" = 0 ] && grep -Eq "^--- PASS: $2 \(" "$TMP/rout"; then
		reached
		return 0
	fi
	grep -Eq "^--- FAIL: $2 \(" "$TMP/rout" || { SETUP=1; return 1; }
	if grep -Eq '^(panic:|[[:space:]]+panic:)|\[recovered\]' "$TMP/rout" || ! grep -Eq "^[[:space:]]+[a-z_]+_test\.go:[0-9]+: $5" "$TMP/rout"; then
		OBS="$OBS; the named test failed outside the intended assertion (fixture, helper or panic)"
		SETUP=1
		return 1
	fi
	reached
	return 1
}
a_animated() { a_go_test "$1" TestRejectsMalformedAndAnimated ./deploy/dev/capture-check '^TestRejectsMalformedAndAnimated$' 'status [0-9]+ \([a-z_]*\) with [0-9]+ output bytes, want [0-9]+ [a-z_]+ and none'; }
a_normalize() { a_go_test "$1" TestSixteenBitAlphaIsJudgedBeforeNormalization ./deploy/dev/capture-check '^TestSixteenBitAlphaIsJudgedBeforeNormalization$' 'alpha 0x[0-9a-f]+: status [0-9]+ \('; }
a_runs() { a_go_test "$1" TestOverlapsAndMarkerLookalikes ./deploy/dev/redact '^TestOverlapsAndMarkerLookalikes$' '(status [0-9]+ output .*, want 0 and |split at [0-9]+: status|one byte per read: status)'; }
a_compose() { a_go_test "$1" TestSelectedValuesInsideURLsDoNotHideThem ./deploy/dev/redact '^TestSelectedValuesInsideURLsDoNotHideThem$' '(status [0-9]+ output .*, want 0 and |split at [0-9]+: status|one byte per read: status|userinfo survived|emitted exactly|emitted cap\+1|tail: status)'; }
# a_compose_consumers DIR: the selected scheme and a credential-bearing URL through the real runner of the
# checkout DIR (its own host-redactor build): child stdout and the published nonzero-child draft must both
# carry the exact union redaction, with the child status unchanged.
a_compose_consumers() {
	_cd=$1
	mkdir -p "$_cd/docs/spikes/issue-drafts"
	rm -f "$_cd/docs/spikes/issue-drafts/s5-admission.md"
	(cd "$_cd" && BOXSET_TEST_SECRET=https "$_cd/scripts/dev-run.sh" --write docs/spikes/issue-drafts -- sh -c 'mkdir -p /src/docs/spikes/issue-drafts && printf "%s" "https://u:p@h/x?k=v"; printf "see https://u:p@h/x?k=v end" >/src/docs/spikes/issue-drafts/s5-admission.md; exit 1') >"$TMP/rout" 2>"$TMP/rerr"
	RS=$?
	rerr_seen
	_cc=$(cname)
	[ -z "$_cc" ] || driver_run_owned "$_cc" || SETUP=1
	_co=$(cat "$TMP/rout")
	_cdr=$(cat "$_cd/docs/spikes/issue-drafts/s5-admission.md" 2>/dev/null)
	rm -f "$_cd/docs/spikes/issue-drafts/s5-admission.md"
	OBS="status $RS, output '$_co', draft '$_cdr'"
	[ "$RS" = 1 ] && [ -n "$_co" ] && [ -n "$_cdr" ] && reached
	[ "$RS" = 1 ] && [ "$_co" = "[REDACTED]://[REDACTED]@h/x?k=[REDACTED]" ] && [ "$_cdr" = "see [REDACTED]://[REDACTED]@h/x?k=[REDACTED] end" ]
}
# go_mutant TITLE FN FILE OLD NEW: FILE is mutated in an isolated checkout (the mutant must compile and
# reach the named test), the real mutated-file SHA is recorded, and the same assertion is then run on
# the original checkout (GREEN).
go_mutant() {
	_gt=$1
	_gf=$2
	_gfile=$3
	_gold=$4
	_gnew=$5
	shift 5
	fiso "mut-$_gf"
	_orig=$(fhash "$FISO/$_gfile")
	if ! mutate_file "$FISO/$_gfile" "$_gold" "$_gnew"; then rm -rf "$FISO"; return; fi
	while [ $# -ge 2 ]; do
		if ! mutate_file "$FISO/$_gfile" "$1" "$2"; then rm -rf "$FISO"; return; fi
		shift 2
	done
	_msha=$(fhash "$FISO/$_gfile")
	if [ "$_msha" = "$_orig" ]; then
		fail "$_gt" "the mutation left $_gfile byte-identical (sha $_orig)"
	else
		rg_reset
		_gc=0
		"$_gf" "$FISO" || _gc=$?
		if rg_verdict red "$_gc"; then pass "$_gt RED on mutated $_gfile sha $_msha (observed: $OBS)"; else fail "$_gt" "mutant ($_gfile sha $_msha): $RG_WHY $OBS"; fi
	fi
	rg_reset
	_gc=0
	"$_gf" "$ISO" || _gc=$?
	if rg_verdict green "$_gc"; then pass "$_gt GREEN on original $_gfile sha $_orig"; else fail "$_gt original" "$RG_WHY $OBS"; fi
	rm -rf "$FISO"
}
go_mutant "animated-check-removed validator mutant (compiling behavior mutant)" a_animated deploy/dev/capture-check/main.go 'if animated {' 'if animated && len(data) < 0 {'
go_mutant "normalize-before-strip validator mutant" a_normalize deploy/dev/capture-check/main.go 'if !stripMatches(img, t, challenge) {' 'if !stripMatches(truecolour(img), t, challenge) {'
go_mutant "replacement-text-feeds-URL-layer redactor mutant" a_compose deploy/dev/redact/main.go 'f.url.write(f.buf[f.start], len(f.ivs) > 0 && f.ivs[0].lo <= f.base)' 'if cov := len(f.ivs) > 0 && f.ivs[0].lo <= f.base; cov { for i := range len(marker) { f.url.write(marker[i], false) } } else { f.url.write(f.buf[f.start], false) }'
go_mutant "marker-per-byte redactor mutant (covered runs not merged)" a_runs deploy/dev/redact/main.go '	if cov {
		s.covered = true
		return
	}' '	if cov {
		s.putString(marker)
		return
	}'
go_mutant "replacement-text-feeds-URL-layer redactor mutant (actual runner output and draft consumers)" a_compose_consumers deploy/dev/redact/main.go 'f.url.write(f.buf[f.start], len(f.ivs) > 0 && f.ivs[0].lo <= f.base)' 'if cov := len(f.ivs) > 0 && f.ivs[0].lo <= f.base; cov { for i := range len(marker) { f.url.write(marker[i], false) } } else { f.url.write(f.buf[f.start], false) }'
go_mutant "replacement-rescan redactor mutant (compiling, bounded: the emitted marker is scanned once for the selected values)" a_runs deploy/dev/redact/main.go '	values, ok := selectValues(environ)' '	values, ok := selectValues(environ)
	rescanValues = values' '		s.putString(marker)' '		s.putString(rescanMarker(marker))' 'func (s *sink) putString(v string) {' 'var rescanValues [][]byte

func rescanMarker(v string) string {
	for _, val := range rescanValues {
		v = strings.ReplaceAll(v, string(val), marker)
	}
	return v
}

func (s *sink) putString(v string) {'
a_clock_reads() { a_go_test "$1" TestClockModeOutput ./deploy/dev/redact '^TestClockModeOutput$' 'status [0-9]+ output .*, want 0 and S\.CC plus LF'; }
a_clock_rounds() { a_go_test "$1" TestClockFormatsAndBounds ./deploy/dev/redact '^TestClockFormatsAndBounds$' 'formatClock\(5, 999999999\) = .*, want the floored 5\.99'; }
go_mutant "clock-reads-selection redactor mutant (the clock mode evaluates the secret selection)" a_clock_reads deploy/dev/redact/main.go '		return clockMode(stdout, clockGettime)' '		if _, ok := selectValues(environ); !ok {
			return exitUsage
		}
		return clockMode(stdout, clockGettime)'
go_mutant "clock-rounds redactor mutant (the reading is rounded to the nearest centisecond, not floored)" a_clock_rounds deploy/dev/redact/main.go 'return fmt.Sprintf("%d.%02d\n", sec, nsec/10000000), true' 'return fmt.Sprintf("%d.%02d\n", sec, (nsec+5000000)/10000000), true'

# ===== 12. admission mutation controls (T01), manifest-only roots in the real admitted image ============================
mkdir -p "$ISO/docs/spikes"
MUTS='set -u
R=/tmp/mut
S=/src/scripts/s5-toolchain.sh
SETUP_BAD=0
reset() { rm -rf "$R"; mkdir -p "$R/deploy/dev" "$R/docs/spikes" "$R/web"; cp /src/deploy/dev/Dockerfile "$R/deploy/dev/"; cp /src/docs/spikes/s5-version-admission.md "$R/docs/spikes/"; cp /src/web/package.json /src/web/bun.lock "$R/web/"; cp /src/go.mod "$R/"; REP=$R/docs/spikes/s5-version-admission.md; PKGJ=$R/web/package.json; DF=$R/deploy/dev/Dockerfile; SETUP_BAD=0; }
admit() { SCRIPT=${1:-$S}; out=$($SCRIPT --admission --root "$R" 2>&1); st=$?; }
# sedx FILE EXPR [N|+]: one sed edit that must change exactly N lines (default 1, + means at least one);
# a fixture edit that changed nothing is a setup failure, never a mutant outcome.
sedx() { cp "$1" "$R/before"; sed -i "$2" "$1"; _c=$(diff "$R/before" "$1" | grep -c "^<"); if [ "${3:-1}" = "+" ]; then [ "$_c" -ge 1 ] || SETUP_BAD=1; else [ "$_c" = "${3:-1}" ] || SETUP_BAD=1; fi; }
want() { # want NAME STATUS PATTERN
	if [ "$SETUP_BAD" = 1 ]; then echo "MUT $1 FAIL: the fixture edit did not make exactly the intended change"
	elif [ "$st" = "$2" ] && printf "%s\n" "$out" | grep -Eq "$3"; then echo "MUT $1 PASS"
	else echo "MUT $1 FAIL: status $st: $(printf "%s\n" "$out" | head -n 4 | tr "\n" "|")"; fi
}
wantpass() { want "$1" 0 "^S5-MANIFEST-ONLY-PASS blocked=0 unlisted=0"; }
wantnot() { # wantnot NAME STATUS PATTERN BADPATTERN: the intended outcome and no unintended block
	if ! printf "%s\n" "$out" | grep -Eq "$4"; then want "$1" "$2" "$3"; else echo "MUT $1 FAIL: unintended output: $(printf "%s\n" "$out" | head -n 4 | tr "\n" "|")"; fi
}
osids=$(grep -E "^\| ADM-[0-9]+ \| apt \| os-(library|font|data) \|" /src/docs/spikes/s5-version-admission.md | cut -d" " -f2)
want_all_os() { # want_all_os NAME PATTERN: every one of the 29 OS rows is blocked with PATTERN
	_n=0; _bad=0
	for id in $osids; do _n=$((_n + 1)); printf "%s\n" "$out" | grep -Eq "^ADMISSION-BLOCKED $id: $2" || _bad=1; done
	if [ "$SETUP_BAD" = 0 ] && [ "$st" = 1 ] && [ "$_bad" = 0 ] && [ "$_n" = 29 ]; then echo "MUT $1 PASS"; else echo "MUT $1 FAIL: status $st, os rows $_n (want 29), missing=$_bad, setup=$SETUP_BAD"; fi
}
cat >/tmp/licmut.js <<"JS"
const fs = require("fs");
const rep = process.env.S5_REP, id = process.env.S5_ID, key = process.env.S5_KEY, val = process.env.S5_VAL;
let hits = 0;
const out = fs.readFileSync(rep, "utf8").split("\n").map((l) => {
  if (!l.startsWith("| " + id + " |")) return l;
  const cells = l.split(" | ");
  const toks = cells[8].split(" ");
  const idx = [];
  toks.forEach((t, i) => { if (t.startsWith(key + "=")) idx.push(i); });
  if (idx.length !== 1) { console.error("tokens named " + key + ": " + idx.length); process.exit(3); }
  const before = toks.join(" ");
  if (val === "-") toks.splice(idx[0], 1); else toks[idx[0]] = key + "=" + val;
  if (toks.join(" ") === before) { console.error("no change"); process.exit(4); }
  cells[8] = toks.join(" ");
  hits++;
  return cells.join(" | ");
});
if (hits !== 1) { console.error("rows changed: " + hits); process.exit(5); }
fs.writeFileSync(rep, out.join("\n"));
JS
licmut() { # licmut ID KEY VALUE|-: structurally replace (or drop) the KEY= token of ID licence cell; exactly one token changes
	S5_REP=$REP S5_ID=$1 S5_KEY=$2 S5_VAL=$3 bun /tmp/licmut.js >/tmp/licmut.out 2>&1 || SETUP_BAD=1
}
today=$(date -u +%F)
dago() { date -u -d "$1 days ago" +%F; }
dahead() { date -u -d "$1 days" +%F; }
rebuild() { # rebuild CONTENTFILE [COMMIT] [RELEASE]: replace the support-list block with new fenced bytes and a matching header; every producer status, the checksum and the block read back are checked, else the fixture is a setup failure and never a scenario outcome
	f=$REP
	n=$(grep -n "^support-list " "$f" | cut -d: -f1)
	case $n in "" | *[!0-9]*) SETUP_BAD=1; return ;; esac
	tail -n +$((n + 2)) "$f" >"$R/t" || { SETUP_BAD=1; return; }
	m=$(grep -n -m 1 -x "\`\`\`" "$R/t" | cut -d: -f1)
	case $m in "" | *[!0-9]*) SETUP_BAD=1; return ;; esac
	m=$((n + 1 + m))
	commit=${2:-be1e8c21ab13b29cb831c7b5890d7420fe36cc56}
	rel=${3:-13}
	sha=$(sha256sum <"$1" | cut -d" " -f1)
	case $sha in "" | *[!0-9a-f]*) SETUP_BAD=1; return ;; esac
	[ "${#sha}" = 64 ] || { SETUP_BAD=1; return; }
	{
		head -n $((n - 1)) "$f" &&
		printf "support-list release=%s ref=master commit=%s sha256=%s url=https://salsa.debian.org/debian/debian-security-support/-/raw/%s/security-support.deb%s\n" "$rel" "$commit" "$sha" "$commit" "$rel" &&
		printf "\`\`\`security-support.deb%s\n" "$rel" &&
		cat "$1" &&
		printf "\`\`\`\n" &&
		tail -n +$((m + 1)) "$f"
	} >"$R/new" || { SETUP_BAD=1; return; }
	cp "$R/new" "$f" || { SETUP_BAD=1; return; }
	tail -n +$((n + 2)) "$f" >"$R/t2" || { SETUP_BAD=1; return; }
	awk "/^\`\`\`\$/ {exit} {print}" "$R/t2" >"$R/chk" || { SETUP_BAD=1; return; }
	cmp -s "$R/chk" "$1" || SETUP_BAD=1
}
blockbytes() { n=$(grep -n "^support-list " "$REP" | cut -d: -f1); case $n in "" | *[!0-9]*) return 1 ;; esac; tail -n +$((n + 2)) "$REP" >"$R/bb" && awk "/^\`\`\`\$/ {exit} {print}" "$R/bb"; }
reset; admit
wantpass original-structure
reset; grep -Eq "^\| ADM-012 .* debian-source gcc-defaults 1\.220 .* work=gcc-defaults/1\.233 " "$REP" || SETUP_BAD=1; admit
wantpass gcc-newer-same-source-work-admits
reset; sedx "$REP" "s/ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fe5/ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fff/"; admit
want tampered-checksum 1 "ADMISSION-BLOCKED ADM-003"
reset; sedx "$PKGJ" "s/\"svelte\": \"5.57.2\"/\"svelte\": \"^5.57.2\"/"; admit
want floating-caret 1 "ADMISSION-BLOCKED ADM-115"
reset; sedx "$PKGJ" "s/\"svelte\": \"5.57.2\"/\"svelte\": \"~5.57.2\"/"; admit
want floating-tilde 1 "ADMISSION-BLOCKED ADM-115"
reset; sedx "$PKGJ" "s/\"svelte\": \"5.57.2\"/\"svelte\": \"*\"/"; admit
want floating-star 1 "ADMISSION-BLOCKED ADM-115"
reset; sedx "$REP" "/^| ADM-022 /s/| 2.9.0-1~deb13u1 |/| >=2.9.0-1~deb13u1 |/"; admit
want apt-range-row 1 "ADMISSION-BLOCKED ADM-022: floating"
reset; sedx "$REP" "/^| ADM-022 /s/| 2.9.0-1~deb13u1 |/| * |/"; admit
want apt-wildcard-row 1 "ADMISSION-BLOCKED ADM-022: floating"
reset; sedx "$DF" "s/    libexpat1=2.9.0-1~deb13u1 /    libexpat1>=2.9.0-1~deb13u1 /"; admit
want apt-range-dockerfile 1 "ADMISSION-BLOCKED ADM-022"
reset; sedx "$DF" "s/    libexpat1=2.9.0-1~deb13u1 /    libexpat1=* /"; admit
want apt-wildcard-dockerfile 1 "ADMISSION-BLOCKED ADM-022"
reset; sedx "$DF" "s/    libexpat1=2.9.0-1~deb13u1 /    libexpat1=2.8.3 /"; admit
want literal-tilde-version-mismatch 1 "ADMISSION-BLOCKED ADM-022"
reset; d=$(dago 366); sedx "$REP" "/^| ADM-004 /s/ 2026-10-10 / $d /"; admit
want annual-366-days 1 "ADMISSION-BLOCKED ADM-004: maintenance_stale"
reset; d=$(dago 365); sedx "$REP" "/^| ADM-004 /s/ 2026-10-10 / $d /"; admit
wantpass annual-365-days-admits
reset; snap=$(sed -n "s/^ARG DEBIAN_SNAPSHOT=//p" "$DF"); [ -n "$snap" ] || SETUP_BAD=1; sedx "$REP" "/^| ADM-004 /s/ release c6da4a4d3010e5553438c60f6bd76d981976867c / release $snap /"; admit
want snapshot-id-as-maintenance 1 "ADMISSION-BLOCKED ADM-004: evidence_invalid"
reset; sedx "$REP" "/^| ADM-004 /s/ release c6da4a4d3010e5553438c60f6bd76d981976867c / release snapshot:20261005T000000Z /"; admit
want snapshot-timestamp-as-maintenance 1 "ADMISSION-BLOCKED ADM-004: evidence_invalid"
reset; sedx "$REP" "/^| ADM-004 /s#https://github.com/oven-sh/bun/releases/tag/bun-v1.4.3#http://snapshot.debian.org/archive/debian/20261005T000000Z/#"; admit
want snapshot-url-as-maintenance-bun 1 "ADMISSION-BLOCKED ADM-004: evidence_invalid"
reset; sedx "$REP" "/^| CMT-P07 /d"; admit
want missing-p07 1 "ADMISSION-BLOCKED CMT-P07"
reset; printf "\nFROM golang:1.27 AS extra\n" >>"$DF"; admit
want unlisted-base-image 1 "ADMISSION-UNLISTED image golang:1.27"
for sec in dependencies devDependencies optionalDependencies peerDependencies; do
	for fmt in 2 8 0; do
		reset
		S5_PKG=$PKGJ S5_FMT=$fmt S5_SEC=$sec bun -e "const fs=require(\"fs\");const p=JSON.parse(fs.readFileSync(process.env.S5_PKG,\"utf8\"));p[process.env.S5_SEC]=p[process.env.S5_SEC]||{};p[process.env.S5_SEC][\"left-pad\"]=\"1.3.0\";const f=Number(process.env.S5_FMT);fs.writeFileSync(process.env.S5_PKG,f?JSON.stringify(p,null,f):JSON.stringify(p));" || SETUP_BAD=1
		admit
		want "unlisted-$sec-indent-$fmt" 1 "ADMISSION-UNLISTED npm left-pad@1.3.0"
	done
done
reset; sedx "$REP" "/^| ADM-115 /s/| npm-dependency |/| os-library |/"; admit
want category-npm-as-os-library 1 "ADMISSION-BLOCKED ADM-115: category_invalid"
reset; sedx "$REP" "/^| ADM-003 /s/| direct-tool |/| os-library |/"; admit
want category-archive-as-os-library 1 "ADMISSION-BLOCKED ADM-003: category_invalid"
reset; sedx "$REP" "/^| ADM-041 /s/| direct-tool |/| os-data |/"; admit
want category-apt-fetch-as-os-data 1 "ADMISSION-BLOCKED ADM-041: category_invalid"
reset; sedx "$REP" "/^| ADM-012 /s/| direct-tool |/| os-library |/"; admit
want category-gcc-as-os-library 1 "ADMISSION-BLOCKED ADM-012: category_invalid"
reset; sedx "$REP" "/^| ADM-039 /s/| direct-tool |/| os-library |/"; admit
want category-qemu-as-os-library 1 "ADMISSION-BLOCKED ADM-039: category_invalid"
reset; sedx "$REP" "/^| ADM-001 /s/| base-image |/| os-data |/"; admit
want category-image-as-os-data 1 "ADMISSION-BLOCKED ADM-001: category_invalid"
reset; sedx "$REP" "/^| ADM-031 /s/| os-library |/| os-data |/"; admit
want category-os-data-name-outside-set 1 "ADMISSION-BLOCKED ADM-031: category_invalid"
reset; sedx "$REP" "/^| ADM-013 /s#| distro-support debian 13 trixie security-until=2028-08-09 https://www.debian.org/releases/trixie/ tracker=https://security-tracker.debian.org/tracker/source-package/alsa-lib lists=be1e8c21ab13b29cb831c7b5890d7420fe36cc56 status=clear |#| release 0123456789abcdef0123456789abcdef01234567 $(dago 30) https://example.test/r work=alsa-lib/1.2.14 |#"; admit
want os-row-with-release-evidence 1 "ADMISSION-BLOCKED ADM-013: evidence_invalid"
reset; sedx "$REP" "/^| ADM-012 /s#| upload 129064bfee8b0b638f68d8ce8957264501f04483 2026-08-02 [^ ]* work=gcc-defaults/1.233 |#| distro-support debian 13 trixie security-until=2028-08-09 https://www.debian.org/releases/trixie/ tracker=https://security-tracker.debian.org/tracker/source-package/gcc-defaults lists=be1e8c21ab13b29cb831c7b5890d7420fe36cc56 status=clear |#"; admit
want direct-tool-with-distro-support 1 "ADMISSION-BLOCKED ADM-012: evidence_invalid"
reset; sedx "$REP" "/^| ADM-012 /s#https://metadata.ftp-master.debian.org/changelogs/main/g/gcc-defaults/gcc-defaults_1.233_changelog#http://snapshot.debian.org/archive/debian/20261005T000000Z/#"; admit
want snapshot-url-as-maintenance 1 "ADMISSION-BLOCKED ADM-012: evidence_invalid"
reset; sedx "$REP" "/^| ADM-012 /s#work=gcc-defaults/1.233#work=gcc-14/14.4.0-2#"; admit
want gcc-work-subject-gcc14 1 "ADMISSION-BLOCKED ADM-012: evidence_invalid"
reset; d=$(dago 366); sedx "$REP" "/^| ADM-012 /s/ 2026-08-02 / $d /"; admit
want gcc-366-days 1 "ADMISSION-BLOCKED ADM-012: maintenance_stale"
reset; sedx "$REP" "/^| ADM-013 /s/ trixie security-until/ bookworm security-until/"; admit
want os-codename-bookworm 1 "ADMISSION-BLOCKED ADM-013: distro_unsupported"
reset; sedx "$REP" "/^| ADM-013 /s/security-until=2028-08-09/security-until=$(dago 1)/"; admit
want os-security-until-past 1 "ADMISSION-BLOCKED ADM-013: distro_unsupported"
reset; sedx "$DF" "s/Suites: trixie trixie-updates/Suites: trixie trixie-updates forky/"; admit
want dockerfile-suite-forky 1 "ADMISSION-BLOCKED ADM-013: distro_unsupported"
# support-list block controls (the original block evaluates every installed source clear)
blockbytes >/tmp/orig.block && [ -s /tmp/orig.block ] || { echo "MUTATIONS-SETUP the original support block could not be read"; exit 99; }
reset; { cat /tmp/orig.block; echo "libx11 limited trusted content only"; } >/tmp/b; rebuild /tmp/b; admit
want support-limited-libx11 1 "ADMISSION-BLOCKED ADM-031: distro_unsupported"
reset; { cat /tmp/orig.block; echo "libx11 non-supported 2:1.8.12-1 $today"; } >/tmp/b; rebuild /tmp/b; admit
want support-ended-today 1 "ADMISSION-BLOCKED ADM-031: distro_unsupported"
reset; t=$(dahead 1); { cat /tmp/orig.block; echo "libx11 non-supported 2:1.8.12-1 $t"; } >/tmp/b; rebuild /tmp/b; sedx "$REP" "/^| ADM-031 /s/status=clear/status=ends-$t/"; admit
wantpass support-ends-tomorrow-admits
reset; { cat /tmp/orig.block; echo "libx.* limited broad"; echo "libx11 supported override"; } >/tmp/b; rebuild /tmp/b; sedx "$REP" "/^| ADM-031 /s/status=clear/status=supported/"; admit
wantnot support-supported-override 1 "ADMISSION-BLOCKED ADM-032: distro_unsupported" "ADMISSION-BLOCKED ADM-031"
reset; { cat /tmp/orig.block; echo "libx1 limited prefix only"; } >/tmp/b; rebuild /tmp/b; admit
wantpass support-full-string-match
for tc in "unknown-status:libx11 maybe text" "nonsupported-without-version:libx11 non-supported" "bad-date:libx11 non-supported 2:1.8.12-1 2026-02-30" "bad-pattern:( limited text"; do
	name=${tc%%:*}; line=${tc#*:}
	reset; { cat /tmp/orig.block; echo "$line"; } >/tmp/b; rebuild /tmp/b; admit
	want_all_os "support-invalid-$name-all-os-rows" "evidence_invalid"
done
reset; n=$(grep -n "^support-list " "$REP" | cut -d: -f1); sedx "$REP" "$((n + 2))s/^#/# /"; admit
want_all_os support-flipped-fenced-byte-all-os-rows "evidence_invalid"
reset; sedx "$REP" "s#/-/raw/be1e8c21ab13b29cb831c7b5890d7420fe36cc56/#/-/raw/c14f35cca9e5cf73de8d00f86f562b836589af7e/#"; admit
want_all_os support-url-commit-differs-all-os-rows "evidence_invalid"
reset; rebuild /tmp/orig.block be1e8c21ab13b29cb831c7b5890d7420fe36cc56 12; admit
want_all_os support-release-12-all-os-rows "evidence_invalid"
reset; n=$(grep -n "^support-list " "$REP" | cut -d: -f1); sed -n "${n}p" "$REP" >>"$REP"; admit
want_all_os support-second-block-all-os-rows "evidence_invalid"
reset; sedx "$REP" "/^support-list /d"; admit
want_all_os support-missing-block-all-os-rows "evidence_invalid"
reset; sedx "$REP" "s#security-support.deb13#security-support-ended.deb13#g" +; admit
want_all_os support-obsolete-ended-file-all-os-rows "evidence_invalid"
reset; sedx "$REP" "/^| ADM-013 /s/status=clear/status=supported/"; admit
want row-status-differs-from-evaluation 1 "ADMISSION-BLOCKED ADM-013: evidence_invalid"
reset; sedx "$REP" "/^| ADM-013 /s#lists=be1e8c21ab13b29cb831c7b5890d7420fe36cc56#lists=c14f35cca9e5cf73de8d00f86f562b836589af7e#"; admit
want row-lists-commit-differs 1 "ADMISSION-BLOCKED ADM-013: evidence_invalid"
# source/licence provenance against the installed package
reset; sedx "$REP" "/^| ADM-013 /s#debian-source alsa-lib 1.2.14-1+deb13u1#debian-source alsa-lib 9.9.9#"; admit
want source-mismatch 1 "ADMISSION-BLOCKED ADM-013: source_mismatch"
# licence tokens are parsed from the existing cell and changed structurally; exactly one token differs
reset; $S --facts --root "$R" 2>/dev/null | grep "^FACT ADM-013 " >/tmp/fact; sha=$(sed -n "s/.*copyright-sha256=\([0-9a-f]*\).*/\1/p" /tmp/fact); dep=$(sed -n "s/.*dep5=\(.*\)$/\1/p" /tmp/fact)
flip=$(printf "%s" "$sha" | tr "0-9a-f" "1-9a-f0")
reset; licmut ADM-013 copyright-sha256 "$flip"; licmut ADM-013 copyright-sha256 "$sha"; admit
wantpass licence-installed-values-admit
reset; licmut ADM-013 copyright-sha256 "$flip"; admit
want licence-flipped-sha 1 "ADMISSION-BLOCKED ADM-013: licence_mismatch"
reset; licmut ADM-013 dep5 not-the-set; admit
want licence-flipped-dep5 1 "ADMISSION-BLOCKED ADM-013: licence_mismatch"
reset; licmut ADM-013 copyright-sha256 -; admit
want licence-missing-sha 1 "ADMISSION-BLOCKED ADM-013: licence_mismatch: licence cell lacks"
reset; licmut ADM-013 dep5 -; admit
want licence-missing-dep5 1 "ADMISSION-BLOCKED ADM-013: licence_mismatch: licence cell lacks"
# DEC-011 go rows: a pseudo-version is admitted for an indirect require only, with no ref, and only when its 12 hex are the prefix of the source commit
GOPSEUDO=v2.8.5-20261007231709-e8c451ca75d2
reset; sedx "$R/go.mod" "s#github.com/dlclark/regexp2/v2 v2.8.4#github.com/dlclark/regexp2/v2 $GOPSEUDO#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; admit
want direct-pseudo-version-blocked 1 "ADMISSION-BLOCKED ADM-200: go version $GOPSEUDO is not an exact vMAJOR.MINOR.PATCH release"
reset; sedx "$R/go.mod" "s#github.com/dlclark/regexp2/v2 v2.8.4#github.com/dlclark/regexp2/v2 $GOPSEUDO // indirect#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; sedx "$REP" "/^| ADM-200 /s# ref=refs/tags/v2.8.4 | Doug# | Doug#"; admit
wantpass indirect-pseudo-version-admits
reset; sedx "$R/go.mod" "s#github.com/dlclark/regexp2/v2 v2.8.4#github.com/dlclark/regexp2/v2 $GOPSEUDO // indirect#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; sedx "$REP" "/^| ADM-200 /s# ref=refs/tags/v2.8.4 | Doug# | Doug#"; sedx "$REP" "/^| ADM-200 /s#commit=e8c451ca75d2#commit=f8c451ca75d2#"; admit
want indirect-pseudo-commit-mismatch 1 "ADMISSION-BLOCKED ADM-200: source_mismatch"
reset; sedx "$R/go.mod" "s#github.com/dlclark/regexp2/v2 v2.8.4#github.com/dlclark/regexp2/v2 $GOPSEUDO // indirect#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; admit
want indirect-pseudo-with-ref-blocked 1 "ADMISSION-BLOCKED ADM-200: source_mismatch"
# a single-line require is read like a block entry: its class and its row rule do not change
reset; sedx "$R/go.mod" "s#\tgithub.com/dlclark/regexp2/v2 v2.8.4#)\n\nrequire github.com/dlclark/regexp2/v2 v2.8.4\n\nrequire (#"; admit
wantpass single-line-require-with-row-admits
reset; sedx "$R/go.mod" "s#\tgithub.com/dlclark/regexp2/v2 v2.8.4#)\n\nrequire github.com/dlclark/regexp2/v2 v2.8.4\n\nrequire example.invalid/unlisted v1.0.0\n\nrequire (#"; admit
want single-line-require-without-row-unlisted 1 "ADMISSION-UNLISTED go example.invalid/unlisted@v1\\.0\\.0"
reset; sedx "$R/go.mod" "s#\tgithub.com/dlclark/regexp2/v2 v2.8.4#)\n\nrequire github.com/dlclark/regexp2/v2 $GOPSEUDO // indirect\n\nrequire (#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; sedx "$REP" "/^| ADM-200 /s# ref=refs/tags/v2.8.4 | Doug# | Doug#"; admit
wantpass single-line-indirect-pseudo-version-admits
reset; sedx "$R/go.mod" "s#\tgithub.com/dlclark/regexp2/v2 v2.8.4#)\n\nrequire github.com/dlclark/regexp2/v2 $GOPSEUDO\n\nrequire (#"; sedx "$REP" "/^| ADM-200 /s#| github.com/dlclark/regexp2/v2 | v2.8.4 |#| github.com/dlclark/regexp2/v2 | $GOPSEUDO |#"; admit
want single-line-direct-pseudo-version-blocked 1 "ADMISSION-BLOCKED ADM-200: go version $GOPSEUDO is not an exact vMAJOR.MINOR.PATCH release"
reset; sedx "$R/go.mod" "s#\tgithub.com/dlclark/regexp2/v2 v2.8.4#)\n\nrequire github.com/dlclark/regexp2/v2 v2.8.4\n\nrequire example.invalid/unlisted-indirect v1.0.0 // indirect\n\nrequire (#"; admit
want single-line-indirect-require-without-row-unlisted 1 "ADMISSION-UNLISTED go example.invalid/unlisted-indirect@v1\\.0\\.0"
echo MUTATIONS-DONE'
rr --timeout 600 -- sh -c "$MUTS"
# every scenario credit needs the script to have completed: its runner status 0 and its closing marker once; an aborted
# script is setup, never a per-scenario outcome
if [ "$RS" != 0 ] || [ "$(grep -c '^MUTATIONS-DONE$' "$TMP/rout")" != 1 ]; then SETUP=1; fi
expect "admission mutation script runner exits 0" "$RS" 0
expect "admission mutation script completed" "$(grep -c '^MUTATIONS-DONE$' "$TMP/rout")" 1
# The required scenario list is fixed here, independent of what the script printed.
REQ_MUTS='original-structure gcc-newer-same-source-work-admits tampered-checksum floating-caret floating-tilde floating-star apt-range-row apt-wildcard-row apt-range-dockerfile apt-wildcard-dockerfile literal-tilde-version-mismatch annual-366-days annual-365-days-admits snapshot-id-as-maintenance snapshot-timestamp-as-maintenance snapshot-url-as-maintenance-bun missing-p07 unlisted-base-image category-npm-as-os-library category-archive-as-os-library category-apt-fetch-as-os-data category-gcc-as-os-library category-qemu-as-os-library category-image-as-os-data category-os-data-name-outside-set os-row-with-release-evidence direct-tool-with-distro-support snapshot-url-as-maintenance gcc-work-subject-gcc14 gcc-366-days os-codename-bookworm os-security-until-past dockerfile-suite-forky support-limited-libx11 support-ended-today support-ends-tomorrow-admits support-supported-override support-full-string-match support-invalid-unknown-status-all-os-rows support-invalid-nonsupported-without-version-all-os-rows support-invalid-bad-date-all-os-rows support-invalid-bad-pattern-all-os-rows support-flipped-fenced-byte-all-os-rows support-url-commit-differs-all-os-rows support-release-12-all-os-rows support-second-block-all-os-rows support-missing-block-all-os-rows support-obsolete-ended-file-all-os-rows row-status-differs-from-evaluation row-lists-commit-differs source-mismatch licence-installed-values-admit licence-flipped-sha licence-flipped-dep5 licence-missing-sha licence-missing-dep5'
REQ_MUTS="$REQ_MUTS direct-pseudo-version-blocked indirect-pseudo-version-admits indirect-pseudo-commit-mismatch indirect-pseudo-with-ref-blocked single-line-require-with-row-admits single-line-require-without-row-unlisted single-line-indirect-pseudo-version-admits single-line-direct-pseudo-version-blocked single-line-indirect-require-without-row-unlisted"
for sec in dependencies devDependencies optionalDependencies peerDependencies; do
	for fmt in 2 8 0; do REQ_MUTS="$REQ_MUTS unlisted-$sec-indent-$fmt"; done
done
_nreq=0
for m in $REQ_MUTS; do
	_nreq=$((_nreq + 1))
	if [ "$(grep -c "^MUT $m " "$TMP/rout")" != 1 ]; then
		fail "admission: $m" "not reported exactly once: $(grep "^MUT $m " "$TMP/rout")"
	elif grep -q "^MUT $m PASS" "$TMP/rout"; then
		pass "admission: $m"
	else
		fail "admission: $m" "$(grep "^MUT $m " "$TMP/rout")"
	fi
done
expect "no admission scenario outside the required list was reported" "$(grep -c '^MUT ' "$TMP/rout")" "$_nreq"

# mutants of the admission script itself: the same named assertions RED then GREEN
mutate_file_copy() { # mutate_file_copy NAME OLD NEW...: SHA-bound copy of the admission script, removed if any replacement fails
	_mn=$1
	shift
	rm -f "$MUT/$_mn.sh"
	cp "$SRC/scripts/s5-toolchain.sh" "$MUT/$_mn.sh"
	chmod +x "$MUT/$_mn.sh"
	while [ $# -ge 2 ]; do
		if ! mutate_file "$MUT/$_mn.sh" "$1" "$2"; then
			rm -f "$MUT/$_mn.sh"
			return 1
		fi
		shift 2
	done
}
# s5_install SCRIPT DEST: the real admission script (or the mutant copy) is installed executable and read back
s5_install() {
	cp "$SRC/scripts/s5-toolchain.sh" "$2" || return 1
	[ "$1" = "$SRC/scripts/s5-toolchain.sh" ] || cp "$1" "$2" || return 1
	chmod +x "$2" || return 1
	cmp -s "$1" "$2"
}
# s5_fixture_ok: the in-image fixture was built, the unmodified copy passed under the original admission script (so no
# unrelated row or environment failure can stand for the target) and the intended edit changed the report; else setup
s5_fixture_ok() {
	if [ "$(grep -c '^FIXTURE-OK$' "$TMP/rout")" = 1 ] && ! grep -q '^FIXTURE-FAIL' "$TMP/rout"; then return 0; fi
	OBS="$OBS; fixture not established: $(grep -m1 '^FIXTURE-FAIL' "$TMP/rout")"
	SETUP=1
	return 1
}
# s5_only ALLOW_RE: every blocked or unlisted line of the admission output names only the intended rows
s5_only() {
	if grep -E '^ADMISSION-(BLOCKED|UNLISTED) ' "$TMP/rout" | grep -Ev "^ADMISSION-(BLOCKED|UNLISTED) ($1)([: ]|\$)" | grep -q .; then
		OBS="$OBS; blocked or unlisted rows outside the intended ones"
		SETUP=1
		return 1
	fi
	return 0
}
# S5FIX: the checked in-image fixture shared by the report-copy controls (copies checked; the unmodified copy must pass first)
S5FIX='R=/tmp/m; rm -rf $R && mkdir -p $R/deploy/dev $R/docs/spikes $R/web && cp /src/deploy/dev/Dockerfile $R/deploy/dev/ && cp /src/docs/spikes/s5-version-admission.md $R/docs/spikes/ && cp /src/web/package.json /src/web/bun.lock $R/web/ && cp /src/go.mod $R/ || { echo FIXTURE-FAIL copy; exit 97; }
REP=$R/docs/spikes/s5-version-admission.md
/src/scripts/s5-toolchain.sh --admission --root $R >$R/baseline.out 2>&1; grep -Eq "^S5-MANIFEST-ONLY-PASS blocked=0 unlisted=0" $R/baseline.out || { echo FIXTURE-FAIL baseline; exit 98; }'
# a_s5_scanner SCRIPT: an unlisted dependency in each of the four package.json sections, in compact
# JSON (no indentation to scan), is reported by the real reader; every section must be found.
a_s5_scanner() {
	s5_install "$1" "$ISO/scripts/s5-mut.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	rrx "$ISO" "$RUNNER" --timeout 300 -- sh -c 'for sec in dependencies devDependencies optionalDependencies peerDependencies; do R=/tmp/m; rm -rf $R && mkdir -p $R/deploy/dev $R/docs/spikes $R/web && cp /src/deploy/dev/Dockerfile $R/deploy/dev/ && cp /src/docs/spikes/s5-version-admission.md $R/docs/spikes/ && cp /src/web/package.json /src/web/bun.lock $R/web/ && cp /src/go.mod $R/ || { echo "SETUP-FAIL $sec"; continue; }; if ! S5_PKG=$R/web/package.json S5_SEC=$sec bun -e "const fs=require(\"fs\");const p=JSON.parse(fs.readFileSync(process.env.S5_PKG,\"utf8\"));p[process.env.S5_SEC]=p[process.env.S5_SEC]||{};p[process.env.S5_SEC][\"left-pad\"]=\"1.3.0\";fs.writeFileSync(process.env.S5_PKG,JSON.stringify(p));" || ! grep -q left-pad $R/web/package.json; then echo "SETUP-FAIL $sec"; continue; fi; out=$(/src/scripts/s5-mut.sh --admission --root $R 2>&1); st=$?; printf "%s\n" "$out" | grep "^ADMISSION-BLOCKED " | head -n 3 | sed "s/^/DETAIL $sec /"; echo "SECTION $sec STATUS $st COUNT $(printf "%s\n" "$out" | grep -c "ADMISSION-UNLISTED npm left-pad@1.3.0") OTHER $(printf "%s\n" "$out" | grep -E "^ADMISSION-(BLOCKED|UNLISTED) " | grep -vc "ADMISSION-UNLISTED npm left-pad@1.3.0") DONE $(printf "%s\n" "$out" | grep -Ec "^S5-(ADMISSION-(PASS|FAIL)|MANIFEST-ONLY-PASS) ")"; done; echo SCANNER-DONE'
	rm -f "$ISO/scripts/s5-mut.sh"
	# the scanner's runner status and EACH section's own reading are prerequisites: a section must have completed (the admission script's own summary
	# line), ended with its accepting 0 or rejecting 1, and carry no blocked row and no unlisted row but the planted dependency. A blocked row
	# (the Bun enumerator, an input or a support failure) prints a normal FAIL summary and status 1 too, so it is a setup failure that is never a
	# section's outcome; the real acceptance or rejection of the planted dependency stays the assertion input
	_pre=0
	{ [ "$RS" = 0 ] && [ "$(grep -c '^SECTION ' "$TMP/rout")" = 4 ] && ! grep -q '^SETUP-FAIL' "$TMP/rout" && [ "$(grep -c '^SCANNER-DONE$' "$TMP/rout")" = 1 ]; } && _pre=1
	for sec in dependencies devDependencies optionalDependencies peerDependencies; do
		[ "$(grep -Ec "^SECTION $sec STATUS [01] COUNT [0-9]+ OTHER 0 DONE 1\$" "$TMP/rout")" = 1 ] || _pre=0
	done
	[ "$_pre" = 1 ] || { OBS="scanner sections did not all complete cleanly: $(grep '^SECTION \|^SETUP-FAIL\|^DETAIL ' "$TMP/rout" | tr '\n' '|')"; SETUP=1; return 1; }
	reached
	_ok=1
	for sec in dependencies devDependencies optionalDependencies peerDependencies; do
		grep -qx "SECTION $sec STATUS 1 COUNT 1 OTHER 0 DONE 1" "$TMP/rout" || _ok=0
	done
	[ "$_ok" = 1 ]
}
# B07: the mutant replaces only the input of the unlisted-input loop (`done <"$T/deps"`) with a four-space line-regex derivation of web/package.json; enum_deps, $T/deps
# and the known-pin check stay byte-identical. Original, every section: STATUS 1 COUNT 1 OTHER 0 DONE 1; mutant: STATUS 0 COUNT 0 OTHER 0 DONE 1 (the prerequisite is met, the assertion refused).
mutate_file_copy s5-line-scanner 'done <"$T/deps"' 'done <<LNSCAN
$(grep -E "^    \"[^\"]+\": \"[^\"]+\",?\$" "$PKG" | sed "s/^    \"\\([^\"]*\\)\": \"\\([^\"]*\\)\",\\{0,1\\}\$/\\1\\t\\2/")
LNSCAN'
redgreen "line-scanner dependency mutant (compact JSON, all four sections)" a_s5_scanner "$MUT/s5-line-scanner.sh" "$SRC/scripts/s5-toolchain.sh"
mutate_file_copy s5-section-dropped '["dependencies","devDependencies","optionalDependencies","peerDependencies"]' '["devDependencies"]'
redgreen "section-dropping dependency mutant (only devDependencies enumerated)" a_s5_scanner "$MUT/s5-section-dropped.sh" "$SRC/scripts/s5-toolchain.sh"

# failing admission drafts: the child creates /src/docs/spikes/issue-drafts/s5-admission.md itself and the runner publishes it. Early missing-input drafts are
# fast; the final-admission drafts below run the real /src script after a real manifest check.
fiso fault-admission
rm -f "$FISO/docs/spikes/s5-version-admission.md"
a_admission_draft() { # holds when a failing admission leaves exactly its redacted draft with status 1
	s5_install "$1" "$FISO/scripts/s5-toolchain.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	find "$FISO/docs/spikes/issue-drafts" -mindepth 1 -delete
	rrx "$FISO" "$FISO/scripts/dev-run.sh" --write docs/spikes/issue-drafts -- scripts/s5-toolchain.sh --admission
	_d=$FISO/docs/spikes/issue-drafts/s5-admission.md
	OBS="status $RS, draft $([ -s "$_d" ] && echo published || echo absent)"
	# the target: the failing admission reached its draft step (the blocked input line and the FAIL summary)
	grep -Fq 'ADMISSION-BLOCKED inputs' "$TMP/rout" && s5_done && reached
	[ "$RS" = 1 ] && [ -s "$_d" ] && [ "$(wc -c <"$_d")" -le 65536 ] && grep -Fq 'ADMISSION-BLOCKED inputs' "$_d" && ! grep -Fq 'synthetic-not-a-credential' "$_d"
}
mutate_file_copy s5-draft-dropped 'if [ -n "$DRAFT" ]; then' 'if false; then'
cp "$SRC/scripts/dev-run.sh" "$FISO/scripts/dev-run.sh"
redgreen "draft-dropping admission mutant (early missing input)" a_admission_draft "$MUT/s5-draft-dropped.sh" "$SRC/scripts/s5-toolchain.sh"
rm -rf "$FISO"

# Final failed admission through /src: a real checksum defect in the report copy blocks ADM-003 in the
# real script, which publishes its redacted draft through the fixed map and keeps exit status 1.
fiso final-admission
SHAFLIP=$(sed -n 's/^| ADM-003 | archive | direct-tool | go | 1.27.2 | \([0-9a-f]*\) |.*/\1/p' "$FISO/docs/spikes/s5-version-admission.md")
FINAL_FIXTURE=0
if [ "${#SHAFLIP}" = 64 ]; then
	mutate_file "$FISO/docs/spikes/s5-version-admission.md" "$SHAFLIP" "$(printf '%s' "$SHAFLIP" | tr '0-9a-f' '1-9a-f0')" && cp "$SRC/scripts/dev-run.sh" "$FISO/scripts/dev-run.sh" && FINAL_FIXTURE=1
else
	fail "final admission setup" "ADM-003 pin not found in the report copy"
fi
a_final_failure_draft() { # a_final_failure_draft SCRIPT [SECRET]: exact blocked row, reason, bounded redacted draft, status 1
	[ "$FINAL_FIXTURE" = 1 ] || { OBS="the report copy's ADM-003 checksum defect was not constructed"; SETUP=1; return 1; }
	s5_install "$1" "$FISO/scripts/s5-toolchain.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	find "$FISO/docs/spikes/issue-drafts" -mindepth 1 -delete
	(cd "$FISO" && BOXSET_SECRET_SENTINEL=${2:-synthetic-not-a-credential} scripts/dev-run.sh --write docs/spikes/issue-drafts -- scripts/s5-toolchain.sh --admission) >"$TMP/rout" 2>"$TMP/rerr"
	RS=$?
	driver_run_owned "$(cname)" || { SETUP=1; return 1; }
	rerr_seen
	_d=$FISO/docs/spikes/issue-drafts/s5-admission.md
	OBS="status $RS, draft $([ -s "$_d" ] && echo "published $(wc -c <"$_d") bytes" || echo absent)"
	# the target: exactly the one intended blocked row (its ID is redacted when selected) and its reason reached the summary
	grep -Fq 'S5-ADMISSION-FAIL blocked=1 unlisted=0' "$TMP/rout" && grep -Eq '^ADMISSION-BLOCKED (ADM-003|\[REDACTED\]): Dockerfile GO_SHA256 differs from' "$TMP/rout" && reached
	[ "$RS" = 1 ] && [ -s "$_d" ] && [ "$(wc -c <"$_d")" -le 65536 ] || return 1
	grep -Fq 'S5-ADMISSION-FAIL blocked=1 unlisted=0' "$TMP/rout" || return 1
	if [ -n "${2:-}" ]; then
		grep -Fq 'ADMISSION-BLOCKED [REDACTED]: Dockerfile GO_SHA256 differs from' "$_d" && ! grep -Fq 'ADM-003' "$_d" "$TMP/rout"
	else
		grep -Fq 'ADMISSION-BLOCKED ADM-003: Dockerfile GO_SHA256 differs from' "$_d" && ! grep -Fq 'synthetic-not-a-credential' "$_d"
	fi
}
redgreen "draft-dropping mutant on a final blocked admission (ADM-003 row and reason)" a_final_failure_draft "$MUT/s5-draft-dropped.sh" "$SRC/scripts/s5-toolchain.sh"
a_final_failure_draft_secret() { a_final_failure_draft "$1" ADM-003; }
redgreen "draft-dropping mutant on a final blocked admission with the seven-byte row ID selected" a_final_failure_draft_secret "$MUT/s5-draft-dropped.sh" "$SRC/scripts/s5-toolchain.sh"
rm -rf "$FISO"

# category / support / linter admission-script mutants against the same named assertions
a_s5_report() { # a_s5_report SCRIPT SEDEXPR WANT_PATTERN: the report-copy control reports WANT_PATTERN with status 1
	s5_install "$1" "$ISO/scripts/s5-mut.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	rrx "$ISO" "$RUNNER" --timeout 300 -- sh -c "$S5FIX
sed -i '$2' \"\$REP\"
if cmp -s \"\$R/docs/spikes/s5-version-admission.md\" /src/docs/spikes/s5-version-admission.md; then echo FIXTURE-FAIL edit; exit 97; fi
echo FIXTURE-OK
/src/scripts/s5-mut.sh --admission --root \$R 2>&1"
	rm -f "$ISO/scripts/s5-mut.sh"
	OBS="status $RS, admission output: $(head -n 2 "$TMP/rout" | tr '\n' '|')"
	s5_fixture_ok || return 1
	s5_done || { SETUP=1; return 1; }
	s5_only "$4" || return 1
	reached
	[ "$RS" = 1 ] && grep -Eq "$3" "$TMP/rout"
}
a_cat_removed() { a_s5_report "$1" '/^| ADM-115 /s/| npm-dependency |/| os-library |/' 'ADMISSION-BLOCKED ADM-115: category_invalid' 'ADM-115|npm svelte@5\.57\.2'; }
mutate_file_copy s5-category-removed 'if [ "$cat_ok" = 0 ]; then' 'if false; then'
redgreen "category-check-removed mutant admits the relabelled npm row" a_cat_removed "$MUT/s5-category-removed.sh" "$SRC/scripts/s5-toolchain.sh"
mutate_file_copy s5-supported-ignored 'supported) _sup=1 ;;' 'supported) : ;;'
mutate_file_copy s5-prefix-match 'pcre_match() { LC_ALL=C grep -P -x -q -e "$1" 2>/dev/null; }' 'pcre_match() { LC_ALL=C grep -P -q -e "$1" 2>/dev/null; }'
# These controls need a modified support block, so they reuse the in-image rebuild helper:
SUPCTL="$S5FIX"'
sf() { echo "FIXTURE-FAIL $1"; exit 97; }
HDR="support-list release=13 ref=master commit=be1e8c21ab13b29cb831c7b5890d7420fe36cc56 sha256=%s url=https://salsa.debian.org/debian/debian-security-support/-/raw/be1e8c21ab13b29cb831c7b5890d7420fe36cc56/security-support.deb13"
[ "$(grep -c "^support-list " "$REP")" = 1 ] || sf support-header
n=$(grep -n "^support-list " "$REP" | cut -d: -f1)
case $n in "" | *[!0-9]*) sf support-line ;; esac
tail -n +$((n + 2)) "$REP" >/tmp/t || sf support-read
awk "/^\`\`\`\$/ {exit} {print}" /tmp/t >/tmp/o || sf support-block
m=$(grep -n -m 1 -x "\`\`\`" /tmp/t | cut -d: -f1)
case $m in "" | *[!0-9]*) sf support-fence ;; esac
m=$((n + 1 + m))
{ cat /tmp/o && printf "%s\n" "$ADD"; } >/tmp/b || sf support-compose
sha=$(sha256sum </tmp/b | cut -d" " -f1)
case $sha in "" | *[!0-9a-f]*) sf support-checksum ;; esac
[ "${#sha}" = 64 ] || sf support-checksum
{ head -n $((n - 1)) "$REP" && printf "$HDR\n" "$sha" && printf "\`\`\`security-support.deb13\n" && cat /tmp/b && printf "\`\`\`\n" && tail -n +$((m + 1)) "$REP"; } >$R/new || sf support-rebuild
cp $R/new "$REP" || sf support-install
tail -n +$((n + 2)) "$REP" >/tmp/t2 || sf support-read
awk "/^\`\`\`\$/ {exit} {print}" /tmp/t2 >/tmp/chk || sf support-readback
cmp -s /tmp/chk /tmp/b || sf support
[ "$(sha256sum </tmp/chk | cut -d" " -f1)" = "$sha" ] || sf support-sha
[ "$(sed -n "${n}p" "$REP")" = "$(printf "$HDR" "$sha")" ] || sf support-header
cp "$REP" $R/before || sf edit
sed -i "$SEDX" "$REP" || sf edit
if [ "$SEDX" != "s/^\$//" ] && cmp -s $R/before "$REP"; then sf edit; fi
echo FIXTURE-OK
/src/scripts/s5-mut.sh --admission --root $R 2>&1'
# a_support_ctl SCRIPT ADDLINE SEDEXPR WANT_STATUS PATTERN [BADPATTERN [ALLOW_RE [LINE_RE]]]: the intended outcome
# (status and decisive output) must occur and the unintended block must not. The fixture is built with every producer
# status, the rebuilt block's checksum, header and bytes and the edit read back (FIXTURE-OK); ALLOW_RE restricts the blocked
# rows by ID and LINE_RE, when given, restricts every blocked or unlisted line to the reason the target outcome names, so
# an unrelated completed failure is setup, never the mutant's RED.
a_support_ctl() {
	s5_install "$1" "$ISO/scripts/s5-mut.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	rrx "$ISO" "$RUNNER" --timeout 300 -- sh -c "ADD='$2' SEDX='$3'; $SUPCTL"
	rm -f "$ISO/scripts/s5-mut.sh"
	OBS="status $RS, admission output: $(head -n 3 "$TMP/rout" | tr '\n' '|')"
	s5_fixture_ok || return 1
	s5_done || { SETUP=1; return 1; }
	[ -z "${7:-}" ] || s5_only "$7" || return 1
	[ -z "${8:-}" ] || s5_lines "$8" || return 1
	reached
	[ "$RS" = "$4" ] && grep -Eq "$5" "$TMP/rout" && { [ -z "${6:-}" ] || ! grep -Eq "$6" "$TMP/rout"; }
}
a_supported_wins() { a_support_ctl "$1" 'libx.* limited broad
libx11 supported override' '/^| ADM-031 /s/status=clear/status=supported/' 1 'ADMISSION-BLOCKED ADM-032: distro_unsupported' 'ADMISSION-BLOCKED ADM-031' 'ADM-03[1-8]'; }
a_full_string() { a_support_ctl "$1" 'libx1 limited prefix only' 's/^$//' 0 '^S5-MANIFEST-ONLY-PASS blocked=0 unlisted=0' '' '' 'ADMISSION-BLOCKED ADM-031: distro_unsupported'; }
redgreen "supported-override-ignored mutant" a_supported_wins "$MUT/s5-supported-ignored.sh" "$SRC/scripts/s5-toolchain.sh"
redgreen "prefix-match mutant" a_full_string "$MUT/s5-prefix-match.sh" "$SRC/scripts/s5-toolchain.sh"
# A matcher evaluation error (grep status above 1) is never a nonmatch: through the real script every
# OS row is evidence_invalid and none becomes clear. The fault copy changes only the matcher seam.
a_eval_error() {
	a_support_ctl "$1" '' 's/^$//' 1 'ADMISSION-BLOCKED ADM-013: evidence_invalid: support-list pattern evaluation failed' '' '' 'ADMISSION-BLOCKED ADM-[0-9]+: evidence_invalid: support-list pattern evaluation failed'
	_r=$?
	_n=$(grep -c '^ADMISSION-BLOCKED ADM-[0-9]*: evidence_invalid: support-list pattern evaluation failed' "$TMP/rout")
	OBS="$OBS; $_n OS rows evidence_invalid (want 29)"
	[ "$_r" = 0 ] && [ "$_n" = 29 ]
}
mutate_file_copy s5-eval-error 'pcre_match() { LC_ALL=C grep -P -x -q -e "$1" 2>/dev/null; }' 'pcre_match() { cat >/dev/null; return 2; }'
mutate_file_copy s5-eval-nonmatch 'pcre_match() { LC_ALL=C grep -P -x -q -e "$1" 2>/dev/null; }' 'pcre_match() { cat >/dev/null; return 2; }' '[ "$_rc" -le 1 ] || { SSTAT=evaluation_error; return; }' ':'
redgreen "evaluation-error-as-nonmatch mutant" a_eval_error "$MUT/s5-eval-nonmatch.sh" "$MUT/s5-eval-error.sh"

# The complete real admission through the actual runner: the lint pair and the other controls pass,
# the admission prints its PASS, and a successful admission publishes no draft.
RA_TARGET=lint
a_real_admission() { # a_real_admission SCRIPT (RA_TARGET lint|pass): holds on status 0, the PASS line, the planted-defect lint control and no published draft
	s5_install "$1" "$ISO/scripts/s5-mut.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	mkdir -p "$ISO/docs/spikes/issue-drafts"
	rm -f "$ISO/docs/spikes/issue-drafts/s5-admission.md"
	rrx "$ISO" "$RUNNER" --write docs/spikes/issue-drafts --timeout 600 -- scripts/s5-mut.sh --admission
	rm -f "$ISO/scripts/s5-mut.sh"
	OBS="status $RS: $(grep -m1 'golangci-lint' "$TMP/rout"), draft $([ -e "$ISO/docs/spikes/issue-drafts/s5-admission.md" ] && echo published || echo absent)"
	# the target of each mutant is its own seam: the linter control (ra_target: the control with the PASS summary, or the planted-defect block as the only
	# blocked row) or the success summary where the success-only draft write sits; an admission that failed elsewhere or carries an unrelated block reaches neither
	case $RA_TARGET in
	lint) if s5_done; then ra_target >/dev/null; fi ;;
	pass) grep -Eq '^S5-ADMISSION-PASS blocked=0 unlisted=0 rows=[0-9]+$' "$TMP/rout" && reached ;;
	esac
	_ok=0
	[ "$RS" = 0 ] && grep -Fq 'CONTROL golangci-lint 2.14.0' "$TMP/rout" && ! grep -Fq 'ADMISSION-BLOCKED' "$TMP/rout" &&
		grep -Eq '^S5-ADMISSION-PASS blocked=0 unlisted=0 rows=[0-9]+$' "$TMP/rout" && [ ! -e "$ISO/docs/spikes/issue-drafts/s5-admission.md" ] && _ok=1
	rm -rf "$ISO/docs/spikes/issue-drafts"
	[ "$_ok" = 1 ]
}
mutate_file_copy s5-no-violation-lint 'fmt.Printf("%%d", "x")' 'fmt.Println("x")'
RA_TARGET=lint
redgreen "no-violation linter mutant" a_real_admission "$MUT/s5-no-violation-lint.sh" "$SRC/scripts/s5-toolchain.sh"
# refuses_both NAME FN MUTANT ORIGINAL: the target is unreachable (an unrelated block is setup through the same ra_target), so the shared classifier gives neither the
# RED credit on the mutant nor the GREEN credit on the original; this meta-control is the only credit and it needs both refusals and both setups
refuses_both() {
	_rbn=$1
	_rbf=$2
	rg_reset
	_rbc=0
	"$_rbf" "$3" || _rbc=$?
	_rbr=1
	rg_verdict red "$_rbc" && _rbr=0
	_rbs=$SETUP
	rg_reset
	_rbc=0
	"$_rbf" "$4" || _rbc=$?
	_rbg=1
	rg_verdict green "$_rbc" && _rbg=0
	_rbt=$SETUP
	META=1
	if [ "$_rbr" = 1 ] && [ "$_rbg" = 1 ] && [ "$_rbs" = 1 ] && [ "$_rbt" = 1 ]; then pass "$_rbn"; else fail "$_rbn" "RED refused=$_rbr GREEN refused=$_rbg setup $_rbs/$_rbt: $OBS"; fi
	META=0
}
mutate_file_copy s5-lint-unrelated-orig '# Browser: only Playwright'"'"'s chromium-headless-shell, resolvable and launching.' 'block ADM-099 "category_invalid"
# Browser: only Playwright'"'"'s chromium-headless-shell, resolvable and launching.'
mutate_file_copy s5-lint-unrelated-novio 'fmt.Printf("%%d", "x")' 'fmt.Println("x")' '# Browser: only Playwright'"'"'s chromium-headless-shell, resolvable and launching.' 'block ADM-099 "category_invalid"
# Browser: only Playwright'"'"'s chromium-headless-shell, resolvable and launching.'
RA_TARGET=lint
refuses_both "linter target beside an unrelated blocked row (actual runner and provider): the no-violation mutant earns no RED and the original no GREEN, both are setup" a_real_admission "$MUT/s5-lint-unrelated-novio.sh" "$MUT/s5-lint-unrelated-orig.sh"
mutate_file_copy s5-draft-on-success "printf 'S5-ADMISSION-PASS blocked=0 unlisted=0 rows=%s\\n' \"\$ROWS\"" "printf 'S5-ADMISSION-PASS blocked=0 unlisted=0 rows=%s\\n' \"\$ROWS\"; mkdir -p /src/docs/spikes/issue-drafts && printf stale >/src/docs/spikes/issue-drafts/s5-admission.md"
RA_TARGET=pass
redgreen "draft-written-on-success mutant" a_real_admission "$MUT/s5-draft-on-success.sh" "$SRC/scripts/s5-toolchain.sh"

# DEC-012 go rules at the real root of an isolated checkout, through that checkout's own runner: every module the checkout compiles needs a go row,
# and go.sum must be what `go mod tidy` writes. Each check is RED on a script mutant without it and GREEN on the original.
# s5_root_run SCRIPT DIR: SCRIPT (or its mutant) runs the real admission at the real root of DIR; the admission must reach its summary line
s5_root_run() {
	s5_install "$1" "$2/scripts/s5-mut.sh" || { OBS="the admission script could not be installed"; SETUP=1; return 1; }
	rrx "$2" "$2/scripts/dev-run.sh" --timeout 600 -- scripts/s5-mut.sh --admission
	rm -f "$2/scripts/s5-mut.sh"
	OBS="status $RS, admission output: $(grep -E '^(ADMISSION-|S5-ADMISSION)' "$TMP/rout" | head -n 4 | tr '\n' '|')"
	s5_done || { SETUP=1; return 1; }
}
GOSUM_FORGED_H1=h1:$(printf '%043d=' 0 | tr 0 A)
fiso s5-compiled
GC_FIXTURE=0
if [ "$(grep -c '^| ADM-200 | go | go-dependency |' "$ISO/docs/spikes/s5-version-admission.md")" = 1 ] &&
	grep -v '^| ADM-200 |' "$ISO/docs/spikes/s5-version-admission.md" >"$FISO/docs/spikes/s5-version-admission.md" &&
	! cmp -s "$ISO/docs/spikes/s5-version-admission.md" "$FISO/docs/spikes/s5-version-admission.md" &&
	cp "$SRC/scripts/dev-run.sh" "$FISO/scripts/dev-run.sh"; then
	GC_FIXTURE=1
else
	fail "compiled module admission setup" "the ADM-200 go row could not be removed from the report copy"
fi
a_s5_compiled() { # holds when the module the checkout compiles, left without a row, is reported ADMISSION-UNLISTED go-compiled
	[ "$GC_FIXTURE" = 1 ] || { OBS="the report copy without its compiled module row was not constructed"; SETUP=1; return 1; }
	s5_root_run "$1" "$FISO" || return 1
	s5_only 'go|go-compiled' || return 1
	grep -Fxq 'ADMISSION-UNLISTED go github.com/dlclark/regexp2/v2@v2.8.4' "$TMP/rout" && reached
	[ "$RS" = 1 ] && grep -Fxq 'ADMISSION-UNLISTED go-compiled github.com/dlclark/regexp2/v2@v2.8.4' "$TMP/rout"
}
mutate_file_copy s5-compiled-check-removed 'grep -Fq "| go | go-dependency | $cmod | $cver |" "$T/rows" || unlisted go-compiled "$cmod@$cver"' ':'
redgreen "compiled-module-check-removed mutant (a compiled module without a go row)" a_s5_compiled "$MUT/s5-compiled-check-removed.sh" "$SRC/scripts/s5-toolchain.sh"
rm -rf "$FISO"
fiso s5-tidy
TD_FIXTURE=0
if printf 'example.invalid/forged v1.0.0 %s\nexample.invalid/forged v1.0.0/go.mod %s\n' "$GOSUM_FORGED_H1" "$GOSUM_FORGED_H1" >>"$FISO/go.sum" &&
	! cmp -s "$ISO/go.sum" "$FISO/go.sum" && cp "$SRC/scripts/dev-run.sh" "$FISO/scripts/dev-run.sh"; then
	TD_FIXTURE=1
else
	fail "tidy-dirty go.sum setup" "the forged go.sum lines could not be appended to the checkout copy"
fi
a_s5_tidy() { # holds when a go.sum that go mod tidy would rewrite is reported by the tidy check itself
	[ "$TD_FIXTURE" = 1 ] || { OBS="the checkout copy with a tidy-dirty go.sum was not constructed"; SETUP=1; return 1; }
	s5_root_run "$1" "$FISO" || return 1
	s5_only 'go\.mod|go\.sum' || return 1
	grep -Fq 'ADMISSION-BLOCKED go.sum: go.sum differs from its regeneration' "$TMP/rout" && reached
	[ "$RS" = 1 ] && grep -Fq 'ADMISSION-BLOCKED go.mod: go mod tidy -diff is not clean' "$TMP/rout"
}
mutate_file_copy s5-tidy-check-removed 'if [ "$tdst" -ne 0 ] || [ -n "$tdout" ]; then' 'if false; then'
redgreen "tidy-check-removed mutant (a go.sum that go mod tidy would rewrite)" a_s5_tidy "$MUT/s5-tidy-check-removed.sh" "$SRC/scripts/s5-toolchain.sh"
rm -rf "$FISO"

# The root-owned H2 currency procedure (pre-run check, actual admission, post-run check,
# evidence acceptance and changed-post invalidation) is root evidence in the feature
# workspace; no copied decision helper in this driver stands in for it.

# ===== 13. ecosystem-scoped lock export and the next-consumer refresh (T01/T27) =================================
if [ ! -f "$ISO/web/bun.lock" ]; then
	fail "lock export" "web/bun.lock is absent: run the documented web lock bootstrap first (docs/spikes/s5-version-admission.md)"
else
	locksum=$(sha256sum <"$ISO/web/bun.lock")
	# DEC-012: the Go lock export of the unmodified checkout reproduces the committed go.mod and go.sum byte for byte
	rm -rf "$TMP/exp-orig"
	mkdir -p "$TMP/exp-orig"
	ctl_begin
	(cd "$ISO" && docker build -f deploy/dev/Dockerfile --target lock-export --build-arg LOCK_ECOSYSTEM=go --output "type=local,dest=$TMP/exp-orig" .) >"$TMP/lock-orig.log" 2>&1
	_lx=$?
	[ "$_lx" = 0 ] || SETUP=1
	expect "Go lock export of the unmodified checkout ran" "$_lx" 0
	expect "Go lock export reproduces the committed go.mod" "$(sha256sum <"$TMP/exp-orig/go.mod")" "$(sha256sum <"$ISO/go.mod")"
	expect "Go lock export reproduces the committed go.sum" "$(sha256sum <"$TMP/exp-orig/go.sum")" "$(sha256sum <"$ISO/go.sum")"
	mkdir -p "$ISO/internal/lockfixture"
	cat >"$ISO/internal/lockfixture/fixture.go" <<'GO'
package lockfixture

import "github.com/dlclark/regexp2/v2"

// Compile is a throwaway fixture that makes the Go lock export non-trivial.
func Compile() (*regexp2.Regexp, error) { return regexp2.Compile(`a+`, 0) }
GO
	printf 'module github.com/ViktorsBaikers/Boxset\n\ngo 1.27\n\nrequire github.com/dlclark/regexp2/v2 v2.8.4\n' >"$ISO/go.mod"
	rm -rf "$TMP/exp-go" "$TMP/exp-web"
	mkdir -p "$TMP/exp-go" "$TMP/exp-web"
	ctl_begin
	(cd "$ISO" && docker build -f deploy/dev/Dockerfile --target lock-export --build-arg LOCK_ECOSYSTEM=go --output "type=local,dest=$TMP/exp-go" .) >"$TMP/lock-go.log" 2>&1
	_lx=$?
	[ "$_lx" = 0 ] || SETUP=1
	expect "Go lock export ran" "$_lx" 0
	expect "Go export publishes only go.mod and go.sum" "$(cd "$TMP/exp-go" && find . -type f | LC_ALL=C sort | tr '\n' ' ')" "./go.mod ./go.sum "
	grep -Fq 'github.com/dlclark/regexp2/v2 v2.8.4' "$TMP/exp-go/go.sum" && pass "go.sum records the fixture dependency" || fail "go.sum" "regexp2 v2.8.4 missing"
	expect "Go export left web/bun.lock byte-identical" "$(sha256sum <"$ISO/web/bun.lock")" "$locksum"
	(cd "$ISO" && docker build -f deploy/dev/Dockerfile --target lock-export --build-arg LOCK_ECOSYSTEM=web --output "type=local,dest=$TMP/exp-web" .) >"$TMP/lock-web.log" 2>&1
	_lx=$?
	[ "$_lx" = 0 ] || SETUP=1
	expect "web lock export ran" "$_lx" 0
	expect "web export publishes only bun.lock" "$(cd "$TMP/exp-web" && find . -type f | tr '\n' ' ')" "./bun.lock "
	expect "regenerating from the bound lock is byte-identical" "$(sha256sum <"$TMP/exp-web/bun.lock")" "$locksum"
	a_go_export_scoped() { # holds when the Go export publishes only Go files
		rm -rf "$TMP/exp-m"
		mkdir -p "$TMP/exp-m"
		(cd "$ISO" && docker build -f "$1" --target lock-export --build-arg LOCK_ECOSYSTEM=go --output "type=local,dest=$TMP/exp-m" .) >"$TMP/lock-m.log" 2>&1 || { OBS="lock-export build failed: $(tail -n 1 "$TMP/lock-m.log")"; SETUP=1; return 1; }
		OBS="exported: $(cd "$TMP/exp-m" && find . -type f | LC_ALL=C sort | tr '\n' ' ')"
		[ -n "$(cd "$TMP/exp-m" && find . -type f)" ] && reached
		[ "$(cd "$TMP/exp-m" && find . -type f | LC_ALL=C sort | tr '\n' ' ')" = "./go.mod ./go.sum " ]
	}
	cp "$ISO/deploy/dev/Dockerfile" "$MUT/Dockerfile.orig"
	cp "$ISO/deploy/dev/Dockerfile" "$MUT/Dockerfile.cross"
	mutate_file "$MUT/Dockerfile.cross" 'cp go.mod /out/go.mod' 'cp go.mod /out/go.mod && cp /src/web/bun.lock /out/bun.lock'
	redgreen "cross-ecosystem export mutant" a_go_export_scoped "$MUT/Dockerfile.cross" "$MUT/Dockerfile.orig"
	rm -rf "$ISO/internal/lockfixture"
	cp "$SRC/go.mod" "$ISO/go.mod"
	before=$(sha256sum "$ISO/web/bun.lock" "$ISO/go.mod" | sha256sum)
	rr -- true
	expect "an ordinary runner refresh succeeds" "$RS" 0
	expect "an ordinary runner refresh neither regenerates nor republishes a lock" "$(sha256sum "$ISO/web/bun.lock" "$ISO/go.mod" | sha256sum)" "$before"
fi

# next-consumer freshness: changed host fixture and Go source reach the next real consumer; locks match host bytes
mkdir -p "$ISO/testdata/refresh" "$ISO/internal/refreshprobe"
printf 'fixture one\n' >"$ISO/testdata/refresh/fixture.txt"
printf 'package refreshprobe\n\nconst Version = 1\n' >"$ISO/internal/refreshprobe/probe.go"
CONSUME='sha256sum /src/testdata/refresh/fixture.txt /src/internal/refreshprobe/probe.go /src/go.mod /src/web/bun.lock'
hostsums() { (cd "$ISO" && for f in testdata/refresh/fixture.txt internal/refreshprobe/probe.go go.mod web/bun.lock; do set -- $(sha256sum "$f"); printf '%s  /src/%s\n' "$1" "$f"; done); }
rr -- sh -c "$CONSUME"
first=$(cat "$TMP/rout")
expect "first consumer reports the host fixture, Go source, go.mod and bun.lock hashes" "$RS:$first" "0:$(hostsums)"
printf 'fixture two, changed on the host\n' >"$ISO/testdata/refresh/fixture.txt"
printf 'package refreshprobe\n\nconst Version = 2\n' >"$ISO/internal/refreshprobe/probe.go"
a_refresh() { # holds when the next consumer observes exactly the new bytes
	rrx "$ISO" "$1" -- sh -c "$CONSUME"
	OBS="status $RS, consumer saw: $(head -c 120 "$TMP/rout" | tr '\n' ' ')"
	[ "$RS" = 0 ] && [ "$(grep -Ec '^[0-9a-f]{64}  /src/' "$TMP/rout")" = 4 ] && reached
	[ "$RS" = 0 ] && [ "$(cat "$TMP/rout")" = "$(hostsums)" ]
}
fiso stale-context
# the mutant is a runner copy whose work-image build reads the stale copy of the checkout instead of the current one
variant mut-refresh-skipped '--progress plain . 2>&1' "--progress plain $TMP/stale-context 2>&1"
rm -rf "$TMP/stale-context"
mv "$FISO" "$TMP/stale-context"
printf 'fixture one\n' >"$TMP/stale-context/testdata/refresh/fixture.txt"
printf 'package refreshprobe\n\nconst Version = 1\n' >"$TMP/stale-context/internal/refreshprobe/probe.go"
redgreen "refresh-skipped mutant (stale build context)" a_refresh "$MUT/mut-refresh-skipped.sh" "$RUNNER"
rm -rf "$TMP/stale-context" "$ISO/testdata" "$ISO/internal/refreshprobe"

if ! driver_cleanup_owned; then
	fail "owned resource cleanup" "cleanup_failed; diagnostics retained"
fi
if [ "$FAILS" -eq 0 ]; then
	printf 'DEV-RUN-TEST-PASS controls=%s\n' "$PASSES"
	exit 0
fi
printf 'DEV-RUN-TEST-FAIL failed=%s passed=%s\n' "$FAILS" "$PASSES"
exit 1
