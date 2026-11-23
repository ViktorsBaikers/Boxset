#!/bin/sh
# bench-compare: the sole source-input and baseline publication helper for the
# closure-v1 series. Modes: prepare, run, rehearse, establish and --self-check.
# Ordinary judgment and rehearsal are read-only; only establish publishes the
# one authoritative baseline leaf.
set -eu
umask 077

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

BENCH_ROOT=docs/spikes/data
BASELINE_DIR=${BOXSET_CLOSURE_BASELINE_DIR:-$BENCH_ROOT/closure-baselines}
case $BASELINE_DIR in
/*) ;;
*) BASELINE_DIR=$ROOT/$BASELINE_DIR ;;
esac
BASELINE_LEAF=$BASELINE_DIR/foundation.json
WORKER=bench/effects/closure_workload.go
lock=
lock_owned=
lock_fail_reason=busy

# The sole seven-file harness/control overlay ownership list, shared by the
# prepare copies, overlay_hash and the self-check. Production List/Search stay
# each arm's own source and are excluded from every overlay copy and digest.
CLOSURE_OVERLAY_FILES="bench/effects/main.go bench/effects/protocol.go bench/effects/workload.go bench/effects/closure_fixture.go bench/effects/closure_protocol.go bench/effects/closure_workload.go internal/library/list_benchqueryslow.go"

usage() {
	cat >&2 <<'EOF'
usage: sh scripts/bench-compare.sh prepare --first --out RUN
       sh scripts/bench-compare.sh prepare --base REF|baseline --out RUN
       sh scripts/bench-compare.sh rehearse --inputs RUN --mode MODE --arm ARM --cpuset CPUSET --run RUN
       sh scripts/bench-compare.sh run --inputs RUN --mode MODE --cpuset CPUSET --run RUN
       sh scripts/bench-compare.sh establish --inputs RUN --healthy RUN --query RUN --block RUN
       sh scripts/bench-compare.sh --self-check
EOF
}

die() {
	code=$1
	shift
	printf 'bench-compare: %s\n' "$*" >&2
	exit "$code"
}

valid_run() {
	case $1 in
	bench-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) return 0 ;;
	*) return 1 ;;
	esac
}

valid_cpuset() {
	case $1 in
	''|*[!0-9,-]*) return 1 ;;
	esac
	return 0
}

need_value() {
	[ $# -ge 2 ] || die 2 "missing value for $1"
}

sha() { sha256sum "$1" | cut -d' ' -f1; }

# ---- prepare -------------------------------------------------------------

# capture_source DIR ARCHIVE builds one bounded, deterministic plain tar of the
# admitted source set: go.mod, go.sum and files below cmd, internal, bench and
# web, excluding generated and private leaves. The built internal/server/dist is
# admitted because the arm embeds it.
validate_source_list() {
	list=$1
	src=$2
	[ -s "$list" ] || return 1
	[ "$(wc -l <"$list")" -le 100000 ] || return 1
	[ -z "$(LC_ALL=C sort "$list" | uniq -d)" ] || return 1
	while IFS= read -r path; do
		[ -n "$path" ] || return 1
		[ "${#path}" -le 256 ] || return 1
		case $path in
		/*|*\\*|*'
'*) return 1 ;;
		esac
		case "/$path/" in
		*/../*) return 1 ;;
		esac
		[ -f "$src/$path" ] || return 1
		[ ! -L "$src/$path" ] || return 1
	done <"$list"
	return 0
}

capture_source() {
	src=$1
	archive=$2
	[ -n "${BOXSET_CLOSURE_IMAGE:-}" ] || die 2 "prepare_image_unavailable"
	tmp=$(mktemp -d)
	cid=$(docker create --network=none --user 0 \
		-v "$(CDPATH= cd -- "$src" && pwd):/src:ro" "$BOXSET_CLOSURE_IMAGE" sh -c '
			cd /src || exit 1
			find go.mod go.sum cmd internal bench web -type f 2>/dev/null |
				grep -v -E "(^|/)(node_modules|\.vite|\.cache)(/|$)" >/tmp/list || exit 1
			LC_ALL=C sort -u -o /tmp/list /tmp/list || exit 1
			[ -s /tmp/list ] || exit 1
			tar --create --file /tmp/source.tar --format=ustar --mtime=@0 --owner=0 --group=0 \
				--numeric-owner --no-recursion --directory /src --files-from=/tmp/list || exit 1
		') || die 2 "prepare_capture_create"
	case $cid in
	????????????*) ;;
	*) docker rm -f "$cid" >/dev/null 2>&1 || true; die 2 "prepare_capture_create" ;;
	esac
	if ! docker start -a "$cid" >/dev/null 2>"$tmp/capture.stderr"; then
		cat "$tmp/capture.stderr" >&2
		docker rm -f "$cid" >/dev/null 2>&1 || true
		rm -rf "$tmp"
		die 2 "prepare_capture"
	fi
	if ! docker cp "$cid:/tmp/list" "$tmp/list" >/dev/null 2>&1 ||
		! docker cp "$cid:/tmp/source.tar" "$archive" >/dev/null 2>&1; then
		docker rm -f "$cid" >/dev/null 2>&1 || true
		rm -rf "$tmp"
		die 2 "prepare_capture_transport"
	fi
	docker rm -f "$cid" >/dev/null 2>&1 || true
	validate_source_list "$tmp/list" "$src" || { rm -rf "$tmp"; die 2 "prepare_source_shape"; }
	rm -rf "$tmp"
	[ -s "$archive" ] || die 2 "prepare_source_missing"
	[ "$(stat -c '%s' "$archive")" -le 33554432 ] || die 2 "prepare_source_oversized"
}

canonical_files_json() {
	dir=$1
	list=$(mktemp)
	(
		cd "$dir"
		if [ -e .git ]; then
			git ls-files --cached --others --exclude-standard -- go.mod go.sum cmd internal bench web 2>/dev/null
		else
			find go.mod go.sum cmd internal bench web -type f 2>/dev/null
		fi
	) | grep -v -E '(^|/)(node_modules|\.vite|\.cache)(/|$)' | LC_ALL=C sort -u >"$list"
	LC_ALL=C sort -u -o "$list" "$list"
	first=1
	printf '['
	while IFS= read -r path; do
		if [ -x "$dir/$path" ]; then mode=493; else mode=420; fi
		bytes=$(stat -c '%s' "$dir/$path")
		sum=$(sha256sum "$dir/$path" | cut -d' ' -f1)
		[ "$first" = 1 ] || printf ','
		first=0
		jq -nc --arg path "$path" --argjson mode "$mode" --argjson bytes "$bytes" --arg sha256 "$sum" \
			'{path:$path,mode:$mode,bytes:$bytes,sha256:$sha256}'
	done <"$list"
	printf ']\n'
	rm -f "$list"
}

build_arm() {
	bsrc=$1
	bdest=$2
	shift 2
	[ -n "${BOXSET_CLOSURE_IMAGE:-}" ] || die 2 "prepare_image_unavailable"
	boutdir=$(dirname "$bdest")
	boutname=$(basename "$bdest")
	# parm1: compile, then execute THAT new binary's -closure-build-info inside
	# the pinned image with GOMAXPROCS=4. OUT stays in the environment, never in
	# the CLI map; the bounded metadata is captured, strictly parsed and
	# associated before the stopped binary export and checked removal.
	cid=$(docker create --network=none --user 0 -e "OUT=$boutname" \
		-v "$(CDPATH= cd -- "$bsrc" && pwd):/src:ro" \
		"$BOXSET_CLOSURE_IMAGE" sh -c '
			mkdir -p /tmp/out || exit 1
			cd /src || exit 1
			env GOPATH=/go GOMODCACHE=/go/pkg/mod GOCACHE=/var/cache/go-build \
				GOTOOLCHAIN=local GOENV=off GOFLAGS=-mod=readonly GOPROXY=off \
				CGO_ENABLED=0 GOMAXPROCS=4 \
				go build -trimpath "$@" -o "/tmp/out/$OUT" ./bench/effects || exit 1
			env GOMAXPROCS=4 "/tmp/out/$OUT" -closure-build-info >/tmp/out/build.json || exit 1
			[ "$(stat -c "%s" /tmp/out/build.json)" -le 262144 ] || exit 1
		' sh "$@") || die 2 "prepare_build_create"
	case $cid in
	????????????*) ;;
	*) docker rm -f "$cid" >/dev/null 2>&1 || true; die 2 "prepare_build_create" ;;
	esac
	if ! docker start -a "$cid" >/dev/null 2>"$boutdir/.build.stderr"; then
		cat "$boutdir/.build.stderr" >&2
		docker rm -f "$cid" >/dev/null 2>&1 || true
		rm -f "$boutdir/.build.stderr"
		die 2 "prepare_build"
	fi
	if ! docker cp "$cid:/tmp/out/$boutname" "$bdest" >/dev/null 2>&1 ||
		! docker cp "$cid:/tmp/out/build.json" "$boutdir/.build.json" >/dev/null 2>&1; then
		docker rm -f "$cid" >/dev/null 2>&1 || true
		rm -f "$boutdir/.build.stderr" "$boutdir/.build.json"
		die 2 "prepare_build_transport"
	fi
	docker rm -f "$cid" >/dev/null 2>&1 || true
	rm -f "$boutdir/.build.stderr"
	[ -s "$bdest" ] || die 2 "prepare_binary_missing"
	[ "$(stat -c '%s' "$bdest")" -le 33554432 ] || die 2 "prepare_binary_oversized"
	jq -e '
		.go_version == "go1.27.2" and .goos == "linux" and .goarch == "amd64" and
		.compiler == "gc" and .cgo_enabled == false and .trimpath == true and
		.race == false and .coverage == false and .gomaxprocs == 4 and
		(.tags == [] or .tags == ["benchqueryslow"]) and
		(.modules | type == "array") and (.modules_sha256 | test("^[0-9a-f]{64}$"))
	' "$boutdir/.build.json" >/dev/null || { rm -f "$boutdir/.build.json"; die 2 "prepare_build_info"; }
	cat "$boutdir/.build.json"
	rm -f "$boutdir/.build.json"
}

# host_judge_build builds the direct judge with module-write guards and host
# caches; the same command is used by establish and the self-check.
host_judge_build() {
	env GOTOOLCHAIN=local GOENV=off GOFLAGS=-mod=readonly GOPROXY=off CGO_ENABLED=0 \
		go build -trimpath -o "$1" ./bench/effects
}

overlay_hash() {
	# shellcheck disable=SC2086
	cat $CLOSURE_OVERLAY_FILES | sha256sum | cut -d' ' -f1
}

prepare() {
	first=0
	base=none
	out=
	while [ $# -gt 0 ]; do
		case $1 in
		--first)
			[ "$first" = 1 ] && die 2 "prepare_duplicate --first"
			first=1
			;;
		--base)
			need_value "$@"
			shift
			[ "$base" = none ] || die 2 "prepare_conflict --base"
			base=$1
			;;
		--out)
			need_value "$@"
			shift
			[ -z "$out" ] || die 2 "prepare_duplicate --out"
			out=$1
			;;
		*) die 2 "prepare_unknown $1" ;;
		esac
		shift
	done
	[ -n "$out" ] || die 2 "prepare_missing --out"
	valid_run "$(basename "$out")" || die 2 "prepare_run_invalid"
	case $out in
	$BENCH_ROOT/*) ;;
	*) die 2 "prepare_out_location" ;;
	esac
	[ ! -e "$out" ] || die 2 "prepare_out_exists"
	if [ "$first" = 1 ] && [ "$base" != none ]; then
		die 2 "prepare_conflict --first/--base"
	fi
	[ "$first" = 1 ] || [ "$base" != none ] || die 2 "prepare_missing_branch"
	if [ -n "${BOXSET_CLOSURE_DIST:-}" ] && [ "${BOXSET_CLOSURE_SELFCHECK:-0}" != 1 ]; then
		die 2 "prepare_dist_override"
	fi
	dist_dir=${BOXSET_CLOSURE_DIST:-internal/server/dist}
	if [ -d "$dist_dir" ] && [ -n "$(find "$dist_dir" -type f ! -name .keep -print -quit)" ]; then
		shell_sha=$(find "$dist_dir" -type f -print0 | LC_ALL=C sort -z | xargs -0 cat | sha256sum | cut -d' ' -f1)
	else
		die 2 "prepare_shell_unavailable"
	fi
	[ -n "${BOXSET_CLOSURE_IMAGE:-}" ] || die 2 "prepare_image_unavailable"
	image=$BOXSET_CLOSURE_IMAGE
	command -v docker >/dev/null || die 2 "prepare_docker_unavailable"
	actual=$(docker image inspect -f '{{.Id}}' "$image" 2>/dev/null) || die 2 "prepare_image_unavailable"
	case $actual in
	sha256:*) ;;
	*) die 2 "prepare_image_identity" ;;
	esac
	image=$actual
	BOXSET_CLOSURE_IMAGE=$image
	export BOXSET_CLOSURE_IMAGE
	inputs_file=$(mktemp)
	if ! docker run --rm --network=none "$image" cat /usr/local/share/boxset/inputs.sha256 >"$inputs_file" 2>/dev/null; then
		rm -f "$inputs_file"
		die 2 "prepare_inputs_read"
	fi
	if [ ! -s "$inputs_file" ]; then
		rm -f "$inputs_file"
		die 2 "prepare_inputs_empty"
	fi
	inputs_digest=$(sha "$inputs_file")
	rm -f "$inputs_file"
	case $inputs_digest in
	[0-9a-f][0-9a-f]*) [ ${#inputs_digest} -eq 64 ] || die 2 "prepare_inputs_digest" ;;
	*) die 2 "prepare_inputs_digest" ;;
	esac
	command -v git >/dev/null || die 2 "prepare_git_unavailable"
	command -v jq >/dev/null || die 2 "prepare_jq_unavailable"
	# The toolchain hash is only written from a real reading: an absent or
	# failing `go version` is refused here, never hashed as an empty string.
	toolchain_version=$(go version 2>/dev/null) || die 2 "prepare_toolchain_unavailable"
	[ -n "$toolchain_version" ] || die 2 "prepare_toolchain_unavailable"
	mkdir -p "$out/samples"
	staging=$(mktemp -d "$out/.prepare.XXXXXX")
	cleanup() { rm -rf "$staging"; }
	trap cleanup EXIT HUP INT TERM

	capture_source . "$out/head.src.tar"
	cp "$out/head.src.tar" "$staging/head.src.tar"
	head_sum=$(sha "$out/head.src.tar")
	[ "$(sha "$staging/head.src.tar")" = "$head_sum" ] || die 2 "prepare_source_copy"
	mkdir "$staging/head"
	tar -xf "$staging/head.src.tar" -C "$staging/head"
	head_files=$(canonical_files_json "$staging/head")
	# The frozen harness overlay: reviewed non-test bench/effects source and the
	# control seam replace their arm copies.
	# shellcheck disable=SC2086
	for file in $CLOSURE_OVERLAY_FILES; do
		mkdir -p "$staging/head/$(dirname "$file")"
		cp "$file" "$staging/head/$file"
	done
	overlay=$(overlay_hash)
	head_build=$(build_arm "$staging/head" "$out/samples/head.bin")
	query_build=$(build_arm "$staging/head" "$out/samples/query.bin" -tags benchqueryslow)
	printf '%s' "$head_build" | jq -e '.tags == []' >/dev/null || die 2 "prepare_head_tags"
	printf '%s' "$query_build" | jq -e '.tags == ["benchqueryslow"]' >/dev/null || die 2 "prepare_query_tags"

	disposition=first_candidate
	baseline_manifest=none
	base_artifact_json=null
	base_kind=none
	base_identity=
	base_files=null
	if [ "$base" != none ]; then
		disposition=comparison_required
		[ -s "$BASELINE_LEAF" ] || die 2 "prepare_baseline_missing"
		baseline_manifest=$(sha "$BASELINE_LEAF")
		if [ "$base" = baseline ]; then
			base_kind=retained-baseline
			base_input=$(jq -r '.baseline_source.input_run' "$BASELINE_LEAF")
			base_archive=$(jq -r '.baseline_source.archive_sha256' "$BASELINE_LEAF")
			[ -s "$BENCH_ROOT/$base_input/head.src.tar" ] || die 2 "prepare_baseline_source_missing"
			cp "$BENCH_ROOT/$base_input/head.src.tar" "$out/base.src.tar"
			[ "$(sha "$out/base.src.tar")" = "$base_archive" ] || die 2 "prepare_baseline_source_digest"
			base_identity=$base_archive
			mkdir -p "$staging/base"
			tar -xf "$out/base.src.tar" -C "$staging/base"
		else
			base_kind=git
			oid=$(git rev-parse --verify "$base^{commit}" 2>/dev/null) || die 2 "prepare_base_unresolved"
			base_identity=$oid
			mkdir -p "$staging/base"
			git archive --format=tar "$oid" go.mod go.sum cmd internal bench web | tar -xf - -C "$staging/base"
			# The git archive has only the tracked .keep; shell identity is embedded_shell_sha256, not a measured path.
			cp -R "$dist_dir/." "$staging/base/internal/server/dist/"
			capture_source "$staging/base" "$out/base.src.tar"
			mkdir -p "$staging/base.check"
			tar -xf "$out/base.src.tar" -C "$staging/base.check"
			diff -qr "$staging/base" "$staging/base.check" >/dev/null 2>&1 || die 2 "prepare_base_capture_mismatch"
			rm -rf "$staging/base.check"
		fi
		base_sum=$(sha "$out/base.src.tar")
		base_files=$(canonical_files_json "$staging/base")
		base_source=$(printf '%s' "$base_files" | jq -cj '.' | sha256sum | cut -d' ' -f1)
		# shellcheck disable=SC2086
		for file in $CLOSURE_OVERLAY_FILES; do
			mkdir -p "$staging/base/$(dirname "$file")"
			cp "$file" "$staging/base/$file"
		done
		base_build=$(build_arm "$staging/base" "$out/samples/base.bin")
		printf '%s' "$base_build" | jq -e '.tags == []' >/dev/null || die 2 "prepare_base_tags"
		base_artifact_json=$(jq -nc --arg leaf "samples/base.bin" --arg source "$base_source" --arg overlay "$overlay" \
			--arg binary "$(sha "$out/samples/base.bin")" --argjson build "$base_build" \
			'{role:"base",leaf:$leaf,source_sha256:$source,overlay_sha256:$overlay,binary_sha256:$binary,build:$build}')
	fi

	head_source=$(printf '%s' "$head_files" | jq -cj '.' | sha256sum | cut -d' ' -f1)
	base_source=none
	[ "$base" = none ] || base_source=$(printf '%s' "$base_files" | jq -cj '.' | sha256sum | cut -d' ' -f1)
	if [ "$base" != none ]; then
		want_source=$(jq -r '.baseline_source.source_sha256' "$BASELINE_LEAF")
		[ "$base_source" = "$want_source" ] || die 2 "prepare_base_mismatch"
	fi

	harness=$(sha "$WORKER")
	protocol=$(sha bench/effects/closure_protocol.go)
	fixture_recipe=$(sha bench/effects/closure_fixture.go)
	schema=$(cat internal/store/migrations/*.sql | sha256sum | cut -d' ' -f1)
	toolchain=$(printf '%s\n' "$toolchain_version" | sha256sum | cut -d' ' -f1)
	benchstat=$(command -v benchstat 2>/dev/null || true)
	if [ -n "$benchstat" ] && [ -x "$benchstat" ]; then
		benchstat_sha=$(sha "$benchstat")
	else
		die 2 "prepare_benchstat_unavailable"
	fi
	profile=$(cat bench/internal/benchprofile/*.go | sha256sum | cut -d' ' -f1)
	head_artifact=$(jq -nc --arg leaf "samples/head.bin" --arg source "$head_source" --arg overlay "$overlay" \
		--arg binary "$(sha "$out/samples/head.bin")" --argjson build "$head_build" \
		'{role:"head",leaf:$leaf,source_sha256:$source,overlay_sha256:$overlay,binary_sha256:$binary,build:$build}')
	query_artifact=$(jq -nc --arg leaf "samples/query.bin" --arg source "$head_source" --arg overlay "$overlay" \
		--arg binary "$(sha "$out/samples/query.bin")" --argjson build "$query_build" \
		'{role:"query",leaf:$leaf,source_sha256:$source,overlay_sha256:$overlay,binary_sha256:$binary,build:$build}')
	jq -nc \
		--arg run "$(basename "$out")" --arg image "$image" --arg inputs "$inputs_digest" \
		--arg harness "$harness" --arg protocol "$protocol" --arg fixture "$fixture_recipe" \
		--arg schema "$schema" --arg toolchain "$toolchain" --arg benchstat "$benchstat_sha" \
		--arg profile "$profile" --arg shell "$shell_sha" --arg disposition "$disposition" \
		--arg manifest "$baseline_manifest" --arg headsum "$head_sum" --arg basesum "${base_sum:-}" \
		--arg headsource "$head_source" --arg basesource "${base_source:-none}" \
		--arg basekind "$base_kind" --arg baseidentity "$base_identity" \
		--argjson headfiles "$head_files" --argjson basefiles "$base_files" \
		--argjson head "$head_artifact" --argjson query "$query_artifact" --argjson basearm "$base_artifact_json" \
		'{
		  schema:1, kind:"closure-inputs", run:$run, capture_image:$image,
		  capture_inputs_sha256:$inputs, harness_sha256:$harness, protocol_sha256:$protocol,
		  fixture_recipe_sha256:$fixture, schema_sha256:$schema, toolchain_sha256:$toolchain,
		  benchstat_sha256:$benchstat, profile_sha256:$profile, embedded_shell_sha256:$shell,
		  baseline_disposition:$disposition, baseline_manifest_sha256:$manifest,
		  head:{kind:"image",identity:$image,archive_sha256:$headsum,source_sha256:$headsource,files:$headfiles},
		  base:(if $disposition=="first_candidate" then "none" else {kind:$basekind,identity:$baseidentity,archive_sha256:$basesum,source_sha256:$basesource,files:$basefiles} end),
		  builds: ([$head,$query] + (if $basearm==null then [] else [$basearm] end))
		}' >"$staging/inputs.json"
	inputs_expected=$(sha "$staging/inputs.json")
	cp "$staging/inputs.json" "$out/inputs.json"
	[ "$(sha "$out/inputs.json")" = "$inputs_expected" ] || die 2 "prepare_manifest"
	printf 'CLOSURE-INPUTS-READY run=%s sha256=%s\n' "$(basename "$out")" "$inputs_expected"
}

# ---- run and rehearse ----------------------------------------------------

series() {
	kind=$1
	shift
	inputs= mode= arm= cpuset= run=
	while [ $# -gt 0 ]; do
		case $1 in
		--inputs) need_value "$@"; shift; inputs=$1 ;;
		--mode) need_value "$@"; shift; mode=$1 ;;
		--arm) need_value "$@"; shift; arm=$1 ;;
		--cpuset) need_value "$@"; shift; cpuset=$1 ;;
		--run) need_value "$@"; shift; run=$1 ;;
		*) die 2 "${kind}_unknown $1" ;;
		esac
		shift
	done
	[ -n "$inputs" ] && [ -n "$mode" ] && [ -n "$cpuset" ] && [ -n "$run" ] || die 2 "${kind}_missing_arg"
	valid_cpuset "$cpuset" || die 2 "${kind}_cpuset_invalid"
	valid_run "$(basename "$run")" || die 2 "${kind}_run_invalid"
	[ -s "$inputs/inputs.json" ] || die 2 "${kind}_inputs_unavailable"
	[ -x "$inputs/samples/head.bin" ] || die 2 "${kind}_binary_unavailable"
	[ ! -e "$run" ] || die 2 "${kind}_run_exists"
	# jq reads this run's output after the child exits; checked before any
	# Docker call so a missing tool names itself, not a wire refusal.
	command -v jq >/dev/null || die 2 "run_jq_unavailable"
	case $mode in
	aa|compare|query-slow|write-block) ;;
	*) die 2 "${kind}_mode_invalid" ;;
	esac
	orchestrator=$inputs/samples/head.bin
	if [ "$kind" = rehearse ]; then
		[ -n "$arm" ] || die 2 "rehearse_missing_arg"
		case $mode:$arm in
		aa:a1|aa:a2|query-slow:control|write-block:control|compare:base|compare:head) ;;
		*) die 2 "rehearse_arm_invalid" ;;
		esac
		:
	else
		[ -z "$arm" ] || die 2 "run_unexpected_arm"
	fi
	timeout=3600
	extra=
	[ "$kind" = rehearse ] && timeout=900 && extra="-closure-rehearse -arm $arm"
	dev_run=scripts/dev-run.sh
	# The self-check substitutes a recorder to assert the series' exact argv and
	# inherited frozen image; production never reads the override.
	if [ "${BOXSET_CLOSURE_SELFCHECK:-0}" = 1 ] && [ -n "${BOXSET_CLOSURE_DEV_RUN:-}" ]; then
		dev_run=$BOXSET_CLOSURE_DEV_RUN
	fi
	plan_sha=$(sha "$inputs/inputs.json")
	# shellcheck disable=SC2086
	"$dev_run" --bench "$cpuset" --write "$run/samples" --bench-data "$run/work" \
		--bench-input "$inputs" --timeout "$timeout" -- \
		"$orchestrator" -closure "$mode" -arm-plan "$inputs/inputs.json" -arm-plan-sha256 "$plan_sha" -out "$run/samples/samples.jsonl" $extra ||
		status=$?
	status=${status:-0}
	[ "$status" = 0 ] || exit "$status"
	[ -s "$run/samples/samples.jsonl" ] || die 2 "${kind}_no_samples"
	summary=$(jq -s '
		[.[] | select(.type == "execution")] as $e |
		[$e[].workers[] | select(.kind == "cold")] as $cold |
		[$e[].workers[] | select(.kind == "warm")] as $warm |
		[ $e[].workers[].queries[].samples[] ] | length as $calls |
		[ $e[].jobs[] ] | length as $jobs |
		{
			executions: ($e | length),
			cold_workers: ($cold | length),
			warm_workers: ($warm | length),
			query_calls: $calls,
			jobs: $jobs
		}' "$run/samples/samples.jsonl") || die 2 "${kind}_wire"
	wire_bytes=$(wc -c <"$run/samples/samples.jsonl")
	header_bytes=$(head -n 1 "$run/samples/samples.jsonl" | wc -c)
	executions=$(printf '%s' "$summary" | jq -r '.executions')
	cold=$(printf '%s' "$summary" | jq -r '.cold_workers')
	warm=$(printf '%s' "$summary" | jq -r '.warm_workers')
	calls=$(printf '%s' "$summary" | jq -r '.query_calls')
	jobs=$(printf '%s' "$summary" | jq -r '.jobs')
	[ "$executions" -ge 1 ] || die 2 "${kind}_execution_count"
	exec_bytes=$(( (wire_bytes - header_bytes) / executions ))
	forecast=$(( header_bytes + exec_bytes * 20 ))
	[ "$forecast" -le 33554432 ] || die 2 "${kind}_forecast_cap"
	if [ "$kind" = rehearse ]; then
		printf 'CLOSURE-REHEARSAL-PASS mode=%s executions=%s cold_workers=%s warm_workers=%s query_calls=%s jobs=%s eligible_for_baseline=false bytes=%s forecast_20=%s\n' \
			"$mode" "$executions" "$cold" "$warm" "$calls" "$jobs" "$wire_bytes" "$forecast"
	else
		printf 'CLOSURE-RUN-COMPLETE mode=%s executions=%s cold_workers=%s warm_workers=%s query_calls=%s jobs=%s bytes=%s forecast_20=%s\n' \
			"$mode" "$executions" "$cold" "$warm" "$calls" "$jobs" "$wire_bytes" "$forecast"
	fi
}

# ---- establish -----------------------------------------------------------

establish() {
	inputs= healthy= query= block=
	while [ $# -gt 0 ]; do
		case $1 in
		--inputs) need_value "$@"; shift; inputs=$1 ;;
		--healthy) need_value "$@"; shift; healthy=$1 ;;
		--query) need_value "$@"; shift; query=$1 ;;
		--block) need_value "$@"; shift; block=$1 ;;
		*) die 2 "establish_unknown $1" ;;
		esac
		shift
	done
	[ -n "$inputs" ] && [ -n "$healthy" ] && [ -n "$query" ] && [ -n "$block" ] || die 2 "establish_missing_arg"
	[ -s "$inputs/inputs.json" ] || die 2 "establish_inputs_unavailable"
	[ -s "$healthy/samples/samples.jsonl" ] && [ -s "$query/samples/samples.jsonl" ] && [ -s "$block/samples/samples.jsonl" ] ||
		die 2 "establish_run_missing"
	[ -n "${BOXSET_CLOSURE_IMAGE:-}" ] || die 2 "establish_image_unset"
	command -v docker >/dev/null || die 2 "establish_docker_unavailable"
	pinned=$(docker image inspect -f '{{.Id}}' "$BOXSET_CLOSURE_IMAGE" 2>/dev/null) || die 2 "establish_image_unavailable"
	case $pinned in
	sha256:????????????????????????????????????????????????????????????????) ;;
	*) die 2 "establish_image_identity" ;;
	esac
	BOXSET_CLOSURE_IMAGE=$pinned
	# The export is intentional: a symbolic tag is resolved to its immutable ID
	# and the judge binds inputs.CaptureImage to that exact value.
	export BOXSET_CLOSURE_IMAGE
	ensure_baseline_dir || die 2 "establish_parent"
	stage=
	manifest_tmp=
	tmp=
	private=
	judge=
	retain=
	lock="$BASELINE_DIR/.lock"
	cleanup() {
		[ -z "$judge" ] || rm -rf "$judge" || true
		if [ -z "$retain" ] && [ -n "$tmp" ]; then rm -f "$tmp" || true; fi
		if [ -z "$retain" ] && [ -n "$private" ]; then rm -f "$private" || true; fi
		[ -z "$manifest_tmp" ] || rm -f "$manifest_tmp" || true
		if [ -n "$stage" ]; then
			chmod -R u+w "$stage" 2>/dev/null || true
			rm -rf "$stage" 2>/dev/null || true
		fi
		lock_release || true
	}
	trap cleanup EXIT
	trap 'cleanup; exit 129' HUP
	trap 'cleanup; exit 130' INT
	trap 'cleanup; exit 143' TERM
	lock_acquire || die 2 "establish_${lock_fail_reason:-busy}"
	# Stage the three runs (and the input run) into a disposable immutable tree;
	# the owner's checkout is never chmodded.
	stage="$BASELINE_DIR/.stage.$$"
	mkdir -p "$stage" || die 2 "establish_stage"
	stage=$(CDPATH= cd -- "$stage" && pwd) || die 2 "establish_stage"
	stage_run() {
		src=$1
		with_inputs=$2
		dst="$stage/docs/spikes/data/$(basename "$src")"
		mkdir -p "$dst/samples" || return 1
		for leaf in before.json during.json after.json; do
			[ ! -f "$src/$leaf" ] || cp "$src/$leaf" "$dst/$leaf" || return 1
		done
		cp "$src/samples/samples.jsonl" "$dst/samples/samples.jsonl" || return 1
		if [ "$with_inputs" = yes ] && [ -f "$src/inputs.json" ]; then
			cp "$src/inputs.json" "$dst/inputs.json" || return 1
		fi
		# A declared execution-only run stages its declaration or staging refuses:
		# dropping a present declaration would undeclare the staged run and let
		# establish publish a baseline from execution-only evidence. Any present
		# nonregular type refuses; a regular file copies whole under the same freeze.
		if [ -e "$src/execution-only.json" ] || [ -L "$src/execution-only.json" ]; then
			{ [ -f "$src/execution-only.json" ] && [ ! -L "$src/execution-only.json" ]; } || return 1
			cp "$src/execution-only.json" "$dst/execution-only.json" || return 1
		fi
		find "$dst" -type f -exec chmod 0444 {} + || return 1
		find "$dst" -type d -exec chmod 0555 {} + || return 1
	}
	stage_run "$healthy" yes || die 2 "establish_stage"
	stage_run "$query" no || die 2 "establish_stage"
	stage_run "$block" no || die 2 "establish_stage"
	stage_input="$stage/docs/spikes/data/$(basename "$inputs")"
	if [ "$stage_input" != "$stage/docs/spikes/data/$(basename "$healthy")" ]; then
		mkdir -p "$stage_input" || die 2 "establish_stage"
		cp "$inputs/inputs.json" "$stage_input/inputs.json" || die 2 "establish_stage"
		chmod 0444 "$stage_input/inputs.json" || die 2 "establish_stage"
		chmod 0555 "$stage_input" || die 2 "establish_stage"
	fi
	chmod 0555 "$stage/docs/spikes/data" "$stage/docs/spikes" "$stage/docs" || die 2 "establish_stage"
	chmod 0555 "$stage" || die 2 "establish_stage"
	[ -z "$(find "$stage" -type f ! -perm 0444 -print -quit)" ] || die 2 "establish_stage_file_mode"
	[ -z "$(find "$stage" -type d ! -perm 0555 -print -quit)" ] || die 2 "establish_stage_dir_mode"
	BOXSET_CLOSURE_IMAGE_ROOT=$stage
	manifest_tmp=$(mktemp) || die 2 "establish_manifest"
	: >"$manifest_tmp"
	find "$stage" -type f | while IFS= read -r f; do
		rel=${f#"$stage"/}
		printf '%s  /src/%s\n' "$(sha "$f")" "$rel" >>"$manifest_tmp"
	done
	BOXSET_CLOSURE_MANIFEST=$manifest_tmp
	export BOXSET_CLOSURE_IMAGE_ROOT BOXSET_CLOSURE_MANIFEST
	healthy_stage="$stage/docs/spikes/data/$(basename "$healthy")"
	query_stage="$stage/docs/spikes/data/$(basename "$query")"
	block_stage="$stage/docs/spikes/data/$(basename "$block")"
	inputs_stage="$stage_input"
	tmp=$(mktemp "$BASELINE_DIR/.candidate.XXXXXX") || die 2 "establish_candidate_tmp"
	private=$(mktemp "$BASELINE_DIR/.candidate.private.XXXXXX") || die 2 "establish_private_tmp"
	judge=$(mktemp -d) || die 2 "establish_judge_tmp"
	host_judge_build "$judge/judge" || die 2 "establish_build"
	out=$("$judge/judge" -closure-establish -closure-inputs "$inputs_stage" -closure-judge "$healthy_stage" \
		-query-run "$query_stage" -block-run "$block_stage") || {
		printf '%s\n' "$out" >&2
		die 2 "establish_invalid"
	}
	candidate=$(printf '%s\n' "$out" | tail -n 1)
	marker=$(printf '%s\n' "$out" | sed -n '1p')
	case $marker in
	CLOSURE-BASELINE-CANDIDATE\ sha256=*) ;;
	*) die 2 "establish_candidate" ;;
	esac
	printf '%s\n' "$candidate" >"$tmp"
	if ! cp "$tmp" "$private"; then
		retain=$tmp
		rm -f "$private" || true
		die 2 "establish_private_candidate"
	fi
	retain=$private
	command -v sync >/dev/null 2>&1 || { retain=$private; die 2 "establish_sync_unavailable"; }
	sync "$private" || { retain=$private; die 2 "establish_sync_private"; }
	marker_sum=${marker#*sha256=}
	[ "$(sha "$tmp")" = "$marker_sum" ] || die 2 "establish_candidate_digest"
	sync "$tmp" || { retain=$private; die 2 "establish_sync_candidate"; }
	sum=$(sha "$tmp")
	# Pre-publish refusals (argv, inputs, run, parent, busy, build, judge,
	# candidate, private, sync) all exit 2. Publish statuses are distinct:
	# 0 established/already, 1 conflict, 2 link write failure, 3 directory sync
	# failure (the leaf may already be published), 4 symlinked leaf, 5 non-regular
	# leaf. A success requires the synced private candidate and then removes the
	# tmp/private files.
	rc=0
	publish_candidate || rc=$?
	case $rc in
	0)
		find "$BASELINE_DIR" -maxdepth 1 -type f -name '.candidate.*' \
			! -name '.candidate.private.*' -exec rm -f {} + 2>/dev/null || true
		retain=
		return 0
		;;
	1) printf 'bench-compare: establish_conflict\n' >&2; exit 1 ;;
	2) printf 'bench-compare: establish_write\n' >&2; exit 2 ;;
	3) printf 'bench-compare: establish_sync_directory\n' >&2; exit 3 ;;
	4) printf 'bench-compare: establish_baseline_link\n' >&2; exit 4 ;;
	5) printf 'bench-compare: establish_baseline_type\n' >&2; exit 5 ;;
	*) printf 'bench-compare: establish_status_unknown\n' >&2; exit 2 ;;
	esac
}

# ensure_baseline_dir creates the one authoritative parent as a real 0700
# directory, never through a link, and syncs the parent entry.
ensure_baseline_dir() {
	parent=$(dirname "$BASELINE_DIR")
	[ ! -L "$BASELINE_DIR" ] || return 1
	if [ -e "$BASELINE_DIR" ]; then
		[ -d "$BASELINE_DIR" ] || return 1
		sync "$parent" || sync "$parent" || return 1
	else
		if ! mkdir -m 0700 "$BASELINE_DIR" 2>/dev/null; then
			[ -d "$BASELINE_DIR" ] && [ ! -L "$BASELINE_DIR" ] || return 1
		fi
		sync "$parent" || sync "$parent" || return 1
	fi
	[ "$(stat -c '%a' "$BASELINE_DIR")" = 700 ] || return 1
}

# publish_candidate publishes or confirms the already-prepared tmp candidate.
# 0 = established/already, 1 = conflicting bytes, 2 = link write failure,
# 3 = directory sync failure, 4 = symlinked leaf, 5 = non-regular leaf.
publish_candidate() {
	if [ -L "$BASELINE_LEAF" ]; then
		return 4
	fi
	if [ -e "$BASELINE_LEAF" ] && [ ! -f "$BASELINE_LEAF" ]; then
		return 5
	fi
	if [ -e "$BASELINE_LEAF" ]; then
		sync "$BASELINE_DIR" || { retain=$private; return 3; }
		if cmp -s "$tmp" "$BASELINE_LEAF"; then
			rm -f "$private"
			printf 'CLOSURE-BASELINE-ALREADY-ESTABLISHED sha256=%s\n' "$(sha "$BASELINE_LEAF")"
			return 0
		fi
		retain=$private
		sync "$BASELINE_DIR" || return 3
		return 1
	fi
	if ln "$tmp" "$BASELINE_LEAF" 2>/dev/null; then
		sync "$BASELINE_DIR" || { retain=$private; return 3; }
		rm -f "$private"
		printf 'CLOSURE-BASELINE-ESTABLISHED sha256=%s\n' "$sum"
		return 0
	fi
	if [ ! -e "$BASELINE_LEAF" ]; then
		retain=$private
		sync "$BASELINE_DIR" || return 3
		return 2
	fi
	if cmp -s "$tmp" "$BASELINE_LEAF"; then
		sync "$BASELINE_DIR" || { retain=$private; return 3; }
		rm -f "$private"
		printf 'CLOSURE-BASELINE-ALREADY-ESTABLISHED sha256=%s\n' "$(sha "$BASELINE_LEAF")"
		return 0
	fi
	retain=$private
	sync "$BASELINE_DIR" || return 3
	return 1
}

# lock_acquire takes the one nonblocking directory latch. A stale latch is not
# stolen automatically: an operator reconciles it offline, so a crash cannot be
# mistaken for a second writer.
lock_acquire() {
	lock_owned=
	lock_fail_reason=busy
	mkdir "$lock" 2>/dev/null || return 1
	token="$$.$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n')"
	if ! printf '%s' "$token" | grep -Eq '^[0-9]+\.[0-9a-f]{16}$'; then
		lock_fail_reason=entropy
		rm -rf "$lock" 2>/dev/null || true
		return 1
	fi
	if ! printf '%s\n' "$token" >"$lock/owner"; then
		rm -rf "$lock" 2>/dev/null || true
		return 1
	fi
	lock_owned=$token
}

lock_release() {
	[ -n "$lock_owned" ] || return 0
	[ -d "$lock" ] || return 0
	[ "$(cat "$lock/owner" 2>/dev/null || true)" = "$lock_owned" ] || return 0
	rm -f "$lock/owner"
	rmdir "$lock" 2>/dev/null || true
	lock_owned=
}

# ---- self-check ----------------------------------------------------------

self_check() {
	T=$(mktemp -d)
	cleanup() {
		rm -rf "$T"
	}
	trap cleanup EXIT HUP INT TERM
	DID=$(timeout 30 docker info --format '{{.ID}}' 2>/dev/null) && [ -n "$DID" ] || die 2 "selfcheck_docker"
	DH=$(timeout 30 docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null) && [ -n "$DH" ] || die 2 "selfcheck_docker"
	mkdir -m 0700 "$T/dockercfg"
	DOCKER_CONFIG=$T/dockercfg
	DOCKER_HOST=$DH
	export DOCKER_CONFIG DOCKER_HOST
	unset DOCKER_CONTEXT
	[ "$(timeout 30 docker info --format '{{.ID}}' 2>/dev/null)" = "$DID" ] || die 2 "selfcheck_docker"
	timeout --kill-after=10s 1800s docker build --file deploy/dev/Dockerfile --target work \
		--iidfile "$T/iid" --progress plain . >"$T/build.log" 2>&1 || {
		tail -n 40 "$T/build.log" >&2
		die 2 "selfcheck_image_build"
	}
	BOXSET_CLOSURE_IMAGE=$(cat "$T/iid")
	export BOXSET_CLOSURE_IMAGE
	case $BOXSET_CLOSURE_IMAGE in
	sha256:????????????????????????????????????????????????????????????????) ;;
	*) die 2 "selfcheck_image" ;;
	esac
	# The judge proves ownership against uid 0, so the real image must carry
	# root-owned records and sticky root-owned parents, not a source-text claim.
	image_owners=$(timeout 120 docker run --rm --network=none --user 0 \
		--entrypoint /bin/sh "$BOXSET_CLOSURE_IMAGE" -euc '
			for d in /src /src/docs /src/docs/spikes /src/docs/spikes/data; do
				[ "$(stat -c "%u:%g:%a" "$d")" = "0:0:1777" ] || {
					echo "$d $(stat -c "%u:%g:%a" "$d")"
					exit 1
				}
			done
			bad=$(find /src/docs/spikes/data -mindepth 1 \( ! -user 0 -o ! -group 0 \) -print -quit)
			[ -z "$bad" ] || { echo "owner $bad"; exit 1; }
			bad=$(find /src/docs/spikes/data -mindepth 1 -type d ! -perm 0555 -print -quit)
			[ -z "$bad" ] || { echo "dir $bad"; exit 1; }
			bad=$(find /src/docs/spikes/data -mindepth 1 -type f ! -perm 0444 ! -perm 0555 -print -quit)
			[ -z "$bad" ] || { echo "file $bad"; exit 1; }
			bad=$(find /src/docs/spikes/data -mindepth 3 -maxdepth 3 -type f -path "*/samples/*.bin" ! -perm 0555 -print -quit)
			[ -z "$bad" ] || { echo "bin $bad"; exit 1; }
		') || {
		printf '%s\n' "$image_owners" >&2
		die 2 "selfcheck_image_owners"
	}
	cases=0
	mod_before=$(sha go.mod)
	sum_before=$(sha go.sum)
	host_judge_build "$T/judge-real" || die 2 "selfcheck_judge_build"
	chmod 0755 "$T/judge-real" || die 2 "selfcheck_judge_chmod"
	"$T/judge-real" -closure-build-info >/dev/null || die 2 "selfcheck_judge_exec"
	# The judge is a uid 1000 child reading the image's root-owned synthetic
	# record; its image-owner expectation is the build's uid 0, so the ownership
	# check must pass and the record must reach its own later refusal.
	image_run=bench-20000101T000000Z
	cross_rc=0
	cross_out=$(timeout 120 docker run --rm --network=none --user 1000 \
		-v "$T/judge-real:/judge:ro" --entrypoint /judge "$BOXSET_CLOSURE_IMAGE" \
		-closure-judge "docs/spikes/data/$image_run" 2>&1) || cross_rc=$?
	[ "$cross_rc" = 2 ] || {
		printf '%s\n' "$cross_out" >&2
		die 2 "selfcheck_judge_crossing_status"
	}
	case $cross_out in
	*"CLOSURE-BENCH-INVALID reason=record_incomplete"*) ;;
	*) printf '%s\n' "$cross_out" >&2; die 2 "selfcheck_judge_crossing_reason" ;;
	esac
	cases=$((cases + 1))
	env CGO_ENABLED=0 go test -count=1 -v ./bench/effects -run '^(TestClosureEstablishAndCandidateJoin|TestClosureShellEstablishStaged)$' >"$T/establish-real.out" 2>&1 || {
		cat "$T/establish-real.out" >&2
		die 2 "selfcheck_establish_real"
	}
	grep -q '^--- PASS: TestClosureEstablishAndCandidateJoin ' "$T/establish-real.out" ||
		die 2 "selfcheck_establish_real_marker"
	grep -q '^--- PASS: TestClosureShellEstablishStaged ' "$T/establish-real.out" ||
		die 2 "selfcheck_establish_shell_marker"
	[ "$(sha go.mod)" = "$mod_before" ] || die 2 "selfcheck_judge_mod"
	[ "$(sha go.sum)" = "$sum_before" ] || die 2 "selfcheck_judge_sum"
	cases=$((cases + 1))
	mkdir "$T/src"
	capture_source . "$T/repo.tar"
	tar -xf "$T/repo.tar" -C "$T/src"
	cases=$((cases + 1))
	# A dirty production change and a built shell must survive capture.
	printf '\n// self-check dirty production change\n' >>"$T/src/internal/library/search.go"
	mkdir -p "$T/src/internal/server/dist/_app"
	printf '<!doctype html>\n' >"$T/src/internal/server/dist/200.html"
	printf '{"version":"selfcheck"}\n' >"$T/src/internal/server/dist/_app/version.json"
	capture_source "$T/src" "$T/head.src.tar"
	tar -tf "$T/head.src.tar" | grep -qx 'internal/server/dist/.keep' || die 2 "selfcheck_dist_keep"
	tar -tf "$T/head.src.tar" | grep -qx 'internal/server/dist/200.html' || die 2 "selfcheck_dist_built"
	tar -tf "$T/head.src.tar" | grep -qx 'internal/server/dist/_app/version.json' || die 2 "selfcheck_dist_built_asset"
	tar -tf "$T/head.src.tar" | grep -qx 'internal/library/search.go' || die 2 "selfcheck_dirty_capture"
	cases=$((cases + 1))
	mkdir "$T/arm"
	tar -xf "$T/head.src.tar" -C "$T/arm"
	# shellcheck disable=SC2086
	for file in $CLOSURE_OVERLAY_FILES; do
		mkdir -p "$T/arm/$(dirname "$file")"
		cp "$file" "$T/arm/$file"
	done
	head_info=$(build_arm "$T/arm" "$T/head.bin")
	query_info=$(build_arm "$T/arm" "$T/query.bin" -tags benchqueryslow)
	cases=$((cases + 1))
	[ "$(printf '%s' "$head_info" | jq -r '.tags | length')" = 0 ] || die 2 "selfcheck_head_tags"
	[ "$(printf '%s' "$query_info" | jq -r '.tags[0]')" = benchqueryslow ] || die 2 "selfcheck_query_tags"
	head_sha=$(sha "$T/head.bin")
	query_sha=$(sha "$T/query.bin")
	[ "$head_sha" != "$query_sha" ] || die 2 "selfcheck_selection"
	# A substituted query binary must not satisfy the head role.
	check_binary_identity "$T/query.bin" "$head_sha" 2>/dev/null && die 2 "selfcheck_substitution"
	cases=$((cases + 1))
	# Sole seven-file overlay: production List/Search bytes are each arm's own.
	# The healthy copy loop leaves distinct base production bytes untouched;
	# each copied-body mutant (head List or head Search over base) is detected
	# by the independent byte oracle, and the overlay digest excludes both.
	mkdir -p "$T/ovl-base/internal/library"
	printf 'distinct base List\n' >"$T/ovl-base/internal/library/list.go"
	printf 'distinct base Search\n' >"$T/ovl-base/internal/library/search.go"
	_ovl_list_before=$(sha "$T/ovl-base/internal/library/list.go")
	_ovl_search_before=$(sha "$T/ovl-base/internal/library/search.go")
	_ovl_seven=$(overlay_hash)
	# shellcheck disable=SC2086
	for file in $CLOSURE_OVERLAY_FILES; do
		mkdir -p "$T/ovl-base/$(dirname "$file")"
		cp "$file" "$T/ovl-base/$file"
	done
	[ "$(sha "$T/ovl-base/internal/library/list.go")" = "$_ovl_list_before" ] || die 2 "selfcheck_overlay_list_copied"
	[ "$(sha "$T/ovl-base/internal/library/search.go")" = "$_ovl_search_before" ] || die 2 "selfcheck_overlay_search_copied"
	for _mut in list search; do
		cp "internal/library/$_mut.go" "$T/ovl-base/internal/library/$_mut.go"
		case $_mut in
		list) _ovl_before=$_ovl_list_before ;;
		search) _ovl_before=$_ovl_search_before ;;
		esac
		[ "$(sha "$T/ovl-base/internal/library/$_mut.go")" != "$_ovl_before" ] || die 2 "selfcheck_copied_$_mut"
		_ovl_mut=$( (CLOSURE_OVERLAY_FILES="$CLOSURE_OVERLAY_FILES internal/library/$_mut.go"; overlay_hash) )
		[ "$_ovl_mut" != "$_ovl_seven" ] || die 2 "selfcheck_overlay_mutant_digest_$_mut"
		printf 'distinct base %s\n' "$_mut" >"$T/ovl-base/internal/library/$_mut.go"
	done
	cases=$((cases + 1))
	# OUT reintroduced into the CLI map: the parm1 compile receives it as a
	# package argument and refuses; the healthy producer keeps OUT in -e only.
	awk '/^build_arm\(\) \{/{f=1} f{print} f&&/^\}$/{exit}' "$0" >"$T/build-arm.sh"
	grep -Fq "' sh \"\$@\")" "$T/build-arm.sh" || die 2 "selfcheck_out_healthy"
	sed 's/'"'"' sh "$@")/'"'"' sh "OUT=$boutname" "$@")/' "$T/build-arm.sh" >"$T/build-arm-out.sh"
	if (. "$T/build-arm-out.sh"; build_arm "$T/arm" "$T/out-mutant.bin") 2>"$T/outmut.err"; then
		die 2 "selfcheck_out_mutant"
	fi
	grep -q 'prepare_build' "$T/outmut.err" || die 2 "selfcheck_out_mutant_diag"
	cases=$((cases + 1))
	# Path, symlink and duplicate refusals.
	badlist="$T/bad.list"
	printf 'internal/library/search.go\ninternal/library/search.go\n' >"$badlist"
	validate_source_list "$badlist" "$T/src" && die 2 "selfcheck_duplicate"
	cases=$((cases + 1))
	printf '../escape\n' >"$badlist"
	validate_source_list "$badlist" "$T/src" && die 2 "selfcheck_traversal"
	cases=$((cases + 1))
	printf 'internal/library/bad\\name.go\n' >"$badlist"
	validate_source_list "$badlist" "$T/src" && die 2 "selfcheck_backslash"
	cases=$((cases + 1))
	ln -s go.mod "$T/src/internal/library/selfcheck-link.go"
	printf 'internal/library/selfcheck-link.go\n' >"$badlist"
	validate_source_list "$badlist" "$T/src" && die 2 "selfcheck_symlink"
	rm -f "$T/src/internal/library/selfcheck-link.go"
	cases=$((cases + 1))
	# Oversized and truncated archives refuse.
	truncate -s 33M "$T/src/internal/library/selfcheck-large.bin"
	if (capture_source "$T/src" "$T/oversize.tar") 2>/dev/null; then
		die 2 "selfcheck_oversize"
	fi
	rm -f "$T/src/internal/library/selfcheck-large.bin"
	cases=$((cases + 1))
	size=$(stat -c '%s' "$T/head.src.tar")
	head -c $((size / 2)) "$T/head.src.tar" >"$T/truncated.tar"
	if tar -tf "$T/truncated.tar" >/dev/null 2>&1; then
		die 2 "selfcheck_truncation"
	fi
	cases=$((cases + 1))
	saved_lock=$lock
	lock=$T/selfcheck.lock
	lock_acquire || die 2 "selfcheck_lock_acquire"
	if lock_acquire; then die 2 "selfcheck_lock_live"; fi
	rm -f "$lock/owner"
	if lock_acquire; then die 2 "selfcheck_lock_unreadable"; fi
	printf '999999\n' >"$lock/owner"
	if lock_acquire; then die 2 "selfcheck_lock_stale_takeover"; fi
	rm -rf "$lock"
	lock=$T/token.lock
	lock_acquire || die 2 "selfcheck_token_acquire"
	(lock_acquire || true; lock_release) || true
	[ -d "$lock" ] || die 2 "selfcheck_token_lost"
	printf 'foreign-owner\n' >"$lock/owner"
	lock_release
	[ -d "$lock" ] || die 2 "selfcheck_foreign_released"
	[ "$(cat "$lock/owner")" = foreign-owner ] || die 2 "selfcheck_foreign_owner"
	rm -rf "$lock"
	mkdir "$T/failod"
	printf '#!/bin/sh\nexit 1\n' >"$T/failod/od"
	chmod +x "$T/failod/od"
	lock=$T/od.lock
	if (PATH="$T/failod:$PATH"; lock_acquire); then die 2 "selfcheck_token_unavailable"; fi
	[ ! -e "$lock" ] || die 2 "selfcheck_token_latch"
	lock=$saved_lock
	cases=$((cases + 1))
	# Docker-free establishment publication: established, already, conflict.
	saved_dir=$BASELINE_DIR
	saved_leaf=$BASELINE_LEAF
	BASELINE_DIR=$T/baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	ensure_baseline_dir || die 2 "selfcheck_parent"
	lock=$BASELINE_DIR/.lock
	lock_acquire || die 2 "selfcheck_publish_lock"
	retain=
	tmp=$BASELINE_DIR/.candidate.selfcheck
	private=$BASELINE_DIR/.candidate.private.selfcheck
	printf 'selfcheck candidate\n' >"$tmp"
	cp "$tmp" "$private"
	sum=$(sha "$tmp")
	out=$(publish_candidate) || die 2 "selfcheck_publish_first"
	case $out in
	CLOSURE-BASELINE-ESTABLISHED\ sha256=*) ;;
	*) die 2 "selfcheck_publish_first_marker" ;;
	esac
	cp "$tmp" "$private"
	out=$(publish_candidate) || die 2 "selfcheck_publish_already"
	case $out in
	CLOSURE-BASELINE-ALREADY-ESTABLISHED\ sha256=*) ;;
	*) die 2 "selfcheck_publish_already_marker" ;;
	esac
	tmp=$BASELINE_DIR/.candidate.conflict
	printf 'different candidate\n' >"$tmp"
	cp "$tmp" "$private"
	public_before=$(sha "$BASELINE_LEAF")
	conflict_rc=0
	publish_candidate || conflict_rc=$?
	[ "$conflict_rc" = 1 ] || die 2 "selfcheck_publish_conflict_status"
	cmp -s "$tmp" "$private" || die 2 "selfcheck_private_retained"
	[ "$(sha "$BASELINE_LEAF")" = "$public_before" ] || die 2 "selfcheck_public_overwritten"
	# A symlinked public leaf is refused before ALREADY, leaving target/link alone.
	leaf_target=$T/leaf-target
	printf 'sentinel target\n' >"$leaf_target"
	target_before=$(sha "$leaf_target")
	cp "$BASELINE_LEAF" "$T/public.leaf"
	rm -f "$BASELINE_LEAF"
	ln -s "$leaf_target" "$BASELINE_LEAF"
	link_rc=0
	publish_candidate || link_rc=$?
	[ "$link_rc" = 4 ] || die 2 "selfcheck_leaf_link_status"
	[ -L "$BASELINE_LEAF" ] || die 2 "selfcheck_leaf_link_removed"
	[ "$(readlink "$BASELINE_LEAF")" = "$leaf_target" ] || die 2 "selfcheck_leaf_link_target"
	[ -s "$leaf_target" ] || die 2 "selfcheck_leaf_target_empty"
	[ "$(sha "$leaf_target")" = "$target_before" ] || die 2 "selfcheck_leaf_target_changed"
	rm -f "$BASELINE_LEAF"
	# A non-regular leaf is refused without reaching cmp.
	mkfifo "$BASELINE_LEAF"
	fifo_rc=0
	publish_candidate || fifo_rc=$?
	[ "$fifo_rc" = 5 ] || die 2 "selfcheck_leaf_fifo_status"
	rm -f "$BASELINE_LEAF"
	cp "$T/public.leaf" "$BASELINE_LEAF"
	# An ALREADY confirmation whose directory sync fails is nonzero and retains
	# the private candidate.
	mkdir "$T/failsync"
	printf '#!/bin/sh\nexit 1\n' >"$T/failsync/sync"
	chmod +x "$T/failsync/sync"
	tmp=$BASELINE_DIR/.candidate.syncfail
	cp "$BASELINE_LEAF" "$tmp"
	private=$BASELINE_DIR/.candidate.private.syncfail
	cp "$tmp" "$private"
	retain=
	sync_rc=0
	(PATH="$T/failsync:$PATH"; publish_candidate) || sync_rc=$?
	[ "$sync_rc" = 3 ] || die 2 "selfcheck_sync_status"
	[ -f "$private" ] || die 2 "selfcheck_sync_private_retained"
	retain=
	lock_release
	BASELINE_DIR=$T/link-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	ln -s "$T/does-not-exist" "$BASELINE_DIR"
	if ensure_baseline_dir; then die 2 "selfcheck_parent_link"; fi
	rm -f "$BASELINE_DIR"
	mkdir -m 0700 "$T/live-target"
	ln -s "$T/live-target" "$BASELINE_DIR"
	if ensure_baseline_dir; then die 2 "selfcheck_parent_live_link"; fi
	rm -f "$BASELINE_DIR"
	# Two fresh establishes race to create the same parent; the loser re-stats
	# the existing 0700 directory instead of reporting establish_parent.
	BASELINE_DIR=$T/race-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	(ensure_baseline_dir && : >"$T/race-first") & race_first=$!
	(ensure_baseline_dir && : >"$T/race-second") & race_second=$!
	wait "$race_first" || die 2 "selfcheck_parent_race_first"
	wait "$race_second" || die 2 "selfcheck_parent_race_second"
	[ -f "$T/race-first" ] && [ -f "$T/race-second" ] || die 2 "selfcheck_parent_race_marker"
	[ "$(stat -c '%a' "$BASELINE_DIR")" = 700 ] || die 2 "selfcheck_parent_race_mode"
	cases=$((cases + 1))
	# A deterministic loser: mkdir creates the directory and still reports
	# failure, so only the EEXIST re-stat can keep the establishment alive.
	mkdir "$T/losemkdir"
	cat >"$T/losemkdir/mkdir" <<'STUBMKDIR'
#!/bin/sh
for last; do :; done
/bin/mkdir -p "$last" && chmod 700 "$last" || exit 1
exit 1
STUBMKDIR
	chmod +x "$T/losemkdir/mkdir"
	BASELINE_DIR=$T/loser-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	(PATH="$T/losemkdir:$PATH"; ensure_baseline_dir) || die 2 "selfcheck_parent_loser"
	[ "$(stat -c '%a' "$BASELINE_DIR")" = 700 ] || die 2 "selfcheck_parent_loser_mode"
	cases=$((cases + 1))
	# A failing mktemp after lock acquisition must not leave a dead-owner latch.
	mkdir -p "$T/fake-input/samples" "$T/fake-healthy/samples" "$T/fake-query/samples" "$T/fake-block/samples"
	printf '{}\n' >"$T/fake-input/inputs.json"
	printf '{}\n' >"$T/fake-healthy/samples/samples.jsonl"
	printf '{}\n' >"$T/fake-healthy/inputs.json"
	printf '{}\n' >"$T/fake-query/samples/samples.jsonl"
	printf '{}\n' >"$T/fake-block/samples/samples.jsonl"
	printf '{"excluded":"query"}\n' >"$T/fake-query/inputs.json"
	printf '{"excluded":"block"}\n' >"$T/fake-block/inputs.json"
	BASELINE_DIR=$T/unset-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	if (unset BOXSET_CLOSURE_IMAGE; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/unset.err"; then
		die 2 "selfcheck_establish_unset_pin"
	fi
	grep -q 'establish_image_unset' "$T/unset.err" || die 2 "selfcheck_establish_unset_diag"
	cases=$((cases + 1))
	mkdir "$T/emptypath"
	if (BOXSET_CLOSURE_IMAGE=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef; \
		export BOXSET_CLOSURE_IMAGE; PATH="$T/emptypath"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/nodocker.err"; then
		die 2 "selfcheck_establish_nodocker"
	fi
	grep -q 'establish_docker_unavailable' "$T/nodocker.err" || die 2 "selfcheck_establish_nodocker_diag"
	cases=$((cases + 1))
	mkdir "$T/baddocker"
	cat >"$T/baddocker/docker" <<'STUBBADDOCKER'
#!/bin/sh
printf 'not-a-digest\n'
exit 0
STUBBADDOCKER
	chmod +x "$T/baddocker/docker"
	if (BOXSET_CLOSURE_IMAGE=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef; \
		export BOXSET_CLOSURE_IMAGE; PATH="$T/baddocker:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/baddigest.err"; then
		die 2 "selfcheck_establish_baddigest"
	fi
	grep -q 'establish_image_identity' "$T/baddigest.err" || die 2 "selfcheck_establish_baddigest_diag"
	cases=$((cases + 1))
	mkdir "$T/faildocker"
	printf '#!/bin/sh\nexit 1\n' >"$T/faildocker/docker"
	chmod +x "$T/faildocker/docker"
	if (BOXSET_CLOSURE_IMAGE=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef; \
		export BOXSET_CLOSURE_IMAGE; PATH="$T/faildocker:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/inspect.err"; then
		die 2 "selfcheck_establish_inspect"
	fi
	grep -q 'establish_image_unavailable' "$T/inspect.err" || die 2 "selfcheck_establish_inspect_diag"
	cases=$((cases + 1))
	mkdir "$T/failmktemp"
	cat >"$T/failmktemp/mktemp" <<'STUBMKTEMP'
#!/bin/sh
[ -d "$EXPECT_LOCK" ] || exit 2
: >"$EXPECT_MARKER"
exit 1
STUBMKTEMP
	chmod +x "$T/failmktemp/mktemp"
	BASELINE_DIR=$T/mktemp-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	if (EXPECT_LOCK=$BASELINE_DIR/.lock; EXPECT_MARKER=$T/mktemp-marker; \
		export EXPECT_LOCK EXPECT_MARKER; PATH="$T/failmktemp:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/mktemp.err"; then
		die 2 "selfcheck_mktemp"
	fi
	grep -q 'establish_manifest' "$T/mktemp.err" || die 2 "selfcheck_mktemp_manifest"
	[ -e "$T/mktemp-marker" ] || die 2 "selfcheck_mktemp_latch"
	[ ! -e "$BASELINE_DIR/.lock" ] || die 2 "selfcheck_mktemp_lock"
	cases=$((cases + 1))
	# Establish-level conflict and sync statuses with a stubbed judge build.
	mkdir "$T/stubgo" "$T/stubmix"
	cat >"$T/stubgo/go" <<'STUBGO'
#!/bin/sh
out=
while [ $# -gt 0 ]; do
	if [ "$1" = "-o" ]; then shift; out=$1; fi
	shift
done
[ -n "$out" ] || exit 1
payload=${STUB_PAYLOAD:-stub candidate}
marker=${STUB_MARKER:-good}
if [ -n "${STUB_HOLD_FILE:-}" ]; then
	while [ ! -e "$STUB_HOLD_FILE" ]; do sleep 0.01; done
fi
cat >"$out" <<STUBJUDGE
#!/bin/sh
inp=
healthy=
query=
block=
while [ \$# -gt 0 ]; do
	case \$1 in
	-closure-inputs) shift; inp=\$1 ;;
	-closure-judge) shift; healthy=\$1 ;;
	-query-run) shift; query=\$1 ;;
	-block-run) shift; block=\$1 ;;
	esac
	shift
done
if [ -n "\${STUB_INVALID_REASON:-}" ]; then
	printf 'CLOSURE-BENCH-INVALID reason=%s\n' "\$STUB_INVALID_REASON"
	exit 2
fi
[ -f "\$inp/inputs.json" ] || { echo "STUB-REJECT inp" >&2; exit 11; }
[ -f "\$healthy/inputs.json" ] || { echo "STUB-REJECT healthy" >&2; exit 12; }
[ ! -e "\$query/inputs.json" ] || { echo "STUB-REJECT query" >&2; exit 13; }
[ ! -e "\$block/inputs.json" ] || { echo "STUB-REJECT block" >&2; exit 14; }
if [ -n "\${STUB_EXPECT_MANIFEST:-}" ] && [ "\$(wc -l <"\$BOXSET_CLOSURE_MANIFEST")" != "\$STUB_EXPECT_MANIFEST" ]; then echo "STUB-REJECT manifest" >&2; exit 15; fi
if [ -n "\${STUB_REQUIRE_IMAGE:-}" ] && [ "\$BOXSET_CLOSURE_IMAGE" != "\$STUB_REQUIRE_IMAGE" ]; then echo "STUB-REJECT image" >&2; exit 9; fi
payload='$payload'
sum=\$(printf '%s\n' "\$payload" | sha256sum | cut -d' ' -f1)
[ '$marker' = good ] || sum=0000000000000000000000000000000000000000000000000000000000000000
printf 'CLOSURE-BASELINE-CANDIDATE sha256=%s\n%s\n' "\$sum" "\$payload"
STUBJUDGE
chmod +x "$out"
STUBGO
	chmod +x "$T/stubgo/go"
	# Establish resolves the pinned image and exports the resolved ID.
	mkdir "$T/fakedocker"
	cat >"$T/fakedocker/docker" <<'FAKEDOCKER'
#!/bin/sh
if [ "$1" = "image" ] && [ "$2" = "inspect" ]; then
	printf 'sha256:%s\n' 1111111111111111111111111111111111111111111111111111111111111111
	exit 0
fi
exit 1
FAKEDOCKER
	chmod +x "$T/fakedocker/docker"
	BASELINE_DIR=$T/establish-refusal
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	refusal_rc=0
	(STUB_INVALID_REASON=stub_refusal; export STUB_INVALID_REASON; \
		PATH="$T/fakedocker:$T/stubgo:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/refusal.err" || refusal_rc=$?
	[ "$refusal_rc" = 2 ] || die 2 "selfcheck_establish_refusal_status"
	grep -q 'CLOSURE-BENCH-INVALID reason=stub_refusal' "$T/refusal.err" || die 2 "selfcheck_establish_refusal_reason"
	cases=$((cases + 1))
	rm -rf "$BASELINE_DIR"
	BASELINE_DIR=$T/establish-pin
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	pin_rc=0
	(STUB_REQUIRE_IMAGE=sha256:1111111111111111111111111111111111111111111111111111111111111111; \
		export STUB_REQUIRE_IMAGE; PATH="$T/fakedocker:$T/stubgo:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>"$T/pin.err" || pin_rc=$?
	if [ "$pin_rc" != 0 ]; then cat "$T/pin.err" >&2; die 2 "selfcheck_establish_pin"; fi
	rm -rf "$BASELINE_DIR"
	# A successful and ALREADY establish sweep non-private candidates but leave
	# a pre-existing retained private candidate untouched.
	BASELINE_DIR=$T/establish-success
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	printf 'stale candidate\n' >"$BASELINE_DIR/.candidate.stale"
	printf 'retained private\n' >"$BASELINE_DIR/.candidate.private.seeded"
	success_rc=0
	(STUB_EXPECT_MANIFEST=5; export STUB_EXPECT_MANIFEST; PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>"$T/success.err" || success_rc=$?
	if [ "$success_rc" != 0 ]; then cat "$T/success.err" >&2; die 2 "selfcheck_establish_success"; fi
	[ "$(ls -A "$BASELINE_DIR" | LC_ALL=C sort | tr '\n' ' ')" = ".candidate.private.seeded foundation.json " ] ||
		die 2 "selfcheck_establish_success_dir"
	already_rc=0
	(PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || already_rc=$?
	[ "$already_rc" = 0 ] || die 2 "selfcheck_establish_already"
	[ "$(ls -A "$BASELINE_DIR" | LC_ALL=C sort | tr '\n' ' ')" = ".candidate.private.seeded foundation.json " ] ||
		die 2 "selfcheck_establish_already_dir"
	# The establish CLI propagates the symlinked-leaf and non-regular-leaf statuses.
	BASELINE_DIR=$T/establish-link
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	ln -s "$T/link-target" "$BASELINE_LEAF"
	link_rc=0
	(PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || link_rc=$?
	[ "$link_rc" = 4 ] || die 2 "selfcheck_establish_link_status"
	rm -rf "$BASELINE_DIR"
	cases=$((cases + 1))
	BASELINE_DIR=$T/establish-fifo
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	mkfifo "$BASELINE_LEAF"
	fifo_rc=0
	(PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || fifo_rc=$?
	[ "$fifo_rc" = 5 ] || die 2 "selfcheck_establish_fifo_status"
	rm -rf "$BASELINE_DIR"
	cases=$((cases + 1))
	# A digest mismatch retains the named private candidate with the emitted bytes.
	BASELINE_DIR=$T/establish-bad
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	bad_rc=0
	(STUB_PAYLOAD='bad candidate'; STUB_MARKER=bad; export STUB_PAYLOAD STUB_MARKER; \
		PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || bad_rc=$?
	[ "$bad_rc" = 2 ] || die 2 "selfcheck_establish_digest_status"
	private_bad=$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate.private.*' -type f -print -quit)
	[ -n "$private_bad" ] || die 2 "selfcheck_establish_digest_private"
	[ "$(cat "$private_bad")" = "bad candidate" ] || die 2 "selfcheck_establish_digest_bytes"
	# Two failing establishments in one directory retain two distinct private files.
	BASELINE_DIR=$T/establish-two
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	printf 'existing public bytes\n' >"$BASELINE_LEAF"
	for payload in candidate-one candidate-two; do
		rc=0
		(STUB_PAYLOAD=$payload; export STUB_PAYLOAD; PATH="$T/stubgo:$PATH"; \
			establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
			--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || rc=$?
		[ "$rc" = 1 ] || die 2 "selfcheck_establish_two_status"
	done
	two_private=$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate.private.*' -type f | wc -l)
	[ "$two_private" = 2 ] || die 2 "selfcheck_establish_two_private"
	[ "$(for f in "$BASELINE_DIR"/.candidate.private.*; do cat "$f"; done | LC_ALL=C sort | tr '\n' ' ')" = "candidate-one candidate-two " ] ||
		die 2 "selfcheck_establish_two_bytes"
	rm -rf "$BASELINE_DIR"
	cat >"$T/stubmix/sync" <<'STUBSYNC'
#!/bin/sh
[ "$1" = "$ESTABLISH_BASELINE" ] && exit 1
exit 0
STUBSYNC
	chmod +x "$T/stubmix/sync"
	ESTABLISH_BASELINE=$T/establish-baseline
	export ESTABLISH_BASELINE
	BASELINE_DIR=$ESTABLISH_BASELINE
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	printf 'existing public bytes\n' >"$BASELINE_LEAF"
	est_rc=0
	(PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>/dev/null || est_rc=$?
	[ "$est_rc" = 1 ] || die 2 "selfcheck_establish_conflict_status"
	sync_est_rc=0
	(ESTABLISH_BASELINE=$ESTABLISH_BASELINE; PATH="$T/stubmix:$T/stubgo:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>/dev/null || sync_est_rc=$?
	[ "$sync_est_rc" = 3 ] || die 2 "selfcheck_establish_sync_status"
	# A link failure with no public leaf retains the private candidate and exits 2.
	mkdir "$T/failln"
	printf '#!/bin/sh\nexit 1\n' >"$T/failln/ln"
	chmod +x "$T/failln/ln"
	BASELINE_DIR=$T/establish-link
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	link_fail_rc=0
	(PATH="$T/failln:$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/linkfail.err" || link_fail_rc=$?
	[ "$link_fail_rc" = 2 ] || die 2 "selfcheck_establish_link_status"
	grep -q 'establish_write' "$T/linkfail.err" || die 2 "selfcheck_establish_link_diag"
	[ ! -e "$BASELINE_LEAF" ] || die 2 "selfcheck_establish_link_public"
	link_private=$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate.private.*' -type f -print -quit)
	[ -n "$link_private" ] || die 2 "selfcheck_establish_link_private"
	[ "$(cat "$link_private")" = "stub candidate" ] || die 2 "selfcheck_establish_link_bytes"
	rm -rf "$BASELINE_DIR"
	# A cp failure removes the empty private and retains the synced tmp bytes.
	mkdir "$T/failcp"
	cat >"$T/failcp/cp" <<'STUBCP'
#!/bin/sh
case "$*" in
*.candidate.*) exit 1 ;;
esac
exec /bin/cp "$@"
STUBCP
	chmod +x "$T/failcp/cp"
	BASELINE_DIR=$T/establish-cp
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	cp_fail_rc=0
	(PATH="$T/failcp:$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>&1 || cp_fail_rc=$?
	[ "$cp_fail_rc" = 2 ] || die 2 "selfcheck_establish_cp_status"
	[ -z "$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate.private.*' -print -quit)" ] ||
		die 2 "selfcheck_establish_cp_private"
	cp_tmp=$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate.*' -type f -print -quit)
	[ -n "$cp_tmp" ] || die 2 "selfcheck_establish_cp_tmp"
	[ "$(cat "$cp_tmp")" = "stub candidate" ] || die 2 "selfcheck_establish_cp_bytes"
	rm -rf "$BASELINE_DIR"
	# Two writers: exactly one establishes, the other reports establish_busy.
	BASELINE_DIR=$T/establish-race
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	(r=0; (STUB_PAYLOAD='candidate-one'; STUB_HOLD_FILE=$T/race.hold; \
		export STUB_PAYLOAD STUB_HOLD_FILE; PATH="$T/stubgo:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>"$T/race1.err" || r=$?; \
		printf '%s\n' "$r" >"$T/race1.rc") &
	race_pid1=$!
	lock_wait=0
	while [ ! -d "$BASELINE_DIR/.lock" ] && [ "$lock_wait" -lt 500 ]; do
		lock_wait=$((lock_wait + 1))
		sleep 0.01
	done
	[ -d "$BASELINE_DIR/.lock" ] || die 2 "selfcheck_establish_race_latch"
	(r=0; (STUB_PAYLOAD='candidate-two'; export STUB_PAYLOAD; \
		PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") >/dev/null 2>"$T/race2.err" || r=$?; \
		printf '%s\n' "$r" >"$T/race2.rc") &
	race_pid2=$!
	wait "$race_pid2" || true
	: >"$T/race.hold"
	wait "$race_pid1" || true
	race1=$(cat "$T/race1.rc")
	race2=$(cat "$T/race2.rc")
	[ "$(printf '%s\n%s\n' "$race1" "$race2" | LC_ALL=C sort | tr '\n' ' ')" = "0 2 " ] ||
		die 2 "selfcheck_establish_race_status"
	if [ "$race1" = 0 ]; then
		loser_err=$T/race2.err
		winner_payload=candidate-one
	else
		loser_err=$T/race1.err
		winner_payload=candidate-two
	fi
	grep -q 'establish_busy' "$loser_err" || die 2 "selfcheck_establish_race_busy"
	[ "$(cat "$BASELINE_LEAF")" = "$winner_payload" ] || die 2 "selfcheck_establish_race_leaf"
	rm -rf "$BASELINE_DIR"
	# Post-sync failure after a successful link leaves the leaf, then retry is ALREADY.
	BASELINE_DIR=$T/establish-post
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	ESTABLISH_BASELINE=$BASELINE_DIR
	export ESTABLISH_BASELINE
	post_rc=0
	(ESTABLISH_BASELINE=$ESTABLISH_BASELINE; PATH="$T/stubmix:$T/stubgo:$PATH"; \
		establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>/dev/null || post_rc=$?
	[ "$post_rc" = 3 ] || die 2 "selfcheck_establish_post_sync_status"
	[ -f "$BASELINE_LEAF" ] || die 2 "selfcheck_establish_post_leaf"
	retry_rc=0
	retry_out=$( (PATH="$T/stubgo:$PATH"; establish --inputs "$T/fake-input" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>/dev/null ) || retry_rc=$?
	[ "$retry_rc" = 0 ] || die 2 "selfcheck_establish_post_retry"
	case $retry_out in
	CLOSURE-BASELINE-ALREADY-ESTABLISHED\ sha256=*) ;;
	*) die 2 "selfcheck_establish_post_retry_marker" ;;
	esac
	retry_sum=${retry_out#*sha256=}
	[ "$retry_sum" = "$(sha "$BASELINE_LEAF")" ] || die 2 "selfcheck_establish_post_retry_digest"
	rm -rf "$BASELINE_DIR"
	BASELINE_DIR=$saved_dir
	BASELINE_LEAF=$saved_leaf
	lock=$saved_lock
	# Prepare --first and --base must emit a decodable bundle whose artifact
	# source hash equals the canonical File-array source hash.
	saved_bench_root=$BENCH_ROOT
	BENCH_ROOT=$T/prep-data
	BASELINE_DIR=$BENCH_ROOT/closure-baselines
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	mkdir -p "$BASELINE_DIR"
	chmod 700 "$BASELINE_DIR"
	prep_first=$BENCH_ROOT/bench-20261029T150000Z
	mkdir "$T/fakebin"
	printf '#!/bin/sh\nexit 0\n' >"$T/fakebin/benchstat"
	chmod +x "$T/fakebin/benchstat"
	saved_path=$PATH
	PATH=$T/fakebin:$PATH
	mkdir -p "$T/dist"
	printf 'self-check shell placeholder\n' >"$T/dist/selfcheck.bin"
	if (unset BOXSET_CLOSURE_SELFCHECK; BOXSET_CLOSURE_DIST=$T/dist; \
		prepare --first --out "$BENCH_ROOT/bench-20261029T145959Z") 2>"$T/distref.err"; then
		die 2 "selfcheck_dist_override"
	fi
	grep -q 'prepare_dist_override' "$T/distref.err" || die 2 "selfcheck_dist_override_diag"
	mkdir -p "$T/keepdist"
	: >"$T/keepdist/.keep"
	if (BOXSET_CLOSURE_DIST=$T/keepdist; BOXSET_CLOSURE_SELFCHECK=1; \
		prepare --first --out "$BENCH_ROOT/bench-20261029T145958Z") 2>"$T/nodist.err"; then
		die 2 "selfcheck_shell_missing"
	fi
	grep -q 'prepare_shell_unavailable' "$T/nodist.err" || die 2 "selfcheck_shell_missing_diag"
	cases=$((cases + 1))
	# A host toolchain that cannot be read is refused, never hashed as empty.
	mkdir "$T/nogo"
	printf '#!/bin/sh\nexit 1\n' >"$T/nogo/go"
	chmod +x "$T/nogo/go"
	if (PATH="$T/nogo:$T/fakebin:$PATH"; BOXSET_CLOSURE_DIST=$T/dist; BOXSET_CLOSURE_SELFCHECK=1; \
		prepare --first --out "$BENCH_ROOT/bench-20261029T145957Z") 2>"$T/nogo.err"; then
		die 2 "selfcheck_toolchain_missing"
	fi
	grep -q 'prepare_toolchain_unavailable' "$T/nogo.err" || die 2 "selfcheck_toolchain_missing_diag"
	[ ! -e "$BENCH_ROOT/bench-20261029T145957Z/inputs.json" ] || die 2 "selfcheck_toolchain_manifest"
	cases=$((cases + 1))
	# A toolchain command that exits zero but prints nothing is still unreadable.
	mkdir "$T/emptygo"
	printf '#!/bin/sh\nexit 0\n' >"$T/emptygo/go"
	chmod +x "$T/emptygo/go"
	if (PATH="$T/emptygo:$T/fakebin:$PATH"; BOXSET_CLOSURE_DIST=$T/dist; BOXSET_CLOSURE_SELFCHECK=1; \
		prepare --first --out "$BENCH_ROOT/bench-20261029T145953Z") 2>"$T/emptygo.err"; then
		die 2 "selfcheck_toolchain_empty"
	fi
	grep -q 'prepare_toolchain_unavailable' "$T/emptygo.err" || die 2 "selfcheck_toolchain_empty_diag"
	[ ! -e "$BENCH_ROOT/bench-20261029T145953Z/inputs.json" ] || die 2 "selfcheck_toolchain_empty_manifest"
	cases=$((cases + 1))
	BOXSET_CLOSURE_DIST=$T/dist
	BOXSET_CLOSURE_SELFCHECK=1
	export BOXSET_CLOSURE_DIST BOXSET_CLOSURE_SELFCHECK
	prepare --first --out "$prep_first" >/dev/null || die 2 "selfcheck_prepare_first"
	jq -e '.kind == "closure-inputs" and (.builds | length) == 2' "$prep_first/inputs.json" >/dev/null ||
		die 2 "selfcheck_prepare_first_shape"
	"$T/head.bin" -closure-decode-inputs "$prep_first/inputs.json" >/dev/null ||
		die 2 "selfcheck_prepare_first_decode"
	# The series hands the runner the prepared bundle as --bench-input and the
	# resolved frozen image through the environment, never a symbolic tag.
	cat >"$T/argv-dev-run" <<'STUBDEVRUN'
#!/bin/sh
printf '%s\n' "$*" >"$ARGV_FILE"
printf '%s\n' "$BOXSET_CLOSURE_IMAGE" >"$ARGV_IMAGE"
write=
while [ $# -gt 0 ]; do
	if [ "$1" = "--write" ]; then shift; write=$1; fi
	shift
done
mkdir -p "$write" || exit 1
printf '%s\n' '{"type":"execution","workers":[{"kind":"cold","queries":[]},{"kind":"warm","queries":[]}],"jobs":[{}]}' >"$write/samples.jsonl"
STUBDEVRUN
	chmod +x "$T/argv-dev-run"
	argv_run=$BENCH_ROOT/bench-20261029T145956Z
	series_rc=0
	(BOXSET_CLOSURE_SELFCHECK=1 BOXSET_CLOSURE_DEV_RUN=$T/argv-dev-run \
		ARGV_FILE=$T/argv.args ARGV_IMAGE=$T/argv.image; \
		export BOXSET_CLOSURE_SELFCHECK BOXSET_CLOSURE_DEV_RUN ARGV_FILE ARGV_IMAGE; \
		series run --inputs "$prep_first" --mode aa --cpuset 0 --run "$argv_run") \
		>"$T/series.out" 2>"$T/series.err" || series_rc=$?
	if [ "$series_rc" != 0 ]; then cat "$T/series.err" >&2; die 2 "selfcheck_series_argv"; fi
	grep -Fq -- "--bench-input $prep_first" "$T/argv.args" || die 2 "selfcheck_series_input"
	grep -Fq -- "--write $argv_run/samples" "$T/argv.args" || die 2 "selfcheck_series_write"
	grep -Fq -- "$prep_first/samples/head.bin" "$T/argv.args" || die 2 "selfcheck_series_orchestrator"
	grep -Fq -- "-arm-plan-sha256 $(sha "$prep_first/inputs.json")" "$T/argv.args" || die 2 "selfcheck_series_plan_digest"
	[ "$(cat "$T/argv.image")" = "$BOXSET_CLOSURE_IMAGE" ] || die 2 "selfcheck_series_image"
	grep -q 'CLOSURE-RUN-COMPLETE mode=aa' "$T/series.out" || die 2 "selfcheck_series_marker"
	rm -rf "$argv_run"
	cases=$((cases + 1))
	# A missing prepared bundle and a missing jq are named refusals before any
	# Docker call, not a wire failure after a container ran.
	if (series run --inputs "$T/no-bundle" --mode aa --cpuset 0 \
		--run "$BENCH_ROOT/bench-20261029T145954Z") 2>"$T/nobundle.err"; then
		die 2 "selfcheck_bundle_missing"
	fi
	grep -q 'run_inputs_unavailable' "$T/nobundle.err" || die 2 "selfcheck_bundle_missing_diag"
	[ ! -e "$BENCH_ROOT/bench-20261029T145954Z" ] || die 2 "selfcheck_bundle_missing_created"
	cases=$((cases + 1))
	mkdir "$T/jqfree"
	ln -s "$(command -v basename)" "$T/jqfree/basename"
	if (PATH="$T/jqfree"; series run --inputs "$prep_first" --mode aa --cpuset 0 \
		--run "$BENCH_ROOT/bench-20261029T145955Z") 2>"$T/nojq.err"; then
		die 2 "selfcheck_run_jq"
	fi
	grep -q 'run_jq_unavailable' "$T/nojq.err" || die 2 "selfcheck_run_jq_diag"
	[ ! -e "$BENCH_ROOT/bench-20261029T145955Z" ] || die 2 "selfcheck_run_jq_created"
	cases=$((cases + 1))
	head_source=$(jq -r '.head.source_sha256' "$prep_first/inputs.json")
	computed_source=$(jq -cj '.head.files' "$prep_first/inputs.json" | sha256sum | cut -d' ' -f1)
	[ "$head_source" = "$computed_source" ] || die 2 "selfcheck_prepare_first_source"
	head_archive=$(sha "$prep_first/head.src.tar")
	jq -n --arg run "$(basename "$prep_first")" --arg archive "$head_archive" --arg source "$head_source" \
		'{schema:1,kind:"closure-baseline",baseline_source:{input_run:$run,archive_sha256:$archive,source_sha256:$source}}' \
		>"$BASELINE_LEAF"
	# The real judge refuses a runner image that is not the prepared capture
	# image, before it loads a run or writes a candidate.
	bind_dir=$BASELINE_DIR
	BASELINE_DIR=$T/binding-baseline
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	bind_rc=0
	(BOXSET_CLOSURE_IMAGE=sha256:1111111111111111111111111111111111111111111111111111111111111111; \
		export BOXSET_CLOSURE_IMAGE; PATH="$T/fakedocker:$PATH"; \
		establish --inputs "$prep_first" --healthy "$T/fake-healthy" \
		--query "$T/fake-query" --block "$T/fake-block") 2>"$T/binding.err" || bind_rc=$?
	[ "$bind_rc" = 2 ] || die 2 "selfcheck_image_binding_status"
	grep -q 'reason=image_binding' "$T/binding.err" || die 2 "selfcheck_image_binding_diag"
	[ -z "$(find "$BASELINE_DIR" -maxdepth 1 -name '.candidate*' -print -quit)" ] ||
		die 2 "selfcheck_image_binding_candidate"
	[ ! -e "$BASELINE_LEAF" ] || die 2 "selfcheck_image_binding_leaf"
	rm -rf "$BASELINE_DIR"
	BASELINE_DIR=$bind_dir
	BASELINE_LEAF=$BASELINE_DIR/foundation.json
	cases=$((cases + 1))
	prep_second=$BENCH_ROOT/bench-20261029T150001Z
	prepare --base baseline --out "$prep_second" >/dev/null || die 2 "selfcheck_prepare_base"
	PATH=$saved_path
	jq -e --arg source "$head_source" '
		(.base.source_sha256 == $source) and
		((.builds | length) == 3) and
		(([.builds[] | select(.role == "base")][0].source_sha256) == $source)' \
		"$prep_second/inputs.json" >/dev/null || die 2 "selfcheck_prepare_base_source"
	"$T/head.bin" -closure-decode-inputs "$prep_second/inputs.json" >/dev/null ||
		die 2 "selfcheck_prepare_base_decode"
	# A git base carries the built shell even though the tracked tree holds only
	# the .keep placeholder; the archive is written before the source comparison.
	mkdir "$T/gitdist"
	printf '<!doctype html>\n' >"$T/gitdist/200.html"
	gitbase=$BENCH_ROOT/bench-20261029T150002Z
	gitbase_rc=0
	(PATH="$T/fakebin:$PATH" BOXSET_CLOSURE_DIST=$T/gitdist; \
		export PATH BOXSET_CLOSURE_DIST; \
		prepare --base HEAD --out "$gitbase") >/dev/null 2>"$T/gitbase.err" || gitbase_rc=$?
	case $gitbase_rc in
	0) ;;
	2) grep -q 'prepare_base_mismatch' "$T/gitbase.err" || die 2 "selfcheck_gitbase_status" ;;
	*) die 2 "selfcheck_gitbase_status" ;;
	esac
	tar -tf "$gitbase/base.src.tar" | grep -qx 'internal/server/dist/200.html' || die 2 "selfcheck_gitbase_dist"
	rm -rf "$gitbase"
	PATH=$saved_path
	cases=$((cases + 1))
	BENCH_ROOT=$saved_bench_root
	BASELINE_DIR=$saved_dir
	BASELINE_LEAF=$saved_leaf
	lock=$saved_lock
	cases=$((cases + 1))
	printf 'CLOSURE-INPUTS-SELFCHECK-PASS cases=%d head=%s query=%s image=%s\n' \
		"$cases" "$head_sha" "$query_sha" "$BOXSET_CLOSURE_IMAGE"
}

# check_binary_identity refuses a binary whose digest differs from want.
check_binary_identity() {
	[ -s "$1" ] || return 1
	[ "$(sha "$1")" = "$2" ]
}


if [ $# -eq 0 ]; then
	usage
	exit 2
fi
case $1 in
--self-check)
	shift
	[ $# -eq 0 ] || die 2 "selfcheck_unknown $1"
	self_check
	;;
prepare) shift; prepare "$@" ;;
rehearse) shift; series rehearse "$@" ;;
run) shift; series run "$@" ;;
establish) shift; establish "$@" ;;
*) usage; exit 2 ;;
esac
