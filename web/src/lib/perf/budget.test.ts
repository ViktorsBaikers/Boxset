import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
	chmodSync,
	existsSync,
	mkdirSync,
	mkdtempSync,
	readFileSync,
	readdirSync,
	rmSync,
	writeFileSync
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { chromium, type Browser } from 'playwright';
import { expect, test } from 'vitest';
import {
	boundedEnv,
	buildHarnessRecord,
	bundleShellBytes,
	fixtureContext,
	IDENTITY_CATEGORIES,
	IDENTITY_IDS,
	identitySummary,
	initialShellJsBytes,
	INP_NAV_INDEXES,
	PLACEHOLDER_LOCALES,
	PSEUDO_LOCALE,
	requirePositiveHeap,
	resolveRunOutput,
	shellPayload,
	stageLocaleCatalogues,
	summarizeVisits,
	writeIdentityRecord,
	type BundleBuild,
	type ShellMeasurements,
	type ShellProtocol,
	type VisitMeasurements
} from '../../../scripts/frontend-budget';
import {
	buildWire,
	loadProtocol,
	repoRootFrom,
	sourcesSubsetSha256,
	type Protocol
} from '../../../scripts/frontend-sample';

declare const Bun: { gzipSync(data: Uint8Array, options?: { level?: number }): Uint8Array };

// The shell report is consumed by the real native judge. These fixtures stage
// the same sealed run shape the judge reads, then cross the canonical payload
// into `go run ./bench/frontend -judge ... -suite shell`.
const ROOT = repoRootFrom(process.cwd());
const TEST_RUN = 'bench-20261018T120000Z';
const TEST_INPUTS = 'b'.repeat(64);
const TEST_IMAGE = 'sha256:' + 'a'.repeat(64);
const BASE_UNIX = Date.UTC(2026, 9, 18, 12, 0, 0) / 1000;

const BASELINE: ShellMeasurements = {
	lcp_ms: 900,
	cls: 0.05,
	warm_nav_ms: 400,
	inp_p75_ms: 80,
	scroll_fps: 55,
	shell_js_bytes: 100000,
	heap_bytes: 90000000,
	locales: 10
};

function sha(data: Uint8Array | string): string {
	return createHash('sha256').update(data).digest('hex');
}

async function protocol(): Promise<ShellProtocol> {
	return (await loadProtocol(ROOT)) as ShellProtocol;
}

function facts(stage: string): Record<string, unknown> {
	const start = stage === 'during' ? BASE_UNIX + 1 : stage === 'after' ? BASE_UNIX + 10 : BASE_UNIX;
	const end = stage === 'during' ? BASE_UNIX + 9 : start;
	return {
		schema: 1,
		stage,
		run: TEST_RUN,
		image: TEST_IMAGE,
		inputs: TEST_INPUTS,
		start_unix: start,
		end_unix: end,
		observations: stage === 'during' ? 9 : 1,
		cpus: 4,
		cores: 4,
		threads_per_core_max: 2,
		siblings_outside_set: 4,
		numa_nodes: 1,
		sibling_runnable_max: 0,
		foreign_allowed_max: 0,
		foreign_runnable_max: 0,
		load1_milli_max: 20,
		mem_available_kib_min: 16 << 20,
		swap_in_start: 7,
		swap_in_end: 7,
		swap_out_start: 9,
		swap_out_end: 9,
		mem_limit_bytes: 4294967296,
		memswap_limit_bytes: 4294967296,
		cpuset_matches: true,
		config_fs: 'ext4',
		config_nvme: true,
		config_empty: true,
		config_readonly: true
	};
}

function syncManifest(root: string): string {
	const rows: string[] = [];
	const walk = (dir: string) => {
		for (const entry of readdirSync(dir, { withFileTypes: true })) {
			const p = path.join(dir, entry.name);
			if (entry.isDirectory()) walk(p);
			else if (entry.isFile()) {
				const rel = path.relative(root, p).split(path.sep).join('/');
				rows.push(`${sha(readFileSync(p))}  /src/${rel}`);
			}
		}
	};
	walk(root);
	rows.sort((a, b) => (a.slice(66) < b.slice(66) ? -1 : 1));
	return rows.join('\n') + '\n';
}

