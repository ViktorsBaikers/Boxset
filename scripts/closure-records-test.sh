#!/bin/sh
# Audits the foundation closure records against the artifacts that own them.
#   sh scripts/closure-records-test.sh
#
# The host script reads bounded repository-local files only. It never evaluates
# document text and never follows a link: every numeric row is checked against its
# named sample/baseline/source file, the numeric key/unit/owner/evidence set and
# the disposition and parity row sets are compared with the exact expected
# manifests in both directions, and the user examples run through the actual
# integration test command.
#
# The principles check compares the source and installed copies byte for byte.
# The fault self-check plants a wrong number, a missing parity owner, a stale
# unproven status, a principle mismatch, a deleted row, a truncated pin, a changed
# owner, traversal evidence, a mutated spike line and repointed pin or disposition
# evidence; each must fail with its exact line before the production audit
# continues.
#
# Verdicts, printed once as the last line:
#   CLOSURE-RECORDS-PASS   exit 0  every audit ran green with positive counts
#   CLOSURE-RECORDS-FAIL   exit 1  an audit, a refusal control or the CLI failed
#   closure-records-test:  exit 2  a setup or tool prerequisite is missing
set -eu
LC_ALL=C
export LC_ALL

fail() {
	printf 'closure-records-test: %s\n' "$1" >&2
	exit 2
}

band_fail() {
	printf 'CLOSURE-RECORDS-FAIL %s\n' "$1" >&2
	exit 1
}

ROOT=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
[ "$(pwd -P)" = "$ROOT" ] || fail run_from_repository_root
{ [ -f Makefile ] && [ -f go.mod ] && [ -d docs ]; } || fail not_repository_root
for _tool in awk cat cmp comm cut dirname grep jq mktemp sed sort sha256sum tr wc; do
	command -v "$_tool" >/dev/null 2>&1 || fail "tool_missing $_tool"
done

TMP=$(mktemp -d "${TMPDIR:-/tmp}/closure-records-test.XXXXXX") || fail temp_dir_failed
{ [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; } || fail temp_dir_failed
trap 'if [ -d "$TMP" ] && [ ! -L "$TMP" ] && [ -O "$TMP" ]; then rm -rf "$TMP"; fi' EXIT
trap 'exit 1' HUP INT TERM

RECORDS=docs/spikes/m00a-closure.md
MATRIX=docs/parity-matrix.md
PRINCIPLES_SOURCE=.devrites/principles.md
PRINCIPLES_INSTALLED=docs/devrites/principles.md
S_PARSER=docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
S_STORE=bench/store/baseline.json
S_BASE=internal/server/base.go
S_SHELL=internal/server/shell.go
S_PROTOCOL=bench/effects/closure_protocol.go
S_FIXTURE=bench/effects/closure_fixture.go
S_FOREGROUND=bench/store/foreground_test.go
S_BUN=docs/spikes/s5-bun-toolchain.md
S1=docs/spikes/s1-parser.md
S2=docs/spikes/s2-sqlite.md
S3=docs/spikes/s3-base.md
BACKEND_REF=docs/reference/parity-backend.md
FRONTEND_REF=docs/reference/parity-frontend.md

CONTROLS=0
NUMERIC=0
DISPOSITIONS=0
PARITY=0

trim() {
	printf '%s' "$1" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//'
}

underscore() {
	printf '%s' "$1" | awk '{
		n = length($0)
		out = ""
		for (i = 1; i <= n; i++) {
			c = substr($0, i, 1)
			k = n - i
			out = out c
			if (k > 0 && k % 3 == 0) out = out "_"
		}
		print out
	}'
}

expect_value() { # key documented evidence computed
	if [ "$2" != "$4" ]; then
		printf 'numeric_value_mismatch key=%s recorded=%s computed=%s evidence=%s\n' "$1" "$2" "$4" "$3"
		band_fail "numeric_value_mismatch key=$1"
	fi
	NUMERIC=$((NUMERIC + 1))
}

# ---- exact expected manifests -------------------------------------------

numeric_manifest() {
	cat <<'EOF'
parser.p50_ns|ns|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.p99_ns|ns|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.samples|samples|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.rounds|rounds|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.cases|cases|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.items|items|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.compile_ns|ns|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.run|-|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.date|-|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
parser.inputs_sha256|-|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
store.executions|executions|M00a|bench/store/baseline.json
store.warm_probes|probes|M00a|bench/store/foreground_test.go
store.rounds|rounds|M00a|bench/store/foreground_test.go
store.probes_per_round|probes|M00a|bench/store/foreground_test.go
store.seed|-|M00a|bench/store/foreground_test.go
store.host_cpus|CPUs|M00a|bench/store/baseline.json
store.host_gomaxprocs|-|M00a|bench/store/baseline.json
store.churn.commit.p50_ns|ns|M00a|bench/store/baseline.json
store.churn.commit.p95_ns|ns|M00a|bench/store/baseline.json
store.churn.commit.p99_ns|ns|M00a|bench/store/baseline.json
store.churn.read.p50_ns|ns|M00a|bench/store/baseline.json
store.churn.read.p95_ns|ns|M00a|bench/store/baseline.json
store.churn.read.p99_ns|ns|M00a|bench/store/baseline.json
store.churn.wait.p50_ns|ns|M00a|bench/store/baseline.json
store.churn.wait.p95_ns|ns|M00a|bench/store/baseline.json
store.churn.wait.p99_ns|ns|M00a|bench/store/baseline.json
store.skew.commit.p50_ns|ns|M00a|bench/store/baseline.json
store.skew.commit.p95_ns|ns|M00a|bench/store/baseline.json
store.skew.commit.p99_ns|ns|M00a|bench/store/baseline.json
store.skew.read.p50_ns|ns|M00a|bench/store/baseline.json
store.skew.read.p95_ns|ns|M00a|bench/store/baseline.json
store.skew.read.p99_ns|ns|M00a|bench/store/baseline.json
store.skew.wait.p50_ns|ns|M00a|bench/store/baseline.json
store.skew.wait.p95_ns|ns|M00a|bench/store/baseline.json
store.skew.wait.p99_ns|ns|M00a|bench/store/baseline.json
store.churn.shape|shape|M00a|bench/store/baseline.json
store.skew.shape|shape|M00a|bench/store/baseline.json
base.max_bytes|bytes|M00a|internal/server/base.go
base.placeholder|-|M00a|internal/server/shell.go
go.version|-|M00a|deploy/dev/Dockerfile
go.sha256|-|M00a|deploy/dev/Dockerfile
bun.version|-|M00a|deploy/dev/Dockerfile
bun.sha256|-|M00a|deploy/dev/Dockerfile
golangci.version|-|M00a|deploy/dev/Dockerfile
golangci.sha256|-|M00a|deploy/dev/Dockerfile
sqlc.version|-|M00a|deploy/dev/Dockerfile
sqlc.sha256|-|M00a|deploy/dev/Dockerfile
benchstat.version|-|M00a|deploy/dev/Dockerfile
benchstat.sha256|-|M00a|deploy/dev/Dockerfile
benchstat.h1|-|M00a|deploy/dev/Dockerfile
chrome.version|-|M00a|deploy/dev/Dockerfile
chrome.sha256|-|M00a|deploy/dev/Dockerfile
debian.digest|-|M00a|deploy/dev/Dockerfile
sqlite.module|-|M00a|go.mod
regexp2.module|-|M00a|go.mod
goose.module|-|M00a|go.mod
bun.tools|tools|M00a|docs/spikes/s5-bun-toolchain.md
bun.failed|tools|M00a|docs/spikes/s5-bun-toolchain.md
bun.skipped|tools|M00a|docs/spikes/s5-bun-toolchain.md
bun.component_tests|tests|M00a|docs/spikes/s5-bun-toolchain.md
bun.playwright|tests|M00a|docs/spikes/s5-bun-toolchain.md
bun.axe_violations|violations|M00a|docs/spikes/s5-bun-toolchain.md
bun.captures|files|M00a|docs/spikes/s5-bun-toolchain.md
bun.date|-|M00a|docs/spikes/s5-bun-toolchain.md
closure.list_budget_ns|ns|M00a|bench/effects/closure_protocol.go
closure.fts_budget_ns|ns|M00a|bench/effects/closure_protocol.go
closure.start_budget_ns|ns|M00a|bench/effects/closure_protocol.go
closure.control_hold_ns|ns|M00a|bench/effects/closure_protocol.go
closure.executions|executions|M00a|bench/effects/closure_protocol.go
closure.pairs|pairs|M00a|bench/effects/closure_protocol.go
closure.list_cases|cases|M00a|bench/effects/closure_protocol.go
closure.fts_cases|cases|M00a|bench/effects/closure_protocol.go
closure.movies|titles|M00a|bench/effects/closure_fixture.go
closure.series|titles|M00a|bench/effects/closure_fixture.go
closure.titles|titles|M00a|bench/effects/closure_fixture.go
closure.episodes|episodes|M00a|bench/effects/closure_fixture.go
closure.slot_episodes|rows|M00a|bench/effects/closure_fixture.go
closure.history|rows|M00a|bench/effects/closure_fixture.go
closure.releases|rows|M00a|bench/effects/closure_fixture.go
closure.aliases|rows|M00a|bench/effects/closure_fixture.go
closure.slots|slots|M00a|bench/effects/closure_fixture.go
closure.memberships|rows|M00a|bench/effects/closure_fixture.go
closure.seed_seconds|seconds|M00a|bench/effects/closure_fixture.go
closure.seed_memory_bytes|bytes|M00a|bench/effects/closure_fixture.go
principles.sha256|-|M00a|docs/devrites/principles.md
EOF
}

