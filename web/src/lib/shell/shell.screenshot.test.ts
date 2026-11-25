// The owned-shell screenshot proof. In an ordinary run it reads the sole
// screenshot protocol and crosses the real fixed-origin collector, wire
// serializer and native judge at the 2% boundary; the acquisition test runs
// only when the bench passes its explicit samples path (M7).
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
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
import { readFile, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { chromium, type Browser, type Page } from 'playwright';
import { expect, test, vi } from 'vitest';
import {
	buildWire,
	collectGeometry,
	loadProtocol,
	maskSha256,
	repoRootFrom,
	sourcesSubsetSha256,
	unionMembership,
	type GeometryRecord,
	type Protocol
} from '../../../scripts/frontend-sample';

const ROOT = repoRootFrom(process.cwd());
const TEST_RUN = 'bench-20261017T101500Z';
const TEST_INPUTS = 'b'.repeat(64);
const TEST_IMAGE = 'sha256:' + 'a'.repeat(64);
const BASE_UNIX = Date.UTC(2026, 9, 17, 10, 15, 0) / 1000;
const VIEWPORTS = ['1440x900', '834x1112', '390x844'] as const;
const SAMPLES = process.env.BOXSET_FRONTEND_SAMPLES;

function sha(data: Uint8Array | string): string {
	return createHash('sha256').update(data).digest('hex');
}

// Literal owned-mask fixture, hand-counted: desktop union is lockup 80x50
// (4000) plus top bar 150x40 (6000); search is nested and the health chip is
// coincident, so neither adds pixels. Phone union is top bar 200x35 (7000)
// plus tabs 150x20 (3000). 10000 owned pixels at every viewport.
const DESKTOP_RECTS = [
	{ id: 'rail-lockup', visible: true, rect: [0, 0, 80, 50] },
	{ id: 'top-bar', visible: true, rect: [80, 0, 150, 40] },
	{ id: 'search-stub', visible: true, rect: [100, 10, 50, 20] },
	{ id: 'health-chip', visible: true, rect: [0, 0, 80, 50] },
	{ id: 'phone-tabs', visible: false, rect: [] }
];
const PHONE_RECTS = [
	{ id: 'rail-lockup', visible: false, rect: [] },
	{ id: 'top-bar', visible: true, rect: [0, 0, 200, 35] },
	{ id: 'search-stub', visible: true, rect: [10, 5, 100, 20] },
	{ id: 'health-chip', visible: false, rect: [] },
	{ id: 'phone-tabs', visible: true, rect: [0, 35, 150, 20] }
];

function literals(viewport: string): typeof DESKTOP_RECTS {
	return viewport === '390x844' ? PHONE_RECTS : DESKTOP_RECTS;
}

function referenceHTML(viewport: string): string {
	const phone = viewport === '390x844';
	const [w, h] = viewport.split('x').map(Number);
	const railHide = phone ? 'display:none;' : '';
	return `<body style="margin:0">
		<div class="rail" style="${railHide}position:absolute;left:0;top:0;width:80px;height:${h}px">
			<div class="lockup" style="position:absolute;left:0;top:0;width:80px;height:50px"></div>
		</div>
		<div class="rail-foot" style="${railHide}position:absolute;left:0;top:0;width:80px;height:50px">
			<div class="health-chip" style="position:absolute;left:0;top:0;width:80px;height:50px"></div>
		</div>
		<div class="main" style="position:absolute;left:${phone ? 0 : 80}px;top:0;width:${w - (phone ? 0 : 80)}px;height:${h}px">
			<div class="topbar" style="position:absolute;left:0;top:0;width:${phone ? 200 : 150}px;height:${phone ? 35 : 40}px">
				<div class="search" style="position:absolute;left:${phone ? 10 : 20}px;top:${phone ? 5 : 10}px;width:${phone ? 100 : 50}px;height:20px"></div>
			</div>
			<div class="tabbar" style="${phone ? '' : 'display:none;'}position:absolute;left:0;top:${phone ? 35 : h - 40}px;width:${phone ? 150 : 300}px;height:${phone ? 20 : 40}px"></div>
		</div>
	</body>`;
}

function actualHTML(viewport: string): string {
	const divs = literals(viewport)
		.map((r) => {
			if (!r.visible) return `<div data-boxset-region="${r.id}" style="display:none"></div>`;
			const [x, y, w, h] = r.rect;
			return `<div data-boxset-region="${r.id}" style="position:absolute;left:${x}px;top:${y}px;width:${w}px;height:${h}px"></div>`;
		})
		.join('\n');
	return `<body style="margin:0">${divs}</body>`;
}

function collect(
	page: Page,
	viewport: string,
	mode: 'reference' | 'actual',
	pngSha256: string
): Promise<GeometryRecord> {
	return page.evaluate(collectGeometry, { viewport, mode, pngSha256 });
}

// One deterministic full-viewport PNG; changed flips the first n pixels
// row-major inside the viewport's owned diff rectangle, outside draws a block
// that never intersects the reference union.
async function drawPNG(
	page: Page,
	viewport: string,
	changed: number,
	outside: boolean
): Promise<Uint8Array> {
	const [w, h] = viewport.split('x').map(Number);
	const rectW = viewport === '390x844' ? 200 : 80;
	const base64 = await page.evaluate(
		async ({ w, h, changed, rectW, outside }) => {
			const canvas = document.createElement('canvas');
			canvas.width = w;
			canvas.height = h;
			const ctx = canvas.getContext('2d')!;
			ctx.fillStyle = 'rgb(17,25,95)';
			ctx.fillRect(0, 0, w, h);
			ctx.fillStyle = 'rgb(255,181,71)';
			if (outside) ctx.fillRect(Math.min(500, w - 25), 300, 20, 25);
			else {
				for (let i = 0; i < changed; i++) {
					ctx.fillRect(i % rectW, Math.floor(i / rectW), 1, 1);
				}
			}
			const { promise, resolve } = Promise.withResolvers<Blob | null>();
			canvas.toBlob(resolve, 'image/png');
			const blob = await promise;
			const bytes = new Uint8Array(await blob!.arrayBuffer());
			let binary = '';
			for (const byte of bytes) binary += String.fromCharCode(byte);
			return btoa(binary);
		},
		{ w, h, changed, rectW, outside }
	);
	return Uint8Array.from(Buffer.from(base64, 'base64'));
}

// ---- staged image helpers (the same publication rules the judge reads) ----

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

function stageRun(root: string, run: string, samples: string): void {
	const dir = path.join(root, 'docs', 'spikes', 'data', run);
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
	const manifest = syncManifest(root);
	writeFileSync(path.join(root, 'inputs.sha256'), manifest);
}

// The native CLI's own exit codes are part of the contract (3 is INVALID), so
// run the built binary rather than `go run`, which folds any nonzero into 1.
function buildJudge(): { dir: string; bin: string } {
	const dir = mkdtempSync(path.join(tmpdir(), 'shell-frontend-judge-'));
	const bin = path.join(dir, 'benchfrontend');
	const result = spawnSync('go', ['build', '-o', bin, './bench/frontend'], {
		cwd: ROOT,
		encoding: 'utf8'
	});
	expect(result.status, result.stderr).toBe(0);
	return { dir, bin };
}

function nativeJudge(bin: string, root: string, args: string[]): { code: number; out: string } {
	const result = spawnSync(bin, args, {
		cwd: ROOT,
		env: {
			...process.env,
			BOXSET_FRONTEND_IMAGE_ROOT: root,
			BOXSET_FRONTEND_MANIFEST: path.join(root, 'inputs.sha256')
		},
		encoding: 'utf8'
	});
	return { code: result.status ?? 1, out: (result.stdout ?? '') + (result.stderr ?? '') };
}

// The admitted-subset recipe sorts by relative path. The staged fixture
// includes one admitted row whose content hash sorts before the protocol hash
// even though its path sorts after, so a hash-sorted regression changes the
// digest instead of coincidentally matching.
let sortFixture: { rel: string; content: string } | undefined;

function sortFixtureRow(): { rel: string; content: string } {
	if (sortFixture) return sortFixture;
	const protocolHash = sha(readFileSync(path.join(ROOT, 'bench', 'frontend', 'protocol.json')));
	const rel = 'bench/frontend/sort-fixture.txt';
	for (let nonce = 0; nonce < 10000; nonce++) {
		const content = `source sort fixture ${nonce}\n`;
		if (sha(content) < protocolHash) {
			sortFixture = { rel, content };
			return sortFixture;
		}
	}
	throw new Error('source sort fixture not found');
}

function headerSources(root: string, p: Protocol): string {
	const fixture = sortFixtureRow();
	const rows = [
		{
			hash: sha(readFileSync(path.join(root, 'bench', 'frontend', 'protocol.json'))),
			rel: 'bench/frontend/protocol.json'
		},
		{ hash: sha(readFileSync(path.join(root, 'web', 'bun.lock'))), rel: 'web/bun.lock' },
		{ hash: sha(fixture.content), rel: fixture.rel }
	].sort((a, b) => (a.rel < b.rel ? -1 : a.rel > b.rel ? 1 : 0));
	const relOrder = rows.map((row) => row.rel);
	const hashOrder = [...rows]
		.sort((a, b) => (a.hash < b.hash ? -1 : a.hash > b.hash ? 1 : 0))
		.map((row) => row.rel);
	expect(hashOrder, 'source fixture must discriminate hash order from path order').not.toEqual(
		relOrder
	);
	const expected = sha(rows.map((row) => `${row.hash}  ${row.rel}\n`).join(''));
	expect(sourcesSubsetSha256(syncManifest(root), p)).toBe(expected);
	return expected;
}

function screenshotHeader(p: Protocol, root: string): Record<string, unknown> {
	return {
		kind: 'frontend',
		schema: 1,
		suite: 'screenshot',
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

function chunkRecords(name: string, bytes: Uint8Array): Record<string, unknown>[] {
	const records: Record<string, unknown>[] = [];
	for (let i = 0; i < bytes.length; i += 6144) {
		records.push({
			kind: 'png',
			name,
			index: i / 6144,
			data: Buffer.from(bytes.slice(i, i + 6144)).toString('base64')
		});
	}
	return records;
}

function stagedRoot(p: Protocol): string {
	const root = mkdtempSync(path.join(tmpdir(), 'shell-screenshot-'));
	mkdirSync(path.join(root, 'bench', 'frontend'), { recursive: true });
	mkdirSync(path.join(root, 'web'), { recursive: true });
	writeFileSync(
		path.join(root, 'bench', 'frontend', 'protocol.json'),
		readFileSync(path.join(ROOT, 'bench', 'frontend', 'protocol.json'))
	);
	writeFileSync(path.join(root, 'web', 'bun.lock'), 'synthetic lock fixture\n');
	const fixture = sortFixtureRow();
	writeFileSync(path.join(root, fixture.rel), fixture.content);
	chmodSync(path.join(root, 'bench', 'frontend', 'protocol.json'), 0o444);
	chmodSync(path.join(root, 'web', 'bun.lock'), 0o444);
	chmodSync(path.join(root, fixture.rel), 0o444);
	expect(p.geometry.region_ids).toHaveLength(5);
	return root;
}

// ---- the protocol and literal mask proofs ----

test('the sole screenshot protocol fixes the five owned regions at each viewport', async () => {
	const p = await loadProtocol(ROOT);
	expect(p.geometry.region_ids).toEqual([
		'rail-lockup',
		'top-bar',
		'search-stub',
		'health-chip',
		'phone-tabs'
	]);
	expect(p.geometry.actual_origin_attribute).toBe('data-boxset-region');
	expect(p.geometry.viewports).toEqual({
		'1440x900': [1440, 900],
		'834x1112': [834, 1112],
		'390x844': [390, 844]
	});
	expect(p.geometry.visibility['1440x900']).toEqual({
		'rail-lockup': true,
		'top-bar': true,
		'search-stub': true,
		'health-chip': true,
		'phone-tabs': false
	});
	expect(p.geometry.visibility['834x1112']).toEqual(p.geometry.visibility['1440x900']);
	expect(p.geometry.visibility['390x844']).toEqual({
		'rail-lockup': false,
		'top-bar': true,
		'search-stub': true,
		'health-chip': false,
		'phone-tabs': true
	});
});

test('the reference union is the hand-counted 10000 pixels, nested pixels once', async () => {
	for (const viewport of VIEWPORTS) {
		const [w, h] = viewport.split('x').map(Number);
		const rects = literals(viewport);
		const membership = unionMembership(rects, w, h);
		let count = 0;
		for (const value of membership) count += value;
		expect(count).toBe(10000);
		expect(membership[0]).toBe(1);
		expect(membership[10 * w + 100]).toBe(1); // nested search, counted once
		expect(membership[300 * w + Math.min(500, w - 25)]).toBe(0); // outside every region

		// Independent literal mask oracle: prefix plus a test-local membership
		// fill, hashed without the production helpers.
		const local = new Uint8Array(w * h);
		for (const r of rects) {
			if (!r.visible) continue;
			const [x, y, rw, rh] = r.rect;
			for (let row = y; row < y + rh; row++) {
				for (let col = x; col < x + rw; col++) local[row * w + col] = 1;
			}
		}
		const baseHash = '1'.repeat(64);
		const actHash = '2'.repeat(64);
		expect(maskSha256(viewport, baseHash, actHash, membership)).toBe(
			sha(
				Buffer.concat([Buffer.from(`${viewport}\n${baseHash}\n${actHash}\n`), Buffer.from(local)])
			)
		);
	}
});

// ---- serialized crossing into the real native judge ----

type Verdict = 'PASS' | 'FAIL';
type ExpectedView = { numerator: number; denominator: number; verdict: Verdict; reason: string };
type Case = {
	label: string;
	counts: Record<string, number>;
	outside?: boolean;
	moveActual?: boolean;
	rescaleActual?: boolean;
	hideRegions?: string[];
	wrongReference?: boolean;
	wrongReferenceRect?: boolean;
	code: number;
	overallReason?: string;
	expected: Record<string, ExpectedView>;
};

const pass = (numerator: number, denominator = 10000): ExpectedView => ({
	numerator,
	denominator,
	verdict: 'PASS',
	reason: ''
});
const fail = (numerator: number, reason: string, denominator = 10000): ExpectedView => ({
	numerator,
	denominator,
	verdict: 'FAIL',
	reason
});
const allViews = (view: ExpectedView): Record<string, ExpectedView> =>
	Object.fromEntries(VIEWPORTS.map((viewport) => [viewport, view]));

// The native report is the only place the three per-viewport counts appear.
// Parse it literally so one matching line cannot stand in for the other sizes.
function parseReport(out: string): Map<string, ExpectedView> {
	const lines = out.split('\n').filter((line) => line.startsWith('viewport='));
	expect(lines, out).toHaveLength(3);
	const report = new Map<string, ExpectedView>();
	for (const line of lines) {
		const match = line.match(
			/^viewport=(\S+) numerator=(\d+) denominator=(\d+) ratio=\S+ verdict=(PASS|FAIL) reason=(\S*) mask_sha256=\S+$/
		);
		expect(match, line).not.toBeNull();
		report.set(match![1], {
			numerator: Number(match![2]),
			denominator: Number(match![3]),
			verdict: match![4] as Verdict,
			reason: match![5]
		});
	}
	return report;
}

test('real collector and serializer output cross the native screenshot judge', async () => {
	const p = await loadProtocol(ROOT);
	const cases: Case[] = [
		{
			label: 'per-viewport boundary counts 199/200/201',
			counts: { '1440x900': 199, '834x1112': 200, '390x844': 201 },
			code: 1,
			overallReason: 'screenshot_diff',
			expected: {
				'1440x900': pass(199),
				'834x1112': pass(200),
				'390x844': fail(201, 'screenshot_diff')
			}
		},
		{
			label: 'excluded-only changes count zero at every size',
			counts: { '1440x900': 500, '834x1112': 400, '390x844': 300 },
			outside: true,
			code: 0,
			expected: allViews(pass(0))
		},
		{
			label: 'moved actual chrome never moves the reference mask',
			counts: { '1440x900': 199, '834x1112': 200, '390x844': 198 },
			moveActual: true,
			code: 0,
			expected: {
				'1440x900': pass(199),
				'834x1112': pass(200),
				'390x844': pass(198)
			}
		},
		{
			label: 'rescaled actual chrome keeps the reference counts',
			counts: { '1440x900': 199, '834x1112': 200, '390x844': 198 },
			rescaleActual: true,
			code: 0,
			expected: {
				'1440x900': pass(199),
				'834x1112': pass(200),
				'390x844': pass(198)
			}
		},
		{
			label: 'missing top bar fails at every viewport',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			hideRegions: ['top-bar'],
			code: 1,
			overallReason: 'shell_region_missing',
			expected: allViews(fail(0, 'shell_region_missing'))
		},
		{
			label: 'missing search stub fails at every viewport',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			hideRegions: ['search-stub'],
			code: 1,
			overallReason: 'shell_region_missing',
			expected: allViews(fail(0, 'shell_region_missing'))
		},
		{
			label: 'missing rail lockup fails where the rail is required',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			hideRegions: ['rail-lockup'],
			code: 1,
			overallReason: 'shell_region_missing',
			expected: {
				'1440x900': fail(0, 'shell_region_missing'),
				'834x1112': fail(0, 'shell_region_missing'),
				'390x844': pass(0)
			}
		},
		{
			label: 'missing phone tabs fail on the phone viewport',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			hideRegions: ['phone-tabs'],
			code: 1,
			overallReason: 'shell_region_missing',
			expected: {
				'1440x900': pass(0),
				'834x1112': pass(0),
				'390x844': fail(0, 'shell_region_missing')
			}
		},
		{
			label: 'missing health chip fails where the rail is required',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			hideRegions: ['health-chip'],
			code: 1,
			overallReason: 'shell_region_missing',
			expected: {
				'1440x900': fail(0, 'shell_region_missing'),
				'834x1112': fail(0, 'shell_region_missing'),
				'390x844': pass(0)
			}
		},
		{
			label: 'wrong reference visibility is invalid',
			counts: { '1440x900': 0, '834x1112': 0, '390x844': 0 },
			wrongReference: true,
			code: 3,
			overallReason: 'geometry_malformed',
			expected: {}
		},
		{
			label: 'shifted reference rects change the per-viewport numerator',
			counts: { '1440x900': 199, '834x1112': 200, '390x844': 201 },
			wrongReferenceRect: true,
			code: 0,
			expected: {
				'1440x900': pass(169),
				'834x1112': pass(170),
				'390x844': pass(190)
			}
		}
	];
	const judge = buildJudge();
	const browser = await chromium.launch({ headless: true });
	try {
		const page = await browser.newPage();
		for (const tc of cases) {
			const root = stagedRoot(p);
			const payload: Record<string, unknown>[] = [];
			for (const viewport of p.geometry.viewport_order) {
				const [w, h] = viewport.split('x').map(Number);
				await page.setViewportSize({ width: w, height: h });
				for (const side of ['baseline', 'actual'] as const) {
					const png = await drawPNG(
						page,
						viewport,
						side === 'actual' ? tc.counts[viewport] : 0,
						Boolean(tc.outside && side === 'actual')
					);
					await page.setContent(
						side === 'baseline' ? referenceHTML(viewport) : actualHTML(viewport)
					);
					const geometry = await collect(
						page,
						viewport,
						side === 'baseline' ? 'reference' : 'actual',
						sha(png)
					);
					if (side === 'actual' && tc.hideRegions) {
						for (const region of geometry.regions) {
							if (tc.hideRegions.includes(region.id)) {
								region.visible = false;
								region.rect = [];
							}
						}
					}
					if (side === 'actual' && tc.moveActual) {
						for (const region of geometry.regions) {
							if (region.visible) {
								const [x, y, rw, rh] = region.rect;
								region.rect = [x + 10, y + 10, rw, rh];
							}
						}
					}
					if (side === 'actual' && tc.rescaleActual) {
						for (const region of geometry.regions) {
							if (region.visible) {
								const [x, y, rw, rh] = region.rect;
								region.rect = [
									x,
									y,
									Math.max(1, Math.floor(rw / 2)),
									Math.max(1, Math.floor(rh / 2))
								];
							}
						}
					}
					if (side === 'baseline' && tc.wrongReference) {
						for (const region of geometry.regions) {
							if (region.id === 'health-chip') {
								region.visible = false;
								region.rect = [];
							}
						}
					}
					if (side === 'baseline' && tc.wrongReferenceRect) {
						for (const region of geometry.regions) {
							if (region.visible) {
								const [x, y, rw, rh] = region.rect;
								region.rect = [x + 10, y, rw, rh];
							}
						}
					}
					payload.push(geometry as unknown as Record<string, unknown>);
					payload.push(...chunkRecords(`${side}-${viewport}.png`, png));
				}
			}
			const wire = buildWire(p, screenshotHeader(p, root), payload);
			stageRun(root, TEST_RUN, wire);
			const { code, out } = nativeJudge(judge.bin, root, [
				'-judge',
				path.join(root, 'docs', 'spikes', 'data', TEST_RUN),
				'-suite',
				'screenshot'
			]);
			expect(code, `${tc.label}: ${out}`).toBe(tc.code);
			if (tc.code === 3) {
				// An INVALID wire has no per-viewport result lines.
				expect(out).toContain(`reason=${tc.overallReason}`);
				expect(out).not.toContain('viewport=');
			} else {
				const report = parseReport(out);
				for (const viewport of p.geometry.viewport_order) {
					expect(report.get(viewport), `${tc.label} ${viewport}: ${out}`).toEqual(
						tc.expected[viewport]
					);
				}
				if (tc.code === 0) expect(out).toContain('GATE AC-001 within-0.02');
				else {
					expect(out).not.toContain('GATE AC-001');
					expect(out).toContain(`reason=${tc.overallReason}`);
				}
			}
			chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN, 'samples'), 0o755);
			chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN), 0o755);
			rmSync(root, { recursive: true, force: true });
		}
	} finally {
		await browser.close();
		rmSync(judge.dir, { recursive: true, force: true });
	}
}, 240000);