function headerSources(root: string, p: Protocol): string {
	const rows = [
		`${sha(readFileSync(path.join(root, 'bench', 'frontend', 'protocol.json')))}  bench/frontend/protocol.json`,
		`${sha(readFileSync(path.join(root, 'web', 'bun.lock')))}  web/bun.lock`
	].sort();
	const expected = sha(rows.join('\n') + '\n');
	expect(sourcesSubsetSha256(syncManifest(root), p)).toBe(expected);
	return expected;
}

function shellHeader(p: ShellProtocol, root: string): Record<string, unknown> {
	return {
		kind: 'frontend',
		schema: 1,
		suite: 'shell',
		run: TEST_RUN,
		golden: false,
		inputs_sha256: TEST_INPUTS,
		protocol_sha256: sha(readFileSync(path.join(root, 'bench', 'frontend', 'protocol.json'))),
		sources_sha256: headerSources(root, p),
		lock_sha256: sha(readFileSync(path.join(root, 'web', 'bun.lock'))),
		bun: '1.4.3',
		browser: 'chromium-test',
		start_unix_ms: (BASE_UNIX + 2) * 1000,
		end_unix_ms: (BASE_UNIX + 8) * 1000
	};
}

function stageRun(root: string, samples: string): void {
	const dir = path.join(root, 'docs', 'spikes', 'data', TEST_RUN);
	mkdirSync(path.join(dir, 'samples'), { recursive: true });
	for (const stage of ['before', 'during', 'after']) {
		writeFileSync(path.join(dir, `${stage}.json`), JSON.stringify(facts(stage)) + '\n');
	}
	writeFileSync(path.join(dir, 'samples', 'samples.jsonl'), samples);
	for (const p of [
		path.join(dir, 'before.json'),
		path.join(dir, 'during.json'),
		path.join(dir, 'after.json'),
		path.join(dir, 'samples', 'samples.jsonl')
	]) {
		chmodSync(p, 0o444);
	}
	chmodSync(path.join(dir, 'samples'), 0o555);
	chmodSync(dir, 0o555);
	for (const d of [
		root,
		path.join(root, 'docs'),
		path.join(root, 'docs', 'spikes'),
		path.join(root, 'docs', 'spikes', 'data')
	]) {
		chmodSync(d, 0o1777);
	}
	writeFileSync(path.join(root, 'inputs.sha256'), syncManifest(root));
}

function nativeJudge(root: string): { code: number; out: string } {
	const result = spawnSync(
		'go',
		[
			'run',
			'./bench/frontend',
			'-judge',
			path.join(root, 'docs', 'spikes', 'data', TEST_RUN),
			'-suite',
			'shell'
		],
		{
			cwd: ROOT,
			env: {
				...process.env,
				BOXSET_FRONTEND_IMAGE_ROOT: root,
				BOXSET_FRONTEND_MANIFEST: path.join(root, 'inputs.sha256')
			},
			stdio: 'pipe'
		}
	);
	return { code: result.status ?? 1, out: result.stdout.toString() + result.stderr.toString() };
}

async function judgeShell(
	p: ShellProtocol,
	measurements: ShellMeasurements,
	mutate?: (payload: Record<string, unknown>[]) => void
): Promise<{ code: number; out: string }> {
	const root = mkdtempSync(path.join(tmpdir(), 'frontend-budget-'));
	mkdirSync(path.join(root, 'bench', 'frontend'), { recursive: true });
	mkdirSync(path.join(root, 'web'), { recursive: true });
	writeFileSync(
		path.join(root, 'bench', 'frontend', 'protocol.json'),
		readFileSync(path.join(ROOT, 'bench', 'frontend', 'protocol.json'))
	);
	writeFileSync(path.join(root, 'web', 'bun.lock'), 'synthetic lock fixture\n');
	chmodSync(path.join(root, 'bench', 'frontend', 'protocol.json'), 0o444);
	chmodSync(path.join(root, 'web', 'bun.lock'), 0o444);
	const payload = shellPayload(p, measurements);
	mutate?.(payload);
	const wire = buildWire(p, shellHeader(p, root), payload);
	stageRun(root, wire);
	const result = nativeJudge(root);
	chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN, 'samples'), 0o755);
	chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN), 0o755);
	rmSync(root, { recursive: true, force: true });
	return result;
}