disposition_manifest() {
	cat <<'EOF'
parser.latency|measured-historical|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl
store.foreground|measured-synthetic|M00a|bench/store/baseline.json
base.url|implemented|M00a|internal/server/base.go
bun.toolchain|measured-historical|M00a|docs/spikes/s5-bun-toolchain.md
tools.pins|implemented|M00a|deploy/dev/Dockerfile
closure.budgets|implemented|M00a|bench/effects/closure_protocol.go
closure.measurement|not-run|root (action-gated)|bench/effects/closure_protocol.go
restore.minimal|implemented|M00a|cmd/boxset/restore_integration_test.go
access.handoff|unproven|M01b|docs/adr/0012-admission-probe-child-and-retention-boundaries.md
durability.power-loss|not-proven|none (hardware)|docs/portability.md
principles.identity|identical|M00a|docs/devrites/principles.md
dev.commands|implemented|M00a|Makefile
user.examples|implemented|M00a|docs/user/first-access-recovery.md
EOF
}

parity_manifest() {
	cat <<'EOF'
B§1.1|.NET solution layout of 28 Sonarr and 25 Radarr projects|implemented|M00a|go.mod
B§1.1|Windows tray app, service helpers, updater and firewall COM interop|reasoned non-goal|none|docs/adr/0001-foundation-decisions.md#D-01
B§1.1|Sonarr Api.V5 surface is deferred after 1.0; the native /api/v1 contract is current|improved|M11|docs/adr/0001-foundation-decisions.md#D-16
B§1.1|NzbDrone.SignalR hub pushes resource-change messages|improved|M11|internal/events/hub.go
B§1.1|A checked-in OpenAPI document per API version|implemented|M00a|internal/api/openapi.json
B§1.1|NzbDrone.Integration.Test and Automation.Test end-to-end suites|improved|M17|cmd/boxset/serve_integration_test.go
B§1.2|NzbDrone.Core holds all domain logic, persistence and integrations|improved|M01a|internal/library/identity.go
B§1.2|Parser and DecisionEngine folders hold release-name and quality logic|improved|M04|internal/parse/regex.go
B§2.1|Every persisted entity has an integer Id; navigations are not columns|implemented|M00a|internal/store/migrations/00001_library.sql
B§2.1|Series metadata and user state live in one row|improved|M02|internal/store/migrations/00001_library.sql
B§2.1|Movie identity, library membership and per-slot user state are separate rows|improved|M05|internal/store/migrations/00001_library.sql
B§2.2|Real foreign keys and cascades replace orphan-cleanup housekeepers|implemented|M00a|internal/store/migrations/00001_library.sql
B§2.3|Series types, anime and alternate episode numbering|improved|M03|internal/store/migrations/00001_library.sql
B§2.4|Relations upstream stores as JSON are normalised into tables where implemented|improved|M05|internal/store/migrations/00001_library.sql
B§2.4|STRICT tables and composite ownership keys replace the loose schema|implemented|M00a|internal/store/migrations/00001_library.sql
B§10.1|Separate OpenAPI documents per API version|improved|M11|internal/api/openapi.json
B§10.2|Shared base controllers, error mapping and current-credential auth|implemented|M00a|internal/api/api.go
B§10.2|Provider-settings client schema builds forms from backend field metadata|improved|M10|docs/adr/0001-foundation-decisions.md#D-08
B§10.3|Versioned route tables for `/api/v3` and `/api/v5`; v5 is deferred after 1.0|improved|M11|docs/adr/0001-foundation-decisions.md#D-16
B§10.6|Forms/basic/API-key auth, CSP, compression and validators|improved|M17|internal/server/compress.go
B§10.6|Weak ETags and collection-revision validators|improved|M01a|internal/api/users.go
B§10.6|The shell is mounted under a per-installation URL base|implemented|M00a|internal/server/base.go
B§10.6|Compatibility virtual instances mount each under its own URL base|improved|M11|docs/adr/0001-foundation-decisions.md#D-16
B§10.7|SignalR hub with resource-change message names|improved|M11|internal/events/stream.go
B§12.1|One Series row mixes user state and metadata; movie metadata is separate|improved|M02|internal/store/migrations/00001_library.sql
B§12.1|File granularity: one episode file may cover several episodes|improved|M02|internal/store/migrations/00001_library.sql
B§12.1|Hierarchical monitoring for TV and flat monitoring for movies|improved|M02|internal/store/migrations/00001_library.sql
B§12.2|Metadata through project-operated proxies (SkyHook, api.radarr.video)|reasoned non-goal|none|docs/adr/0001-foundation-decisions.md#D-14
B§12.3|Stable string codes replace the colliding app-specific integer enums|improved|M11|internal/parse/vocab.go
B§13.1|Provider framework with settings schema, test-before-save and masked secrets|improved|M10|internal/secret/secret.go
B§13.1|Typed event bus publishes after commit to sync and async handlers|improved|M01a|internal/events/hub.go
B§13.1|Persisted command queue with lanes, priority and orphan recovery|improved|M01a|internal/jobs/jobs.go
B§13.1|Backup and restore of database plus configuration|improved|M15|docs/operations.md
B§13.2|Real foreign keys with cascades replace orphan housekeepers|implemented|M00a|internal/store/migrations/00001_library.sql
B§13.2|Parser depends on .NET-only regex features|improved|M04|internal/parse/regex.go
B§13.2|SignalR replaced with SSE carrying the same messages|improved|M11|internal/events/hub.go
B§13.2|Platform shims replaced with Go-native service management|improved|M15|docs/portability.md
B§13.3|Upstream parser test corpora reused under GPL-3.0|improved|M04|internal/parse/corpus/corpus.go
F§1.1|React 18, Vite/webpack, react-router, redux/zustand and react-window|improved|M00b|web/package.json
F§1.1|TanStack Query server-state hooks|improved|M01a|web/package.json
F§1.1|Icons, fonts, drag-and-drop and component libraries|improved|M00b|web/package.json
F§1.3|Redux tree, react-query caches and persisted option stores|improved|M01a|web/src/lib/api.ts
F§1.4|SignalR reconnect/backoff and message-name handlers|improved|M11|web/src/lib/events/client.ts
F§1.5|Server-side localization dictionaries and 45 locale files|improved|M14|web/messages/en.json
F§1.6|Boot sequence gates the shell on whole-library, command and status fetches|improved|M00b|web/src/routes/+layout.svelte
F§1.6|Authentication is a dedicated sign-in route, not an undismissable modal|improved|M00b|web/src/routes/sign-in/+page.svelte
EOF
}

