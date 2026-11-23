#!/bin/sh
# Benchstat admission proof, run inside the work image through scripts/dev-run.sh:
#   scripts/dev-run.sh -- sh scripts/s5-benchstat-test.sh
# It checks the installed tool against the exact x/perf identity (proxy ZIP
# SHA-256, module h1, compiled go-moremath closure and CGO_ENABLED=0) and
# exercises a complete ten-row comparison plus malformed and missing inputs.
# The pinned tool reports those diagnostics while still exiting zero, so exit
# status alone is never completeness. It then drives the S5 parser over
# manifest-only fixture copies: the amended policy admits the benchstat row, a
# malformed or short pseudo-version, the ZIP/h1 confusion, a report-only forged
# module h1 and a Dockerfile without (or with a commented-out) proxy ZIP
# verification are rejected, a missing row is unlisted, and both the previous
# policy and the dotted-only grammar for every other archive tool still reject.
# With benchstat off PATH the real-root control names the absent tool, exits 1
# and keeps the owner draft.
# `BENCHSTAT-ADMISSION-PASS` prints only when every control behaved and the
# product manifests are byte-unchanged.
set -u
set -f
LC_ALL=C
export LC_ALL

HERE=$(cd -- "$(dirname -- "$0")" && pwd -P)
REPO=$(cd -- "$HERE/.." && pwd -P)
S5=$HERE/s5-toolchain.sh
REPORT=$REPO/docs/spikes/s5-version-admission.md
DOCKERFILE=$REPO/deploy/dev/Dockerfile
VERSION=v0.0.0-20261009192801-be2c69fb417e
ZIP_SHA256=42b000aca577aab5c6c125216511bb253deb7f82c111f657386743959bbd8a0a
MOREMATH=v0.0.0-20210112150236-f10218a38794
MOREMATH_H1=xlwdaKcTNVW4PtpQb8aKA4Pjy0CdJHEqvFbAnvR5m2g=

fail() {
	printf 'BENCHSTAT-ADMISSION-FAIL %s\n' "$1"
	exit 1
}
ok() { printf 'BENCHSTAT-CONTROL %s ok\n' "$1"; }

for _f in "$S5" "$REPORT" "$DOCKERFILE" "$REPO/go.mod" "$REPO/go.sum" \
	"$REPO/web/package.json" "$REPO/web/bun.lock"; do
	[ -s "$_f" ] || fail "missing or empty $_f"
done
H1=$(sed -n 's/.*normalized module h1 `\([^`]*\)`.*/\1/p' "$REPORT")
[ -n "$H1" ] || fail "the report does not document the normalized module h1"

T=$(mktemp -d) || exit 125
trap 'rm -rf "$T"' EXIT
trap 'exit 125' HUP INT TERM

manifest_hashes() { (cd "$REPO" && sha256sum go.mod go.sum web/package.json web/bun.lock); }
BEFORE=$(manifest_hashes) || fail "cannot hash the product manifests"

# --- identity agreement: ADR-amended pin, Dockerfile input and report row ------------------
grep -Fxq "ARG BENCHSTAT_VERSION=$VERSION" "$DOCKERFILE" || fail "Dockerfile BENCHSTAT_VERSION is not $VERSION"
grep -Fxq "ARG BENCHSTAT_SHA256=$ZIP_SHA256" "$DOCKERFILE" || fail "Dockerfile BENCHSTAT_SHA256 is not the proxy ZIP SHA-256"
grep -Fxq "ARG BENCHSTAT_H1=$H1" "$DOCKERFILE" || fail "Dockerfile BENCHSTAT_H1 is not the module h1"
grep -Fq "| benchstat | $VERSION | $ZIP_SHA256 |" "$REPORT" || fail "report row does not pin benchstat $VERSION with the proxy ZIP SHA-256"
grep -Fq 'go install "golang.org/x/perf/cmd/benchstat@${BENCHSTAT_VERSION}"' "$DOCKERFILE" ||
	fail "Dockerfile does not install the pinned benchstat module"