function webFixture(): string {
	const dir = mkdtempSync(path.join(tmpdir(), 'frontend-locales-'));
	mkdirSync(path.join(dir, 'messages'), { recursive: true });
	mkdirSync(path.join(dir, 'project.inlang'), { recursive: true });
	writeFileSync(path.join(dir, 'messages', 'en.json'), '{\n\t"hello": "Hello"\n}\n');
	writeFileSync(
		path.join(dir, 'project.inlang', 'settings.json'),
		JSON.stringify({ baseLocale: 'en', locales: ['en'] }, null, '\t') + '\n'
	);
	return dir;
}

test('the canonical shell payload is the fixed metric set with pending identities', async () => {
	const p = await protocol();
	const payload = shellPayload(p, BASELINE);
	expect(payload.map((row) => row.metric)).toEqual([
		'lcp_ms',
		'cls',
		'warm_nav_ms',
		'inp_p75_ms',
		'scroll_fps',
		'shell_js_bytes',
		'heap_bytes',
		'locales',
		'identity_c06',
		'identity_wp04',
		'identity_pi018'
	]);
	expect(payload.find((row) => row.metric === 'locales')?.value).toBe(10);
	expect(payload.find((row) => row.metric === 'scroll_fps')?.cpu_rate).toBe(4);
	for (const metric of p.shell.identity_metrics) {
		expect(payload.find((row) => row.metric === metric)?.value).toBe(
			p.shell.identity_values.pending
		);
	}
});

test('locale staging writes the pseudo-locale plus exactly ten placeholders', () => {
	const dir = webFixture();
	const source = readFileSync(path.join(dir, 'messages', 'en.json'), 'utf8');
	expect(stageLocaleCatalogues(dir)).toBe(PLACEHOLDER_LOCALES.length);
	expect(PLACEHOLDER_LOCALES).toHaveLength(10);
	expect(PSEUDO_LOCALE).toBe('en-XA');
	for (const locale of [PSEUDO_LOCALE, ...PLACEHOLDER_LOCALES]) {
		expect(readFileSync(path.join(dir, 'messages', `${locale}.json`), 'utf8')).toBe(source);
	}
	const settings = JSON.parse(
		readFileSync(path.join(dir, 'project.inlang', 'settings.json'), 'utf8')
	);
	expect(settings.locales).toEqual(['en', PSEUDO_LOCALE, ...PLACEHOLDER_LOCALES]);
	expect(readFileSync(path.join(dir, 'messages', 'en.json'), 'utf8')).toBe(source);

	const nine = webFixture();
	expect(stageLocaleCatalogues(nine, PLACEHOLDER_LOCALES.slice(0, 9))).toBe(9);
	const eleven = webFixture();
	expect(stageLocaleCatalogues(eleven, [...PLACEHOLDER_LOCALES, 'xx'])).toBe(11);
	rmSync(dir, { recursive: true, force: true });
	rmSync(nine, { recursive: true, force: true });
	rmSync(eleven, { recursive: true, force: true });
});

test('bundleShellBytes reports the staged locale count', async () => {
	const root = mkdtempSync(path.join(tmpdir(), 'frontend-bundle-'));
	const web = path.join(root, 'web');
	mkdirSync(path.join(web, 'messages'), { recursive: true });
	mkdirSync(path.join(web, 'project.inlang'), { recursive: true });
	mkdirSync(path.join(web, 'node_modules'), { recursive: true });
	writeFileSync(path.join(web, 'messages', 'en.json'), '{"hello":"Hello"}\n');
	writeFileSync(
		path.join(web, 'project.inlang', 'settings.json'),
		JSON.stringify({ baseLocale: 'en', locales: ['en'] }, null, '\t') + '\n'
	);
	const shell = 'export const shell = 1;\n';
	const build: BundleBuild = (target, dist) => {
		const settings = JSON.parse(
			readFileSync(path.join(target, 'project.inlang', 'settings.json'), 'utf8')
		);
		expect(settings.locales).toEqual(['en', PSEUDO_LOCALE, ...PLACEHOLDER_LOCALES]);
		mkdirSync(path.join(dist, '_app'), { recursive: true });
		writeFileSync(path.join(dist, '_app', 'shell.js'), shell);
		writeFileSync(
			path.join(dist, '200.html'),
			'<script src="/__boxset_base__/_app/shell.js"></script>'
		);
		return 0;
	};
	const result = await bundleShellBytes(root, build);
	expect(result.locales).toBe(PLACEHOLDER_LOCALES.length);
	expect(result.bytes).toBe(Bun.gzipSync(Buffer.from(shell), { level: 9 }).byteLength);
	rmSync(root, { recursive: true, force: true });
});