non_goal_citations() {
	cat <<'EOF'
B§1.1|Windows tray app, service helpers, updater and firewall COM interop|D-01|one static binary
B§12.2|Metadata through project-operated proxies (SkyHook, api.radarr.video)|D-14|use SkyHook
EOF
}

# ---- bounded evidence ----------------------------------------------------

# check_evidence refuses an absolute path, a traversal, a symlink, an oversized
# file, or a file whose resolved directory leaves the repository.
check_evidence() {
	path=$1
	case $path in
	'' | /* | *..*) band_fail "evidence_path_invalid path=$path" ;;
	esac
	scan=$path
	prefix=
	while :; do
		component=${scan%%/*}
		if [ -z "$prefix" ]; then
			prefix=$component
		else
			prefix=$prefix/$component
		fi
		[ -L "$prefix" ] && band_fail "evidence_path_invalid path=$path"
		case $scan in
		*/*) scan=${scan#*/} ;;
		*) break ;;
		esac
	done
	if [ ! -f "$path" ] || [ -L "$path" ]; then
		band_fail "evidence_path_invalid path=$path"
	fi
	dir=$(dirname -- "$path")
	real=$(cd -- "$dir" 2>/dev/null && pwd -P) || band_fail "evidence_path_invalid path=$path"
	case $real in
	"$ROOT" | "$ROOT"/*) ;;
	*) band_fail "evidence_path_outside path=$path" ;;
	esac
	size=$(wc -c <"$path" | tr -d ' ')
	[ "$size" -le 16777216 ] || band_fail "evidence_path_oversized path=$path"
}

evidence_file() { printf '%s' "${1%%#*}"; }
evidence_anchor() {
	case $1 in
	*'#'*) printf '%s' "${1#*#}" ;;
	*) printf '' ;;
	esac
}

compare_sets() { # expected recorded label
	sort "$1" >"$TMP/$3.expected"
	sort "$2" >"$TMP/$3.recorded"
	missing=$(comm -23 "$TMP/$3.expected" "$TMP/$3.recorded" | sed -n '1p')
	extra=$(comm -13 "$TMP/$3.expected" "$TMP/$3.recorded" | sed -n '1p')
	[ -z "$missing" ] || band_fail "$3_missing $missing"
	[ -z "$extra" ] || band_fail "$3_unexpected $extra"
}

# ---- parser and store facts ---------------------------------------------

parser_stats() {
	pfile=$1
	[ -s "$pfile" ] || band_fail parser_samples_missing
	P_ROUNDS=$(grep -c '"ns":\[' "$pfile" || :)
	P_ROUNDS=${P_ROUNDS:-0}
	awk '
		/"ns":\[/ {
			s = $0
			sub(/.*"ns":\[/, "", s)
			sub(/\].*/, "", s)
			n = split(s, a, ",")
			for (i = 1; i <= n; i++) if (a[i] ~ /^[0-9]+$/) print a[i]
		}
	' "$pfile" >"$TMP/parser.ns"
	P_SAMPLES=$(wc -l <"$TMP/parser.ns" | tr -d ' ')
	[ "$P_SAMPLES" -gt 0 ] || band_fail parser_samples_empty
	sort -n "$TMP/parser.ns" >"$TMP/parser.sorted"
	rank50=$(( (P_SAMPLES * 50 + 99) / 100 ))
	rank99=$(( (P_SAMPLES * 99 + 99) / 100 ))
	P_P50=$(awk -v r="$rank50" 'NR == r { print; exit }' "$TMP/parser.sorted")
	P_P99=$(awk -v r="$rank99" 'NR == r { print; exit }' "$TMP/parser.sorted")
	header=$(awk 'NR == 1 { print; exit }' "$pfile")
	P_RUN=$(printf '%s\n' "$header" | jq -r '.run')
	P_DATE=$(printf '%s\n' "$header" | jq -r '.start_date')
	P_CASES=$(printf '%s\n' "$header" | jq -r '.cases')
	P_ITEMS=$(printf '%s\n' "$header" | jq -r '.items')
	P_COMPILE=$(printf '%s\n' "$header" | jq -r '.compile_ns')
	P_INPUTS=$(printf '%s\n' "$header" | jq -r '.inputs_sha256')
}

store_value() { # workload metric percentile
	jq -r --arg w "$1" --arg m "$2" --arg p "$3" \
		'.Workloads[] | select(.Name == $w) | .[$m][$p]' "$S_STORE"
}

store_shape() { # workload
	jq -r --arg w "$1" '.Workloads[] | select(.Name == $w) | .Shape' "$S_STORE"
}

percent_of() { # store key -> P50|P95|P99
	printf '%s' "$1" | sed 's/.*\.\(p[0-9]*\)_ns$/\1/' | tr '[:lower:]' '[:upper:]'
}

# ---- source constants ----------------------------------------------------

const_int() { # file name
	sed -n "s/^[[:space:]]*$2[[:space:]]*=[[:space:]]*\\([0-9][0-9_]*\\).*/\\1/p" "$1" | tr -d '_' | sed -n '1p'
}

check_int64() { # name documented
	number=$(underscore "$2")
	grep -Eq "$1[[:space:]]*=[[:space:]]*int64\\($number\\)" "$S_PROTOCOL" ||
		band_fail "closure_constant_mismatch name=$1 recorded=$2"
}

pin_line() { # key value -> the exact source line
	case $1 in
	go.version) printf 'ARG GO_VERSION=%s' "$2" ;;
	go.sha256) printf 'ARG GO_SHA256=%s' "$2" ;;
	bun.version) printf 'ARG BUN_VERSION=%s' "$2" ;;
	bun.sha256) printf 'ARG BUN_SHA256=%s' "$2" ;;
	golangci.version) printf 'ARG GOLANGCI_LINT_VERSION=%s' "$2" ;;
	golangci.sha256) printf 'ARG GOLANGCI_LINT_SHA256=%s' "$2" ;;
	sqlc.version) printf 'ARG SQLC_VERSION=%s' "$2" ;;
	sqlc.sha256) printf 'ARG SQLC_SHA256=%s' "$2" ;;
	benchstat.version) printf 'ARG BENCHSTAT_VERSION=%s' "$2" ;;
	benchstat.sha256) printf 'ARG BENCHSTAT_SHA256=%s' "$2" ;;
	benchstat.h1) printf 'ARG BENCHSTAT_H1=%s' "$2" ;;
	chrome.version) printf 'ARG CHROME_HEADLESS_SHELL_VERSION=%s' "$2" ;;
	chrome.sha256) printf 'ARG CHROME_HEADLESS_SHELL_SHA256=%s' "$2" ;;
	debian.digest) printf 'FROM debian:trixie-slim@%s AS base' "$2" ;;
	sqlite.module) printf '\tmodernc.org/sqlite %s' "$2" ;;
	regexp2.module) printf '\tgithub.com/dlclark/regexp2/v2 %s' "$2" ;;
	goose.module) printf '\tgithub.com/pressly/goose/v3 %s' "$2" ;;
	*) return 1 ;;
	esac
}