if grep -Fq 'golang.org/x/perf' "$REPO/go.mod" "$REPO/go.sum"; then
	fail "the product module requires x/perf"
fi
ok "pins"

# --- installed tool: exact module, compiled closure, no cgo, no product module -------------
BIN=$(command -v benchstat 2>/dev/null) || fail "benchstat is not installed"
BINFO=$(go version -m "$BIN" 2>&1) || fail "go version -m failed for $BIN"
info_has() {
	printf '%s\n' "$BINFO" | grep -Fxq "$1" || fail "build info lacks: $1"
}
info_has "	path	golang.org/x/perf/cmd/benchstat"
info_has "	mod	golang.org/x/perf	$VERSION	h1:$H1"
info_has "	dep	github.com/aclements/go-moremath	$MOREMATH	h1:$MOREMATH_H1"
info_has "	build	CGO_ENABLED=0"
printf '%s\n' "$BINFO" | grep -Fq 'github.com/ViktorsBaikers/Boxset' && fail "benchstat links the product module"
ok "installed-identity"

# --- capability: complete rows, and diagnostics that exit zero -----------------------------
make_arm() {
	_file=$1
	_value=$2
	: >"$_file"
	_i=1
	while [ "$_i" -le 10 ]; do
		_j=0
		while [ "$_j" -lt 10 ]; do
			printf 'BenchmarkAdmission%d-4\t10\t%s ns/op\n' "$_i" "$_value" >>"$_file"
			_j=$((_j + 1))
		done
		_i=$((_i + 1))
	done
}
make_arm "$T/old.txt" 1000
make_arm "$T/new.txt" 1200
if benchstat "$T/old.txt" "$T/new.txt" >"$T/positive.out" 2>"$T/positive.err"; then
	pos_st=0
else
	pos_st=$?
fi
[ "$pos_st" = 0 ] || fail "positive comparison exited $pos_st: $(head -c 300 "$T/positive.err")"
[ -s "$T/positive.err" ] && fail "positive comparison wrote stderr: $(head -c 300 "$T/positive.err")"
pos_rows=$(grep -c '^Admission[0-9][0-9]*-4 ' "$T/positive.out")
[ "$pos_rows" = 10 ] || fail "positive comparison printed $pos_rows complete rows, want 10"
[ "$(grep -c '±' "$T/positive.out")" = 10 ] || fail "positive comparison rows do not each carry a confidence interval"
ok "positive rows=$pos_rows"

# A malformed measurement among valid rows is a warning, not a failure: stdout
# looks complete and the exit status is zero. The consumer must read stderr.
{ cat "$T/old.txt"; printf 'BenchmarkBad 10 xyz ns/op\n'; } >"$T/warn.txt"
if benchstat "$T/warn.txt" "$T/new.txt" >"$T/warn.out" 2>"$T/warn.err"; then
	warn_st=0
else
	warn_st=$?
fi
[ -s "$T/warn.out" ] || fail "warning control produced no comparison output"
[ -s "$T/warn.err" ] || fail "malformed row was not reported on stderr"
[ "$warn_st" = 0 ] || fail "pinned benchstat changed malformed-row status to $warn_st"
ok "malformed stderr=yes exit=0"

if benchstat "$T/absent.txt" >"$T/absent.out" 2>"$T/absent.err"; then
	miss_st=0
else
	miss_st=$?
fi
[ -s "$T/absent.err" ] || fail "missing input was not reported on stderr"
[ "$miss_st" = 0 ] || fail "pinned benchstat changed missing-input status to $miss_st"
ok "missing stderr=yes exit=0"

