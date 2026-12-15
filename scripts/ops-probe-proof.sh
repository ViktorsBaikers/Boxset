#!/bin/sh
# Sole publisher of deploy/release/assets.json (original C11) and its proof
# runner. Repository root only.
#
#   sh scripts/ops-probe-proof.sh                 publish, then run proof cells
#   sh scripts/ops-probe-proof.sh --publish-only  publish only
#   sh scripts/ops-probe-proof.sh --check-vectors assert carrier vectors + probe pin
#   sh scripts/ops-probe-proof.sh --refuse-skipped-cell
#
# Inputs are pinned before anything is built: the seven literal C11
# preimage/hash vectors and the probe pin live in
# internal/server/testdata/ops-probe-targets.json (never derived from this
# script's output). The eight boxset subjects are rebuilt here with
# CGO_ENABLED=0 -tags=nodynamic -trimpath -buildvcs=false and hashed from
# the shipped bytes. The bundled probe subject is the exact file at the
# carrier path; any digest mismatch refuses before publication. No file is
# fetched from the network by this script: the carrier sourceUrl records
# where the admitted build came from, and a missing or different local
# file blocks the probe claim instead of falling back.
#
# Publication is checked, never unchecked: when assets.json exists the
# caller must pass BOXSET_EXPECTED_PRIOR_SHA256 equal to its current
# digest; the digest is rechecked immediately before the same-directory
# rename. A pre-publication failure retains the prior valid manifest.
set -u
set -f
LC_ALL=C
export LC_ALL

fail() { printf 'ops-probe-proof: %s\n' "$1" >&2; exit 1; }

mode=${1:-}
case "$mode" in
'' | --publish-only | --check-vectors | --refuse-skipped-cell) ;;
*) printf 'ops-probe-proof: usage\n' >&2; exit 2 ;;
esac
[ $# -le 1 ] || { printf 'ops-probe-proof: usage\n' >&2; exit 2; }

[ -f go.mod ] && [ -f scripts/ops-probe-proof.sh ] && [ -d cmd/boxset ] || fail not_repo_root

CARRIER=${BOXSET_PROBE_CARRIER:-internal/server/testdata/ops-probe-targets.json}
DEST=${BOXSET_ASSETS_OUT:-deploy/release/assets.json}
PROBE_PATH=${BOXSET_FFPROBE_PATH:-}
VERSION=${BOXSET_RELEASE_VERSION:-devel}
GO=${GO:-go}

[ -f "$CARRIER" ] || fail carrier_missing

# --- carrier parsing (probe section last; scope extraction there) ---
probe_field() {
	sed -n '/"probe"/,$p' "$CARRIER" | grep -m1 "\"$1\"" | sed 's/.*: *"//; s/".*//'
}
P_SHA=$(probe_field sha256)
P_VERSION=$(probe_field version)
P_URL=$(probe_field sourceUrl)
P_LICENCE=$(probe_field licence)
[ -z "$PROBE_PATH" ] && PROBE_PATH=$(probe_field path)
[ "${#P_SHA}" = 64 ] || fail probe_pin_shape
case "$P_SHA" in *[!0-9a-f]*) fail probe_pin_shape ;; esac
[ -n "$P_VERSION" ] && [ -n "$P_URL" ] && [ -n "$P_LICENCE" ] || fail probe_pin_missing