nrows() { # file exact header
	awk -v h="$2" '
		$0 == h { on = 1; next }
		on && substr($0, 1, 3) == "## " { exit }
		on && /^\|/ { print }
	' "$1"
}

# ---- numeric audit -------------------------------------------------------

audit_numeric() {
	file=$1
	[ -s "$file" ] || band_fail numeric_records_missing
	parser_stats "$S_PARSER"
	BUN_LINE=$(grep -F 'S5-TOOLS-PASS tools=8 failed=0 skipped=0 bun_only=true' "$S_BUN" || :)
	[ -n "$BUN_LINE" ] || band_fail bun_tools_line_missing

	f_movies=$(const_int "$S_FIXTURE" closureMovies)
	f_series=$(const_int "$S_FIXTURE" closureSeries)
	f_episodes=$(const_int "$S_FIXTURE" closureEpisodes)
	f_history=$(const_int "$S_FIXTURE" closureHistory)
	f_releases=$(const_int "$S_FIXTURE" closureReleases)
	f_seed_seconds=$(const_int "$S_FIXTURE" closureSeedBudget)
	[ -n "$f_movies" ] && [ -n "$f_series" ] && [ -n "$f_episodes" ] ||
		band_fail closure_fixture_unreadable
	titles=$((f_movies + f_series))
	slot_episodes=$((2 * f_episodes))
	aliases=$((2 * titles))
	memberships=$((titles + titles / 2))
	slots=$((titles * 2))
	grep -Eq 'closureTitles[[:space:]]*=[[:space:]]*closureMovies[[:space:]]*\+[[:space:]]*closureSeries' "$S_FIXTURE" ||
		band_fail closure_titles_expression_missing
	grep -Eq 'closureSlotEpisodes[[:space:]]*=[[:space:]]*2[[:space:]]*\*[[:space:]]*closureEpisodes' "$S_FIXTURE" ||
		band_fail closure_slot_episode_expression_missing
	grep -Eq 'closureAliases[[:space:]]*=[[:space:]]*2[[:space:]]*\*[[:space:]]*closureTitles' "$S_FIXTURE" ||
		band_fail closure_alias_expression_missing
	grep -Eq 'closureMemberships[[:space:]]*=[[:space:]]*closureTitles[[:space:]]*\+[[:space:]]*closureTitles/2' "$S_FIXTURE" ||
		band_fail closure_membership_expression_missing
	[ "$(const_int "$S_FIXTURE" closureSlotPerTitle)" = 2 ] || band_fail closure_slot_per_title_changed
	grep -Eq 'Slots:[[:space:]]*closureTitles[[:space:]]*\*[[:space:]]*closureSlotPerTitle' "$S_PROTOCOL" ||
		band_fail closure_slots_expression_missing
	grep -Fq 'closureSeedMemoryBytes = 2 << 30' "$S_FIXTURE" || band_fail closure_seed_memory_missing
	memory=$((2 << 30))

	numeric_manifest >"$TMP/numeric.want"
	nrows "$file" '## Numeric records' >"$TMP/numeric.raw"
	[ -s "$TMP/numeric.raw" ] || band_fail numeric_table_missing
	: >"$TMP/numeric.recorded"
	while IFS= read -r row; do
		IFS='|' read -r _ key value unit owner evidence _ <<EOF
$row
EOF
		key=$(trim "$key")
		value=$(trim "$value")
		unit=$(trim "$unit")
		owner=$(trim "$owner")
		evidence=$(trim "$evidence")
		case $key in
		Key | '') continue ;;
		---*) continue ;;
		esac
		[ -n "$value" ] || band_fail "numeric_empty_value key=$key"
		[ -n "$owner" ] || band_fail "numeric_owner_missing key=$key"
		check_evidence "$evidence"
		want=$(awk -F'|' -v k="$key" '$1 == k { print $2 "|" $3 "|" $4 }' "$TMP/numeric.want")
		[ -n "$want" ] || band_fail "numeric_key_unexpected key=$key"
		want_unit=${want%%|*}
		want_rest=${want#*|}
		want_owner=${want_rest%%|*}
		want_evidence=${want_rest#*|}
		[ "$unit" = "$want_unit" ] || band_fail "numeric_unit_mismatch key=$key unit=$unit"
		[ "$owner" = "$want_owner" ] || band_fail "numeric_owner_mismatch key=$key owner=$owner"
		[ "$evidence" = "$want_evidence" ] || band_fail "numeric_evidence_file_mismatch key=$key"
		printf '%s|%s|%s|%s\n' "$key" "$unit" "$owner" "$evidence" >>"$TMP/numeric.recorded"
		case $key in
		parser.p50_ns)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_P50"
			;;
		parser.p99_ns)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_P99"
			;;
		parser.samples)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_SAMPLES"
			;;
		parser.rounds)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_ROUNDS"
			;;
		parser.cases)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_CASES"
			;;
		parser.items)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_ITEMS"
			;;
		parser.compile_ns)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_COMPILE"
			;;
		parser.run)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_RUN"
			;;
		parser.date)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_DATE"
			;;
		parser.inputs_sha256)
			[ "$evidence" = "$S_PARSER" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$P_INPUTS"
			;;
		store.executions)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(jq -r '.Executions | length' "$S_STORE")"
			;;
		store.warm_probes)
			[ "$evidence" = "$S_FOREGROUND" ] || band_fail "numeric_evidence key=$key"
			grep -Eq 'warmProbes[[:space:]]*=[[:space:]]*'"$value"'([^0-9]|$)' "$S_FOREGROUND" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		store.rounds)
			[ "$evidence" = "$S_FOREGROUND" ] || band_fail "numeric_evidence key=$key"
			grep -Eq '(^|[[:space:]])rounds[[:space:]]*=[[:space:]]*'"$value"'([^0-9]|$)' "$S_FOREGROUND" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		store.probes_per_round)
			[ "$evidence" = "$S_FOREGROUND" ] || band_fail "numeric_evidence key=$key"
			grep -Eq 'roundProbes[[:space:]]*=[[:space:]]*'"$value"'([^0-9]|$)' "$S_FOREGROUND" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		store.seed)
			[ "$evidence" = "$S_FOREGROUND" ] || band_fail "numeric_evidence key=$key"
			grep -Eq 'seed[[:space:]]*=[[:space:]]*'"$value"'([^0-9]|$)' "$S_FOREGROUND" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		store.host_cpus)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(jq -r '.Host.CPUs' "$S_STORE")"
			;;
		store.host_gomaxprocs)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(jq -r '.Host.GOMAXPROCS' "$S_STORE")"
			;;
		store.churn.commit.p50_ns | store.churn.commit.p95_ns | store.churn.commit.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value churn Commit "$(percent_of "$key")")"
			;;
		store.churn.read.p50_ns | store.churn.read.p95_ns | store.churn.read.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value churn Read "$(percent_of "$key")")"
			;;
		store.churn.wait.p50_ns | store.churn.wait.p95_ns | store.churn.wait.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value churn Wait "$(percent_of "$key")")"
			;;
		store.skew.commit.p50_ns | store.skew.commit.p95_ns | store.skew.commit.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value skew Commit "$(percent_of "$key")")"
			;;
		store.skew.read.p50_ns | store.skew.read.p95_ns | store.skew.read.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value skew Read "$(percent_of "$key")")"
			;;
		store.skew.wait.p50_ns | store.skew.wait.p95_ns | store.skew.wait.p99_ns)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_value skew Wait "$(percent_of "$key")")"
			;;
		store.churn.shape)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_shape churn)"
			;;
		store.skew.shape)
			[ "$evidence" = "$S_STORE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$(store_shape skew)"
			;;
		base.max_bytes)
			[ "$evidence" = "$S_BASE" ] || band_fail "numeric_evidence key=$key"
			grep -Eq 'maxBaseLen[[:space:]]*=[[:space:]]*'"$value"'([^0-9]|$)' "$S_BASE" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		base.placeholder)
			[ "$evidence" = "$S_SHELL" ] || band_fail "numeric_evidence key=$key"
			grep -Fq "placeholder = \"$value\"" "$S_SHELL" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		bun.tools | bun.failed | bun.skipped)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			field=${key#bun.}
			got=$(printf '%s\n' "$BUN_LINE" | sed -n "s/.*$field=\\([0-9]*\\).*/\\1/p")
			expect_value "$key" "$value" "$evidence" "$got"
			;;
		bun.component_tests)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			grep -Fq "component tests $value" "$S_BUN" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		bun.playwright)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			grep -Fq "Playwright $value" "$S_BUN" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		bun.axe_violations)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			grep -Fq "axe violations $value" "$S_BUN" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		bun.captures)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			[ "$value" = 4 ] && grep -Fq 'four captures' "$S_BUN" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		bun.date)
			[ "$evidence" = "$S_BUN" ] || band_fail "numeric_evidence key=$key"
			grep -Fq "pass on $value (EVID-002)" "$S_BUN" || band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.list_budget_ns)
			[ "$evidence" = "$S_PROTOCOL" ] || band_fail "numeric_evidence key=$key"
			check_int64 closureBudgetList "$value"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.fts_budget_ns)
			[ "$evidence" = "$S_PROTOCOL" ] || band_fail "numeric_evidence key=$key"
			check_int64 closureBudgetFTS "$value"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.start_budget_ns)
			[ "$evidence" = "$S_PROTOCOL" ] || band_fail "numeric_evidence key=$key"
			check_int64 closureBudgetStart "$value"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.control_hold_ns)
			[ "$evidence" = "$S_PROTOCOL" ] || band_fail "numeric_evidence key=$key"
			check_int64 closureControlHold "$value"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.executions | closure.pairs | closure.list_cases | closure.fts_cases)
			[ "$evidence" = "$S_PROTOCOL" ] || band_fail "numeric_evidence key=$key"
			field=$(printf '%s' "$key" | sed 's/^closure\.//')
			case $field in
			executions) label=Executions ;;
			pairs) label=Pairs ;;
			list_cases) label=ListCases ;;
			fts_cases) label=FTSCases ;;
			esac
			grep -Eq "$label:[[:space:]]*$value([^0-9]|$)" "$S_PROTOCOL" ||
				band_fail "numeric_source_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		closure.movies | closure.series | closure.titles | closure.episodes | closure.slot_episodes | closure.history | closure.releases | closure.aliases | closure.slots | closure.memberships)
			[ "$evidence" = "$S_FIXTURE" ] || band_fail "numeric_evidence key=$key"
			case $key in
			closure.movies) got=$f_movies ;;
			closure.series) got=$f_series ;;
			closure.titles) got=$titles ;;
			closure.episodes) got=$f_episodes ;;
			closure.slot_episodes) got=$slot_episodes ;;
			closure.history) got=$f_history ;;
			closure.releases) got=$f_releases ;;
			closure.aliases) got=$aliases ;;
			closure.slots) got=$slots ;;
			closure.memberships) got=$memberships ;;
			esac
			expect_value "$key" "$value" "$evidence" "$got"
			;;
		closure.seed_seconds)
			[ "$evidence" = "$S_FIXTURE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$f_seed_seconds"
			;;
		closure.seed_memory_bytes)
			[ "$evidence" = "$S_FIXTURE" ] || band_fail "numeric_evidence key=$key"
			expect_value "$key" "$value" "$evidence" "$memory"
			;;
		principles.sha256)
			[ "$evidence" = "$PRINCIPLES_INSTALLED" ] || band_fail "numeric_evidence key=$key"
			got=$(sha256sum "$PRINCIPLES_SOURCE" | cut -d' ' -f1)
			expect_value "$key" "$value" "$evidence" "$got"
			;;
		go.version | go.sha256 | bun.version | bun.sha256 | golangci.version | golangci.sha256 | sqlc.version | sqlc.sha256 | benchstat.version | benchstat.sha256 | benchstat.h1 | chrome.version | chrome.sha256 | debian.digest | sqlite.module | regexp2.module | goose.module)
			line=$(pin_line "$key" "$value") || band_fail "numeric_key_unknown $key"
			grep -Fxq -- "$line" "$evidence" || band_fail "numeric_pin_mismatch key=$key"
			NUMERIC=$((NUMERIC + 1))
			;;
		*)
			band_fail "numeric_key_unknown $key"
			;;
		esac
	done <"$TMP/numeric.raw"
	compare_sets "$TMP/numeric.want" "$TMP/numeric.recorded" numeric_set
	printf 'numeric rows=%d\n' "$NUMERIC"
}