test('visit summary keeps five raw visits and their median/p75', () => {
	const visits: VisitMeasurements[] = [
		{ lcp_ms: 50, cls: 0.5, warm_nav_ms: 500, inp_ms: 50 },
		{ lcp_ms: 10, cls: 0.1, warm_nav_ms: 100, inp_ms: 10 },
		{ lcp_ms: 30, cls: 0.3, warm_nav_ms: 300, inp_ms: 30 },
		{ lcp_ms: 20, cls: 0.2, warm_nav_ms: 200, inp_ms: 20 },
		{ lcp_ms: 40, cls: 0.4, warm_nav_ms: 400, inp_ms: 40 }
	];
	const summary = summarizeVisits(visits);
	expect(summary.lcp_ms).toBe(30);
	expect(summary.cls).toBeCloseTo(0.3);
	expect(summary.warm_nav_ms).toBe(300);
	expect(summary.inp_p75_ms).toBe(40);
	expect(summary.visits).toHaveLength(5);
	expect(summary.visits).toEqual(visits);
	expect(() => summarizeVisits(visits.slice(0, 4))).toThrow('visits_missing');
	expect(() =>
		summarizeVisits(visits.map((visit, i) => (i === 0 ? { ...visit, inp_ms: 0 } : visit)))
	).toThrow('visit_missing');
});

test('initial shell JS dedupes src/preload refs, ignores route chunks and gzips each file', () => {
	const dist = mkdtempSync(path.join(tmpdir(), 'frontend-dist-'));
	mkdirSync(path.join(dist, '_app', 'nodes'), { recursive: true });
	const start = 'export const start = 1;\n';
	const node = 'console.log("shell");\n';
	const route = 'export const routeOnly = true;\n';
	writeFileSync(path.join(dist, '_app', 'start.js'), start);
	writeFileSync(path.join(dist, '_app', 'nodes', '0.js'), node);
	writeFileSync(path.join(dist, '_app', 'route-only.js'), route);
	writeFileSync(
		path.join(dist, '200.html'),
		[
			'<link rel="modulepreload" href="/__boxset_base__/_app/start.js?cache=1">',
			'<script src="/__boxset_base__/_app/start.js"></script>',
			'<link rel="modulepreload" href="/__boxset_base__/_app/nodes/0.js">'
		].join('\n')
	);
	const expected =
		Bun.gzipSync(Buffer.from(start), { level: 9 }).byteLength +
		Bun.gzipSync(Buffer.from(node), { level: 9 }).byteLength;
	expect(initialShellJsBytes(dist)).toBe(expected);

	writeFileSync(path.join(dist, '200.html'), '<p>empty</p>');
	expect(() => initialShellJsBytes(dist)).toThrow('bundle_graph');
	writeFileSync(
		path.join(dist, '200.html'),
		'<script src="/__boxset_base__/_app/missing.js"></script>'
	);
	expect(() => initialShellJsBytes(dist)).toThrow('bundle_missing');
	rmSync(dist, { recursive: true, force: true });
});

test('bounded env keeps the runtime allowlist and drops inherited BOXSET tokens', () => {
	const previous = process.env.BOXSET_SECRET_SENTINEL;
	process.env.BOXSET_SECRET_SENTINEL = 'sentinel';
	try {
		const env = boundedEnv({ BOXSET_BUILD_VERSION: 'fixture' });
		expect(env.BOXSET_SECRET_SENTINEL).toBeUndefined();
		expect(env.BOXSET_BUILD_VERSION).toBe('fixture');
		expect(env.PATH).toBe(process.env.PATH);
	} finally {
		if (previous === undefined) delete process.env.BOXSET_SECRET_SENTINEL;
		else process.env.BOXSET_SECRET_SENTINEL = previous;
	}
});

