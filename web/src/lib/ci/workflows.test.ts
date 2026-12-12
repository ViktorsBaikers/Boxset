// Host proof for the CI and edge workflows (AC-014, AC-015). The tests read the
// actual workflow YAML semantically, then execute the actual step bodies offline
// against isolated command and artifact fixtures. Nothing here contacts a
// registry, runs Docker, or pushes anything; the fixture credentials are
// synthetic literals, never live secrets. Hosted PRs gate no PROMPT section 8
// number: the shell initial-JS cap (AC-012) stays enforced by the dev-image host
// harness under the dated P-05 exception (DEC-015), not by a workflow step.
declare const Bun: {
	version: string;
	file(path: string): { text(): Promise<string> };
	YAML: { parse(text: string): unknown };
};
import { spawnSync } from 'node:child_process';
import { chmod, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterAll, expect, test } from 'vitest';

const REPO = '/src';
const CI_PATH = join(REPO, '.github/workflows/ci.yml');
const EDGE_PATH = join(REPO, '.github/workflows/edge.yml');

// Independently verified pins: GitHub API tag refs for the actions, and the
// upstream release checksums for cosign v3.1.4 / syft v1.57.2 / crane v0.22.1.
const CHECKOUT_SHA = '11bd71901bbe5b1630ceea73d27597364c9af683';
const UPLOAD_SHA = 'ea165f8d65b6e75b540449e92b4886f43607fa02';
const COSIGN_SHA = '424e2c97d0b45fd7a6b608a87f090f35633f4c23ece5f092d48bba11aaf4bbfa';
const SYFT_SHA = 'ad92bd3ec1b94a3df01d4d0aec199afa9c42b72e86da436ff5f837914d32706b';
const CRANE_SHA = '0ab7a1d6932a213aed964ce97666c3077fe691c8606413674a8b3e0b9ec4cda0';
// Observed from the local buildx builder image (moby/buildkit:buildx-stable-1).
const BUILDKIT_DIGEST = 'sha256:baf6138eb8c37644800c7c913fba051e840ebb9ba13eaf92d92ef9a1712d0b4c';
const DISTROLESS_DIGEST = 'sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab';

// The fixture OCI layout mirrors a real buildx export (probed against the
// pinned buildkit image): index.json is an outer wrapper whose single manifest
// descriptor names the image index blob, and that blob's sha256 is the build
// digest. The fixture digest is the real hash of the fixture inner index.
const FIXTURE_INNER_INDEX =
	'{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}\n';
const FIXTURE_DIGEST = 'sha256:' + createHash('sha256').update(FIXTURE_INNER_INDEX).digest('hex');
const DRIFT_DIGEST = 'sha256:' + 'cd'.repeat(32);
const FIXTURE_TOKEN = 'fixture-token-not-a-secret';
// Synthetic encrypted-key PEM assembled from fragments so no key-shaped
// literal appears in source; the fixture doubles only read its markers.
const FIXTURE_KEY = [
	'-----BEGIN ' + 'ENCRYPTED COSIGN ' + 'PRIVATE KEY-----',
	'Zml4dHVyZS1ub3QtYS1yZWFsLWtleQ==',
	'-----END ' + 'ENCRYPTED COSIGN ' + 'PRIVATE KEY-----'
].join('\n');
const FIXTURE_PASSWORD = 'fixture-password-not-a-secret';

// The eight release targets of scripts/build-targets.sh, named as AC-014 names
// them; linux/arm/v7 is the GOARM=7 arm build.
const EIGHT_TARGETS = [
	'linux/amd64',
	'linux/arm64',
	'linux/arm',
	'windows/amd64',
	'windows/arm64',
	'darwin/amd64',
	'freebsd/amd64',
	'freebsd/arm64'
];

const SEAM_BOUNDARIES = [
	'EDGE-REGISTRY-CREDENTIAL',
	'EDGE-SIGNING-IDENTITY',
	'EDGE-IMAGE-BUILD',
	'EDGE-SBOM',
	'EDGE-SIGN',
	'EDGE-VERIFY',
	'EDGE-PUSH-EXIT',
	'EDGE-PUSH-INTERRUPTED',
	'EDGE-ATTACH',
	'EDGE-RECONCILE',
	'EDGE-CLEANUP'
];

type Step = {
	name?: string;
	uses?: string;
	run?: string;
	with?: Record<string, unknown>;
	if?: string;
	'continue-on-error'?: boolean;
};
type Job = { 'runs-on'?: string; env?: Record<string, string>; steps?: Step[] };
type Workflow = {
	on?: unknown;
	permissions?: Record<string, string>;
	jobs?: Record<string, Job>;
};

function asRecord(value: unknown): Record<string, unknown> {
	return (value ?? {}) as Record<string, unknown>;
}

async function loadWorkflow(path: string): Promise<Workflow> {
	const doc = Bun.YAML.parse(await Bun.file(path).text());
	expect(typeof doc).toBe('object');
	return doc as Workflow;
}

function steps(wf: Workflow, job: string): Step[] {
	const list = wf.jobs?.[job]?.steps;
	expect(Array.isArray(list)).toBe(true);
	return list ?? [];
}

function stepNamed(wf: Workflow, job: string, name: string): Step {
	const step = steps(wf, job).find((s) => s.name === name);
	expect(step, `step ${name}`).toBeDefined();
	return step as Step;
}

// --- Semantic checks, reused against mutants so a planted defect goes red. ---

function checkActionPins(wf: Workflow, job: string): void {
	for (const step of steps(wf, job)) {
		if (step.uses === undefined) continue;
		const match = /^actions\/(checkout|upload-artifact)@([0-9a-f]{40})$/.exec(step.uses);
		expect(match, `pinned action: ${step.uses}`).not.toBeNull();
		const sha = match?.[2];
		if (step.uses.startsWith('actions/checkout@')) expect(sha).toBe(CHECKOUT_SHA);
		else expect(sha).toBe(UPLOAD_SHA);
	}
}

const CI_RECIPES: Record<string, string> = {
	lint: "scripts/dev-run.sh --timeout 1800 -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'",
	'test-go':
		"scripts/dev-run.sh --timeout 1800 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -p 1 -timeout 1770s ./...'",
	'test-race':
		"scripts/dev-run.sh --timeout 1800 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'",
	'test-web': 'scripts/dev-run.sh -- bun --cwd=web run test',
	'build-targets': 'scripts/dev-run.sh -- sh scripts/build-targets.sh',
	'series-key-exclusion':
		'scripts/dev-run.sh -- sh -euc \'test -z "${TVDB_PROJECT_KEY:-}"; CGO_ENABLED=0 go build -trimpath -tags=nodynamic -o /tmp/boxset-series-key-check ./cmd/boxset; test -s /tmp/boxset-series-key-check\''
};

function checkCiStructure(wf: Workflow): void {
	expect(asRecord(wf.on).pull_request).toBeDefined();
	expect(wf.permissions?.contents).toBe('read');
	const list = steps(wf, 'check');
	const runSteps = list.filter((s) => s.run !== undefined);
	expect(runSteps.map((s) => s.name)).toEqual([
		'lint',
		'test-go',
		'test-race',
		'test-web',
		'build-targets',
		'series-key-exclusion'
	]);
	for (const step of runSteps) {
		const body = step.run ?? '';
		// Every command executes inside the pinned dev image; the hosted runner
		// itself never runs a toolchain or a section 8 budget gate.
		expect(body.startsWith('scripts/dev-run.sh '), `${step.name} runs in the dev image`).toBe(true);
		expect(body).toBe(CI_RECIPES[step.name ?? '']);
		expect(body.includes('|| true')).toBe(false);
		expect(step['continue-on-error']).not.toBe(true);
	}
}

function checkEdgeStructure(wf: Workflow): void {
	const on = asRecord(asRecord(wf.on).push);
	expect(on.branches).toEqual(['main']);
	expect(wf.permissions?.contents).toBe('read');
	expect(wf.permissions?.packages).toBe('write');
	const job = wf.jobs?.publish;
	expect(job?.['runs-on']).toBe('ubuntu-latest');
	const env = job?.env ?? {};
	expect(env.EDGE_RETENTION_DIR).toContain('github.workspace');
	expect(JSON.stringify(env)).not.toContain('runner.temp');
	expect(env.BOXSET_GHCR_TOKEN).toBe('${{ secrets.BOXSET_GHCR_TOKEN }}');
	expect(env.BOXSET_COSIGN_PRIVATE_KEY).toBe('${{ secrets.BOXSET_COSIGN_PRIVATE_KEY }}');
	expect(env.COSIGN_PASSWORD).toBe('${{ secrets.BOXSET_COSIGN_PASSWORD }}');
	expect(env.TVDB_PROJECT_KEY).toBe('${{ secrets.TVDB_PROJECT_KEY }}');
	const list = steps(wf, 'publish');
	const index = (name: string): number => list.findIndex((s) => s.name === name);
	const order = [
		'credential-prerequisite',
		'signing-prerequisite',
		'series-key',
		'image-build',
		'sbom',
		'sign',
		'verify-binding',
		'push',
		'attach',
		'reconcile'
	];
	for (let i = 1; i < order.length; i++) {
		expect(index(order[i - 1]), `${order[i - 1]} before ${order[i]}`).toBeLessThan(index(order[i]));
	}
	const keyBody = stepNamed(wf, 'publish', 'series-key').run ?? '';
	expect(keyBody).toContain('TVDB_PROJECT_KEY');
	const imageBody = stepNamed(wf, 'publish', 'image-build').run ?? '';
	expect(imageBody).toContain('ARG TVDB_PROJECT_KEY');
	expect(imageBody).toContain('--build-arg TVDB_PROJECT_KEY=');
	expect(imageBody).toContain('-X main.tvdbProjectKey=${TVDB_PROJECT_KEY}');
	expect(imageBody).toContain('-trimpath');
	const pushAt = index('push');
	expect(pushAt).toBeGreaterThan(0);
	let uploadCount = 0;
	for (const step of list) {
		expect(step['continue-on-error']).not.toBe(true);
		if (step.if !== undefined) {
			expect(['always()', 'failure()', 'failure() || cancelled()']).toContain(step.if);
			if (step.if !== 'always()') expect(['revoke-tag', 'retain-revoke']).toContain(step.name);
		}
		if (step.uses === undefined || !step.uses.startsWith('actions/upload-artifact@')) continue;
		uploadCount++;
		const withMap = asRecord(step.with);
		const name = String(withMap.name ?? '');
		const path = String(withMap.path ?? '');
		expect(name).toMatch(
			/^m00b-edge-\$\{\{ github\.run_id \}\}-\$\{\{ github\.run_attempt \}\}-\d+$/
		);
		expect(path.startsWith('${{ env.EDGE_RETENTION_DIR }}/')).toBe(true);
		const seq = Number(/-(\d+)$/.exec(name)?.[1]);
		if (seq <= 8) {
			expect(list.indexOf(step), `upload ${name} before push`).toBeLessThan(pushAt);
		} else {
			expect(list.indexOf(step), `terminal upload ${name} after push`).toBeGreaterThan(pushAt);
		}
	}
	expect(uploadCount).toBe(13);
	const text = list.map((s) => s.run ?? '').join('\n');
	expect(text.includes('imagetools')).toBe(false);
	// The push uploads the retained OCI artifact verbatim; never a rebuild.
	expect(text).not.toContain('push=true');
	expect((text.match(/crane push/g) ?? []).length).toBe(1);
	const pushBody = stepNamed(wf, 'publish', 'push').run ?? '';
	expect(pushBody).toContain('image.oci.tar');
	expect(pushBody).not.toContain('buildx build');
	// The layout's single top-level descriptor is the signed image index;
	// --index would push buildx's outer wrapper with a different digest.
	expect(pushBody).not.toContain('--index');
	const signBody = stepNamed(wf, 'publish', 'sign').run ?? '';
	expect(signBody).toContain(
		'cosign signing-config create --out "$EDGE_SCRATCH/signing-config.json"'
	);
	expect(signBody).toContain('cosign sign --yes --upload=false');
	expect(signBody).toContain('cosign attest --yes --no-upload=true');
	expect(signBody).toContain('--signing-config "$EDGE_SCRATCH/signing-config.json"');
	const attachBody = stepNamed(wf, 'publish', 'attach').run ?? '';
	expect(attachBody).toContain('cosign attach signature --bundle "$EDGE_SCRATCH/sign.bundle.json"');
	expect(attachBody).toContain(
		'cosign attach attestation --attestation "$EDGE_SCRATCH/attest.bundle.json"'
	);
	const reconcileBody = stepNamed(wf, 'publish', 'reconcile').run ?? '';
	expect(reconcileBody).toContain('cosign public-key --key env://BOXSET_COSIGN_PRIVATE_KEY');
	expect(reconcileBody).toContain(
		'cosign verify --key "$EDGE_SCRATCH/cosign.pub" --insecure-ignore-tlog=true'
	);
	expect(reconcileBody).toContain(
		'cosign verify-attestation --key "$EDGE_SCRATCH/cosign.pub" --type spdxjson --insecure-ignore-tlog=true'
	);
	expect(reconcileBody).not.toContain('verify --key env://BOXSET_COSIGN_PRIVATE_KEY');
	const revokeBody = stepNamed(wf, 'publish', 'revoke-tag').run ?? '';
	expect(revokeBody).toContain('crane delete "$ref"');
	// INV-006: a cancelled run must revoke the just-pushed :edge tag too.
	for (const name of ['revoke-tag', 'retain-revoke']) {
		expect(stepNamed(wf, 'publish', name).if).toBe('failure() || cancelled()');
	}
	expect(text).toContain(CRANE_SHA);
	expect(text).toContain(BUILDKIT_DIGEST);
	for (const boundary of SEAM_BOUNDARIES) expect(text).toContain(boundary);
	expect(text).toContain('boundary collision');
	// Secrets enter only as GitHub Actions secret expressions, never literals.
	expect(text).not.toContain(FIXTURE_TOKEN);
}

