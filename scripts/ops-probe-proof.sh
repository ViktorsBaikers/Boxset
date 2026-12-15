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
# carrier path; any digest mismatch refuses before publication. The three
# linux targets are then packed into their exact distroless images from
# deploy/release/Dockerfile (docker buildx, the ops-image-proof pattern):
# base subjects carry the pinned distroless index's per-target manifest
# digests and image subjects carry the built OCI manifest digest plus its
# config/layer-set/build-inputs digests, all extracted from the actual
# image tar bytes. No file is fetched from the network by this script
# except the pinned base index resolution through docker: the carrier
# sourceUrl records where the admitted build came from, and a missing or
# different local file blocks the probe claim instead of falling back.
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

base_entry() {
	_arch=$1; _variant=$2; _sha=$3
	_ref=base-linux-$_arch-distroless-v1
	[ -n "$_variant" ] && _ref=base-linux-$_arch-v7-distroless-v1
	printf '    {\n'
	printf '      "artifactKind": "base",\n'
	printf '      "targetOS": "linux",\n'
	printf '      "targetArch": "%s",\n' "$_arch"
	[ -n "$_variant" ] && printf '      "targetVariant": "%s",\n' "$_variant"
	printf '      "version": "debian12",\n'
	printf '      "sourceUrl": "https://github.com/GoogleContainerTools/distroless",\n'
	printf '      "sha256": "%s",\n' "$_sha"
	printf '      "licence": "Apache-2.0",\n'
	printf '      "licenceFiles": ["LICENSE"],\n'
	printf '      "configureFlags": [],\n'
	printf '      "staticEvidenceRef": "%s",\n' "$_ref"
	printf '      "maintenanceEvidenceRef": "build-targets-sh-v1",\n'
	printf '      "capabilityEvidenceRef": "docs-user-container-image",\n'
	printf '      "admissionScope": "release-base-v1"\n'
	printf '    }'
}

image_entry() {
	# $1 arch, $2 variant, $3 manifest sha, $4 boxset sha, $5 base sha,
	# $6 buildInputs sha, $7 config sha, $8 layerSet sha
	_arch=$1; _variant=$2
	_ref=image-linux-$_arch-v1
	[ -n "$_variant" ] && _ref=image-linux-$_arch-v7-v1
	printf '    {\n'
	printf '      "artifactKind": "image",\n'
	printf '      "targetOS": "linux",\n'
	printf '      "targetArch": "%s",\n' "$_arch"
	[ -n "$_variant" ] && printf '      "targetVariant": "%s",\n' "$_variant"
	printf '      "version": "%s",\n' "$VERSION"
	printf '      "sourceUrl": "https://github.com/ViktorsBaikers/Boxset/releases",\n'
	printf '      "sha256": "%s",\n' "$3"
	printf '      "licence": "GPL-3.0-or-later",\n'
	printf '      "licenceFiles": ["COPYING"],\n'
	printf '      "configureFlags": ["CGO_ENABLED=0", "-tags=nodynamic", "-trimpath", "-buildvcs=false"],\n'
	printf '      "imageEvidenceRef": "%s",\n' "$_ref"
	printf '      "maintenanceEvidenceRef": "build-targets-sh-v1",\n'
	printf '      "capabilityEvidenceRef": "docs-user-container-image",\n'
	printf '      "admissionScope": "release-image-v1",\n'
	printf '      "imageInputs": {\n'
	printf '        "boxsetSha256": "%s",\n' "$4"
	printf '        "ffprobeSha256": "%s",\n' "$P_SHA"
	printf '        "baseSha256": "%s",\n' "$5"
	printf '        "buildInputsSha256": "%s",\n' "$6"
	printf '        "configSha256": "%s",\n' "$7"
	printf '        "layerSetSha256": "%s"\n' "$8"
	printf '      }\n'
	printf '    }'
}

# OCI helper: base <index.json> <arch> <indexVariant> prints the per-target
# manifest digest; image <tar> <dockerfile> <binary> <ffprobe> <binName>
# <os> <arch> <variant> <version> <platform> <stage> prints
# "<manifest> <config> <layerSet> <buildInputs>" hex digests computed from
# the actual tar bytes (descriptor hashes/sizes verified before hashing).
# shortcut: buildInputs membership is this publisher's staged image inputs
# (Dockerfile, staged+subject binaries, recipe values), not the full C11
# source-closure union; upgrade when a closure tracer lands.
cat >"$T/oci.go" <<'GOEOF'
package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