# ---- disposition audit ---------------------------------------------------

audit_dispositions() {
	file=$1
	disposition_manifest >"$TMP/disposition.want"
	nrows "$file" '## Dispositions' >"$TMP/disposition.raw"
	[ -s "$TMP/disposition.raw" ] || band_fail disposition_table_missing
	: >"$TMP/disposition.recorded"
	while IFS= read -r row; do
		IFS='|' read -r _ key status owner evidence basis _ <<EOF
$row
EOF
		key=$(trim "$key")
		status=$(trim "$status")
		owner=$(trim "$owner")
		evidence=$(trim "$evidence")
		basis=$(trim "$basis")
		case $key in
		Key | '') continue ;;
		---*) continue ;;
		esac
		case $status in
		implemented | measured-historical | measured-synthetic | identical | not-run | unproven | not-proven) ;;
		*) band_fail "disposition_status_unknown key=$key status=$status" ;;
		esac
		[ -n "$owner" ] || band_fail "disposition_owner_missing key=$key"
		check_evidence "$evidence"
		case $status in
		not-run | unproven | not-proven)
			case $basis in
			*reason=*) ;;
			*) band_fail "disposition_reason_missing key=$key" ;;
			esac
			;;
		esac
		case $key in
		parser.latency)
			[ "$status" = measured-historical ] || band_fail "parser_status_regressed $status"
			case $basis in
			*'not a fresh'*) ;;
			*) band_fail parser_status_not_labeled ;;
			esac
			;;
		store.foreground)
			[ "$status" = measured-synthetic ] || band_fail "store_status_regressed $status"
			;;
		closure.measurement)
			[ "$status" = not-run ] || band_fail "closure_status_regressed $status"
			;;
		access.handoff)
			[ "$status" = unproven ] || band_fail "access_handoff_status_regressed $status"
			;;
		durability.power-loss)
			[ "$status" = not-proven ] || band_fail "power_loss_status_regressed $status"
			;;
		principles.identity)
			[ "$status" = identical ] || band_fail "principles_status_regressed $status"
			;;
		esac
		printf '%s|%s|%s|%s\n' "$key" "$status" "$owner" "$evidence" >>"$TMP/disposition.recorded"
		DISPOSITIONS=$((DISPOSITIONS + 1))
	done <"$TMP/disposition.raw"
	compare_sets "$TMP/disposition.want" "$TMP/disposition.recorded" disposition_set
	printf 'dispositions rows=%d\n' "$DISPOSITIONS"
}