// ---- acquisition (M7) ------------------------------------------------------------

const PROTO_DOCS: Record<string, true> = {
	'library.html': true,
	'tokens.css': true,
	'app.css': true,
	'navigation.js': true,
	'assets/boxset-icon.svg': true,
	'fonts/archivo-latin.woff2': true,
	'fonts/archivo-latin-ext.woff2': true,
	'fonts/OFL.txt': true
};

const SESSION_FIXTURE = {
	user: {
		id: 1,
		username: 'shelf-owner',
		role: 'admin',
		revision: 1,
		disabled: false,
		createdAt: '2026-10-24T00:00:00Z'
	},
	rights: ['status:read'],
	credential: 'cookie',
	installId: 'aaaaaaaaaaaa',
	restoreEpoch: 1,
	expiresAt: '2099-01-01T00:00:00Z',
	localBypassEnabled: false,
	canLogout: true
};

const STATUS_FIXTURE = {
	state: 'ready',
	version: 'test',
	schemaVersion: 4,
	restoreEpoch: 1,
	startedAt: '2026-10-24T00:00:00Z',
	timings: { migrationMs: 0, recoveryMs: 0 },
	goMemLimitBytes: 1048576,
	goroutines: 1
};

// Integration waits track the real dev server's readiness and termination
// grace, so they use the platform clock rather than fake time.
function delay(ms: number): Promise<void> {
	const { promise, resolve } = Promise.withResolvers<void>();
	setTimeout(resolve, ms);
	return promise;
}