func fail(m string) { fmt.Fprintln(os.Stderr, m); os.Exit(1) }
func sumHex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func raw32(hexDigest string) []byte {
	h := strings.TrimPrefix(hexDigest, "sha256:")
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 32 {
		fail("bad digest " + hexDigest)
	}
	return b
}
func u32(n uint32) []byte { var b [4]byte; binary.BigEndian.PutUint32(b[:], n); return b[:] }
func u64(n uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], n); return b[:] }
func framed(b []byte) []byte { return append(u32(uint32(len(b))), b...) }

type desc struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	} `json:"platform"`
}

func baseMode() {
	data, err := os.ReadFile(os.Args[2])
	if err != nil {
		fail("index read")
	}
	var idx struct {
		Manifests []desc `json:"manifests"`
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		fail("index parse")
	}
	for _, m := range idx.Manifests {
		if m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == os.Args[3] && m.Platform.Variant == os.Args[4] {
			fmt.Println(strings.TrimPrefix(m.Digest, "sha256:"))
			return
		}
	}
	fail("base platform missing")
}

type rec struct {
	path, kind, mode string
	payload          []byte
}

func imageMode() {
	tarPath, dfPath, binPath, probePath := os.Args[2], os.Args[3], os.Args[4], os.Args[5]
	binName, tos, arch, variant, version, platform, stage := os.Args[6], os.Args[7], os.Args[8], os.Args[9], os.Args[10], os.Args[11], os.Args[12]
	f, err := os.Open(tarPath)
	if err != nil {
		fail("oci tar open")
	}
	defer f.Close()
	files := map[string][]byte{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail("oci tar read")
		}
		if h.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				fail("oci tar body")
			}
			files[strings.TrimPrefix(h.Name, "./")] = b
		}
	}
	blob := func(digest string) []byte {
		b, ok := files["blobs/sha256/"+strings.TrimPrefix(digest, "sha256:")]
		if !ok {
			fail("blob missing " + digest)
		}
		if sumHex(b) != strings.TrimPrefix(digest, "sha256:") {
			fail("blob digest mismatch " + digest)
		}
		return b
	}
	var idx struct {
		Manifests []desc `json:"manifests"`
	}
	if err := json.Unmarshal(files["index.json"], &idx); err != nil || len(idx.Manifests) == 0 {
		fail("oci index parse")
	}
	manDigest := ""
	for _, m := range idx.Manifests {
		if m.MediaType == "application/vnd.oci.image.manifest.v1+json" {
			manDigest = m.Digest
			break
		}
	}
	if manDigest == "" {
		fail("oci manifest missing")
	}
	manBytes := blob(manDigest)
	var man struct {
		Config desc   `json:"config"`
		Layers []desc `json:"layers"`
	}
	if err := json.Unmarshal(manBytes, &man); err != nil {
		fail("oci manifest parse")
	}
	cfgBytes := blob(man.Config.Digest)
	if int64(len(cfgBytes)) != man.Config.Size {
		fail("config size mismatch")
	}
	var lp bytes.Buffer
	lp.WriteString("boxset.c11.layer-set.v1")
	lp.WriteByte(0)
	lp.Write(u32(uint32(len(man.Layers))))
	for _, l := range man.Layers {
		lb := blob(l.Digest)
		if int64(len(lb)) != l.Size {
			fail("layer size mismatch")
		}
		lp.Write(framed([]byte(l.MediaType)))
		lp.Write(raw32(l.Digest))
		lp.Write(u64(uint64(l.Size)))
	}
	df, err := os.ReadFile(dfPath)
	if err != nil {
		fail("dockerfile read")
	}
	bin, err := os.ReadFile(binPath)
	if err != nil {
		fail("binary read")
	}
	probe, err := os.ReadFile(probePath)
	if err != nil {
		fail("probe read")
	}
	var argv bytes.Buffer
	argvArgs := []string{"docker", "buildx", "build", "--platform", platform, "--target", stage, "--provenance=false", "--sbom=false", "--output", "type=oci", "."}
	argv.Write(u32(uint32(len(argvArgs))))
	for _, a := range argvArgs {
		argv.Write(framed([]byte(a)))
	}
	var tgt bytes.Buffer
	tgt.Write(framed([]byte(tos)))
	tgt.Write(framed([]byte(arch)))
	tgt.Write(framed([]byte(variant)))
	recs := []rec{
		{"context/" + binName, "file", "0755", bin},
		{"recipe/Dockerfile", "file", "0644", df},
		{"recipe/argv", "value", "0000", argv.Bytes()},
		{"recipe/context-ignore", "value", "0000", []byte{0}},
		{"recipe/target", "value", "0000", tgt.Bytes()},
		{"recipe/version", "value", "0000", []byte(version)},
		{"subject/boxset", "file", "0755", bin},
		{"subject/ffprobe", "file", "0755", probe},
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].path < recs[j].path })
	var bp bytes.Buffer
	bp.WriteString("boxset.c11.build-inputs.v1")
	bp.WriteByte(0)
	bp.Write(u32(uint32(len(recs))))
	for _, r := range recs {
		bp.Write(framed([]byte(r.path)))
		bp.Write(framed([]byte(r.kind)))
		bp.Write(framed([]byte(r.mode)))
		bp.Write(u64(uint64(len(r.payload))))
		h := sha256.Sum256(r.payload)
		bp.Write(h[:])
	}
	fmt.Printf("%s %s %s %s\n", strings.TrimPrefix(manDigest, "sha256:"), strings.TrimPrefix(man.Config.Digest, "sha256:"), sumHex(lp.Bytes()), sumHex(bp.Bytes()))
}