test('the output path resolves inside docs/spikes/data', () => {
	const inside = path.join(ROOT, 'docs', 'spikes', 'data', TEST_RUN, 'samples', 'samples.jsonl');
	expect(resolveRunOutput(ROOT, inside)).toEqual({ run: TEST_RUN, path: inside });
	expect(
		resolveRunOutput(
			ROOT,
			path.join('docs', 'spikes', 'data', TEST_RUN, 'samples', 'samples.jsonl')
		)
	).toEqual({ run: TEST_RUN, path: inside });
	expect(() =>
		resolveRunOutput(
			ROOT,
			path.join(tmpdir(), 'docs', 'spikes', 'data', TEST_RUN, 'samples', 'samples.jsonl')
		)
	).toThrow('out_path');
	expect(() =>
		resolveRunOutput(
			ROOT,
			path.join(ROOT, 'docs', 'spikes', 'data', TEST_RUN, 'samples', 'other.jsonl')
		)
	).toThrow('out_path');
	expect(() =>
		resolveRunOutput(ROOT, path.join(ROOT, 'docs', 'spikes', 'data', '..', 'x'))
	).toThrow('out_path');
});

test('the heap guard rejects a missing observation', () => {
	expect(requirePositiveHeap(1)).toBe(1);
	expect(() => requirePositiveHeap(0)).toThrow('heap_missing');
	expect(() => requirePositiveHeap(-1)).toThrow('heap_missing');
});

test('the native judge accepts 10 placeholder locales and rejects 9 or 11', async () => {
	const p = await protocol();
	const accepted = await judgeShell(p, BASELINE);
	expect(accepted.code, accepted.out).toBe(0);
	expect(accepted.out).toContain('FRONTEND-SHELL verdict=PASS shell_js_bytes=100000 locales=10');
	expect(accepted.out).toContain('GATE AC-009 locales-10');
	expect(accepted.out).toContain('GATE AC-012 shell-js');
	expect(accepted.out).toContain('GATE AC-013 identity-not-pass');

	for (const locales of [9, 11]) {
		const result = await judgeShell(p, { ...BASELINE, locales });
		expect(result.code, result.out).toBe(1);
		expect(result.out).toContain('reason=locales');
		expect(result.out).not.toContain('GATE AC-009');
	}
}, 30000);

test('only initial shell JS over 100000 gzip bytes fails; other rows are reported', async () => {
	const p = await protocol();
	const atCap = await judgeShell(p, { ...BASELINE, shell_js_bytes: 100000 });
	expect(atCap.code, atCap.out).toBe(0);
	const overCap = await judgeShell(p, { ...BASELINE, shell_js_bytes: 100001 });
	expect(overCap.code, overCap.out).toBe(1);
	expect(overCap.out).toContain('reason=shell_js');

	const slow = await judgeShell(p, {
		...BASELINE,
		lcp_ms: 99999,
		cls: 9,
		warm_nav_ms: 99999,
		inp_p75_ms: 9999,
		scroll_fps: 1,
		heap_bytes: 150000001
	});
	expect(slow.code, slow.out).toBe(0);
	expect(slow.out).toContain('FRONTEND-SHELL verdict=PASS');
});

test('missing report rows are incomplete, not a silent zero', async () => {
	const p = await protocol();
	const heapMissing = await judgeShell(p, BASELINE, (payload) => {
		payload.splice(
			payload.findIndex((row) => row.metric === 'heap_bytes'),
			1
		);
	});
	expect(heapMissing.code, heapMissing.out).toBe(1);
	expect(heapMissing.out).toContain('reason=report_incomplete');

	const identityMissing = await judgeShell(p, BASELINE, (payload) => {
		payload.splice(
			payload.findIndex((row) => row.metric === 'identity_wp04'),
			1
		);
	});
	expect(identityMissing.code, identityMissing.out).toBe(1);
	expect(identityMissing.out).toContain('reason=report_incomplete');
});

test('the harness identity record covers every id and category as non-pass', async () => {
	const pending = buildHarnessRecord('pending');
	expect(pending.identities).toHaveLength(IDENTITY_IDS.length * IDENTITY_CATEGORIES.length);
	for (const id of IDENTITY_IDS) {
		for (const category of IDENTITY_CATEGORIES) {
			const row = pending.identities.find(
				(identity) => identity.id === id && identity.category === category
			);
			expect(row?.state).toBe('pending');
			expect(row?.pass).toBe(false);
		}
	}
	const notExecuted = buildHarnessRecord('not-executed');
	expect(notExecuted.identities.every((identity) => identity.state === 'not-executed')).toBe(true);
	expect(notExecuted.identities.every((identity) => identity.pass === false)).toBe(true);
});