// --- Offline fixture harness. ---

const roots: string[] = [];
afterAll(async () => {
	for (const root of roots) {
		spawnSync('chmod', ['-R', 'u+w', root]);
		await rm(root, { recursive: true, force: true });
	}
});

async function freshRoot(prefix: string): Promise<string> {
	const root = await mkdtemp(join(tmpdir(), prefix));
	roots.push(root);
	return root;
}

async function writeExec(path: string, body: string): Promise<void> {
	await writeFile(path, body);
	await chmod(path, 0o755);
}

function runBody(
	body: string,
	env: Record<string, string>,
	cwd: string
): { status: number | null; stdout: string; stderr: string } {
	const result = spawnSync('sh', ['-c', body], {
		cwd,
		env: { ...env, LC_ALL: 'C' },
		encoding: 'utf8',
		timeout: 20000
	});
	return { status: result.status, stdout: result.stdout ?? '', stderr: result.stderr ?? '' };
}

const REAL_PATH = process.env.PATH ?? '/usr/bin:/bin';

// The runner double parses the dev-run flags and execs the exact child argv;
// the recipe itself then runs against the fixture toolchain below.
const FIXTURE_DEV_RUN = String.raw`#!/bin/sh
set -u
while [ $# -gt 0 ]; do
  case "$1" in
    --timeout) shift 2;;
    --) shift; break;;
    *) shift;;
  esac
done
exec "$@"
`;

const FIXTURE_GO = String.raw`#!/bin/sh
set -u
printf 'go %s GOOS=%s GOARCH=%s GOARM=%s\n' "$*" "$GOOS" "$GOARCH" "$GOARM" >> "$FIXTURE_LOG"
case "$1" in
build)
  [ "$CGO_ENABLED" = 0 ] || exit 1
  [ "$FIXTURE_GO_BUILD_MODE" = ok ] || exit 1
  if [ "$FIXTURE_GO_FAIL_TARGET" = "$GOOS/$GOARCH" ]; then exit 1; fi
  printf '%s' "$*" | grep -q -- '-tags=nodynamic' || exit 1
  out=''; prev=''
  for a in "$@"; do
    if [ "$prev" = -o ]; then out=$a; fi
    prev=$a
  done
  case "$GOOS" in
    windows) printf 'MZ' > "$out";;
    darwin) printf '\317\372\355\376' > "$out";;
    *) printf '\177ELF' > "$out";;
  esac
  exit 0;;
version)
  printf 'build\tCGO_ENABLED=%s\n' "$FIXTURE_GO_CGO"
  printf 'build\t-tags=nodynamic\n'
  exit 0;;
vet)
  [ "$FIXTURE_GO_VET_MODE" = ok ] || exit 1
  exit 0;;
test)
  [ "$FIXTURE_GO_TEST_MODE" = ok ] || exit 1
  exit 0;;
esac
exit 0
`;

const FIXTURE_BUN = String.raw`#!/bin/sh
set -u
printf 'bun %s\n' "$*" >> "$FIXTURE_LOG"
mode=ok
case "$*" in
  *'run build'*) mode=$FIXTURE_BUN_BUILD_MODE;;
  *'run check:api'*) mode=$FIXTURE_BUN_CHECKAPI_MODE;;
  *'run check'*) mode=$FIXTURE_BUN_CHECK_MODE;;
  *'run test'*) mode=$FIXTURE_BUN_TEST_MODE;;
esac
if [ -n "$FIXTURE_SLOW_REPORT" ]; then printf '%s\n' "$FIXTURE_SLOW_REPORT"; fi
[ "$mode" = ok ] || exit 1
exit 0
`;

const FIXTURE_GOLANGCI = String.raw`#!/bin/sh
set -u
printf 'golangci-lint %s\n' "$*" >> "$FIXTURE_LOG"
[ "$FIXTURE_LINT_MODE" = ok ] || exit 1
exit 0
`;

type CiFixture = { root: string; repo: string; env: Record<string, string> };

async function setupCi(overrides: Record<string, string> = {}): Promise<CiFixture> {
	const root = await freshRoot('ci-workflows-');
	const repo = join(root, 'repo');
	const bin = join(root, 'bin');
	await mkdir(join(repo, 'scripts'), { recursive: true });
	await mkdir(bin, { recursive: true });
	await mkdir(join(repo, 'cmd/boxset'), { recursive: true });
	await writeFile(join(repo, 'go.mod'), 'module fixture\n\ngo 1.27\n');
	await writeExec(join(repo, 'scripts/dev-run.sh'), FIXTURE_DEV_RUN);
	await writeFile(
		join(repo, 'scripts/build-targets.sh'),
		await readFile(join(REPO, 'scripts/build-targets.sh'), 'utf8')
	);
	await chmod(join(repo, 'scripts/build-targets.sh'), 0o755);
	await writeExec(join(bin, 'go'), FIXTURE_GO);
	await writeExec(join(bin, 'bun'), FIXTURE_BUN);
	await writeExec(join(bin, 'golangci-lint'), FIXTURE_GOLANGCI);
	const env: Record<string, string> = {
		PATH: `${bin}:${REAL_PATH}`,
		HOME: root,
		FIXTURE_LOG: join(root, 'calls.log'),
		FIXTURE_GO_BUILD_MODE: 'ok',
		FIXTURE_GO_FAIL_TARGET: '',
		FIXTURE_GO_CGO: '0',
		FIXTURE_GO_VET_MODE: 'ok',
		FIXTURE_GO_TEST_MODE: 'ok',
		FIXTURE_BUN_BUILD_MODE: 'ok',
		FIXTURE_BUN_CHECK_MODE: 'ok',
		FIXTURE_BUN_CHECKAPI_MODE: 'ok',
		FIXTURE_BUN_TEST_MODE: 'ok',
		FIXTURE_LINT_MODE: 'ok',
		FIXTURE_SLOW_REPORT: '',
		GOOS: '',
		GOARCH: '',
		GOARM: '',
		...overrides
	};
	await writeFile(env.FIXTURE_LOG, '');
	return { root, repo, env };
}

async function runCiStep(
	fixture: CiFixture,
	wf: Workflow,
	name: string
): Promise<{ status: number | null; stdout: string; stderr: string }> {
	const body = stepNamed(wf, 'check', name).run ?? '';
	return runBody(body, fixture.env, fixture.repo);
}

// --- Edge fixtures: docker/syft/cosign/curl/sha256sum/jq boundary doubles. ---

const FIXTURE_DOCKER = String.raw`#!/bin/sh
set -u
printf 'docker %s\n' "$*" >> "$FIXTURE_LOG"
case "$1" in
login)
  [ "$FIXTURE_DOCKER_LOGIN" = ok ] || exit 1
  exit 0;;
buildx)
  if [ "$2" = create ]; then exit 0; fi
  meta=''; output=''
  shift 2
  while [ $# -gt 0 ]; do
    case "$1" in
      --metadata-file) meta=$2; shift 2;;
      --output) output=$2; shift 2;;
      *) shift;;
    esac
  done
  case "$FIXTURE_BUILD_MODE" in
    ok|driftindex|corruptblob|missingblob|multiindex)
      printf '{"containerimage.digest":"%s"}\n' "$FIXTURE_DIGEST" > "$meta"
      dest=$(printf '%s' "$output" | sed 's/.*dest=//')
      d=$(mktemp -d)
      hex=$(printf '%s' "$FIXTURE_DIGEST" | sed 's/^sha256://')
      printf '{"imageLayoutVersion":"1.0.0"}\n' > "$d/oci-layout"
      mkdir -p "$d/blobs/sha256"
      cp "$FIXTURE_RELEASE/inner-index.json" "$d/blobs/sha256/$hex"
      desc=$FIXTURE_DIGEST
      extra=''
      case "$FIXTURE_BUILD_MODE" in
        driftindex) desc=$FIXTURE_DRIFT_DIGEST;;
        corruptblob) printf 'corrupt' > "$d/blobs/sha256/$hex";;
        missingblob) rm "$d/blobs/sha256/$hex";;
        multiindex) extra=',{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"'"$FIXTURE_DRIFT_DIGEST"'","size":1}';;
      esac
      size=$(wc -c < "$FIXTURE_RELEASE/inner-index.json")
      printf '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":"application/vnd.oci.image.index.v1+json","digest":"%s","size":%s}%s]}\n' "$desc" "$size" "$extra" > "$d/index.json"
      tar -cf "$dest" -C "$d" oci-layout index.json blobs
      rm -rf "$d"
      exit 0;;
    fail) exit 1;;
    hostile) printf '}) hostile {\n' >&2; exit 42;;
    badmeta) printf '{"containerimage.digest":"sha256:not-hex"}\n' > "$meta"; exit 0;;
    nometa) exit 0;;
  esac
  exit 0;;
esac
exit 0
`;