# --- S5 parser controls over manifest-only copies ------------------------------------------
mkfix() {
	_d=$1
	mkdir -p "$_d/deploy/dev" "$_d/docs/spikes" "$_d/web" || return 1
	cp "$DOCKERFILE" "$_d/deploy/dev/Dockerfile" &&
		cp "$REPORT" "$_d/docs/spikes/s5-version-admission.md" &&
		cp "$REPO/web/package.json" "$_d/web/package.json" &&
		cp "$REPO/web/bun.lock" "$_d/web/bun.lock" &&
		cp "$REPO/go.mod" "$_d/go.mod"
}
# admission SCRIPT ROOT OUT: success/failure of the manifest-only run.
admission() {
	sh "$1" --admission --root "$2" >"$3" 2>&1
}
blocked() { grep -Fq "ADMISSION-BLOCKED $1" "$2"; }
rows=$(grep -c '^| ADM-' "$REPORT")

mkfix "$T/fix-ok" || fail "cannot prepare the positive fixture"
admission "$S5" "$T/fix-ok" "$T/ok.out" || fail "the amended policy rejected the admission report: $(head -c 300 "$T/ok.out")"
grep -Fxq "S5-MANIFEST-ONLY-PASS blocked=0 unlisted=0 rows=$rows" "$T/ok.out" ||
	fail "positive admission did not print the expected manifest-only pass"
ok "policy-amended rows=$rows"

mkfix "$T/fix-version" || fail "cannot prepare the malformed-version fixture"
bad=${VERSION%-*}-deadbeefcafe
sed -i "s/$VERSION/$bad/g" "$T/fix-version/docs/spikes/s5-version-admission.md" "$T/fix-version/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-version" "$T/version.out"; then
	fail "a pseudo-version suffix that is not the commit prefix was admitted"
fi
blocked "ADM-008: source_mismatch" "$T/version.out" || fail "malformed pseudo-version was not rejected by the source check"
ok "malformed-pseudo-version rejected"

mkfix "$T/fix-short" || fail "cannot prepare the short-hex fixture"
short=v0.0.0-20261009192801-be2c69fb41
sed -i "s/$VERSION/$short/g" "$T/fix-short/docs/spikes/s5-version-admission.md" "$T/fix-short/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-short" "$T/short.out"; then
	fail "a short-hex pseudo-version was admitted"
fi
blocked "ADM-008: benchstat version $short is not an exact pseudo-version" "$T/short.out" ||
	fail "a short-hex pseudo-version was not rejected by the exact grammar"
ok "short-pseudo-version rejected"

mkfix "$T/fix-h1" || fail "cannot prepare the ZIP/h1 fixture"
sed -i "s/$ZIP_SHA256/$H1/g" "$T/fix-h1/docs/spikes/s5-version-admission.md" "$T/fix-h1/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-h1" "$T/h1.out"; then
	fail "the module h1 was admitted in place of the ZIP SHA-256"
fi
blocked "ADM-008: pin is not a lowercase SHA-256" "$T/h1.out" || fail "ZIP/h1 confusion was not rejected by the pin check"
ok "zip-versus-h1 rejected"

mkfix "$T/fix-arg-h1" || fail "cannot prepare the non-h1 fixture"
sed -i 's/^ARG BENCHSTAT_H1=.*/ARG BENCHSTAT_H1=not-a-module-h1/' "$T/fix-arg-h1/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-arg-h1" "$T/arg-h1.out"; then
	fail "a non-h1 ARG BENCHSTAT_H1 was admitted"
fi
blocked "ADM-008: Dockerfile BENCHSTAT_H1 is not a module h1: hash" "$T/arg-h1.out" ||
	fail "a non-h1 ARG BENCHSTAT_H1 was not rejected by the h1 grammar"
ok "non-h1-arg rejected"

mkfix "$T/fix-zip-h1" || fail "cannot prepare the reverse ZIP/h1 fixture"
sed -i "s/^ARG BENCHSTAT_H1=.*/ARG BENCHSTAT_H1=$ZIP_SHA256/" "$T/fix-zip-h1/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-zip-h1" "$T/zip-h1.out"; then
	fail "the 64-hex ZIP digest was admitted as the module h1"