const CONTENT_TYPES: Record<string, string> = {
	'.html': 'text/html',
	'.css': 'text/css',
	'.js': 'text/javascript',
	'.svg': 'image/svg+xml',
	'.woff2': 'font/woff2',
	'.txt': 'text/plain'
};

function prototypeServer(directory: string): Promise<{ port: number; close: () => void }> {
	const server = createServer((request, response) => {
		const { pathname } = new URL(request.url ?? '/', 'http://127.0.0.1');
		const rel = (pathname === '/' ? '/library.html' : pathname).replace(/^\/+/, '');
		const notFound = () => {
			response.writeHead(404);
			response.end('not found');
		};
		if (!PROTO_DOCS[rel]) return notFound();
		readFile(path.join(directory, rel)).then((bytes) => {
			response.writeHead(200, {
				'content-type': CONTENT_TYPES[path.extname(rel)] ?? 'application/octet-stream'
			});
			response.end(bytes);
		}, notFound);
	});
	const { promise, resolve } = Promise.withResolvers<{ port: number; close: () => void }>();
	server.listen(0, '127.0.0.1', () => {
		resolve({ port: (server.address() as AddressInfo).port, close: () => server.close() });
	});
	return promise;
}

async function settle(page: Page): Promise<void> {
	await page.evaluate(async () => {
		await document.fonts.ready;
		const { promise, resolve } = Promise.withResolvers<void>();
		requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
		await promise;
	});
}