// crane double models v0.22.1 push/delete against a fixture registry: push
// reads the OCI layout exactly as crane does (one top-level descriptor, its
// blob present) and prints the untagged repo@digest claim, as real crane
// v0.22.1 does; delete removes the tag. The
// registry keeps subject/tag markers so the cosign subject-existence contract
// (referrer upload needs the pushed subject) is testable offline.
const FIXTURE_CRANE = String.raw`#!/bin/sh
set -u
printf 'crane %s\n' "$*" >> "$FIXTURE_LOG"
case "$1" in
push)
  [ -f "$2/index.json" ] || exit 1
  n=$(jq '.manifests | length' "$2/index.json") || exit 1
  [ "$n" = 1 ] || exit 1
  desc=$(jq -er '.manifests[0].digest' "$2/index.json") || exit 1
  hex=$(printf '%s' "$desc" | sed 's/^sha256://')
  [ -f "$2/blobs/sha256/$hex" ] || exit 1
  case "$FIXTURE_PUSH_MODE" in
    ok|drift|nometa)
      claim=$desc
      if [ "$FIXTURE_PUSH_MODE" = drift ]; then claim=$FIXTURE_DRIFT_DIGEST; fi
      claimhex=$(printf '%s' "$claim" | sed 's/^sha256://')
      mkdir -p "$FIXTURE_REGISTRY/subjects" "$FIXTURE_REGISTRY/tags"
      : > "$FIXTURE_REGISTRY/subjects/$claimhex"
      printf '%s\n' "$claim" > "$FIXTURE_REGISTRY/tags/$(printf '%s' "$3" | tr '/:' '__')"
      if [ "$FIXTURE_PUSH_MODE" = nometa ]; then exit 0; fi
      printf '%s@%s\n' "$(printf '%s' "$3" | sed 's/:[^:]*$//')" "$claim"
      exit 0;;
    fail) exit 7;;
    timeout) sleep 30; exit 0;;
    signal) kill -9 $$;;
  esac
  exit 0;;
delete)
  case "$FIXTURE_DELETE_MODE" in
    ok) rm -f "$FIXTURE_REGISTRY/tags/$(printf '%s' "$2" | tr '/:' '__')"; exit 0;;
    fail) exit 1;;
  esac
  exit 0;;
esac
exit 0
`;

const FIXTURE_CURL = String.raw`#!/bin/sh
set -u
printf 'curl %s\n' "$*" >> "$FIXTURE_LOG"
dest=''; prev=''
for a in "$@"; do
  if [ "$prev" = -o ]; then dest=$a; fi
  prev=$a
done
[ "$FIXTURE_CURL_MODE" = ok ] || exit 1
case "$dest" in
  */cosign) cp "$FIXTURE_RELEASE/cosign" "$dest";;
  */syft.tar.gz) cp "$FIXTURE_RELEASE/syft.tar.gz" "$dest";;
  */crane.tar.gz) cp "$FIXTURE_RELEASE/crane.tar.gz" "$dest";;
  *) exit 1;;
esac
exit 0
`;

// Offline double for coreutils sha256sum -c: the real arithmetic runs on the
// GitHub runner; here the pin must equal the independently admitted checksum
// and the file must exist, and a refusal mode fails the install step closed.
const FIXTURE_SHA256SUM = String.raw`#!/bin/sh
set -u
if [ "$1" != -c ]; then exec /usr/bin/sha256sum "$@"; fi
line=$(cat)
pin=$(printf '%s' "$line" | sed 's/ .*//')
file=$(printf '%s' "$line" | sed 's/^[^ ]*  //')
[ -f "$file" ] || exit 1
case "$file" in
  */cosign) want=$FIXTURE_COSIGN_SHA;;
  */syft.tar.gz) want=$FIXTURE_SYFT_SHA;;
  */crane.tar.gz) want=$FIXTURE_CRANE_SHA;;
  *) exit 1;;
esac
[ "$FIXTURE_SHA_MODE" = ok ] || exit 1
[ "$pin" = "$want" ] || exit 1
printf '%s: OK\n' "$file"
exit 0
`;

// cosign double models the v3.1.4 contract: key loading (env:// resolved,
// encrypted keys need COSIGN_PASSWORD); the registry subject-existence rule —
// referrer upload (sign --upload=true, attest upload, attach) refuses a subject
// digest not pushed first, while --upload=false / --no-upload=true sign
// locally regardless; the explicit offline signing policy (--yes plus a
// --signing-config file, no implicit TUF fetch); and new-bundle verify, which
// reads the attached referrers and accepts key-only no-tlog bundles only with
// --insecure-ignore-tlog=true. sign --bundle writes a v0.3 DSSE bundle: the
// in-toto statement in dsseEnvelope.payload carries the subject digest and the
// cosign sign predicate type. attach signature --bundle accepts only that DSSE
// shape and refuses a messageSignature bundle, as v3.1.4 does.
const FIXTURE_COSIGN = String.raw`#!/bin/sh
set -u
printf 'cosign %s\n' "$*" >> "$FIXTURE_LOG"
cmd=$1
shift
sub=''
case "$cmd" in attach|signing-config) sub=$1; shift;; esac
bundle=''; ref=''; key=''; upload=true; no_upload=false; yes=false
signcfg=''; out=''; attfile=''; type=''; ignore_tlog=false
while [ $# -gt 0 ]; do
  case "$1" in
    --bundle) bundle=$2; shift 2;;
    --key) key=$2; shift 2;;
    --predicate) shift 2;;
    --type) type=$2; shift 2;;
    --upload=*) upload=$(printf '%s' "$1" | sed 's/^--upload=//'); shift;;
    --no-upload=*) no_upload=$(printf '%s' "$1" | sed 's/^--no-upload=//'); shift;;
    --insecure-ignore-tlog=*) ignore_tlog=$(printf '%s' "$1" | sed 's/^--insecure-ignore-tlog=//'); shift;;
    --signing-config) signcfg=$2; shift 2;;
    --out) out=$2; shift 2;;
    --attestation) attfile=$2; shift 2;;
    --yes|-y) yes=true; shift;;
    -*) shift;;
    *) ref=$1; shift;;
  esac
done
case "$key" in
  env://*) var=$(printf '%s' "$key" | sed 's/^env:\/\///'); val=$(printenv "$var" || true);;
  *) if [ -f "$key" ]; then val=$(cat "$key"); else val=$key; fi;;
esac
case "$cmd" in
sign|attest|public-key)
  case "$val" in
    *'PRIVATE KEY'*) ;;
    *) echo 'cosign: signing requires a private key PEM' >&2; exit 1;;
  esac
  case "$val" in
    *'ENCRYPTED'*) [ -n "$COSIGN_PASSWORD" ] || { echo 'cosign: password required' >&2; exit 1; };;
  esac
  ;;
verify|verify-attestation)
  case "$val" in
    *'PRIVATE KEY'*) echo 'cosign: verify refuses a private key PEM' >&2; exit 1;;
    *'PUBLIC KEY'*) ;;
    *) echo 'cosign: verify requires a public key PEM' >&2; exit 1;;
  esac
  ;;
esac
hex=$(printf '%s' "$ref" | sed 's/.*@//' | sed 's/^sha256://')
case "$cmd" in
signing-config)
  [ "$sub" = create ] || exit 1
  [ -n "$out" ] || exit 1
  printf '{"mediaType":"application/vnd.dev.sigstore.signingconfig.v0.2+json","rekorTlogConfig":{},"tsaConfig":{}}\n' > "$out"
  exit 0;;
sign)
  [ "$FIXTURE_COSIGN_MODE" = ok ] || exit 1
  [ "$yes" = true ] || { echo 'cosign: interactive confirmation not allowed' >&2; exit 1; }
  [ -n "$signcfg" ] && [ -f "$signcfg" ] || { echo 'cosign: explicit signing config required' >&2; exit 1; }
  if [ "$upload" != false ]; then
    [ -f "$FIXTURE_REGISTRY/subjects/$hex" ] || { echo 'cosign: subject not in registry (HEAD 404)' >&2; exit 1; }
  fi
  if [ "$FIXTURE_SIGN_BINDING" = legacy ]; then
    message_digest=$(FIXTURE_HEX="$hex" bun -e 'console.log(Buffer.from(process.env.FIXTURE_HEX,"hex").toString("base64"))')
    printf '{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{"publicKey":{"hint":"fixture"}},"messageSignature":{"messageDigest":{"algorithm":"SHA2_256","digest":"%s"},"signature":"Zml4dHVyZQ=="}}\n' "$message_digest" > "$bundle"
  else
    payload=$(FIXTURE_HEX="$hex" FIXTURE_PRED='https://sigstore.dev/cosign/sign/v1' bun -e 'const hex=process.env.FIXTURE_HEX;const stmt={"_type":"https://in-toto.io/Statement/v1",subject:[{digest:{sha256:hex}}],predicateType:process.env.FIXTURE_PRED,predicate:{}};console.log(Buffer.from(JSON.stringify(stmt)).toString("base64"))')
    printf '{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{"publicKey":{"hint":"fixture"}},"dsseEnvelope":{"payloadType":"application/vnd.in-toto+json","payload":"%s","signatures":[{"sig":"Zml4dHVyZQ=="}]}}\n' "$payload" > "$bundle"
  fi
  if [ "$upload" != false ]; then
    mkdir -p "$FIXTURE_REGISTRY/referrers"
    : > "$FIXTURE_REGISTRY/referrers/$hex.signature"
  fi
  exit 0;;
attest)
  [ "$FIXTURE_ATTEST_MODE" = ok ] || exit 1
  [ "$yes" = true ] || { echo 'cosign: interactive confirmation not allowed' >&2; exit 1; }
  [ -n "$signcfg" ] && [ -f "$signcfg" ] || { echo 'cosign: explicit signing config required' >&2; exit 1; }
  if [ "$no_upload" != true ]; then
    [ -f "$FIXTURE_REGISTRY/subjects/$hex" ] || { echo 'cosign: subject not in registry (HEAD 404)' >&2; exit 1; }
  fi
  if [ "$FIXTURE_ATTEST_BINDING" = drift ]; then hex=$(printf '%s' "$FIXTURE_DRIFT_DIGEST" | sed 's/^sha256://'); fi
  if [ -n "$bundle" ]; then
    if [ "$FIXTURE_ATTEST_BINDING" = legacy ]; then
      printf '{"base64Signature":"Zml4dHVyZQ==","cert":"fixture"}\n' > "$bundle"
    else
      pred='https://spdx.dev/Document'
      if [ "$FIXTURE_ATTEST_BINDING" = signpredicate ]; then pred='https://sigstore.dev/cosign/sign/v1'; fi
      payload=$(FIXTURE_HEX="$hex" FIXTURE_PRED="$pred" bun -e 'const hex=process.env.FIXTURE_HEX;const stmt={"_type":"https://in-toto.io/Statement/v1",subject:[{name:"fixture",digest:{sha256:hex}}],predicateType:process.env.FIXTURE_PRED,predicate:{}};console.log(Buffer.from(JSON.stringify(stmt)).toString("base64"))')
      printf '{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","dsseEnvelope":{"payloadType":"application/vnd.in-toto+json","payload":"%s","signatures":[{"sig":"Zml4dHVyZQ=="}]}}\n' "$payload" > "$bundle"
    fi
  fi
  if [ "$no_upload" != true ]; then
    mkdir -p "$FIXTURE_REGISTRY/referrers"
    : > "$FIXTURE_REGISTRY/referrers/$hex.attestation"
  fi
  exit 0;;
attach)
  [ "$FIXTURE_ATTACH_MODE" = ok ] || exit 1
  [ -f "$FIXTURE_REGISTRY/subjects/$hex" ] || { echo 'cosign: subject not in registry (HEAD 404)' >&2; exit 1; }
  mkdir -p "$FIXTURE_REGISTRY/referrers"
  case "$sub" in
    signature)
      [ -n "$bundle" ] && [ -f "$bundle" ] || exit 1
      grep -q messageSignature "$bundle" && exit 1
      grep -q dsseEnvelope "$bundle" || exit 1
      : > "$FIXTURE_REGISTRY/referrers/$hex.signature";;
    attestation)
      [ -n "$attfile" ] && [ -f "$attfile" ] || exit 1
      grep -q dsseEnvelope "$attfile" || exit 1
      : > "$FIXTURE_REGISTRY/referrers/$hex.attestation";;
    *) exit 1;;
  esac
  exit 0;;
public-key)
  [ "$FIXTURE_PUBLIC_KEY_MODE" = ok ] || exit 1
  printf '%s\n' '-----BEGIN PUBLIC KEY-----' 'Zml4dHVyZS1wdWJsaWMta2V5' '-----END PUBLIC KEY-----'
  exit 0;;
verify)
  [ "$FIXTURE_VERIFY_MODE" = ok ] || exit 1
  [ "$ignore_tlog" = true ] || { echo 'cosign: key-only bundle has no tlog entry' >&2; exit 1; }
  [ -f "$FIXTURE_REGISTRY/referrers/$hex.signature" ] || { echo 'cosign: no signature referrer' >&2; exit 1; }
  exit 0;;
verify-attestation)
  [ "$FIXTURE_ATTEST_VERIFY_MODE" = ok ] || exit 1
  [ "$type" = spdxjson ] || exit 1
  [ "$ignore_tlog" = true ] || { echo 'cosign: key-only bundle has no tlog entry' >&2; exit 1; }
  [ -f "$FIXTURE_REGISTRY/referrers/$hex.attestation" ] || { echo 'cosign: no attestation referrer' >&2; exit 1; }
  exit 0;;
esac
exit 0
`;