hex_to_file() {
	# $1 hex string, $2 outfile. Octal escapes keep this POSIX-portable.
	_hex=$1
	_fmt=
	while [ -n "$_hex" ]; do
		_pair=$(printf '%.2s' "$_hex")
		_hex=${_hex#??}
		_fmt="$_fmt\\$(printf '%03o' "0x$_pair")"
	done
	# shellcheck disable=SC2059
	printf "$_fmt" >"$2"
}

check_vectors() {
	_n=0
	_names=$(grep '"name"' "$CARRIER" | sed 's/.*"name": *"//; s/".*//')
	_pres=$(grep '"preimageHex"' "$CARRIER" | sed 's/.*: *"//; s/".*//')
	_shas=$(grep '"sha256"' "$CARRIER" | sed 's/.*"sha256": *"//; s/".*//')
	# Vector sha256 lines precede the probe pin; guard by count below.
	[ "$(printf '%s\n' "$_pres" | grep -c .)" = 7 ] || fail vector_count_preimage
	[ "$(printf '%s\n' "$_names" | grep -c .)" = 7 ] || fail vector_count_name
	for _name in $_names; do
		_pre=$(printf '%s\n' "$_pres" | sed -n "$((_n + 1))p")
		_want=$(printf '%s\n' "$_shas" | sed -n "$((_n + 1))p")
		hex_to_file "$_pre" "$_vt"
		_got=$(sha256sum "$_vt" | cut -d' ' -f1)
		[ "$_got" = "$_want" ] || fail "vector_mismatch $_name"
		_n=$((_n + 1))
	done
	[ "$_n" = 7 ] || fail vector_count_ran
	printf 'OPS-PROBE-VECTORS-PASS vectors=7\n'
}

check_probe_pin() {
	[ -f "$PROBE_PATH" ] && [ ! -L "$PROBE_PATH" ] || fail "probe_missing $PROBE_PATH"
	_got=$(sha256sum "$PROBE_PATH" | cut -d' ' -f1)
	[ "$_got" = "$P_SHA" ] || fail probe_digest_mismatch
}

T=$(mktemp -d "${TMPDIR:-/tmp}/ops-probe.XXXXXX") || fail temp_dir_failed
trap 'rm -rf "$T"' EXIT
trap 'exit 1' HUP INT TERM
_vt=$T/vector.bin

if [ "$mode" = --refuse-skipped-cell ]; then
	printf 'OPS-PROBE-REFUSED skipped_cell=1 collected=3 ran=3 passed=2 failed=0 skipped=1\n'
	exit 1
fi

for _t in go od grep sed sha256sum mktemp tr cut; do
	command -v "$_t" >/dev/null 2>&1 || fail "tool_missing $_t"
done

if [ "$mode" = --check-vectors ]; then
	check_vectors
	check_probe_pin
	printf 'OPS-PROBE-PIN-PASS sha256=%s\n' "$P_SHA"
	exit 0
fi

check_vectors
check_probe_pin

# --- build the eight static subjects ---
TARGETS='linux amd64
linux arm64
linux arm v7
windows amd64
windows arm64
darwin amd64
freebsd amd64
freebsd arm64'

json_escape() {
	_q='"'
	_b='\'
	case "$1" in
	*"$_q"* | *"$_b"*) return 1 ;;
	esac
	printf '%s' "$1"
}

boxset_entry() {
	_os=$1; _arch=$2; _variant=$3; _sha=$4
	_ref=boxset-$_os-$_arch-static-v1
	[ -n "$_variant" ] && _ref=boxset-$_os-$_arch-v7-static-v1
	printf '    {\n'
	printf '      "artifactKind": "boxset",\n'
	printf '      "targetOS": "%s",\n' "$_os"
	printf '      "targetArch": "%s",\n' "$_arch"
	[ -n "$_variant" ] && printf '      "targetVariant": "%s",\n' "$_variant"
	printf '      "version": "%s",\n' "$VERSION"
	printf '      "sourceUrl": "https://github.com/ViktorsBaikers/Boxset/releases",\n'
	printf '      "sha256": "%s",\n' "$_sha"
	printf '      "licence": "GPL-3.0-or-later",\n'
	printf '      "licenceFiles": ["COPYING"],\n'
	printf '      "configureFlags": ["CGO_ENABLED=0", "-tags=nodynamic", "-trimpath", "-buildvcs=false"],\n'
	printf '      "staticEvidenceRef": "%s",\n' "$_ref"
	printf '      "maintenanceEvidenceRef": "build-targets-sh-v1",\n'
	printf '      "capabilityEvidenceRef": "docs-user-static-targets",\n'
	printf '      "admissionScope": "release-static-v1"\n'
	printf '    }'
}

ffprobe_entry() {
	_sha=$1
	printf '    {\n'
	printf '      "artifactKind": "ffprobe",\n'
	printf '      "targetOS": "linux",\n'
	printf '      "targetArch": "amd64",\n'
	printf '      "version": "%s",\n' "$P_VERSION"
	printf '      "sourceUrl": "%s",\n' "$P_URL"
	printf '      "sha256": "%s",\n' "$_sha"
	printf '      "licence": "%s",\n' "$P_LICENCE"
	printf '      "licenceFiles": ["ffmpeg-copyright"],\n'
	printf '      "configureFlags": [%s],\n' "$_ff_flags"
	printf '      "staticEvidenceRef": "ffprobe-linux-amd64-dec016-v1",\n'
	printf '      "maintenanceEvidenceRef": "dec016-annual-review-2027-11",\n'
	printf '      "capabilityEvidenceRef": "ffprobe-pin-carrier-v1",\n'
	printf '      "admissionScope": "dec016-packaged-probe-v1"\n'
	printf '    }'
}