# ---- parity audit --------------------------------------------------------



cite_line() { # file anchor -> the last matching decision row
	awk -v a="$2" 'index($0, "| " a " |") == 1 { line = $0 } END { if (line != "") print line }' "$1"
}

audit_parity() {
	file=$1
	parity_manifest >"$TMP/parity.want"
	non_goal_citations >"$TMP/non_goal.want"
	nrows "$file" '## Backend dispositions (B §1, §2, §10, §12, §13)' >"$TMP/parity.backend"
	nrows "$file" '## Frontend dispositions (F §1)' >"$TMP/parity.frontend"
	[ -s "$TMP/parity.backend" ] || band_fail parity_backend_missing
	[ -s "$TMP/parity.frontend" ] || band_fail parity_frontend_missing
	cat "$TMP/parity.backend" "$TMP/parity.frontend" >"$TMP/parity.raw"
	: >"$TMP/parity.recorded"
	b1=0
	b2=0
	b10=0
	b12=0
	b13=0
	f1=0
	while IFS= read -r row; do
		IFS='|' read -r _ ref text disposition owner evidence _ <<EOF
$row
EOF
		ref=$(trim "$ref")
		text=$(trim "$text")
		disposition=$(trim "$disposition")
		owner=$(trim "$owner")
		evidence=$(trim "$evidence")
		case $ref in
		Ref | '') continue ;;
		---*) continue ;;
		esac
		[ -n "$owner" ] || band_fail "parity_owner_missing ref=$ref"
		case $disposition in
		implemented | improved | 'reasoned non-goal') ;;
		*) band_fail "parity_disposition_unknown ref=$ref value=$disposition" ;;
		esac
		case $disposition in
		implemented)
			[ "$owner" = M00a ] || band_fail "parity_implemented_owner ref=$ref owner=$owner"
			;;
		improved)
			case $owner in
			M00b | M0[1-9][ab] | M0[2-9] | M1[0-7]) ;;
			*) band_fail "parity_later_owner ref=$ref owner=$owner" ;;
			esac
			;;
		'reasoned non-goal')
			[ "$owner" = none ] || band_fail "parity_non_goal_owner ref=$ref owner=$owner"
			;;
		esac
		evfile=$(evidence_file "$evidence")
		anchor=$(evidence_anchor "$evidence")
		check_evidence "$evfile"
		case $ref in
		B§*)
			num=${ref#B§}
			grep -Fq "### $num " "$BACKEND_REF" || band_fail "parity_source_heading_missing ref=$ref"
			;;
		F§*)
			num=${ref#F§}
			grep -Fq "### $num " "$FRONTEND_REF" || band_fail "parity_source_heading_missing ref=$ref"
			;;
		*)
			band_fail "parity_ref_unknown $ref"
			;;
		esac
		if [ -n "$anchor" ]; then
			clause=$(cite_line "$evfile" "$anchor")
			[ -n "$clause" ] || band_fail "parity_clause_missing ref=$ref anchor=$anchor"
		fi
		if [ "$disposition" = 'reasoned non-goal' ]; then
			citation=$(awk -F'|' -v r="$ref" -v t="$text" '$1 == r && $2 == t { print $3 "|" $4 }' "$TMP/non_goal.want")
			[ -n "$citation" ] || band_fail "non_goal_citation_missing ref=$ref"
			want_anchor=${citation%%|*}
			needle=${citation#*|}
			[ "$anchor" = "$want_anchor" ] || band_fail "non_goal_anchor_mismatch ref=$ref"
			printf '%s\n' "$clause" | grep -Fq -- "$needle" || band_fail "non_goal_clause_text ref=$ref"
		fi
		case $ref in
		B§1 | B§1.*) b1=$((b1 + 1)) ;;
		B§2 | B§2.*) b2=$((b2 + 1)) ;;
		B§10 | B§10.*) b10=$((b10 + 1)) ;;
		B§12 | B§12.*) b12=$((b12 + 1)) ;;
		B§13 | B§13.*) b13=$((b13 + 1)) ;;
		F§1 | F§1.*) f1=$((f1 + 1)) ;;
		*) band_fail "parity_ref_unknown $ref" ;;
		esac
		printf '%s|%s|%s|%s|%s\n' "$ref" "$text" "$disposition" "$owner" "$evidence" >>"$TMP/parity.recorded"
		PARITY=$((PARITY + 1))
	done <"$TMP/parity.raw"
	compare_sets "$TMP/parity.want" "$TMP/parity.recorded" parity_set
	[ "$b1" -gt 0 ] || band_fail parity_section_b1_empty
	[ "$b2" -gt 0 ] || band_fail parity_section_b2_empty
	[ "$b10" -gt 0 ] || band_fail parity_section_b10_empty
	[ "$b12" -gt 0 ] || band_fail parity_section_b12_empty
	[ "$b13" -gt 0 ] || band_fail parity_section_b13_empty
	[ "$f1" -gt 0 ] || band_fail parity_section_f1_empty
	printf 'parity rows=%d backend=%d frontend=%d\n' "$PARITY" "$((b1 + b2 + b10 + b12 + b13))" "$f1"
}

# ---- development and user documentation --------------------------------

recipe() { # target -> its recipe lines without the leading tab
	awk -v target="$1:" '
		$0 == target { found = 1; next }
		found && substr($0, 1, 1) == "\t" { print substr($0, 2); next }
		found { exit }
	' Makefile
}

audit_development() {
	doc=docs/user/development.md
	[ -f "$doc" ] || band_fail development_doc_missing
	for target in dev test lint build; do
		recipe "$target" >"$TMP/recipe.$target"
		[ -s "$TMP/recipe.$target" ] || band_fail "makefile_recipe_missing $target"
		while IFS= read -r line; do
			case $line in
			'' | @*) continue ;;
			esac
			grep -Fq -- "$line" "$doc" || band_fail "development_recipe_not_documented $target"
		done <"$TMP/recipe.$target"
	done
	grep -E '^[[:space:]]*make bench ' "$doc" >"$TMP/bench.lines" || :
	bench_examples=$(wc -l <"$TMP/bench.lines" | tr -d ' ')
	bench_examples=${bench_examples:-0}
	[ "$bench_examples" -gt 0 ] || band_fail development_bench_example_missing
	while IFS= read -r line; do
		case $line in
		*INPUT_RUN=*) ;;
		*) band_fail "development_bench_example_without_input_run"
		esac
	done <"$TMP/bench.lines"
	for target in dev test lint build bench fixtures-record; do
		grep -Eq "^$target:" Makefile || band_fail "makefile_target_missing $target"
		grep -Fq "make $target" "$doc" || band_fail "development_target_documented_missing $target"
	done
	grep -Fq 'anonymous volume copied up from the image' "$doc" || band_fail development_volume_claim_missing
	first=docs/user/first-access-recovery.md
	grep -Fq 'import and secret reenter run with the server stopped' "$first" ||
		band_fail first_access_lock_scope_missing
	printf 'development targets=6 bench_examples=%d input_run=explicit\n' "$bench_examples"
}

# ---- spike reports -------------------------------------------------------

