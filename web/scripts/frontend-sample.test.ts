import { createHash } from 'node:crypto';
import {
	chmodSync,
	mkdirSync,
	mkdtempSync,
	readFileSync,
	readdirSync,
	rmSync,
	writeFileSync
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { expect, test } from 'vitest';
import { chromium, type Page } from 'playwright';
import {
	buildWire,
	canonicalSubject,
	collectGeometry,
	loadProtocol,
	maskSha256,
	repoRootFrom,
	sourcesSubsetSha256,
	unionMembership,
	type GeometryRecord,
	type Protocol
} from './frontend-sample';

// The provider proofs read the sole protocol and the committed golden run
// first, then cross actual collector/serializer output into the real native
// judge. Expected membership and counts are literal, hand-counted oracles,
// never the production mask helpers.
const ROOT = repoRootFrom(process.cwd());
const GOLDEN_RUN = 'bench-20000101T000001Z';
const TEST_RUN = 'bench-20261017T101500Z';
const TEST_INPUTS = 'b'.repeat(64);
const TEST_IMAGE = 'sha256:' + 'a'.repeat(64);
const BASE_UNIX = Date.UTC(2026, 9, 17, 10, 15, 0) / 1000;

function sha(data: Uint8Array | string): string {
	return createHash('sha256').update(data).digest('hex');
}

async function protocol(): Promise<Protocol> {
	return loadProtocol(ROOT);
}

// The literal owned-mask fixture, hand-counted: desktop union is lockup
// 80x50 (4000) plus top bar 150x40 (6000); the search rectangle is nested and
// the health chip coincident, so neither adds pixels. Phone union is top bar
// 200x35 (7000) plus tabs 150x20 (3000). 10000 owned pixels at every viewport.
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
	const rects = viewport === '390x844' ? PHONE_RECTS : DESKTOP_RECTS;
	const divs = rects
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

// One deterministic full-viewport PNG drawn in the browser; changed flips the
// first n pixels row-major inside the viewport's owned diff rectangle.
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
			for (let i = 0; i < changed; i++) {
				if (outside) ctx.fillRect(500 + i, 500, 1, 1);
				else ctx.fillRect(i % rectW, Math.floor(i / rectW), 1, 1);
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

function stageRun(
	root: string,
	run: string,
	samples: string,
	extra: Record<string, string> = {}
): { manifest: string } {
	const dir = path.join(root, 'docs', 'spikes', 'data', run);
	mkdirSync(path.join(dir, 'samples'), { recursive: true });
	for (const stage of ['before', 'during', 'after']) {
		writeFileSync(path.join(dir, `${stage}.json`), JSON.stringify(facts(stage)) + '\n');
	}
	writeFileSync(path.join(dir, 'samples', 'samples.jsonl'), samples);
	for (const [name, content] of Object.entries(extra)) {
		writeFileSync(path.join(dir, name), content);
	}
	for (const p of [
		path.join(dir, 'before.json'),
		path.join(dir, 'during.json'),
		path.join(dir, 'after.json'),
		path.join(dir, 'samples', 'samples.jsonl'),
		...Object.keys(extra).map((name) => path.join(dir, name))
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
	return { manifest };
}

function nativeJudge(root: string, args: string[]): { code: number; out: string } {
	const result = Bun.spawnSync(['go', 'run', './bench/frontend', ...args], {
		cwd: ROOT,
		env: {
			...process.env,
			BOXSET_FRONTEND_IMAGE_ROOT: root,
			BOXSET_FRONTEND_MANIFEST: path.join(root, 'inputs.sha256')
		},
		stdout: 'pipe',
		stderr: 'pipe'
	});
	return {
		code: result.exitCode,
		out: result.stdout.toString() + result.stderr.toString()
	};
}

// headerSources computes the admitted subset hash independently of the
// production helper: the staged image holds exactly the protocol and the lock
// fixture under admitted paths.
function headerSources(root: string, p: Protocol): string {
	const rows = [
		`${sha(readFileSync(path.join(root, 'bench', 'frontend', 'protocol.json')))}  bench/frontend/protocol.json`,
		`${sha(readFileSync(path.join(root, 'web', 'bun.lock')))}  web/bun.lock`
	].sort();
	const expected = sha(rows.join('\n') + '\n');
	// The production recipe must agree with the independent literal oracle.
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

// ---- the proofs ----

test('the sole protocol and the committed golden run load first', async () => {
	const p = await protocol();
	expect(p.spike.rows).toBe(100000);
	expect(p.spike.posters).toBe(10000);
	expect(p.spike.events).toBe(1000);
	expect(p.spike.refetch_window_ms).toBe(250);
	expect(p.spike.inp_median_cap_ms).toBe(100);
	expect(p.spike.aa_spread_stop_ms).toBe(100);
	expect(p.spike.heap_cap_bytes).toBe(150000000);
	expect(p.spike.fling_cpu_rate).toBe(6);
	expect(p.golden.run).toBe(GOLDEN_RUN);
	expect(p.golden.mark).toBe(true);

	const golden = readFileSync(
		path.join(ROOT, 'docs', 'spikes', 'data', GOLDEN_RUN, 'samples', 'samples.jsonl'),
		'utf8'
	);
	const lines = golden.trimEnd().split('\n');
	const header = JSON.parse(lines[0]);
	expect(header.kind).toBe('frontend');
	expect(header.suite).toBe('screenshot');
	expect(header.run).toBe(GOLDEN_RUN);
	expect(header.golden).toBe(true);
	const host = JSON.parse(lines[1]);
	expect(host.kind).toBe('host');
	expect(host.facts).toHaveLength(3);
	// Self-consistent header-to-envelope identity (DEC-019).
	expect(header.inputs_sha256).toBe(host.facts[0].inputs);
	expect(header.sources_sha256).toBe(host.sources_sha256);
	expect(header.protocol_sha256).toBe(host.protocol_sha256);
	expect(header.lock_sha256).toBe(host.lock_sha256);
	const terminal = JSON.parse(lines[lines.length - 1]);
	expect(terminal.kind).toBe('terminal');
	expect(terminal.complete).toBe(true);
	expect(terminal.records).toBe(lines.length);
	const payloadBytes = lines
		.slice(1, -1)
		.map((line) => line + '\n')
		.join('');
	expect(terminal.payload_sha256).toBe(sha(payloadBytes));
	const approval = JSON.parse(
		readFileSync(path.join(ROOT, 'docs', 'spikes', 'data', GOLDEN_RUN, 'approval.json'), 'utf8')
	);
	expect(approval.kind).toBe('screenshot-owner-approval');
	expect(approval.decision).toBe('approve-exact-diff');
	expect(approval.owner_words).toContain(GOLDEN_RUN);
});

test('the fixed-origin collector matches literal geometry at all three viewports', async () => {
	const browser = await chromium.launch({ headless: true });
	try {
		const page = await browser.newPage();
		for (const viewport of ['1440x900', '834x1112', '390x844']) {
			const [w, h] = viewport.split('x').map(Number);
			await page.setViewportSize({ width: w, height: h });
			const expected = viewport === '390x844' ? PHONE_RECTS : DESKTOP_RECTS;
			await page.setContent(referenceHTML(viewport));
			const reference = await collect(page, viewport, 'reference', '0'.repeat(64));
			expect(reference.regions).toEqual(expected);
			expect(reference.name).toBe(`baseline-${viewport}.png`);
			await page.setContent(actualHTML(viewport));
			const actual = await collect(page, viewport, 'actual', '0'.repeat(64));
			expect(actual.regions).toEqual(expected);
			expect(actual.name).toBe(`actual-${viewport}.png`);
		}
		// Missing, duplicate and unexpectedly hidden origins fail closed.
		await page.setViewportSize({ width: 1440, height: 900 });
		await page.setContent(
			referenceHTML('1440x900').replace('<div class="lockup"', '<div class="lockup-x"')
		);
		await expect(collect(page, '1440x900', 'reference', '0'.repeat(64))).rejects.toThrow(
			'origin count 0'
		);
		await page.setContent(
			referenceHTML('1440x900') +
				'<div class="rail"><div class="lockup" style="position:absolute;left:0;top:0;width:80px;height:50px"></div></div>'
		);
		await expect(collect(page, '1440x900', 'reference', '0'.repeat(64))).rejects.toThrow(
			'origin count 2'
		);
		await page.setContent(
			actualHTML('1440x900').replace(
				'data-boxset-region="rail-lockup" style="position:absolute',
				'data-boxset-region="rail-lockup" style="display:none;position:absolute'
			)
		);
		await expect(collect(page, '1440x900', 'actual', '0'.repeat(64))).rejects.toThrow(
			'visibility mismatch'
		);
		await expect(collect(page, '1024x768', 'actual', '0'.repeat(64))).rejects.toThrow(
			'unknown viewport'
		);
	} finally {
		await browser.close();
	}
});

test('the owned union is the hand-counted 10000 pixels, nested pixels once', async () => {
	const p = await protocol();
	for (const [viewport, rects] of [
		['1440x900', DESKTOP_RECTS],
		['834x1112', DESKTOP_RECTS],
		['390x844', PHONE_RECTS]
	] as const) {
		const [w, h] = viewport.split('x').map(Number);
		const membership = unionMembership(rects as GeometryRecord['regions'], w, h);
		let count = 0;
		for (const v of membership) count += v;
		expect(count).toBe(10000);
		expect(membership[0]).toBe(1);
		expect(membership[10 * w + 100]).toBe(1); // nested search, counted once
		expect(membership[500 * w + 500]).toBe(0); // outside every owned rect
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
		const expected = sha(
			Buffer.concat([Buffer.from(`${viewport}\n${baseHash}\n${actHash}\n`), Buffer.from(local)])
		);
		expect(maskSha256(viewport, baseHash, actHash, membership)).toBe(expected);
		expect(p.geometry.viewports[viewport]).toEqual([w, h]);
	}
});

test('actual serialized collector output crosses into the native judge', async () => {
	const p = await protocol();
	const browser = await chromium.launch({ headless: true });
	try {
		const page = await browser.newPage();
		for (const tc of [
			{ changed: 199, outside: false, code: 0, counts: 'numerator=199 denominator=10000' },
			{ changed: 200, outside: false, code: 0, counts: 'numerator=200 denominator=10000' },
			{ changed: 201, outside: false, code: 1, counts: 'numerator=201 denominator=10000' },
			{ changed: 500, outside: true, code: 0, counts: 'numerator=0 denominator=10000' }
		]) {
			const root = mkdtempSync(path.join(tmpdir(), 'frontend-sample-crossing-'));
			mkdirSync(path.join(root, 'bench', 'frontend'), { recursive: true });
			mkdirSync(path.join(root, 'web'), { recursive: true });
			writeFileSync(
				path.join(root, 'bench', 'frontend', 'protocol.json'),
				readFileSync(path.join(ROOT, 'bench', 'frontend', 'protocol.json'))
			);
			writeFileSync(path.join(root, 'web', 'bun.lock'), 'synthetic lock fixture\n');
			chmodSync(path.join(root, 'bench', 'frontend', 'protocol.json'), 0o444);
			chmodSync(path.join(root, 'web', 'bun.lock'), 0o444);
			const payload: Record<string, unknown>[] = [];
			for (const viewport of p.geometry.viewport_order) {
				const [w, h] = viewport.split('x').map(Number);
				await page.setViewportSize({ width: w, height: h });
				for (const side of ['baseline', 'actual'] as const) {
					const png = await drawPNG(
						page,
						viewport,
						side === 'actual' ? tc.changed : 0,
						tc.outside && side === 'actual'
					);
					const pngHash = sha(png);
					await page.setContent(
						side === 'baseline' ? referenceHTML(viewport) : actualHTML(viewport)
					);
					const geometry = await collect(
						page,
						viewport,
						side === 'baseline' ? 'reference' : 'actual',
						pngHash
					);
					payload.push(geometry as unknown as Record<string, unknown>);
					payload.push(...chunkRecords(`${side}-${viewport}.png`, png));
				}
			}
			const wire = buildWire(p, screenshotHeader(p, root), payload);
			stageRun(root, TEST_RUN, wire);
			const { code, out } = nativeJudge(root, [
				'-judge',
				path.join(root, 'docs', 'spikes', 'data', TEST_RUN),
				'-suite',
				'screenshot'
			]);
			expect(code, out).toBe(tc.code);
			expect(out).toContain(tc.counts);
			if (tc.code === 0) expect(out).toContain('GATE AC-001 within-0.02');
			else expect(out).toContain('reason=screenshot_diff');
			expect(out).not.toContain('GATE AC-001 accepted');
			chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN, 'samples'), 0o755);
			chmodSync(path.join(root, 'docs', 'spikes', 'data', TEST_RUN), 0o755);
			rmSync(root, { recursive: true, force: true });
		}
	} finally {
		await browser.close();
	}
}, 240000);

test('the wire serializer binds the terminal and refuses oversize records', async () => {
	const p = await protocol();
	const header = {
		kind: 'frontend',
		schema: 1,
		suite: 'spike',
		run: TEST_RUN,
		golden: false,
		inputs_sha256: TEST_INPUTS,
		protocol_sha256: '0'.repeat(64),
		sources_sha256: '0'.repeat(64),
		lock_sha256: '0'.repeat(64),
		bun: '1.4.3',
		browser: 'chromium-test',
		start_unix_ms: 0,
		end_unix_ms: 1
	};
	const wire = buildWire(p, header, []);
	const lines = wire.trimEnd().split('\n');
	expect(lines).toHaveLength(2);
	const terminal = JSON.parse(lines[1]);
	expect(terminal.records).toBe(2);
	expect(terminal.payload_sha256).toBe(sha(''));
	expect(() => buildWire(p, header, [{ kind: 'sample', blob: 'x'.repeat(17000) }])).toThrow(
		'line oversized'
	);
	expect(() =>
		buildWire(
			p,
			header,
			Array.from({ length: 33000 }, () => ({ kind: 'sample' }))
		)
	).toThrow('too many records');
});

test('the canonical subject is fixed-key-order compact JSON with integer counts', async () => {
	const p = await protocol();
	// Caller insertion order is deliberately scrambled: the producer must
	// serialize in the protocol's key order, not the caller's.
	const viewport = {
		reason: 'screenshot_diff',
		verdict: 'FAIL',
		denominator: 10000,
		numerator: 201,
		mask_sha256: '5'.repeat(64),
		actual_geometry_sha256: '6'.repeat(64),
		baseline_geometry_sha256: '7'.repeat(64),
		actual_png_sha256: '8'.repeat(64),
		baseline_png_sha256: '9'.repeat(64),
		viewport: '1440x900'
	};
	const fields = {
		viewports: [viewport],
		qualification: 'eligible',
		raw_reason: 'screenshot_diff',
		raw_verdict: 'FAIL',
		samples_sha256: '4'.repeat(64),
		after_sha256: '3'.repeat(64),
		during_sha256: '2'.repeat(64),
		before_sha256: '1'.repeat(64),
		browser: 'chromium-test',
		bun: '1.4.3',
		lock_sha256: 'e'.repeat(64),
		protocol_sha256: 'd'.repeat(64),
		sources_sha256: 'c'.repeat(64),
		inputs_sha256: TEST_INPUTS,
		image: TEST_IMAGE,
		run: TEST_RUN,
		suite: 'screenshot',
		schema: 1
	};
	const { bytes, sha256 } = canonicalSubject(p, fields);
	// The literal oracle: the exact compact bytes in the protocol's key order.
	const literal =
		`{"schema":1,"suite":"screenshot","run":"${TEST_RUN}","image":"${TEST_IMAGE}",` +
		`"inputs_sha256":"${TEST_INPUTS}","sources_sha256":"${'c'.repeat(64)}",` +
		`"protocol_sha256":"${'d'.repeat(64)}","lock_sha256":"${'e'.repeat(64)}",` +
		`"bun":"1.4.3","browser":"chromium-test","before_sha256":"${'1'.repeat(64)}",` +
		`"during_sha256":"${'2'.repeat(64)}","after_sha256":"${'3'.repeat(64)}",` +
		`"samples_sha256":"${'4'.repeat(64)}","raw_verdict":"FAIL","raw_reason":"screenshot_diff",` +
		`"qualification":"eligible","viewports":[{"viewport":"1440x900",` +
		`"baseline_png_sha256":"${'9'.repeat(64)}","actual_png_sha256":"${'8'.repeat(64)}",` +
		`"baseline_geometry_sha256":"${'7'.repeat(64)}","actual_geometry_sha256":"${'6'.repeat(64)}",` +
		`"mask_sha256":"${'5'.repeat(64)}","numerator":201,"denominator":10000,` +
		`"verdict":"FAIL","reason":"screenshot_diff"}]}\n`;
	expect(bytes).toBe(literal);
	expect(sha256).toBe(sha(literal));
	expect(p.screenshot.subject_keys[0]).toBe('schema');
	expect(bytes).not.toContain('ratio');
	const missing = { ...fields } as Record<string, unknown>;
	delete missing.viewports;
	expect(() => canonicalSubject(p, missing)).toThrow('subject: missing viewports');
});