async function capture(
	page: Page,
	viewport: string,
	mode: 'reference' | 'actual'
): Promise<{ geometry: GeometryRecord; png: Uint8Array }> {
	const before = await page.evaluate(collectGeometry, {
		viewport,
		mode,
		pngSha256: '0'.repeat(64)
	});
	const png = new Uint8Array(
		await page.screenshot({ type: 'png', animations: 'disabled', caret: 'hide' })
	);
	const after = await page.evaluate(collectGeometry, {
		viewport,
		mode,
		pngSha256: '0'.repeat(64)
	});
	if (JSON.stringify(before.regions) !== JSON.stringify(after.regions)) {
		throw new Error('geometry_unstable');
	}
	return {
		geometry: { ...before, png_sha256: sha(png) },
		png
	};
}

async function acquireScreenshot(outPath: string): Promise<void> {
	const runMatch = outPath.match(
		/docs\/spikes\/data\/(bench-\d{8}T\d{6}Z)\/samples\/samples\.jsonl$/
	);
	if (!runMatch) throw new Error('out_path');
	const run = runMatch[1];
	// A bench publishes into a precreated root; a fresh smoke path may not exist.
	mkdirSync(path.dirname(outPath), { recursive: true });
	const prototype = path.join(ROOT, 'design', 'prototype');
	if (!existsSync(path.join(prototype, 'library.html'))) throw new Error('prototype_missing');
	const p = await loadProtocol(ROOT);
	const manifestPath =
		process.env.BOXSET_FRONTEND_MANIFEST ??
		(existsSync(path.join(ROOT, 'inputs.sha256'))
			? path.join(ROOT, 'inputs.sha256')
			: '/usr/local/share/boxset/inputs.sha256');
	const manifest = await readFile(manifestPath, 'utf8');
	const protocolBytes = await readFile(path.join(ROOT, p.sources.protocol_path));
	const lockBytes = await readFile(path.join(ROOT, p.sources.lock_path));
	const startUnixMs = Date.now();

	const prototypeHTTP = await prototypeServer(prototype);
	const vite = spawn(
		'bun',
		['--bun', 'vite', '--port', '5199', '--strictPort', '--host', '127.0.0.1'],
		{
			cwd: path.join(ROOT, 'web'),
			stdio: 'ignore'
		}
	);
	const base = 'http://127.0.0.1:5199';
	let browser: Browser | undefined;
	try {
		const deadline = Date.now() + 30000;
		// Local dev-server readiness probe, outside the app API client.
		const probe = globalThis.fetch;
		for (;;) {
			try {
				const response = await probe(base + '/');
				if (response.ok) break;
			} catch {
				// not ready yet
			}
			if (Date.now() > deadline) throw new Error('vite_readiness');
			await delay(200);
		}
		browser = await chromium.launch({ headless: true });
		const payload: Record<string, unknown>[] = [];
		for (const viewport of p.geometry.viewport_order) {
			const [width, height] = p.geometry.viewports[viewport];
			const context = await browser.newContext({
				viewport: { width, height },
				deviceScaleFactor: 1,
				colorScheme: 'dark',
				reducedMotion: 'reduce'
			});
			// The network-none dev container reports the tab offline and hidden,
			// so the page would render its offline notice instead of the shell.
			await context.addInitScript(() => {
				Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => true });
				Object.defineProperty(document, 'visibilityState', {
					configurable: true,
					get: () => 'visible'
				});
			});
			await context.route('**/*', (route) => {
				const host = new URL(route.request().url()).hostname;
				if (host === '127.0.0.1' || host === 'localhost') return route.continue();
				return route.abort();
			});
			// Synthetic signed-in fixture responses, never real credentials.
			await context.route('**/ping', (route) =>
				route.fulfill({ status: 200, headers: { 'X-Boxset-State': 'ready' }, body: '' })
			);
			await context.route('**/api/v1/session', (route) => route.fulfill({ json: SESSION_FIXTURE }));
			await context.route('**/api/v1/system/status', (route) =>
				route.fulfill({ json: STATUS_FIXTURE })
			);

			const baselinePage = await context.newPage();
			await baselinePage.goto(`http://127.0.0.1:${prototypeHTTP.port}/library.html`);
			await settle(baselinePage);
			await baselinePage.addStyleTag({
				content: '*,*::before,*::after{transition:none!important;animation:none!important}'
			});
			const baseline = await capture(baselinePage, viewport, 'reference');
			payload.push(baseline.geometry as unknown as Record<string, unknown>);
			payload.push(...chunkRecords(baseline.geometry.name, baseline.png));
			await baselinePage.close();

			const actualPage = await context.newPage();
			await actualPage.goto(base + '/');
			const visibility = p.geometry.visibility[viewport];
			for (const id of p.geometry.region_ids) {
				await actualPage.waitForSelector(`[data-boxset-region="${id}"]`, {
					state: visibility[id] ? 'visible' : 'attached'
				});
			}
			await settle(actualPage);
			await actualPage.addStyleTag({
				content: '*,*::before,*::after{transition:none!important;animation:none!important}'
			});
			const actual = await capture(actualPage, viewport, 'actual');
			payload.push(actual.geometry as unknown as Record<string, unknown>);
			payload.push(...chunkRecords(actual.geometry.name, actual.png));
			await actualPage.close();
			await context.close();
		}
		const header = {
			kind: 'frontend',
			schema: 1,
			suite: 'screenshot',
			run,
			golden: false,
			inputs_sha256: sha(manifest),
			protocol_sha256: sha(protocolBytes),
			sources_sha256: sourcesSubsetSha256(manifest, p),
			lock_sha256: sha(lockBytes),
			bun: (process.versions as Record<string, string | undefined>).bun ?? 'bun',
			browser: browser.version(),
			start_unix_ms: startUnixMs,
			end_unix_ms: Date.now()
		};
		const wire = buildWire(p, header, payload);
		await writeFile(outPath, wire);
		console.log('FRONTEND-SAMPLES-WRITTEN');
	} catch (error) {
		const reason = error instanceof Error ? error.message : 'acquisition';
		console.error(
			`FRONTEND-SAMPLES-FAILED reason=${reason.replace(/[^a-z0-9_]/gi, '_').slice(0, 64)}`
		);
		throw error;
	} finally {
		if (browser) {
			await Promise.race([browser.close(), delay(5000)]);
		}
		vite.kill();
		prototypeHTTP.close();
		await Promise.race([once(vite, 'exit'), delay(5000)]);
	}
}