const FIXTURE_SYFT = String.raw`#!/bin/sh
set -u
printf 'syft %s\n' "$*" >> "$FIXTURE_LOG"
out=''; prev=''
for a in "$@"; do
  if [ "$prev" = -o ]; then out=$(printf '%s' "$a" | sed 's/^spdx-json=//'); fi
  prev=$a
done
case "$FIXTURE_SYFT_MODE" in
  ok) printf '{"artifacts":[{"name":"fixture","versionInfo":"1.0"}],"source":{"type":"oci-archive"}}\n' > "$out"; exit 0;;
  emptyartifacts) printf '{"artifacts":[],"source":{"type":"oci-archive"}}\n' > "$out"; exit 0;;
  fail) exit 1;;
  empty) : > "$out"; exit 0;;
  hostile) printf 'not json {{{' > "$out"; exit 0;;
esac
exit 0
`;

// Faithful double for the exact jq queries the workflow uses; an unknown query
// is refused so drift surfaces instead of silently passing.
const FIXTURE_JQ_JS = `
const args = process.argv.slice(2);
let raw = false, fail = false, query = '', file = '';
const named = {};
for (let i = 0; i < args.length; i++) {
  const a = args[i];
  if (a === '-er' || a === '-re') { raw = true; fail = true; }
  else if (a === '-e') { fail = true; }
  else if (a === '-r') { raw = true; }
  else if (a === '--arg') { named[args[i + 1]] = args[i + 2]; i += 2; }
  else if (a.startsWith('-')) { continue; }
  else if (query === '') { query = a; }
  else { file = a; }
}
const text = file ? await Bun.file(file).text() : await Bun.stdin.text();
const doc = JSON.parse(text);
let result;
switch (query) {
  case '."containerimage.digest"':
    result = doc['containerimage.digest'];
    break;
  case '(.artifacts | type) == "array" and (.artifacts | length) > 0 and (.source | type) == "object"':
    result = Array.isArray(doc.artifacts) && doc.artifacts.length > 0 && typeof doc.source === 'object' && doc.source !== null;
    break;
  case '.dsseEnvelope.payload':
    result = doc?.dsseEnvelope?.payload;
    break;
  case '.subject[0].digest.sha256':
    result = doc?.subject?.[0]?.digest?.sha256;
    break;
  case '.predicateType':
    result = doc?.predicateType;
    break;
  case '.boundary_id == $b and .schema == 1 and .state == $w':
    result = doc?.boundary_id === named.b && doc?.schema === 1 && doc?.state === named.w;
    break;
  case '.manifests | length':
    result = Array.isArray(doc?.manifests) ? doc.manifests.length : null;
    break;
  case '.manifests[0].digest':
    result = doc?.manifests?.[0]?.digest;
    break;
  case '.state':
    result = doc?.state;
    break;
  default:
    console.error('fixture jq: unknown query');
    process.exit(2);
}
if (typeof result === 'string') {
  console.log(raw ? result : JSON.stringify(result));
  process.exit(0);
}
if (typeof result === 'number') { console.log(String(result)); process.exit(0); }
if (result === true) { console.log('true'); process.exit(0); }
console.log('false');
process.exit(fail ? 1 : 0);
`;

type EdgeFixture = {
	root: string;
	repo: string;
	retention: string;
	scratch: string;
	durable: string;
	env: Record<string, string>;
};

async function setupEdge(overrides: Record<string, string> = {}): Promise<EdgeFixture> {
	const root = await freshRoot('edge-workflows-');
	const repo = join(root, 'repo');
	const bin = join(root, 'bin');
	const retention = join(root, 'retention');
	const scratch = join(root, 'scratch');
	const durable = join(root, 'durable');
	const release = join(root, 'release');
	const registry = join(root, 'registry');
	for (const dir of [repo, bin, retention, scratch, durable, release, registry]) {
		await mkdir(dir, { recursive: true });
	}
	await writeFile(join(release, 'inner-index.json'), FIXTURE_INNER_INDEX);
	await writeExec(join(bin, 'docker'), FIXTURE_DOCKER);
	await writeExec(join(bin, 'curl'), FIXTURE_CURL);
	await writeExec(join(bin, 'crane'), FIXTURE_CRANE);
	await writeExec(join(bin, 'sha256sum'), FIXTURE_SHA256SUM);
	await writeFile(join(bin, 'jq'), '#!/bin/sh\nexec bun "$FIXTURE_JQ_JS" "$@"\n');
	await chmod(join(bin, 'jq'), 0o755);
	await writeFile(join(root, 'fixture-jq.js'), FIXTURE_JQ_JS);
	await writeExec(join(release, 'cosign'), FIXTURE_COSIGN);
	await writeExec(join(release, 'syft'), FIXTURE_SYFT);
	const tar = spawnSync('tar', ['czf', join(release, 'syft.tar.gz'), '-C', release, 'syft'], {
		encoding: 'utf8'
	});
	expect(tar.status).toBe(0);
	await writeExec(join(release, 'crane'), FIXTURE_CRANE);
	const craneTar = spawnSync(
		'tar',
		['czf', join(release, 'crane.tar.gz'), '-C', release, 'crane'],
		{
			encoding: 'utf8'
		}
	);
	expect(craneTar.status).toBe(0);
	const env: Record<string, string> = {
		PATH: `${bin}:${REAL_PATH}`,
		HOME: root,
		FIXTURE_LOG: join(root, 'calls.log'),
		FIXTURE_RELEASE: release,
		FIXTURE_JQ_JS: join(root, 'fixture-jq.js'),
		FIXTURE_DIGEST,
		FIXTURE_DRIFT_DIGEST: DRIFT_DIGEST,
		FIXTURE_REGISTRY: registry,
		FIXTURE_COSIGN_SHA: COSIGN_SHA,
		FIXTURE_CRANE_SHA: CRANE_SHA,
		FIXTURE_SYFT_SHA: SYFT_SHA,
		FIXTURE_DOCKER_LOGIN: 'ok',
		FIXTURE_BUILD_MODE: 'ok',
		FIXTURE_PUSH_MODE: 'ok',
		FIXTURE_CURL_MODE: 'ok',
		FIXTURE_SHA_MODE: 'ok',
		FIXTURE_SYFT_MODE: 'ok',
		FIXTURE_PUBLIC_KEY_MODE: 'ok',
		FIXTURE_COSIGN_MODE: 'ok',
		FIXTURE_ATTEST_MODE: 'ok',
		FIXTURE_VERIFY_MODE: 'ok',
		FIXTURE_ATTEST_VERIFY_MODE: 'ok',
		FIXTURE_ATTACH_MODE: 'ok',
		FIXTURE_DELETE_MODE: 'ok',
		FIXTURE_SIGN_BINDING: 'ok',
		FIXTURE_ATTEST_BINDING: 'ok',
		EDGE_RETENTION_DIR: retention,
		EDGE_SCRATCH: scratch,
		EDGE_RUN_ID: '20000101000001',
		EDGE_RUN_ATTEMPT: '1',
		EDGE_COMMIT: '0123456789abcdef0123456789abcdef01234567',
		EDGE_PUSH_TIMEOUT_SECONDS: '5',
		GITHUB_REPOSITORY_OWNER: 'Fixture-Owner',
		GITHUB_ACTOR: 'fixture-actor',
		GITHUB_WORKSPACE: repo,
		GITHUB_PATH: join(root, 'github-path'),
		BOXSET_GHCR_TOKEN: FIXTURE_TOKEN,
		BOXSET_COSIGN_PRIVATE_KEY: FIXTURE_KEY,
		COSIGN_PASSWORD: FIXTURE_PASSWORD,
		TVDB_PROJECT_KEY: 'fixture-series-key-not-a-secret',
		...overrides
	};
	await writeFile(env.FIXTURE_LOG, '');
	await writeFile(env.GITHUB_PATH, '');
	return { root, repo, retention, scratch, durable, env };
}

type EdgeStepResult = {
	name: string;
	status: number | null;
	kind: 'run' | 'upload';
	stderr: string;
};

// Executes the workflow steps in order with GitHub Actions semantics: a failed
// step stops the job unless it is if: always() or if: failure(); an
// upload-artifact step durably copies the named record before any later step.
async function runEdgeSteps(
	fixture: EdgeFixture,
	wf: Workflow,
	stopAfter?: string,
	startAfter?: string,
	cancelAfter?: string
): Promise<{ results: EdgeStepResult[]; pushCount: number }> {
	const results: EdgeStepResult[] = [];
	let failed = false;
	let cancelled = false;
	let started = startAfter === undefined;
	for (const step of steps(wf, 'publish')) {
		const name = step.name ?? step.uses ?? 'unnamed';
		if (!started) {
			if (name === startAfter) started = true;
			continue;
		}
		const always = step.if === 'always()';
		const onFailure = step.if === 'failure()';
		const onFailureOrCancelled = step.if === 'failure() || cancelled()';
		// GitHub cancellation stops the job like a failure but only
		// failure-or-cancellation conditions run; a plain failure condition
		// never runs on cancellation alone.
		if (!always) {
			if (failed) {
				if (!onFailure && !onFailureOrCancelled) continue;
			} else if (cancelled) {
				if (!onFailureOrCancelled) continue;
			} else if (onFailure || onFailureOrCancelled) continue;
		}
		if (step.uses !== undefined && !step.uses.startsWith('actions/upload-artifact@')) {
			results.push({ name, status: 0, kind: 'upload', stderr: '' });
		} else if (step.uses !== undefined) {
			const withMap = asRecord(step.with);
			const nameExpr = String(withMap.name ?? '');
			const pathExpr = String(withMap.path ?? '');
			const concrete = (expr: string): string =>
				expr
					.replaceAll('${{ github.run_id }}', fixture.env.EDGE_RUN_ID)
					.replaceAll('${{ github.run_attempt }}', fixture.env.EDGE_RUN_ATTEMPT)
					.replaceAll('${{ env.EDGE_RETENTION_DIR }}', fixture.env.EDGE_RETENTION_DIR);
			const recordPath = concrete(pathExpr);
			let status = 0;
			try {
				const bytes = await readFile(recordPath);
				await writeFile(join(fixture.durable, concrete(nameExpr)), bytes);
			} catch {
				status = withMap['if-no-files-found'] === 'ignore' ? 0 : 1;
			}
			results.push({ name, status, kind: 'upload', stderr: '' });
			if (status !== 0) failed = true;
		} else {
			const result = runBody(step.run ?? '', fixture.env, fixture.repo);
			results.push({ name, status: result.status, kind: 'run', stderr: result.stderr });
			if (result.status !== 0) failed = true;
			// GITHUB_PATH: the install step prepends the pinned tool directory.
			const pathFile = await readFile(fixture.env.GITHUB_PATH, 'utf8');
			const extra = pathFile.split('\n').filter((line) => line.length > 0);
			if (extra.length > 0) {
				fixture.env.PATH = `${extra.join(':')}:${fixture.env.PATH}`;
				await writeFile(fixture.env.GITHUB_PATH, '');
			}
		}
		if (stopAfter !== undefined && name === stopAfter) break;
		if (cancelAfter !== undefined && name === cancelAfter) cancelled = true;
	}
	const log = await readFile(fixture.env.FIXTURE_LOG, 'utf8');
	const pushCount = log.split('\n').filter((line) => line.includes('crane push')).length;
	return { results, pushCount };
}