fi
blocked "ADM-008: Dockerfile BENCHSTAT_H1 is not a module h1: hash" "$T/zip-h1.out" ||
	fail "the reverse ZIP/h1 confusion was not rejected by the h1 grammar"
ok "zip-in-h1 rejected"

# The report's documented h1 is the parser's reference, so a report-only edit
# that leaves ARG BENCHSTAT_H1 alone is rejected. A forgery that moves both the
# report and the ARG together is caught by the image build instead: the
# Dockerfile's `go version -m` line compares the installed module h1 with
# ARG BENCHSTAT_H1.
mkfix "$T/fix-report-h1" || fail "cannot prepare the report-h1 fixture"
forged_h1=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
sed -i "s|$H1|$forged_h1|" "$T/fix-report-h1/docs/spikes/s5-version-admission.md"
if admission "$S5" "$T/fix-report-h1" "$T/report-h1.out"; then
	fail "a report-only forged module h1 was admitted"
fi
blocked "ADM-008: Dockerfile BENCHSTAT_H1 is not the report's documented normalized module h1" "$T/report-h1.out" ||
	fail "the report-only forged h1 was not rejected by the report comparison"
ok "report-h1-forged rejected"

mkfix "$T/fix-missing" || fail "cannot prepare the missing-row fixture"
grep -v '^| ADM-008 |' "$T/fix-missing/docs/spikes/s5-version-admission.md" >"$T/report.missing" &&
	mv "$T/report.missing" "$T/fix-missing/docs/spikes/s5-version-admission.md" || fail "cannot remove the benchstat row"
if admission "$S5" "$T/fix-missing" "$T/missing.out"; then
	fail "an install without a benchstat archive row was admitted"
fi
grep -Fq 'ADMISSION-UNLISTED dockerfile 1 go install lines but 0 benchstat archive rows' "$T/missing.out" ||
	fail "missing benchstat row was not listed as unlisted"
ok "missing-row unlisted"

mkfix "$T/fix-zip-verify" || fail "cannot prepare the ZIP-verification fixture"
sed -i '/cut -d.*-f1.*BENCHSTAT_SHA256/d' "$T/fix-zip-verify/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-zip-verify" "$T/zip-verify.out"; then
	fail "a Dockerfile without the proxy ZIP verification was admitted"
fi
blocked "ADM-008: Dockerfile does not verify the proxy ZIP SHA-256" "$T/zip-verify.out" ||
	fail "the dropped proxy ZIP verification was not rejected by the named block"
ok "zip-verification-required"

mkfix "$T/fix-zip-comment" || fail "cannot prepare the commented-verification fixture"
sed -i 's|^    \[ "\$(sha256sum|    # [ "$(sha256sum|' "$T/fix-zip-comment/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-zip-comment" "$T/zip-comment.out"; then
	fail "a commented-out proxy ZIP verification was admitted"
fi
blocked "ADM-008: Dockerfile does not verify the proxy ZIP SHA-256" "$T/zip-comment.out" ||
	fail "the commented-out proxy ZIP verification was not rejected"
ok "zip-verification-comment rejected"

cp "$S5" "$T/s5-old-policy.sh" || fail "cannot copy the parser for the old-policy control"
sed -i 's/ | archive:benchstat//' "$T/s5-old-policy.sh"
[ "$(grep -c 'archive:benchstat' "$T/s5-old-policy.sh")" = 0 ] || fail "old-policy mutant kept the benchstat admission"
if admission "$T/s5-old-policy.sh" "$T/fix-ok" "$T/oldp.out"; then
	fail "the previous policy admitted benchstat"
fi
blocked "ADM-008: category_invalid direct-tool for archive benchstat" "$T/oldp.out" ||
	fail "the previous policy did not reject benchstat as category_invalid"