test.skipIf(!SAMPLES)(
	'acquisition writes the six owned screenshots',
	async () => {
		const log = vi.spyOn(console, 'log');
		try {
			await acquireScreenshot(SAMPLES!);
			// Assert while the spy still holds its call history; mockRestore
			// clears it.
			expect(log).toHaveBeenCalledWith('FRONTEND-SAMPLES-WRITTEN');
		} finally {
			log.mockRestore();
		}
		const p = await loadProtocol(ROOT);
		const lines = (await readFile(SAMPLES!, 'utf8')).trimEnd().split('\n');
		const run = SAMPLES!.match(/bench-\d{8}T\d{6}Z/)?.[0];
		expect(run).toBeDefined();
		const header = JSON.parse(lines[0]);
		expect(header).toMatchObject({
			kind: 'frontend',
			schema: 1,
			suite: 'screenshot',
			run,
			golden: false
		});
		const records = lines.slice(1, -1).map((line) => JSON.parse(line) as Record<string, unknown>);
		const geometryNames = records
			.filter((record) => record.kind === 'geometry')
			.map((record) => record.name as string);
		expect(geometryNames.sort()).toEqual([...p.geometry.png_names].sort());
		const pngNames = records
			.filter((record) => record.kind === 'png')
			.map((record) => record.name as string);
		expect(new Set(pngNames)).toEqual(new Set(p.geometry.png_names));
		for (const name of p.geometry.png_names) {
			const indexes = records
				.filter((record) => record.kind === 'png' && record.name === name)
				.map((record) => record.index as number);
			expect(indexes).toEqual([...Array(indexes.length).keys()]);
		}
		const terminal = JSON.parse(lines[lines.length - 1]);
		expect(terminal).toMatchObject({
			kind: 'terminal',
			complete: true,
			records: lines.length
		});
		expect(terminal.payload_sha256).toBe(
			sha(
				lines
					.slice(1, -1)
					.map((line) => line + '\n')
					.join('')
			)
		);
	},
	600000
);