audit_spikes() {
	s1=${1:-$S1}
	s2=${2:-$S2}
	s3=${3:-$S3}
	[ -f "$s1" ] && [ -f "$s2" ] && [ -f "$s3" ] || band_fail spike_report_missing
	grep -Fq 'PARSER-LATENCY-PASS eligible=VALID p50_ns=83215 p99_ns=516380 samples=52410 rounds=30 base=none' "$s1" ||
		band_fail spike_parser_judge
	grep -Fq 'candidate digest prefix `0d51cdce`' "$s1" || band_fail spike_parser_candidate
	grep -Fq 'not a fresh assembled pass' "$s1" || band_fail spike_parser_freshness
	grep -Fxq '| `busy_timeout` | 5000 ms | a writer waits for the current writer |' "$s2" ||
		band_fail spike_store_busy_timeout
	grep -Fxq '| `foreign_keys` | 1 | enforced on every connection |' "$s2" ||
		band_fail spike_store_foreign_keys
	grep -Fxq '| `journal_mode` | `wal` | fixed once at bootstrap, read back everywhere |' "$s2" ||
		band_fail spike_store_journal_mode
	grep -Fxq '| `auto_vacuum` | 2 (`INCREMENTAL`) | fixed once at bootstrap |' "$s2" ||
		band_fail spike_store_auto_vacuum
	grep -Fxq '| `query_only` | 0 writer / 1 reader | the reader pool cannot write |' "$s2" ||
		band_fail spike_store_query_only
	grep -Fxq '| `fullfsync`, `checkpoint_fullfsync` | 1 on darwin, 0 elsewhere | enforced on darwin only, recorded everywhere |' "$s2" ||
		band_fail spike_store_fullfsync
	grep -Fxq '| `cache_size` | -8192 KiB (8 MiB) | negative means KiB, not pages |' "$s2" ||
		band_fail spike_store_cache_size
	grep -Fxq '| `mmap_size` | 67108864 bytes (64 MiB) | capped per process address size |' "$s2" ||
		band_fail spike_store_mmap
	grep -Fxq '| `journal_size_limit` | 67108864 bytes (64 MiB) | WAL truncation bound |' "$s2" ||
		band_fail spike_store_journal_limit
	grep -Fxq '| `synchronous` | 2 (`FULL`) | accepted ADR 0003 policy |' "$s2" ||
		band_fail spike_store_synchronous
	grep -Fxq '| churn | titles=16 episodes=50 hot=0 writers=4 readers=4 lifetime=20ms skewed=false warm=1200 rounds=5 probes_per_round=4000 seed=20261019 | 45,137 | 148,221 | 276,051 | 133,159 | 386,367 | 684,341 | 1,189,173 | 4,767,961 | 7,623,859 |' "$s2" ||
		band_fail spike_store_churn
	grep -Fxq '| skew | titles=8 episodes=20 hot=1500 writers=4 readers=4 lifetime=0s skewed=true warm=1200 rounds=5 probes_per_round=4000 seed=20261019 | 46,950 | 190,784 | 307,519 | 157,555 | 800,905 | 1,094,243 | 1,240,852 | 4,791,015 | 7,657,099 |' "$s2" ||
		band_fail spike_store_skew
	grep -Fq 'Executions[].Workloads[].Plans' "$s2" || band_fail spike_store_plans_pointer
	grep -Fxq '| Longest accepted base | 128 bytes | `maxBaseLen` in `internal/server/base.go` |' "$s3" ||
		band_fail spike_base_length
	grep -Fxq '| Build placeholder | `/__boxset_base__` | `internal/server/shell.go` |' "$s3" ||
		band_fail spike_base_placeholder
}

# ---- principles ----------------------------------------------------------

principles_equal() { # source installed
	[ -s "$1" ] && [ -s "$2" ] && cmp -s "$1" "$2"
}

audit_principles() { # source installed
	principles_equal "$1" "$2" || band_fail principles_mismatch
}

# ---- fault self-check ----------------------------------------------------