test('the persisted identity record is four categories per id and non-pass', () => {
	expect(IDENTITY_CATEGORIES).toEqual([
		'foreground',
		'background',
		'downstream-work',
		'intervention'
	]);
	const dir = mkdtempSync(path.join(tmpdir(), 'frontend-identities-'));
	const file = path.join(dir, 'identities.json');
	for (const state of ['pending', 'not-executed'] as const) {
		const record = buildHarnessRecord(state);
		writeIdentityRecord(file, record);
		const saved = JSON.parse(readFileSync(file, 'utf8'));
		expect(saved).toEqual(record);
		expect(saved.identities).toHaveLength(IDENTITY_IDS.length * IDENTITY_CATEGORIES.length);
		expect(
			saved.identities.every(
				(identity: { state: string; pass: boolean }) =>
					identity.state === state && identity.pass === false
			)
		).toBe(true);
		expect(identitySummary(record)).toBe(`ids=3 categories=4 state=${state} pass=0`);
	}
	expect(identitySummary(buildHarnessRecord('pending'))).toBe(
		'ids=3 categories=4 state=pending pass=0'
	);
	rmSync(dir, { recursive: true, force: true });
});

test('the identity sidecar creates a fresh run samples directory', () => {
	const root = mkdtempSync(path.join(tmpdir(), 'frontend-sidecar-'));
	const samples = path.join(root, TEST_RUN, 'samples');
	const output = path.join(samples, 'samples.jsonl');
	const record = buildHarnessRecord('pending');
	writeIdentityRecord(path.join(samples, 'identities.json'), record);
	writeFileSync(output, '{}\n');
	expect(existsSync(output)).toBe(true);
	expect(existsSync(path.join(samples, 'identities.json'))).toBe(true);
	expect(JSON.parse(readFileSync(path.join(samples, 'identities.json'), 'utf8'))).toEqual(record);
	rmSync(root, { recursive: true, force: true });
});

test('identity rows store state and never become a runtime pass', async () => {
	const p = await protocol();

	// All three wire identity rows accept both non-pass states.
	for (const metric of p.shell.identity_metrics) {
		for (const state of [p.shell.identity_values.pending, p.shell.identity_values.not_executed]) {
			const result = await judgeShell(p, BASELINE, (payload) => {
				const row = payload.find((entry) => entry.metric === metric);
				if (row) row.value = state;
			});
			expect(result.code, result.out).toBe(0);
			expect(result.out).toContain('GATE AC-013 identity-not-pass');
		}
	}

	// A value outside the two non-pass states is rejected for every row.
	for (const metric of p.shell.identity_metrics) {
		const claim = await judgeShell(p, BASELINE, (payload) => {
			const row = payload.find((entry) => entry.metric === metric);
			if (row) row.value = 2;
		});
		expect(claim.code, claim.out).toBe(1);
		expect(claim.out).toContain('reason=identity_pass');
	}
});

test('INP acquisition uses five trusted nav activations, never Tab', () => {
	expect(INP_NAV_INDEXES).toEqual([0, 1, 0, 1, 0]);
	expect(new Set(INP_NAV_INDEXES).size).toBe(2);
});

test('the fixture context paints the shell top bar', async () => {
	const port = 5399;
	const vite = spawn(
		'bun',
		['--bun', 'vite', '--port', String(port), '--strictPort', '--host', '127.0.0.1'],
		{ cwd: path.join(ROOT, 'web'), env: boundedEnv(), stdio: 'ignore' }
	);
	let browser: Browser | undefined;
	try {
		const deadline = Date.now() + 30000;
		// Local dev-server readiness probe, outside the app API client.
		const probe = globalThis.fetch;
		for (;;) {
			try {
				const response = await probe(`http://127.0.0.1:${port}/`);
				if (response.ok) break;
			} catch {
				// not ready yet
			}
			if (Date.now() > deadline) throw new Error('vite_readiness');
			await new Promise((resolve) => setTimeout(resolve, 200));
		}
		browser = await chromium.launch({ headless: true, env: boundedEnv() });
		const context = await fixtureContext(browser);
		const page = await context.newPage();
		await page.goto(`http://127.0.0.1:${port}/`);
		await page.waitForSelector('[data-boxset-region="top-bar"]');
		expect(await page.locator('[data-boxset-region="top-bar"]').isVisible()).toBe(true);
		await context.close();
	} finally {
		if (browser) await browser.close();
		vite.kill();
	}
}, 120000);