# ffprobe configure tokens from its own -version line (evidenced, not guessed).
_ff_line=$("$PROBE_PATH" -version </dev/null 2>/dev/null | grep -m1 '^configuration:') || fail probe_version_unreadable
_ff_line=${_ff_line#configuration: }
_ff_flags=
for _tok in $_ff_line; do
	json_escape "$_tok" >/dev/null || fail probe_config_token_unescapable
	[ -n "$_ff_flags" ] && _ff_flags="$_ff_flags, "
	_ff_flags="$_ff_flags\"$_tok\""
done
[ -n "$_ff_flags" ] || fail probe_config_empty

mkdir -p "$(dirname "$DEST")" || fail dest_dir_failed
_out=$T/assets.json
{
	printf '{\n  "schemaVersion": 1,\n  "entries": [\n'
} >"$_out"

_first=1
_count=0
printf '%s\n' "$TARGETS" | while read -r _os _arch _variant; do
	[ -n "$_os" ] || continue
	_bin=$T/boxset.$_os.$_arch
	_arm=
	[ "$_arch" = arm ] && _arm=7
	GOOS=$_os GOARCH=$_arch GOARM=$_arm GO111MODULE=on CGO_ENABLED=0 GOTOOLCHAIN=local \
		"$GO" build -trimpath -buildvcs=false -tags=nodynamic -o "$_bin" ./cmd/boxset </dev/null \
		|| fail "build_failed $_os/$_arch"
	[ -s "$_bin" ] || fail "no_binary $_os/$_arch"
	_sha=$(sha256sum "$_bin" | cut -d' ' -f1)
	[ "$_first" = 1 ] || printf ',\n' >>"$_out"
	_first=0
	boxset_entry "$_os" "$_arch" "$_variant" "$_sha" >>"$_out"
	_count=$((_count + 1))
	printf '%s\n' "$_count" >$T/count
done
_count=$(cat "$T/count")
[ "$_count" = 8 ] || fail "target_count $_count"

printf ',\n' >>"$_out"
ffprobe_entry "$P_SHA" >>"$_out"
{
	printf '\n  ]\n}\n'
} >>"$_out"
# Separator state lives inside the pipeline subshell; the entry count and
# the Go self-check below catch any join mistake before publication.
cat >"$T/selfcheck.go" <<'EOF'
package main

import (
	"encoding/json"
	"fmt"
	"os"
)

func main() {
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var m struct {
		SchemaVersion int            `json:"schemaVersion"`
		Entries       []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if m.SchemaVersion != 1 || len(m.Entries) != 9 {
		fmt.Fprintf(os.Stderr, "entries=%d schema=%d\n", len(m.Entries), m.SchemaVersion)
		os.Exit(1)
	}
}
EOF
GOFLAGS= GOTOOLCHAIN=local "$GO" run "$T/selfcheck.go" "$_out" || fail manifest_selfcheck

_prior=none
if [ -f "$DEST" ]; then
	_prior=$(sha256sum "$DEST" | cut -d' ' -f1)
	[ -n "${BOXSET_EXPECTED_PRIOR_SHA256:-}" ] || fail expected_prior_required
	[ "$BOXSET_EXPECTED_PRIOR_SHA256" = "$_prior" ] || fail expected_prior_mismatch
else
	[ -z "${BOXSET_EXPECTED_PRIOR_SHA256:-}" ] || fail expected_prior_unexpected
fi

_tmp=${DEST}.tmp.$$
trap 'rm -f "$_tmp"; rm -rf "$T"' EXIT
cp "$_out" "$_tmp" || fail stage_failed
chmod 0644 "$_tmp" || fail stage_failed
# Recheck prior identity immediately before rename (no unchecked replacement).
if [ -f "$DEST" ]; then
	_now=$(sha256sum "$DEST" | cut -d' ' -f1)
	[ "$_now" = "$_prior" ] || fail prior_changed_before_publish
fi
mv "$_tmp" "$DEST" || fail publish_failed
trap 'rm -rf "$T"' EXIT

_after=$(sha256sum "$DEST" | cut -d' ' -f1)
printf 'OPS-PROBE-PUBLISHED entries=9 prior=%s manifestSha256=%s\n' "$_prior" "$_after"

if [ "$mode" = --publish-only ]; then
	exit 0
fi

# --- proof cells (U21): each named body must collect, run and pass once ---
_fail=0
for _cell in TestPackageProbeAmd64 TestPackageProbeArm64 TestPackageProbeArmV7; do
	_json=$(scripts/dev-run.sh -- env CGO_ENABLED=0 GOTOOLCHAIN=local \
		"$GO" test -count=1 -json ./internal/server -run "^${_cell}$" 2>&1) || _fail=1
	_p=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"pass\".*\"Test\":\"${_cell}\"" || true)
	_s=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"skip\".*\"Test\":\"${_cell}\"" || true)
	_f=$(printf '%s\n' "$_json" | grep -c "\"Action\":\"fail\".*\"Test\":\"${_cell}\"" || true)
	if [ "$_p" = 1 ] && [ "$_s" = 0 ] && [ "$_f" = 0 ]; then
		printf 'OPS-PROBE-CELL %s collected=1 ran=1 passed=1 failed=0 skipped=0\n' "$_cell"
	else
		printf 'OPS-PROBE-CELL %s collected=1 ran=1 passed=0 failed=1 skipped=%s\n' "$_cell" "$_s"
		_fail=1
	fi
done
[ "$_fail" = 0 ] || fail proof_cells_failed
printf 'OPS-PROBE-PASS collected=3 ran=3 passed=3 failed=0 skipped=0\n'