function resultOf(results: EdgeStepResult[], name: string): EdgeStepResult {
	const found = results.find((r) => r.name === name);
	expect(found, `step result ${name}`).toBeDefined();
	return found as EdgeStepResult;
}

async function readRecord(fixture: EdgeFixture, seq: number): Promise<Record<string, unknown>> {
	const path = join(
		fixture.retention,
		`m00b-edge-${fixture.env.EDGE_RUN_ID}-${fixture.env.EDGE_RUN_ATTEMPT}-${seq}.json`
	);
	return asRecord(JSON.parse(await readFile(path, 'utf8')));
}

function sha256(bytes: string): string {
	return createHash('sha256').update(bytes).digest('hex');
}

// --- AC-014: the PR workflow. ---

test('AC-014: both workflows pin every action by commit SHA', async () => {
	const ci = await loadWorkflow(CI_PATH);
	const edge = await loadWorkflow(EDGE_PATH);
	checkActionPins(ci, 'check');
	checkActionPins(edge, 'publish');
});

test('AC-014: PR structure runs lint, test and the eight targets in the dev image', async () => {
	checkCiStructure(await loadWorkflow(CI_PATH));
});

test('AC-014: the structural checks reject planted mutants', async () => {
	const ci = await loadWorkflow(CI_PATH);
	const withBudgetGate = structuredClone(ci);
	withBudgetGate.jobs?.check?.steps?.push({
		name: 'budget-gate',
		run: 'bun --cwd=web run frontend-budget --fail-on-regression'
	});
	expect(() => checkCiStructure(withBudgetGate)).toThrow();
	const withoutWebTests = structuredClone(ci);
	withoutWebTests.jobs!.check!.steps = withoutWebTests.jobs!.check!.steps!.filter(
		(s) => s.name !== 'test-web'
	);
	expect(() => checkCiStructure(withoutWebTests)).toThrow();
	const unpinned = structuredClone(ci);
	unpinned.jobs!.check!.steps![0].uses = 'actions/checkout@v4';
	expect(() => checkActionPins(unpinned, 'check')).toThrow();
});

test('GATE AC-014 eight-targets: the PR build step compiles all eight CGO_ENABLED=0 targets', async () => {
	const fixture = await setupCi();
	const ci = await loadWorkflow(CI_PATH);
	const result = await runCiStep(fixture, ci, 'build-targets');
	expect(result.status).toBe(0);
	for (const target of EIGHT_TARGETS) {
		expect(result.stdout).toContain(`build-targets: ${target} ok`);
	}
	expect(result.stdout).toContain('BUILD-TARGETS-PASS targets=8 cgo=0');
	const log = await readFile(fixture.env.FIXTURE_LOG, 'utf8');
	const armBuild = log.split('\n').find((line) => line.includes('GOOS=linux GOARCH=arm GOARM=7'));
	expect(armBuild).toBeDefined();
	console.log('GATE AC-014 eight-targets');
});

test('AC-014: a single failing target fails the PR build step', async () => {
	const fixture = await setupCi({ FIXTURE_GO_FAIL_TARGET: 'freebsd/arm64' });
	const result = await runCiStep(fixture, await loadWorkflow(CI_PATH), 'build-targets');
	expect(result.status).not.toBe(0);
	expect(result.stdout).not.toContain('BUILD-TARGETS-PASS');
	expect(result.stderr).toContain('build_failed freebsd/arm64');
});

test('AC-014: a CGO_ENABLED=1 binary fails the compile proof', async () => {
	const fixture = await setupCi({ FIXTURE_GO_CGO: '1' });
	const result = await runCiStep(fixture, await loadWorkflow(CI_PATH), 'build-targets');
	expect(result.status).not.toBe(0);
	expect(result.stderr).toContain('cgo_enabled');
	// The fixture build itself refuses a non-zero CGO environment, so the
	// metadata seam cannot mask an enabled-CGO build.
	const direct = await setupCi();
	const refused = runBody(
		'go build -trimpath -o ./fixture-bin ./cmd/boxset',
		{ ...direct.env, CGO_ENABLED: '1' },
		direct.repo
	);
	expect(refused.status).not.toBe(0);
});

test('AC-014: lint, go test, race and web test failures each fail their own step', async () => {
	const ci = await loadWorkflow(CI_PATH);
	const lint = await setupCi({ FIXTURE_LINT_MODE: 'fail' });
	expect((await runCiStep(lint, ci, 'lint')).status).not.toBe(0);
	const goTest = await setupCi({ FIXTURE_GO_TEST_MODE: 'fail' });
	expect((await runCiStep(goTest, ci, 'test-go')).status).not.toBe(0);
	const race = await setupCi({ FIXTURE_GO_TEST_MODE: 'fail' });
	expect((await runCiStep(race, ci, 'test-race')).status).not.toBe(0);
	const webTest = await setupCi({ FIXTURE_BUN_TEST_MODE: 'fail' });
	expect((await runCiStep(webTest, ci, 'test-web')).status).not.toBe(0);
});

test('DEC-015: a slow report-only section 8 value does not fail the PR steps', async () => {
	const fixture = await setupCi({
		FIXTURE_SLOW_REPORT: 'frontend-budget report-only LCP=9999ms CLS=0.99 INP=999ms'
	});
	const ci = await loadWorkflow(CI_PATH);
	for (const name of ['lint', 'test-go', 'test-race', 'test-web', 'build-targets']) {
		const result = await runCiStep(fixture, ci, name);
		expect(result.status, `${name} with slow report-only values`).toBe(0);
	}
	expect((await readFile(fixture.env.FIXTURE_LOG, 'utf8')).includes('run test')).toBe(true);
});

test('AC-012: the exception never bypasses the dev-image shell cap', async () => {
	const ci = await loadWorkflow(CI_PATH);
	const web = stepNamed(ci, 'check', 'test-web');
	// The web tests (which collect the budget host tests) stay inside the dev
	// image; no hosted-runner step claims or relaxes the 100000-byte shell cap.
	expect(web.run).toBe('scripts/dev-run.sh -- bun --cwd=web run test');
	const ciText = await readFile(CI_PATH, 'utf8');
	expect(ciText).not.toContain('GATE AC-012');
	expect(ciText).not.toContain('100000');
	const viteConfig = await readFile(join(REPO, 'web/vite.config.ts'), 'utf8');
	expect(viteConfig).toContain("include: ['src/**/*.test.ts', 'scripts/**/*.test.ts']");
});

// --- AC-015: the edge publish workflow. ---

test('AC-015: edge structure orders SBOM, signature and retention before the single push', async () => {
	checkEdgeStructure(await loadWorkflow(EDGE_PATH));
});

test('AC-015: the structural checks reject planted mutants', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const lateUpload = structuredClone(edge);
	const list = lateUpload.jobs!.publish!.steps!;
	const uploadAt = list.findIndex((s) => s.name === 'retain-verify');
	const pushAt = list.findIndex((s) => s.name === 'push');
	const [upload] = list.splice(uploadAt, 1);
	list.splice(pushAt, 0, upload);
	expect(() => checkEdgeStructure(lateUpload)).toThrow();
	const retag = structuredClone(edge);
	const pushStep = retag.jobs!.publish!.steps!.find((s) => s.name === 'reconcile');
	pushStep!.run += '\ndocker buildx imagetools create -t "$ref" "$ref@$pushed"\n';
	expect(() => checkEdgeStructure(retag)).toThrow();
	const swapped = structuredClone(edge);
	const swapList = swapped.jobs!.publish!.steps!;
	const sbomAt = swapList.findIndex((s) => s.name === 'sbom');
	const swapPushAt = swapList.findIndex((s) => s.name === 'push');
	[swapList[sbomAt], swapList[swapPushAt]] = [swapList[swapPushAt], swapList[sbomAt]];
	expect(() => checkEdgeStructure(swapped)).toThrow();
	const earlyAttach = structuredClone(edge);
	const attachList = earlyAttach.jobs!.publish!.steps!;
	const attachAt = attachList.findIndex((s) => s.name === 'attach');
	const attachPushAt = attachList.findIndex((s) => s.name === 'push');
	const [attachStep] = attachList.splice(attachAt, 1);
	attachList.splice(attachPushAt, 0, attachStep);
	expect(() => checkEdgeStructure(earlyAttach)).toThrow();
	const uploadSign = structuredClone(edge);
	const uploadSignStep = uploadSign.jobs!.publish!.steps!.find((s) => s.name === 'sign');
	uploadSignStep!.run = (uploadSignStep!.run ?? '').replace('--upload=false', '--upload=true');
	expect(() => checkEdgeStructure(uploadSign)).toThrow();
});

test('AC-015: the edge image reuses the admitted dev-image toolchain pins', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const body = stepNamed(edge, 'publish', 'image-build').run ?? '';
	const devDockerfile = await readFile(join(REPO, 'deploy/dev/Dockerfile'), 'utf8');
	const goSha = /ARG GO_SHA256=([0-9a-f]{64})/.exec(devDockerfile)?.[1];
	const bunSha = /ARG BUN_SHA256=([0-9a-f]{64})/.exec(devDockerfile)?.[1];
	const debian = /FROM (debian:trixie-slim@sha256:[0-9a-f]{64}) AS base/.exec(devDockerfile)?.[1];
	const snapshot = /ARG DEBIAN_SNAPSHOT=(\S+)/.exec(devDockerfile)?.[1];
	expect(goSha).toBeDefined();
	expect(bunSha).toBeDefined();
	expect(debian).toBeDefined();
	expect(snapshot).toBeDefined();
	expect(body).toContain(`--checksum=sha256:${goSha}`);
	expect(body).toContain(`--checksum=sha256:${bunSha}`);
	expect(body).toContain(debian as string);
	expect(body).toContain(`FROM gcr.io/distroless/static-debian12@${DISTROLESS_DIGEST}`);
	expect(body).toContain('--platform linux/amd64,linux/arm64,linux/arm/v7');
	expect(body).toContain('CGO_ENABLED=0');
	expect(body).toContain('bun --cwd=web install --frozen-lockfile');
	// The apt pins resolve against the same frozen snapshot as the dev image.
	expect(body).toContain(`ARG DEBIAN_SNAPSHOT=${snapshot}`);
	expect(body).toContain('snapshot.debian.org/archive/debian/${DEBIAN_SNAPSHOT}');
	expect(body).toContain(`--driver-opt image=moby/buildkit@${BUILDKIT_DIGEST}`);
	const install = stepNamed(edge, 'publish', 'install-publish-tools').run ?? '';
	expect(install).toContain('releases/download/v0.22.1/go-containerregistry_Linux_x86_64.tar.gz');
	expect(install).toContain(CRANE_SHA);
});