self_check() {
	planted_line() { sed -n '1p' "$1"; }

	sed 's/^| parser\.p50_ns | 83215 |/| parser.p50_ns | 83216 |/' "$RECORDS" >"$TMP/wrong-number.md"
	cmp -s "$RECORDS" "$TMP/wrong-number.md" && band_fail selfcheck_wrong_number_not_planted
	control_status=0
	(audit_numeric "$TMP/wrong-number.md") >/dev/null 2>"$TMP/wrong-number.err" || control_status=$?
	[ "$control_status" = 1 ] || band_fail "selfcheck_wrong_number_exit status=$control_status"
	[ "$(planted_line "$TMP/wrong-number.err")" = 'CLOSURE-RECORDS-FAIL numeric_value_mismatch key=parser.p50_ns' ] ||
		band_fail selfcheck_wrong_number_line
	printf 'ok: wrong number refused\n'
	CONTROLS=$((CONTROLS + 1))

	awk -F'|' '
		BEGIN { done = 0 }
		!done && $2 ~ /^ B§1\.1 $/ { $5 = " "; done = 1 }
		{ print }
	' OFS='|' "$MATRIX" >"$TMP/no-owner.md"
	cmp -s "$MATRIX" "$TMP/no-owner.md" && band_fail selfcheck_owner_not_planted
	if (audit_parity "$TMP/no-owner.md") >/dev/null 2>"$TMP/no-owner.err"; then
		band_fail selfcheck_accepted_missing_owner
	fi
	[ "$(planted_line "$TMP/no-owner.err")" = 'CLOSURE-RECORDS-FAIL parity_owner_missing ref=B§1.1' ] ||
		band_fail selfcheck_missing_owner_line
	printf 'ok: missing parity owner refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| access\.handoff | unproven |/| access.handoff | implemented |/' "$RECORDS" >"$TMP/stale-status.md"
	cmp -s "$RECORDS" "$TMP/stale-status.md" && band_fail selfcheck_status_not_planted
	if (audit_dispositions "$TMP/stale-status.md") >/dev/null 2>"$TMP/stale-status.err"; then
		band_fail selfcheck_accepted_stale_status
	fi
	[ "$(planted_line "$TMP/stale-status.err")" = 'CLOSURE-RECORDS-FAIL access_handoff_status_regressed implemented' ] ||
		band_fail "selfcheck_stale_status_line actual=$(planted_line "$TMP/stale-status.err")" 
	printf 'ok: stale unproven status refused\n'
	CONTROLS=$((CONTROLS + 1))

	cp "$PRINCIPLES_SOURCE" "$TMP/principles-source"
	cp "$PRINCIPLES_INSTALLED" "$TMP/principles-installed"
	(audit_principles "$TMP/principles-source" "$TMP/principles-installed") >/dev/null 2>&1 ||
		band_fail selfcheck_principles_control_failed
	printf 'x\n' >>"$TMP/principles-installed"
	if (audit_principles "$TMP/principles-source" "$TMP/principles-installed") >/dev/null 2>"$TMP/principles.err"; then
		band_fail selfcheck_accepted_principle_mismatch
	fi
	[ "$(planted_line "$TMP/principles.err")" = 'CLOSURE-RECORDS-FAIL principles_mismatch' ] ||
		band_fail selfcheck_principle_line
	printf 'ok: principle mismatch refused\n'
	CONTROLS=$((CONTROLS + 1))

	grep -v '^| parser\.p50_ns |' "$RECORDS" >"$TMP/deleted-row.md"
	cmp -s "$RECORDS" "$TMP/deleted-row.md" && band_fail selfcheck_deleted_row_not_planted
	if (audit_numeric "$TMP/deleted-row.md") >/dev/null 2>"$TMP/deleted-row.err"; then
		band_fail selfcheck_accepted_deleted_row
	fi
	[ "$(planted_line "$TMP/deleted-row.err")" = 'CLOSURE-RECORDS-FAIL numeric_set_missing parser.p50_ns|ns|M00a|docs/spikes/data/bench-20261019T140736Z/samples/samples.jsonl' ] ||
		band_fail "selfcheck_deleted_row_line actual=$(planted_line "$TMP/deleted-row.err")"
	printf 'ok: deleted numeric row refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| go.sha256 | ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fe5 |/| go.sha256 | ecbadb99091a3f46 |/' "$RECORDS" >"$TMP/truncated-pin.md"
	cmp -s "$RECORDS" "$TMP/truncated-pin.md" && band_fail selfcheck_truncated_pin_not_planted
	if (audit_numeric "$TMP/truncated-pin.md") >/dev/null 2>"$TMP/truncated-pin.err"; then
		band_fail selfcheck_accepted_truncated_pin
	fi
	[ "$(planted_line "$TMP/truncated-pin.err")" = 'CLOSURE-RECORDS-FAIL numeric_pin_mismatch key=go.sha256' ] ||
		band_fail "selfcheck_truncated_pin_line actual=$(planted_line "$TMP/truncated-pin.err")"
	printf 'ok: truncated pin refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| go.sha256 | ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fe5 | - | M00a | deploy\/dev\/Dockerfile |/| go.sha256 | ecbadb99091a3f46e31f5f934b068b1864eafa7995211b39eaddf76996045fe5 | - | M00a | go.mod |/' "$RECORDS" >"$TMP/pin-evidence.md"
	cmp -s "$RECORDS" "$TMP/pin-evidence.md" && band_fail selfcheck_pin_evidence_not_planted
	if (audit_numeric "$TMP/pin-evidence.md") >/dev/null 2>"$TMP/pin-evidence.err"; then
		band_fail selfcheck_accepted_pin_evidence
	fi
	[ "$(planted_line "$TMP/pin-evidence.err")" = 'CLOSURE-RECORDS-FAIL numeric_evidence_file_mismatch key=go.sha256' ] ||
		band_fail "selfcheck_pin_evidence_line actual=$(planted_line "$TMP/pin-evidence.err")"
	printf 'ok: repointed pin evidence path refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| B§1.1 | .NET solution layout of 28 Sonarr and 25 Radarr projects | implemented | M00a |/| B§1.1 | .NET solution layout of 28 Sonarr and 25 Radarr projects | implemented | M01a |/' "$MATRIX" >"$TMP/changed-owner.md"
	cmp -s "$MATRIX" "$TMP/changed-owner.md" && band_fail selfcheck_changed_owner_not_planted
	if (audit_parity "$TMP/changed-owner.md") >/dev/null 2>"$TMP/changed-owner.err"; then
		band_fail selfcheck_accepted_changed_owner
	fi
	[ "$(planted_line "$TMP/changed-owner.err")" = 'CLOSURE-RECORDS-FAIL parity_implemented_owner ref=B§1.1 owner=M01a' ] ||
		band_fail "selfcheck_changed_owner_line actual=$(planted_line "$TMP/changed-owner.err")"
	printf 'ok: changed owner refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| B§1.1 | .NET solution layout of 28 Sonarr and 25 Radarr projects | implemented | M00a | go.mod |/| B§1.1 | .NET solution layout of 28 Sonarr and 25 Radarr projects | implemented | M00a | docs\/..\/go.mod |/' "$MATRIX" >"$TMP/traversal.md"
	cmp -s "$MATRIX" "$TMP/traversal.md" && band_fail selfcheck_traversal_not_planted
	if (audit_parity "$TMP/traversal.md") >/dev/null 2>"$TMP/traversal.err"; then
		band_fail selfcheck_accepted_traversal
	fi
	[ "$(planted_line "$TMP/traversal.err")" = 'CLOSURE-RECORDS-FAIL evidence_path_invalid path=docs/../go.mod' ] ||
		band_fail "selfcheck_traversal_line actual=$(planted_line "$TMP/traversal.err")"
	printf 'ok: traversal evidence refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| `synchronous` | 2 (`FULL`) |/| `synchronous` | 1 (`FULL`) |/' "$S2" >"$TMP/spike.md"
	cmp -s "$S2" "$TMP/spike.md" && band_fail selfcheck_spike_not_planted
	if (audit_spikes "$S1" "$TMP/spike.md" "$S3") >/dev/null 2>"$TMP/spike.err"; then
		band_fail selfcheck_accepted_spike
	fi
	[ "$(planted_line "$TMP/spike.err")" = 'CLOSURE-RECORDS-FAIL spike_store_synchronous' ] ||
		band_fail "selfcheck_spike_line actual=$(planted_line "$TMP/spike.err")"
	printf 'ok: mutated spike line refused\n'
	CONTROLS=$((CONTROLS + 1))

	sed 's/^| base.url | implemented | M00a | internal\/server\/base.go |/| base.url | implemented | M00a | internal\/server\/shell.go |/' "$RECORDS" >"$TMP/repointed-evidence.md"
	cmp -s "$RECORDS" "$TMP/repointed-evidence.md" && band_fail selfcheck_evidence_not_planted
	if (audit_dispositions "$TMP/repointed-evidence.md") >/dev/null 2>"$TMP/repointed-evidence.err"; then
		band_fail selfcheck_accepted_repointed_evidence
	fi
	[ "$(planted_line "$TMP/repointed-evidence.err")" = 'CLOSURE-RECORDS-FAIL disposition_set_missing base.url|implemented|M00a|internal/server/base.go' ] ||
		band_fail "selfcheck_repointed_evidence_line actual=$(planted_line "$TMP/repointed-evidence.err")"
	printf 'ok: repointed disposition evidence refused\n'
	CONTROLS=$((CONTROLS + 1))
}

# ---- run -----------------------------------------------------------------

self_check
audit_principles "$PRINCIPLES_SOURCE" "$PRINCIPLES_INSTALLED"
printf 'principles identical sha256=%s\n' "$(sha256sum "$PRINCIPLES_SOURCE" | cut -d' ' -f1)"
audit_numeric "$RECORDS"
audit_dispositions "$RECORDS"
audit_parity "$MATRIX"
audit_spikes
audit_development

# The user-facing commands are exercised through the exact test-plan invocation.
P9_COMMAND='bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -v -tags=integration ./cmd/boxset -run "^TestClosureUserExamples$"'
if ! scripts/dev-run.sh -- sh -euc "$P9_COMMAND" >"$TMP/p9.log" 2>&1; then
	tail -n 40 "$TMP/p9.log" >&2 || :
	band_fail p9_cli_failed
fi
grep -Fq -- '--- PASS: TestClosureUserExamples' "$TMP/p9.log" || {
	tail -n 40 "$TMP/p9.log" >&2 || :
	band_fail p9_cli_not_passed
}
grep -Fq -- 'USER-EXAMPLES-PASS commands=6' "$TMP/p9.log" || {
	tail -n 40 "$TMP/p9.log" >&2 || :
	band_fail p9_cli_example_count
}
commands=$(sed -n 's/.*USER-EXAMPLES-PASS commands=\([0-9][0-9]*\).*/\1/p' "$TMP/p9.log" | sed -n '1p')
printf 'user commands=%s\n' "$commands"
[ "$CONTROLS" = 11 ] || band_fail "control_count=$CONTROLS"
printf 'CLOSURE-RECORDS-PASS numbers=%d dispositions=%d parity=%d commands=%s controls=%d\n' \
	"$NUMERIC" "$DISPOSITIONS" "$PARITY" "$commands" "$CONTROLS"