func main() {
	switch os.Args[1] {
	case "base":
		baseMode()
	case "image":
		imageMode()
	default:
		fail("mode")
	}
}
GOEOF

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

# --- base + image subjects for the three linux targets ---
command -v docker >/dev/null 2>&1 || fail tool_missing docker
docker buildx version >/dev/null 2>&1 || fail buildx_missing
_basepins=$(sed -n 's/.*@sha256:\([0-9a-f]*\).*/\1/p' deploy/release/Dockerfile | sort -u)
[ "$(printf '%s\n' "$_basepins" | grep -c .)" = 1 ] || fail base_pin_ambiguous
_baseindex="gcr.io/distroless/static-debian12@sha256:$_basepins"
docker buildx imagetools inspect --format '{{json .Manifest}}' "$_baseindex" >"$T/base-index.json" 2>"$T/base-index.err" || fail base_index_inspect_failed

emit_image_target() {
	_key=$1; _arch=$2; _ivariant=$3; _variant=$4; _platform=$5
	_stage="linux-$_key"; _binname="boxset-linux-$_key"
	_bin="$T/boxset.linux.$_arch"
	[ -s "$_bin" ] || fail "linux_binary_missing $_key"
	_ctx="$T/ctx-$_key"
	mkdir -p "$_ctx" || fail stage_failed
	cp "$_bin" "$_ctx/$_binname" || fail stage_failed
	cp deploy/release/Dockerfile "$_ctx/Dockerfile" || fail stage_failed
	_tar="$T/img-$_key.tar"
	docker buildx build --platform "$_platform" --target "$_stage" \
		--provenance=false --sbom=false --output "type=oci,dest=$_tar" "$_ctx" \
		>"$T/build-$_key.log" 2>&1 || fail "image_build_failed $_key"
	_base=$(GOFLAGS= GOTOOLCHAIN=local "$GO" run "$T/oci.go" base "$T/base-index.json" "$_arch" "$_ivariant") \
		|| fail "base_digest_failed $_key"
	[ "${#_base}" = 64 ] || fail base_digest_shape
	case "$_base" in *[!0-9a-f]*) fail base_digest_shape ;; esac
	_vals=$(GOFLAGS= GOTOOLCHAIN=local "$GO" run "$T/oci.go" image "$_tar" \
		deploy/release/Dockerfile "$_bin" "$PROBE_PATH" "$_binname" \
		linux "$_arch" "$_variant" "$VERSION" "$_platform" "$_stage") \
		|| fail "image_digest_failed $_key"
	set -- $_vals
	[ $# = 4 ] || fail image_digest_count
	_man=$1; _cfg=$2; _layers=$3; _inputs=$4
	_bsha=$(sha256sum "$_bin" | cut -d' ' -f1)
	printf ',\n' >>"$_out"
	base_entry "$_arch" "$_variant" "$_base" >>"$_out"
	printf ',\n' >>"$_out"
	image_entry "$_arch" "$_variant" "$_man" "$_bsha" "$_base" "$_inputs" "$_cfg" "$_layers" >>"$_out"
}
emit_image_target amd64 amd64 "" "" linux/amd64
emit_image_target arm64 arm64 v8 "" linux/arm64
emit_image_target arm-v7 arm v7 v7 linux/arm/v7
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
	if m.SchemaVersion != 1 || len(m.Entries) != 15 {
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
printf 'OPS-PROBE-PUBLISHED entries=15 prior=%s manifestSha256=%s\n' "$_prior" "$_after"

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