test('GATE AC-015 fail-closed: missing credential or artifact fails before any push', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const noToken = await setupEdge({ BOXSET_GHCR_TOKEN: '' });
	const tokenRun = await runEdgeSteps(noToken, edge);
	expect(resultOf(tokenRun.results, 'credential-prerequisite').status).not.toBe(0);
	expect(tokenRun.pushCount).toBe(0);
	expect((await readRecord(noToken, 1)).state).toBe('not-started');
	expect((await readRecord(noToken, 1)).reason).toBe('credential_missing');
	expect(await readFile(noToken.env.FIXTURE_LOG, 'utf8')).not.toContain('docker login');
	expect(await readFile(noToken.env.FIXTURE_LOG, 'utf8')).not.toContain('crane delete');
	expect((await readRecord(noToken, 12)).reason).toBe('nothing_pushed');

	const noSeriesKey = await setupEdge({ TVDB_PROJECT_KEY: '' });
	const keyRun = await runEdgeSteps(noSeriesKey, edge);
	expect(resultOf(keyRun.results, 'series-key').status).not.toBe(0);
	expect(keyRun.pushCount).toBe(0);
	expect(await readFile(noSeriesKey.env.FIXTURE_LOG, 'utf8')).not.toContain(
		'-X main.tvdbProjectKey'
	);

	const noSbom = await setupEdge({ FIXTURE_SYFT_MODE: 'fail' });
	const sbomRun = await runEdgeSteps(noSbom, edge);
	expect(resultOf(sbomRun.results, 'sbom').status).not.toBe(0);
	expect(sbomRun.pushCount).toBe(0);
	expect((await readRecord(noSbom, 4)).state).toBe('failed');
	console.log('GATE AC-015 fail-closed');
});

test('AC-015: the happy path publishes once with every record retained and uploaded', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	const { results, pushCount } = await runEdgeSteps(fixture, edge, 'retain-reconcile');
	for (const result of results) expect(result.status, result.name).toBe(0);
	expect(pushCount).toBe(1);
	const expected: Array<[number, string, string]> = [
		[1, 'EDGE-REGISTRY-CREDENTIAL', 'succeeded'],
		[2, 'EDGE-SIGNING-IDENTITY', 'succeeded'],
		[3, 'EDGE-IMAGE-BUILD', 'succeeded'],
		[4, 'EDGE-SBOM', 'succeeded'],
		[5, 'EDGE-SIGN', 'in-flight'],
		[6, 'EDGE-SIGN', 'succeeded'],
		[7, 'EDGE-VERIFY', 'succeeded'],
		[8, 'EDGE-PUSH-EXIT', 'in-flight'],
		[9, 'EDGE-PUSH-EXIT', 'succeeded'],
		[10, 'EDGE-ATTACH', 'succeeded'],
		[11, 'EDGE-RECONCILE', 'succeeded']
	];
	for (const [seq, boundary, state] of expected) {
		const record = await readRecord(fixture, seq);
		expect(record.schema).toBe(1);
		expect(record.boundary_id).toBe(boundary);
		expect(record.state).toBe(state);
		expect(record.image).toBe(seq >= 3 ? FIXTURE_DIGEST : '');
		// No credential material ever enters a retained record.
		const bytes = JSON.stringify(record);
		expect(bytes).not.toContain(FIXTURE_TOKEN);
		expect(bytes).not.toContain(FIXTURE_KEY);
		expect(bytes).not.toContain(FIXTURE_PASSWORD);
	}
	// Every pre-push record reached the durable artifact store before the push.
	const durableFiles = spawnSync('ls', [fixture.durable], { encoding: 'utf8' }).stdout;
	for (const seq of [1, 2, 3, 4, 5, 6, 7, 8]) {
		expect(durableFiles).toContain(`m00b-edge-${fixture.env.EDGE_RUN_ID}-1-${seq}`);
	}
	const log = await readFile(fixture.env.FIXTURE_LOG, 'utf8');
	expect(log).toContain('cosign sign');
	expect(log).toContain('cosign attest');
	// Corrected ordering: local sign before the push, referrer attach after.
	expect(log.indexOf('cosign sign --yes')).toBeLessThan(log.indexOf('crane push'));
	expect(log.indexOf('crane push')).toBeLessThan(log.indexOf('cosign attach signature'));
	expect(log.indexOf('cosign attach signature')).toBeLessThan(log.indexOf('cosign verify'));
	// crane v0.22.1 prints the untagged repo@digest claim; the push-digest
	// file is that stdout, captured verbatim by the push step.
	const pushClaim = await readFile(join(fixture.scratch, 'push-digest'), 'utf8');
	expect(pushClaim.trim()).toBe(`ghcr.io/fixture-owner/boxset@${FIXTURE_DIGEST}`);
	// Verbatim push: exactly one image build, and the push uploads the retained
	// OCI artifact — never a rebuild that could drift from the signed digest.
	expect(log.split('\n').filter((line) => line.includes('docker buildx build')).length).toBe(1);
	const pushLine = log.split('\n').find((line) => line.includes('crane push'));
	expect(pushLine).not.toContain('--index');
	expect(pushLine).toContain('oci-layout');
	expect(pushLine).toContain('ghcr.io/fixture-owner/boxset:edge');
	// The registry claim exists: the :edge tag points at the signed digest and
	// both referrers are attached to the pushed subject.
	const registry = fixture.env.FIXTURE_REGISTRY;
	const tag = await readFile(join(registry, 'tags', 'ghcr.io_fixture-owner_boxset_edge'), 'utf8');
	expect(tag.trim()).toBe(FIXTURE_DIGEST);
	const hex = FIXTURE_DIGEST.slice('sha256:'.length);
	const referrers = spawnSync('ls', [join(registry, 'referrers')], { encoding: 'utf8' }).stdout;
	expect(referrers).toContain(`${hex}.signature`);
	expect(referrers).toContain(`${hex}.attestation`);
	// Independent oracle: sign --bundle writes the v0.3 DSSE sign bundle whose
	// statement carries the subject digest; the attestation carries the SPDX
	// statement and is the only bundle the SBOM binding reads.
	const bundle = asRecord(
		JSON.parse(await readFile(join(fixture.scratch, 'sign.bundle.json'), 'utf8'))
	);
	expect(asRecord(bundle.verificationMaterial).publicKey).toBeDefined();
	expect(bundle.messageSignature).toBeUndefined();
	const signStatement = asRecord(
		JSON.parse(
			Buffer.from(String(asRecord(bundle.dsseEnvelope).payload), 'base64').toString('utf8')
		)
	);
	expect(signStatement.predicateType).toBe('https://sigstore.dev/cosign/sign/v1');
	const signSubjects = signStatement.subject as Array<Record<string, unknown>>;
	expect(asRecord(signSubjects[0].digest).sha256).toBe(FIXTURE_DIGEST.slice('sha256:'.length));
	const attestBundle = asRecord(
		JSON.parse(await readFile(join(fixture.scratch, 'attest.bundle.json'), 'utf8'))
	);
	const attestStatement = asRecord(
		JSON.parse(
			Buffer.from(String(asRecord(attestBundle.dsseEnvelope).payload), 'base64').toString('utf8')
		)
	);
	expect(attestStatement.predicateType).toBe('https://spdx.dev/Document');
	const attestSubjects = attestStatement.subject as Array<Record<string, unknown>>;
	expect(asRecord(attestSubjects[0].digest).sha256).toBe(FIXTURE_DIGEST.slice('sha256:'.length));
	const cleanup = stepNamed(edge, 'publish', 'cleanup');
	expect(runBody(cleanup.run ?? '', fixture.env, fixture.repo).status).toBe(0);
});

test('EDGE-004: an invalid registry credential fails closed before the build', async () => {
	const fixture = await setupEdge({ FIXTURE_DOCKER_LOGIN: 'fail' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'credential-prerequisite').status).not.toBe(0);
	expect(results.find((r) => r.name === 'image-build')).toBeUndefined();
	expect(pushCount).toBe(0);
	expect((await readRecord(fixture, 1)).reason).toBe('credential_rejected');
});

test('EDGE-004: a missing signing identity or password fails closed', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const noKey = await setupEdge({ BOXSET_COSIGN_PRIVATE_KEY: '' });
	const keyRun = await runEdgeSteps(noKey, edge);
	expect(resultOf(keyRun.results, 'signing-prerequisite').status).not.toBe(0);
	expect(keyRun.pushCount).toBe(0);
	expect((await readRecord(noKey, 2)).reason).toBe('signing_identity_missing');
	const noPassword = await setupEdge({ COSIGN_PASSWORD: '' });
	const passwordRun = await runEdgeSteps(noPassword, edge);
	expect(resultOf(passwordRun.results, 'signing-prerequisite').status).not.toBe(0);
	expect(passwordRun.pushCount).toBe(0);
});

test('AC-015: a checksum refusal fails the tool install before any build', async () => {
	const fixture = await setupEdge({ FIXTURE_SHA_MODE: 'fail' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'install-publish-tools').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).not.toContain('docker buildx build');
});

test('AC-015: build failures, hostile output and malformed digests fail closed', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	for (const [mode, reason] of [
		['fail', 'build_failed'],
		['hostile', 'build_failed'],
		['badmeta', 'digest_malformed'],
		['nometa', 'digest_missing']
	] as Array<[string, string]>) {
		const fixture = await setupEdge({ FIXTURE_BUILD_MODE: mode });
		const { results, pushCount } = await runEdgeSteps(fixture, edge);
		expect(resultOf(results, 'image-build').status, mode).not.toBe(0);
		expect(pushCount, mode).toBe(0);
		expect((await readRecord(fixture, 3)).reason, mode).toBe(reason);
	}
});

test('AC-015: an empty or hostile SBOM fails validation before signing', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	for (const mode of ['empty', 'hostile', 'emptyartifacts']) {
		const fixture = await setupEdge({ FIXTURE_SYFT_MODE: mode });
		const { results, pushCount } = await runEdgeSteps(fixture, edge);
		expect(resultOf(results, 'sbom').status, mode).not.toBe(0);
		expect(pushCount, mode).toBe(0);
		expect((await readRecord(fixture, 4)).reason, mode).toBe('sbom_invalid');
		expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).not.toContain('cosign sign');
	}
});

test('AC-015: signature or attestation failure stays unknown and never pushes', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const signFail = await setupEdge({ FIXTURE_COSIGN_MODE: 'fail' });
	const signRun = await runEdgeSteps(signFail, edge);
	expect(resultOf(signRun.results, 'sign').status).not.toBe(0);
	expect(signRun.pushCount).toBe(0);
	expect((await readRecord(signFail, 6)).state).toBe('unknown');
	expect((await readRecord(signFail, 6)).reason).toBe('sign_failed');
	const attestFail = await setupEdge({ FIXTURE_ATTEST_MODE: 'fail' });
	const attestRun = await runEdgeSteps(attestFail, edge);
	expect(resultOf(attestRun.results, 'sign').status).not.toBe(0);
	expect(attestRun.pushCount).toBe(0);
	expect((await readRecord(attestFail, 6)).reason).toBe('attest_failed');
});

test('AC-015: an attestation bound to another digest is rejected before push', async () => {
	const fixture = await setupEdge({ FIXTURE_ATTEST_BINDING: 'drift' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'verify-binding').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect((await readRecord(fixture, 7)).reason).toBe('binding_mismatch');
});

test('AC-015: a signature-only bundle without a statement still binds through the attestation', async () => {
	const fixture = await setupEdge({ FIXTURE_SIGN_BINDING: 'legacy' });
	const { results } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH), 'verify-binding');
	expect(resultOf(results, 'verify-binding').status).toBe(0);
	expect((await readRecord(fixture, 7)).state).toBe('succeeded');
});