ok "old-policy rejected"

mkfix "$T/fix-sqlc" || fail "cannot prepare the dotted-grammar fixture"
sqlc_pseudo=v0.0.0-20260422000000-a95e91d70ad9
sed -i "s/1\.31\.1/$sqlc_pseudo/g" "$T/fix-sqlc/docs/spikes/s5-version-admission.md" "$T/fix-sqlc/deploy/dev/Dockerfile"
if admission "$S5" "$T/fix-sqlc" "$T/sqlc.out"; then
	fail "a non-benchstat archive row accepted a pseudo-version"
fi
blocked "ADM-007: archive version $sqlc_pseudo is not exact dotted" "$T/sqlc.out" ||
	fail "the dotted-only grammar did not reject a non-benchstat pseudo-version"
ok "other-tool-grammar rejected"

# Every remaining archive row keeps the dotted grammar: each of go, bun,
# golangci-lint and chrome-headless-shell rejects a pseudo-version on its own row.
for _spec in "ADM-003:1.27.2" "ADM-004:1.4.3" "ADM-005:2.14.0" "ADM-006:156.0.8078.4"; do
	_id=${_spec%%:*}
	_ver=${_spec#*:}
	_dir=$T/fix-$_id
	pseudo=v0.0.0-20260422000000-a95e91d70ad9
	mkfix "$_dir" || fail "cannot prepare the $_id dotted-grammar fixture"
	sed -i "s/$(printf '%s' "$_ver" | sed 's/\./\\./g')/$pseudo/g" "$_dir/docs/spikes/s5-version-admission.md" "$_dir/deploy/dev/Dockerfile"
	if admission "$S5" "$_dir" "$T/$_id.out"; then
		fail "$_id accepted a pseudo-version"
	fi
	blocked "$_id: archive version $pseudo is not exact dotted" "$T/$_id.out" ||
		fail "$_id did not reject a non-benchstat pseudo-version with the dotted grammar"
	ok "dotted-grammar-$_id rejected"
done

# Missing tool: with benchstat off PATH the real-root control names the absent
# tool, exits 1 and keeps the owner draft instead of aborting on the unset
# build-info variable.
mkdir "$T/nobenchstat" || fail "cannot stage the restricted PATH"
for _t in bun golangci-lint sqlc; do
	ln -s "$(command -v "$_t")" "$T/nobenchstat/$_t" || fail "cannot stage $_t for the missing-tool control"
done
nopath=$T/nobenchstat:/usr/local/go/bin:/usr/sbin:/usr/bin:/sbin:/bin
draft=$REPO/docs/spikes/issue-drafts/s5-admission.md
PATH=$nopath sh "$S5" --admission >"$T/nobin.out" 2>&1
nobin_st=$?
[ "$nobin_st" = 1 ] || fail "admission without benchstat exited $nobin_st, want 1"
blocked "benchstat: benchstat is not installed" "$T/nobin.out" ||
	fail "the absent benchstat was not named by its control"
grep -Fq 'ADMISSION-BLOCKED benchstat: benchstat is not installed' "$draft" ||
	fail "the missing-tool failure left no owner draft"
ok "missing-tool block exit=1 draft=yes"

AFTER=$(manifest_hashes) || fail "cannot re-hash the product manifests"
[ "$BEFORE" = "$AFTER" ] || fail "a control changed go.mod, go.sum, web/package.json or web/bun.lock"
ok "product-manifests unchanged"

printf 'BENCHSTAT-ADMISSION-PASS version=%s zip_sha256=%s h1=%s rows=10 malformed_stderr=yes missing_stderr=yes old_policy=rejected other_grammar=rejected zip_verification=required zip_comment=rejected report_h1=rejected missing_tool=exit-1 manifests=unchanged\n' \
	"$VERSION" "$ZIP_SHA256" "$H1"
exit 0