test('AC-015: attach refuses a legacy messageSignature sign bundle and revokes the tag', async () => {
	const fixture = await setupEdge({ FIXTURE_SIGN_BINDING: 'legacy' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(pushCount).toBe(1);
	expect(resultOf(results, 'attach').status).not.toBe(0);
	expect((await readRecord(fixture, 10)).reason).toBe('attach_signature_failed');
	expect((await readRecord(fixture, 12)).reason).toBe('tag_revoked');
});

test('AC-015: a sign-shaped DSSE statement cannot satisfy the SBOM binding', async () => {
	const fixture = await setupEdge({ FIXTURE_ATTEST_BINDING: 'signpredicate' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'verify-binding').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect((await readRecord(fixture, 7)).reason).toBe('binding_malformed');
});

test('AC-015: a missing artifact at the binding seam fails before push', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge, 'retain-sbom');
	await rm(join(fixture.scratch, 'sbom.spdx.json'));
	const { results, pushCount } = await runEdgeSteps(fixture, edge, undefined, 'retain-sbom');
	expect(resultOf(results, 'verify-binding').status).not.toBe(0);
	expect(pushCount).toBe(0);
});

test('AC-015: the collision mutant aliasing the signature seam to EDGE-SBOM is refused', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	// At the emit seam itself: record.sh refuses the aliased boundary.
	await runEdgeSteps(fixture, edge, 'retention-init');
	const aliased = runBody(
		`sh "$EDGE_RETENTION_DIR/record.sh" 6 EDGE-SBOM unknown 1 collision`,
		fixture.env,
		fixture.repo
	);
	expect(aliased.status).not.toBe(0);
	expect(aliased.stderr).toContain('boundary collision');
	// And at the push seam: with records 1-8 all present, a tampered record 6
	// identity stops the push on the boundary comparison itself, not on a
	// missing record.
	await runEdgeSteps(fixture, edge, 'retain-push-in-flight', 'retention-init');
	const recordPath = join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-6.json`);
	const record = JSON.parse(await readFile(recordPath, 'utf8')) as Record<string, unknown>;
	record.boundary_id = 'EDGE-SBOM';
	await writeFile(recordPath, JSON.stringify(record));
	const { results, pushCount } = await runEdgeSteps(
		fixture,
		edge,
		undefined,
		'retain-push-in-flight'
	);
	const push = resultOf(results, 'push');
	expect(push.status).not.toBe(0);
	expect(push.stderr).toContain('retained record 6');
	expect(pushCount).toBe(0);
});

test('AC-015: push nonzero, timeout and signal each stay unknown without a claim', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const fail = await setupEdge({ FIXTURE_PUSH_MODE: 'fail' });
	const failRun = await runEdgeSteps(fail, edge);
	expect(resultOf(failRun.results, 'push').status).not.toBe(0);
	expect((await readRecord(fail, 9)).boundary_id).toBe('EDGE-PUSH-EXIT');
	expect((await readRecord(fail, 9)).state).toBe('unknown');
	expect((await readRecord(fail, 9)).exit).toBe(7);

	const timeout = await setupEdge({ FIXTURE_PUSH_MODE: 'timeout', EDGE_PUSH_TIMEOUT_SECONDS: '1' });
	const timeoutRun = await runEdgeSteps(timeout, edge);
	expect(resultOf(timeoutRun.results, 'push').status).not.toBe(0);
	expect((await readRecord(timeout, 9)).boundary_id).toBe('EDGE-PUSH-INTERRUPTED');
	expect((await readRecord(timeout, 9)).state).toBe('unknown');

	const signal = await setupEdge({ FIXTURE_PUSH_MODE: 'signal' });
	const signalRun = await runEdgeSteps(signal, edge);
	expect(resultOf(signalRun.results, 'push').status).not.toBe(0);
	expect((await readRecord(signal, 9)).state).toBe('unknown');
	expect((await readRecord(signal, 9)).exit).toBe(137);
	// A push that never claimed the tag is never deleted on speculation.
	for (const f of [fail, timeout, signal]) {
		expect((await readRecord(f, 12)).reason).toBe('nothing_pushed');
		expect(await readFile(f.env.FIXTURE_LOG, 'utf8')).not.toContain('crane delete');
	}
});

test('AC-015: post-push failures stay unknown, never retag, and revoke the :edge tag', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const tagGone = async (f: EdgeFixture): Promise<boolean> =>
		!(await readFile(
			join(f.env.FIXTURE_REGISTRY, 'tags', 'ghcr.io_fixture-owner_boxset_edge'),
			'utf8'
		).catch(() => null));
	// Provider drift: the pushed claim differs from the signed digest, so the
	// signed subject is absent and attach fails closed; the tag is revoked.
	const drift = await setupEdge({ FIXTURE_PUSH_MODE: 'drift' });
	const driftRun = await runEdgeSteps(drift, edge);
	expect(driftRun.pushCount).toBe(1);
	expect(resultOf(driftRun.results, 'attach').status).not.toBe(0);
	expect((await readRecord(drift, 10)).reason).toBe('attach_signature_failed');
	expect(driftRun.results.find((r) => r.name === 'reconcile')).toBeUndefined();
	expect((await readRecord(drift, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(drift)).toBe(true);
	const driftLog = await readFile(drift.env.FIXTURE_LOG, 'utf8');
	expect(driftLog).not.toContain('imagetools');
	expect(driftLog.split('\n').filter((line) => line.includes('docker buildx build')).length).toBe(
		1
	);

	const verifyFail = await setupEdge({ FIXTURE_VERIFY_MODE: 'fail' });
	const verifyRun = await runEdgeSteps(verifyFail, edge);
	expect(resultOf(verifyRun.results, 'reconcile').status).not.toBe(0);
	expect(verifyRun.pushCount).toBe(1);
	expect((await readRecord(verifyFail, 11)).reason).toBe('verify_failed');
	expect((await readRecord(verifyFail, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(verifyFail)).toBe(true);

	const attestVerifyFail = await setupEdge({ FIXTURE_ATTEST_VERIFY_MODE: 'fail' });
	const attestVerifyRun = await runEdgeSteps(attestVerifyFail, edge);
	expect(resultOf(attestVerifyRun.results, 'reconcile').status).not.toBe(0);
	expect((await readRecord(attestVerifyFail, 11)).reason).toBe('attestation_verify_failed');
	expect((await readRecord(attestVerifyFail, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(attestVerifyFail)).toBe(true);

	const noMeta = await setupEdge({ FIXTURE_PUSH_MODE: 'nometa' });
	const noMetaRun = await runEdgeSteps(noMeta, edge);
	expect(resultOf(noMetaRun.results, 'reconcile').status).not.toBe(0);
	expect((await readRecord(noMeta, 11)).reason).toBe('reconcile_unavailable');
	expect((await readRecord(noMeta, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(noMeta)).toBe(true);

	// Garbage claim: push-digest content that parses to no digest at all is
	// reconcile_unavailable, and the claimed tag is still revoked.
	const garbage = await setupEdge();
	await runEdgeSteps(garbage, edge, 'retain-push');
	await writeFile(join(garbage.scratch, 'push-digest'), 'garbage-not-a-digest\n');
	const garbageRun = await runEdgeSteps(garbage, edge, undefined, 'retain-push');
	expect(resultOf(garbageRun.results, 'reconcile').status).not.toBe(0);
	const garbageLog = await readFile(garbage.env.FIXTURE_LOG, 'utf8');
	expect(garbageLog.split('\n').filter((line) => line.includes('crane push')).length).toBe(1);
	expect((await readRecord(garbage, 11)).reason).toBe('reconcile_unavailable');
	expect((await readRecord(garbage, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(garbage)).toBe(true);

	// Claim drift: the push succeeded, but the provider claim no longer
	// matches the signed digest; reconcile refuses it and revokes the tag.
	const driftClaim = await setupEdge();
	await runEdgeSteps(driftClaim, edge, 'retain-push');
	await writeFile(
		join(driftClaim.scratch, 'push-digest'),
		`ghcr.io/fixture-owner/boxset@${DRIFT_DIGEST}\n`
	);
	const driftClaimRun = await runEdgeSteps(driftClaim, edge, undefined, 'retain-push');
	expect(resultOf(driftClaimRun.results, 'reconcile').status).not.toBe(0);
	const driftClaimLog = await readFile(driftClaim.env.FIXTURE_LOG, 'utf8');
	expect(driftClaimLog.split('\n').filter((line) => line.includes('crane push')).length).toBe(1);
	expect((await readRecord(driftClaim, 11)).reason).toBe('digest_drift');
	expect((await readRecord(driftClaim, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(driftClaim)).toBe(true);

	// Deriving the public key is a fail-closed seam of its own.
	const keyFail = await setupEdge({ FIXTURE_PUBLIC_KEY_MODE: 'fail' });
	const keyRun = await runEdgeSteps(keyFail, edge);
	expect(resultOf(keyRun.results, 'reconcile').status).not.toBe(0);
	expect((await readRecord(keyFail, 11)).reason).toBe('key_derivation_failed');
	expect((await readRecord(keyFail, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(keyFail)).toBe(true);

	// Mutant: verifying with the private key env directly must fail — cosign
	// verify accepts only public key PEM, and the fixture models that refusal.
	const privateKeyVerify = structuredClone(edge);
	const reconcileStep = privateKeyVerify.jobs!.publish!.steps!.find((s) => s.name === 'reconcile');
	reconcileStep!.run = (reconcileStep!.run ?? '').replace(
		'cosign verify --key "$EDGE_SCRATCH/cosign.pub"',
		'cosign verify --key env://BOXSET_COSIGN_PRIVATE_KEY'
	);
	const mutant = await setupEdge();
	const mutantRun = await runEdgeSteps(mutant, privateKeyVerify);
	expect(resultOf(mutantRun.results, 'reconcile').status).not.toBe(0);
	expect((await readRecord(mutant, 11)).reason).toBe('verify_failed');
	expect((await readRecord(mutant, 12)).reason).toBe('tag_revoked');
	expect(await tagGone(mutant)).toBe(true);
}, 30000);

test('EDGE-RETAIN-INIT: an unwritable retention store refuses the run before any action', async () => {
	const fixture = await setupEdge();
	const locked = join(fixture.root, 'locked');
	await mkdir(locked);
	await chmod(locked, 0o500);
	fixture.env.EDGE_RETENTION_DIR = join(locked, 'retention');
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'retention-init').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).toBe('');
});

test('EDGE-RETAIN-TERMINAL: a terminal persistence refusal keeps the in-flight record', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge, 'retain-sign-in-flight');
	const inFlightPath = join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-5.json`);
	const before = sha256(await readFile(inFlightPath, 'utf8'));
	await chmod(fixture.retention, 0o500);
	const { results, pushCount } = await runEdgeSteps(
		fixture,
		edge,
		undefined,
		'retain-sign-in-flight'
	);
	expect(resultOf(results, 'sign').status).not.toBe(0);
	expect(pushCount).toBe(0);
	await chmod(fixture.retention, 0o700);
	expect(sha256(await readFile(inFlightPath, 'utf8'))).toBe(before);
	expect((await readRecord(fixture, 5)).state).toBe('in-flight');
});

test('AC-015: record.sh refuses hostile fields, oversize reasons and duplicate names', async () => {
	const fixture = await setupEdge();
	await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH), 'retention-init');
	const call = (args: string): { status: number | null; stderr: string } =>
		runBody(`sh "$EDGE_RETENTION_DIR/record.sh" ${args}`, fixture.env, fixture.repo);
	expect(call('1 EDGE-REGISTRY-CREDENTIAL bogus 0 ok').status).not.toBe(0);
	expect(call('1 EDGE-REGISTRY-CREDENTIAL succeeded 0 "bad reason"').status).not.toBe(0);
	expect(call(`1 EDGE-REGISTRY-CREDENTIAL succeeded 0 ${'x'.repeat(129)}`).status).not.toBe(0);
	expect(call('1 EDGE-REGISTRY-CREDENTIAL succeeded 0 ok').status).toBe(0);
	const duplicate = call('1 EDGE-REGISTRY-CREDENTIAL succeeded 0 ok');
	expect(duplicate.status).not.toBe(0);
	expect(duplicate.stderr).toContain('immutable name exists');
});

test('EDGE-CLEANUP: cleanup removes scratch, keeps every retained record, and reports its own failure', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge);
	const hashes: Array<[string, string]> = [];
	for (const seq of [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]) {
		const path = join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-${seq}.json`);
		hashes.push([path, sha256(await readFile(path, 'utf8'))]);
	}
	const cleanup = stepNamed(edge, 'publish', 'cleanup');
	expect(runBody(cleanup.run ?? '', fixture.env, fixture.repo).status).toBe(0);
	expect(spawnSync('ls', [fixture.scratch], { encoding: 'utf8' }).status).not.toBe(0);
	for (const [path, hash] of hashes) {
		expect(sha256(await readFile(path, 'utf8'))).toBe(hash);
	}
	// A failing cleanup records its own seam without erasing the primary records.
	const blocked = await setupEdge();
	await runEdgeSteps(blocked, edge, 'retention-init');
	const lockedDir = join(blocked.scratch, 'locked');
	await mkdir(lockedDir);
	await writeFile(join(lockedDir, 'stub'), 'x');
	await chmod(lockedDir, 0o500);
	const failedCleanup = runBody(cleanup.run ?? '', blocked.env, blocked.repo);
	expect(failedCleanup.status).not.toBe(0);
	expect((await readRecord(blocked, 13)).boundary_id).toBe('EDGE-CLEANUP');
	expect((await readRecord(blocked, 13)).state).toBe('failed');
	await chmod(lockedDir, 0o700);
});

test('AC-015: an attestation bundle without a statement is refused at the binding seam', async () => {
	const fixture = await setupEdge({ FIXTURE_ATTEST_BINDING: 'legacy' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'verify-binding').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect((await readRecord(fixture, 7)).reason).toBe('binding_malformed');
});

test('AC-015: a failed retained verify state refuses the push', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge, 'retain-push-in-flight');
	const recordPath = join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-7.json`);
	const record = JSON.parse(await readFile(recordPath, 'utf8')) as Record<string, unknown>;
	record.state = 'failed';
	await writeFile(recordPath, JSON.stringify(record));
	const { results, pushCount } = await runEdgeSteps(
		fixture,
		edge,
		undefined,
		'retain-push-in-flight'
	);
	const push = resultOf(results, 'push');
	expect(push.status).not.toBe(0);
	expect(push.stderr).toContain('retained record 7');
	expect(pushCount).toBe(0);
});

test('AC-015: a corrupted release pin fails the tool install before any build', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	const install = edge.jobs!.publish!.steps!.find((s) => s.name === 'install-publish-tools');
	install!.run = (install!.run ?? '').replace(COSIGN_SHA, '0'.repeat(64));
	const fixture = await setupEdge();
	const { results, pushCount } = await runEdgeSteps(fixture, edge);
	expect(resultOf(results, 'install-publish-tools').status).not.toBe(0);
	expect(pushCount).toBe(0);
	expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).not.toContain('docker buildx build');
});

test('AC-015: signing an unpushed subject with referrer upload fails closed', async () => {
	// cosign v3.1.4 routes referrer upload through a HEAD on the subject
	// digest; before the push the subject is absent and sign exits 1.
	const edge = await loadWorkflow(EDGE_PATH);
	const signUpload = structuredClone(edge);
	const signStep = signUpload.jobs!.publish!.steps!.find((s) => s.name === 'sign');
	signStep!.run = (signStep!.run ?? '').replace(
		'cosign sign --yes --upload=false',
		'cosign sign --yes --upload=true'
	);
	const signFixture = await setupEdge();
	const signRun = await runEdgeSteps(signFixture, signUpload);
	expect(resultOf(signRun.results, 'sign').status).not.toBe(0);
	expect(signRun.pushCount).toBe(0);
	expect((await readRecord(signFixture, 6)).state).toBe('unknown');
	expect((await readRecord(signFixture, 6)).reason).toBe('sign_failed');
	expect(await readFile(signFixture.env.FIXTURE_LOG, 'utf8')).not.toContain('crane push');
	const attestUpload = structuredClone(edge);
	const attestStep = attestUpload.jobs!.publish!.steps!.find((s) => s.name === 'sign');
	attestStep!.run = (attestStep!.run ?? '').replace('--no-upload=true', '--no-upload=false');
	const attestFixture = await setupEdge();
	const attestRun = await runEdgeSteps(attestFixture, attestUpload);
	expect(resultOf(attestRun.results, 'sign').status).not.toBe(0);
	expect(attestRun.pushCount).toBe(0);
	expect((await readRecord(attestFixture, 6)).reason).toBe('attest_failed');
});

test('INV-006: a post-push attach failure deletes the just-pushed :edge tag', async () => {
	const fixture = await setupEdge({ FIXTURE_ATTACH_MODE: 'fail' });
	const { results, pushCount } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'push').status).toBe(0);
	expect(pushCount).toBe(1);
	expect(resultOf(results, 'attach').status).not.toBe(0);
	expect((await readRecord(fixture, 10)).state).toBe('failed');
	expect(resultOf(results, 'revoke-tag').status).toBe(0);
	expect((await readRecord(fixture, 12)).reason).toBe('tag_revoked');
	const log = await readFile(fixture.env.FIXTURE_LOG, 'utf8');
	expect(log).toContain('crane delete ghcr.io/fixture-owner/boxset:edge');
	// No unsigned :edge remains: the tag marker is gone from the registry.
	const tags = spawnSync('ls', [join(fixture.env.FIXTURE_REGISTRY, 'tags')], {
		encoding: 'utf8'
	}).stdout;
	expect(tags).not.toContain('boxset_edge');
});

test('INV-006: a failed tag deletion stays failed and keeps the job red', async () => {
	const fixture = await setupEdge({ FIXTURE_ATTACH_MODE: 'fail', FIXTURE_DELETE_MODE: 'fail' });
	const { results } = await runEdgeSteps(fixture, await loadWorkflow(EDGE_PATH));
	expect(resultOf(results, 'revoke-tag').status).not.toBe(0);
	expect((await readRecord(fixture, 12)).state).toBe('failed');
	expect((await readRecord(fixture, 12)).reason).toBe('tag_revoke_failed');
	// The unsigned tag survives only as a recorded fail-closed failure.
	const tags = spawnSync('ls', [join(fixture.env.FIXTURE_REGISTRY, 'tags')], {
		encoding: 'utf8'
	}).stdout;
	expect(tags).toContain('boxset_edge');
});

test('INV-006: a record-9 write failure after a successful push still revokes the tag', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge, 'retain-push-in-flight');
	// The push claims the tag, then the record-9 write itself fails; a
	// read-only retention store models that refusal at the emit seam.
	await chmod(fixture.retention, 0o500);
	const pushRun = await runEdgeSteps(fixture, edge, 'push', 'retain-push-in-flight');
	expect(resultOf(pushRun.results, 'push').status).not.toBe(0);
	expect(pushRun.pushCount).toBe(1);
	await chmod(fixture.retention, 0o700);
	const record9 = join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-9.json`);
	expect(await readFile(record9, 'utf8').catch(() => null)).toBeNull();
	const tagPath = join(fixture.env.FIXTURE_REGISTRY, 'tags', 'ghcr.io_fixture-owner_boxset_edge');
	expect((await readFile(tagPath, 'utf8')).trim()).toBe(FIXTURE_DIGEST);
	// With record 9 absent, the push-digest claim parsing to the signed
	// digest is the proof of the push; the unsigned :edge must not survive.
	const { results } = await runEdgeSteps(fixture, edge, undefined, 'push');
	expect(resultOf(results, 'revoke-tag').status).toBe(0);
	expect((await readRecord(fixture, 12)).reason).toBe('tag_revoked');
	expect(await readFile(tagPath, 'utf8').catch(() => null)).toBeNull();
});

test('INV-006: a run cancelled after the push still revokes the :edge tag', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	// Cancel after record 9 is retained: the push has claimed the tag, then
	// cancellation stops the job before attach or reconcile can sign it.
	const { results, pushCount } = await runEdgeSteps(
		fixture,
		edge,
		undefined,
		undefined,
		'retain-push'
	);
	expect(pushCount).toBe(1);
	expect(resultOf(results, 'retain-push').status).toBe(0);
	expect(results.find((r) => r.name === 'attach')).toBeUndefined();
	expect(results.find((r) => r.name === 'reconcile')).toBeUndefined();
	expect(resultOf(results, 'revoke-tag').status).toBe(0);
	expect((await readRecord(fixture, 12)).reason).toBe('tag_revoked');
	const tagPath = join(fixture.env.FIXTURE_REGISTRY, 'tags', 'ghcr.io_fixture-owner_boxset_edge');
	expect(await readFile(tagPath, 'utf8').catch(() => null)).toBeNull();
});

test('INV-006: a lost record 9 with a drifted claim never deletes on speculation', async () => {
	const fixture = await setupEdge();
	const edge = await loadWorkflow(EDGE_PATH);
	await runEdgeSteps(fixture, edge, 'retain-push');
	// Record 9 is lost and the provider claim no longer matches the signed
	// digest: there is no proof this run claimed the tag, so nothing is deleted.
	await rm(join(fixture.retention, `m00b-edge-${fixture.env.EDGE_RUN_ID}-1-9.json`));
	await writeFile(
		join(fixture.scratch, 'push-digest'),
		`ghcr.io/fixture-owner/boxset@${DRIFT_DIGEST}\n`
	);
	const { results } = await runEdgeSteps(fixture, edge, undefined, 'retain-push');
	expect(resultOf(results, 'revoke-tag').status).toBe(0);
	expect((await readRecord(fixture, 12)).reason).toBe('nothing_pushed');
	expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).not.toContain('crane delete');
	const tagPath = join(fixture.env.FIXTURE_REGISTRY, 'tags', 'ghcr.io_fixture-owner_boxset_edge');
	expect((await readFile(tagPath, 'utf8')).trim()).toBe(FIXTURE_DIGEST);
});

test('AC-015: the export anchor refuses a drifted, corrupt or partial OCI tar', async () => {
	const edge = await loadWorkflow(EDGE_PATH);
	for (const [mode, reason] of [
		['driftindex', 'export_drift'],
		['multiindex', 'export_drift'],
		['corruptblob', 'export_drift'],
		['missingblob', 'export_missing']
	] as Array<[string, string]>) {
		const fixture = await setupEdge({ FIXTURE_BUILD_MODE: mode });
		const { results, pushCount } = await runEdgeSteps(fixture, edge);
		expect(resultOf(results, 'image-build').status, mode).not.toBe(0);
		expect(pushCount, mode).toBe(0);
		expect((await readRecord(fixture, 3)).reason, mode).toBe(reason);
		expect(await readFile(fixture.env.FIXTURE_LOG, 'utf8')).not.toContain('cosign sign');
	}
});
