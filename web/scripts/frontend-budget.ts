// The shell budget report: cold LCP, CLS, warm navigation, INP, 4× scroll
// frame rate, bundle size and heap soak. Only the initial shell JS byte count
// is enforced by the native judge; every other row is reported.
//
// The bundle step builds an isolated copy of web/ with the pseudo-locale and
// ten temporary placeholder catalogues, so the shipped catalogues and locks
// never change. The browser step reuses the spike fixture's synthetic
// ready-session routes through the shell's own dev server. Spawned builds,
// Vite and Chromium receive only the bounded environment below.
import {
	cpSync,
	existsSync,
	mkdirSync,
	mkdtempSync,
	readFileSync,
	rmSync,
	statSync,
	symlinkSync,
	writeFileSync
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright';
import {
	buildWire,
	loadProtocol,
	repoRootFrom,
	sha256Hex,
	sourcesSubsetSha256,
	type EventTimingObserverInit,
	type Protocol
} from './frontend-sample';

// Bun runs these scripts; @types/bun is not in the checked program, so declare
// only the members used here.
declare const Bun: {
	version: string;
	spawn(
		command: string[],
		options: { cwd: string; env?: Record<string, string>; stdout: 'ignore'; stderr: 'ignore' }
	): { kill(): void; exited: Promise<number> };
	spawnSync(
		command: string[],
		options: { cwd: string; env: Record<string, string>; stdout: 'pipe'; stderr: 'pipe' }
	): { exitCode: number };
	write(path: string, data: string): Promise<number>;
	gzipSync(data: Uint8Array, options: { level: number }): Uint8Array;
};

export const PLACEHOLDER_LOCALES = ['es', 'fr', 'de', 'it', 'pt', 'nl', 'sv', 'pl', 'tr', 'ja'];
export const PSEUDO_LOCALE = 'en-XA';
export const IDENTITY_IDS = ['C06', 'WP-04', 'PI-018'] as const;
export const IDENTITY_CATEGORIES = [
	'foreground',
	'background',
	'downstream-work',
	'intervention'
] as const;

export type IdentityState = 'pending' | 'not-executed';
export type HarnessIdentity = {
	id: (typeof IDENTITY_IDS)[number];
	category: (typeof IDENTITY_CATEGORIES)[number];
	state: IdentityState;
	pass: false;
};
export type HarnessRecord = {
	schema: 1;
	kind: 'frontend-harness-identities';
	identities: HarnessIdentity[];
};
export type VisitMeasurements = {
	lcp_ms: number;
	cls: number;
	warm_nav_ms: number;
	inp_ms: number;
};
export type VisitSummary = {
	lcp_ms: number;
	cls: number;
	warm_nav_ms: number;
	inp_p75_ms: number;
	visits: VisitMeasurements[];
};
export type ShellMeasurements = {
	lcp_ms: number;
	cls: number;
	warm_nav_ms: number;
	inp_p75_ms: number;
	scroll_fps: number;
	shell_js_bytes: number;
	heap_bytes: number;
	locales: number;
};

export type ShellProtocol = Protocol & {
	sample: { shell_metrics: Record<string, string> };
	shell: {
		enforced: Record<string, number>;
		locales_required: number;
		identity_metrics: string[];
		identity_values: { pending: number; not_executed: number };
	};
};

const SHELL_ROWS = [
	'lcp_ms',
	'cls',
	'warm_nav_ms',
	'inp_p75_ms',
	'scroll_fps',
	'shell_js_bytes',
	'heap_bytes',
	'locales'
] as const;

const IDENTITY_METRICS: Record<(typeof IDENTITY_IDS)[number], string> = {
	C06: 'identity_c06',
	'WP-04': 'identity_wp04',
	'PI-018': 'identity_pi018'
};

const ENV_KEYS = [
	'PATH',
	'HOME',
	'TMPDIR',
	'LANG',
	'LC_ALL',
	'XDG_CACHE_HOME',
	'BUN_INSTALL_CACHE_DIR',
	'BUN_RUNTIME_TRANSPILER_CACHE_PATH',
	'PLAYWRIGHT_BROWSERS_PATH',
	'PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD',
	'DO_NOT_TRACK'
];

declare global {
	interface Window {
		__budget?: {
			lcp: number;
			cls: number;
			entries: { interactionId: number; duration: number; startTime: number }[];
		};
	}
}

// A spawned process sees only these keys plus the explicit extras. Owner and
// CI variables (including every inherited BOXSET_* token) never cross.
export function boundedEnv(extra: Record<string, string> = {}): Record<string, string> {
	const env: Record<string, string> = {};
	for (const key of ENV_KEYS) {
		const value = process.env[key];
		if (value !== undefined) env[key] = value;
	}
	return { ...env, ...extra };
}

export function buildHarnessRecord(state: IdentityState): HarnessRecord {
	const identities: HarnessIdentity[] = [];
	for (const id of IDENTITY_IDS) {
		for (const category of IDENTITY_CATEGORIES) {
			identities.push({ id, category, state, pass: false });
		}
	}
	return { schema: 1, kind: 'frontend-harness-identities', identities };
}

export function identitySummary(record: HarnessRecord): string {
	const ids = new Set(record.identities.map((identity) => identity.id)).size;
	const categories = new Set(record.identities.map((identity) => identity.category)).size;
	const states = [...new Set(record.identities.map((identity) => identity.state))].sort();
	const passed = record.identities.filter((identity) => identity.pass).length;
	return `ids=${ids} categories=${categories} state=${states.join(',')} pass=${passed}`;
}

export function writeIdentityRecord(file: string, record: HarnessRecord): void {
	mkdirSync(path.dirname(file), { recursive: true });
	writeFileSync(file, JSON.stringify(record) + '\n');
}

function identityWireValue(
	record: HarnessRecord,
	protocol: ShellProtocol,
	id: (typeof IDENTITY_IDS)[number]
): number {
	const rows = record.identities.filter((identity) => identity.id === id);
	const states = new Set(rows.map((identity) => identity.state));
	if (rows.length !== IDENTITY_CATEGORIES.length || states.size !== 1) {
		throw new Error('identity_mixed');
	}
	const state = rows[0].state;
	return state === 'pending'
		? protocol.shell.identity_values.pending
		: protocol.shell.identity_values.not_executed;
}

// The canonical shell payload. The three wire identity rows derive from the
// bounded harness record; its four categories per ID stay pending/not-executed
// and never become a runtime pass.
export function shellPayload(
	protocol: ShellProtocol,
	measurements: ShellMeasurements,
	record: HarnessRecord = buildHarnessRecord('pending')
): Record<string, unknown>[] {
	const rows: Record<string, unknown>[] = [];
	for (const metric of SHELL_ROWS) {
		const unit = protocol.sample.shell_metrics[metric];
		if (!unit) throw new Error(`budget: unknown metric ${metric}`);
		const value = measurements[metric];
		if (!Number.isFinite(value) || value < 0) throw new Error(`budget: invalid ${metric}`);
		if (metric === 'shell_js_bytes' && !(value > 0)) {
			throw new Error('budget: missing shell_js_bytes');
		}
		rows.push({
			kind: 'sample',
			visit: 1,
			phase: 'measured',
			metric,
			value,
			unit,
			cpu_rate: metric === 'scroll_fps' ? 4 : 1,
			sequence: rows.length,
			interaction_id: 0,
			start_ms: 0,
			end_ms: 0
		});
	}
	for (const metric of protocol.shell.identity_metrics) {
		const unit = protocol.sample.shell_metrics[metric];
		const entry = Object.entries(IDENTITY_METRICS).find(([, wire]) => wire === metric);
		if (!unit || !entry) throw new Error(`budget: unknown identity ${metric}`);
		rows.push({
			kind: 'sample',
			visit: 1,
			phase: 'measured',
			metric,
			value: identityWireValue(record, protocol, entry[0] as (typeof IDENTITY_IDS)[number]),
			unit,
			cpu_rate: 1,
			sequence: rows.length,
			interaction_id: 0,
			start_ms: 0,
			end_ms: 0
		});
	}
	return rows;
}

function delay(ms: number): Promise<void> {
	const { promise, resolve } = Promise.withResolvers<void>();
	setTimeout(resolve, ms);
	return promise;
}

function median(values: number[]): number {
	const sorted = [...values].sort((a, b) => a - b);
	return sorted[Math.floor((sorted.length - 1) / 2)];
}

// Nearest-rank p75 of the five visit INPs.
function p75(values: number[]): number {
	const sorted = [...values].sort((a, b) => a - b);
	return sorted[Math.ceil(0.75 * sorted.length) - 1];
}

// Every raw visit stays with its aggregate; the report uses the median of LCP,
// CLS and warm navigation and the nearest-rank p75 of the five visit INPs.
export function summarizeVisits(visits: VisitMeasurements[]): VisitSummary {
	if (visits.length !== 5) throw new Error('visits_missing');
	for (const visit of visits) {
		for (const value of Object.values(visit)) {
			if (!Number.isFinite(value) || value < 0) throw new Error('visit_missing');
		}
		if (!(visit.lcp_ms > 0) || !(visit.warm_nav_ms > 0) || !(visit.inp_ms > 0)) {
			throw new Error('visit_missing');
		}
	}
	return {
		lcp_ms: median(visits.map((visit) => visit.lcp_ms)),
		cls: median(visits.map((visit) => visit.cls)),
		warm_nav_ms: median(visits.map((visit) => visit.warm_nav_ms)),
		inp_p75_ms: p75(visits.map((visit) => visit.inp_ms)),
		visits: visits.map((visit) => ({ ...visit }))
	};
}

export function requirePositiveHeap(usedSize: number): number {
	if (!(usedSize > 0) || !Number.isFinite(usedSize)) throw new Error('heap_missing');
	return usedSize;
}

// Initial shell JS is every .js file the generated 200.html loads or
// preloads. Route-only chunks are not referenced there, so they stay out.
// Each file is gzipped separately and the compressed sizes are summed.
export function initialShellJsBytes(dist: string): number {
	const html = readFileSync(path.join(dist, '200.html'), 'utf8');
	const refs = new Set<string>();
	for (const match of html.matchAll(/(?:src|href)="([^"]+\.js)(?:\?[^"]*)?"/g)) {
		const rel = match[1];
		const appAt = rel.indexOf('_app/');
		if (appAt < 0) continue;
		refs.add(rel.slice(appAt));
	}
	if (refs.size === 0) throw new Error('bundle_graph');
	let total = 0;
	for (const rel of refs) {
		const file = path.join(dist, rel);
		if (!existsSync(file) || !statSync(file).isFile()) throw new Error('bundle_missing');
		total += Bun.gzipSync(readFileSync(file), { level: 9 }).byteLength;
	}
	return total;
}

// The build copy stages the pseudo-locale plus the placeholder catalogues and
// reports the placeholder count actually written to the staged settings.
export function stageLocaleCatalogues(
	webDir: string,
	placeholders: readonly string[] = PLACEHOLDER_LOCALES
): number {
	const messages = path.join(webDir, 'messages');
	const catalogue = readFileSync(path.join(messages, 'en.json'), 'utf8');
	const locales = [PSEUDO_LOCALE, ...placeholders];
	if (new Set(locales).size !== locales.length) throw new Error('locale_duplicate');
	for (const locale of locales) {
		writeFileSync(path.join(messages, `${locale}.json`), catalogue);
	}
	const settingsPath = path.join(webDir, 'project.inlang', 'settings.json');
	const settings = JSON.parse(readFileSync(settingsPath, 'utf8'));
	settings.locales = ['en', ...locales];
	writeFileSync(settingsPath, JSON.stringify(settings, null, '\t') + '\n');
	const staged = (settings.locales as string[]).filter(
		(locale) => locale !== 'en' && locale !== PSEUDO_LOCALE
	);
	for (const locale of staged) {
		if (!existsSync(path.join(messages, `${locale}.json`))) throw new Error('locale_missing');
	}
	return staged.length;
}

// Resolve the single admitted output shape under this repository's
// docs/spikes/data root; a suffix match elsewhere is refused.
export function resolveRunOutput(root: string, outPath: string): { run: string; path: string } {
	const dataRoot = path.resolve(root, 'docs', 'spikes', 'data');
	const resolved = path.resolve(root, outPath);
	const rel = path.relative(dataRoot, resolved);
	const parts = rel.split(path.sep);
	if (
		rel === '' ||
		path.isAbsolute(rel) ||
		parts[0] === '..' ||
		parts.length !== 3 ||
		!/^bench-\d{8}T\d{6}Z$/.test(parts[0]) ||
		parts[1] !== 'samples' ||
		parts[2] !== 'samples.jsonl'
	) {
		throw new Error('out_path');
	}
	return { run: parts[0], path: resolved };
}

export type BundleBuild = (target: string, dist: string) => number;

function runBundleBuild(target: string): number {
	const build = Bun.spawnSync(['bun', '--bun', 'vite', 'build'], {
		cwd: target,
		env: boundedEnv({
			BOXSET_BUILD_VERSION: 'frontend-budget',
			BOXSET_I18N_DIR: target
		}),
		stdout: 'pipe',
		stderr: 'pipe'
	});
	return build.exitCode;
}

export async function bundleShellBytes(
	root: string,
	build: BundleBuild = runBundleBuild
): Promise<{ bytes: number; locales: number }> {
	const base = mkdtempSync(path.join(tmpdir(), 'boxset-budget-'));
	try {
		const source = path.join(root, 'web');
		const target = path.join(base, 'web');
		cpSync(source, target, {
			recursive: true,
			filter: (from) => {
				const rel = path.relative(source, from).split(path.sep).join('/');
				return !['node_modules', '.svelte-kit', 'build', 'test-results'].some(
					(skip) => rel === skip || rel.startsWith(skip + '/')
				);
			}
		});
		symlinkSync(path.join(source, 'node_modules'), path.join(target, 'node_modules'), 'dir');
		const dist = path.join(base, 'internal', 'server', 'dist');
		mkdirSync(dist, { recursive: true });
		const locales = stageLocaleCatalogues(target);
		if (build(target, dist) !== 0) throw new Error('bundle_build');
		return { bytes: initialShellJsBytes(dist), locales };
	} finally {
		rmSync(base, { recursive: true, force: true });
	}
}

const SHELL_INIT = () => {
	const state = {
		lcp: 0,
		cls: 0,
		entries: [] as { interactionId: number; duration: number; startTime: number }[]
	};
	window.__budget = state;
	new PerformanceObserver((list) => {
		for (const entry of list.getEntries()) {
			const paint = entry as PerformanceEntry & { renderTime?: number };
			state.lcp = Math.max(state.lcp, paint.renderTime || paint.startTime);
		}
	}).observe({ type: 'largest-contentful-paint', buffered: true });
	new PerformanceObserver((list) => {
		for (const entry of list.getEntries() as (PerformanceEntry & {
			value: number;
			hadRecentInput: boolean;
		})[]) {
			if (!entry.hadRecentInput) state.cls += entry.value;
		}
	}).observe({ type: 'layout-shift', buffered: true });
	new PerformanceObserver((list) => {
		for (const entry of list.getEntries() as (PerformanceEntry & { interactionId: number })[]) {
			state.entries.push({
				interactionId: entry.interactionId,
				duration: entry.duration,
				startTime: entry.startTime
			});
		}
	}).observe({ type: 'event', durationThreshold: 0, buffered: true } as EventTimingObserverInit);
};

// Fixture routes: the shell paints only after the liveness probe and the
// session confirmation, and the health chip reads a ready status. The
// network-none dev container reports the tab offline and hidden, so the fixture
// forces online/visible exactly like the screenshot harness. No real credential
// or provider read.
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

export async function fixtureContext(browser: Browser): Promise<BrowserContext> {
	const context = await browser.newContext();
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
	await context.route('**/ping', (route) =>
		route.fulfill({ status: 200, headers: { 'X-Boxset-State': 'ready' }, body: '' })
	);
	await context.route('**/api/v1/session', (route) => route.fulfill({ json: SESSION_FIXTURE }));
	await context.route('**/api/v1/system/status', (route) =>
		route.fulfill({ json: STATUS_FIXTURE })
	);
	return context;
}

async function settle(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve) =>
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()))
			)
	);
}

// Five trusted nav activations resolve Event Timing interactions. Bare
// keydowns (Tab or letters) never do: Chrome reports only interactions that
// reach a frame, and a no-op key press renders nothing.
export const INP_NAV_INDEXES = [0, 1, 0, 1, 0] as const;

async function measureVisits(browser: Browser, base: string): Promise<VisitMeasurements[]> {
	const visits: VisitMeasurements[] = [];
	for (let visit = 0; visit < 5; visit++) {
		const context = await fixtureContext(browser);
		const page = await context.newPage();
		await page.addInitScript(SHELL_INIT);
		await page.goto(base + '/');
		await page.waitForSelector('[data-boxset-region="top-bar"]');
		await settle(page);
		const observation = await page.evaluate(() => window.__budget!);
		if (!(observation.lcp > 0)) throw new Error('lcp_missing');

		// Warm navigation: Home -> unavailable destination -> Home, ending at
		// the required content plus presentation.
		const navStart = await page.evaluate(() => performance.now());
		await page.locator('aside nav button').nth(1).click();
		await page.waitForSelector('#shell-unavailable-title');
		await page.locator('aside nav button').nth(0).click();
		await page.waitForSelector('[data-boxset-region="top-bar"]');
		await settle(page);
		const navEnd = await page.evaluate(() => performance.now());

		// Five trusted nav activations produce this visit's INP. Entries that
		// started before the reset are stale delivery from the warm navigation.
		const resetAt = await page.evaluate(() => {
			window.__budget!.entries = [];
			return performance.now();
		});
		for (const index of INP_NAV_INDEXES) {
			await page.locator('aside nav button').nth(index).click();
			await delay(120);
		}
		const entries = (await page.evaluate(() => window.__budget!.entries)).filter(
			(entry) => entry.startTime >= resetAt
		);
		const ids = [...new Set(entries.map((entry) => entry.interactionId))].filter((id) => id > 0);
		if (ids.length !== INP_NAV_INDEXES.length) throw new Error('inp_missing');
		const visitInp = Math.max(
			...ids.map((id) =>
				Math.max(
					...entries.filter((entry) => entry.interactionId === id).map((entry) => entry.duration)
				)
			)
		);
		visits.push({
			lcp_ms: observation.lcp,
			cls: observation.cls,
			warm_nav_ms: navEnd - navStart,
			inp_ms: visitInp
		});
		await context.close();
	}
	return visits;
}

// Compositor frames, not rAF callbacks: the screencast stream advances only
// when the compositor commits a frame.
async function measureScrollFps(browser: Browser, base: string): Promise<number> {
	const context = await fixtureContext(browser);
	const page = await context.newPage();
	try {
		await page.goto(base + '/spike');
		await page.waitForSelector('[data-testid="spike-lab"]');
		const cdp = await context.newCDPSession(page);
		await cdp.send('Page.enable');
		await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 });
		let frames = 0;
		cdp.on('Page.screencastFrame', (event) => {
			frames += 1;
			void cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId }).catch(() => {});
		});
		await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 10, everyNthFrame: 1 });
		const start = Date.now();
		for (let step = 0; step < 10; step++) {
			await page.mouse.wheel(0, 300);
			await delay(100);
		}
		await delay(Math.max(0, 1000 - (Date.now() - start)));
		await cdp.send('Page.stopScreencast');
		const fps = frames / ((Date.now() - start) / 1000);
		if (!(fps > 0) || !Number.isFinite(fps)) throw new Error('scroll_missing');
		return fps;
	} finally {
		await context.close();
	}
}

// The stated soak: 100000 events through the synthetic fixture and ten
// Home/spike navigation loops, then one forced GC and usedSize.
async function measureHeap(browser: Browser, base: string): Promise<number> {
	const context = await fixtureContext(browser);
	const page = await context.newPage();
	try {
		await page.goto(base + '/spike');
		await page.waitForSelector('[data-testid="spike-lab"]');
		await page.evaluate(async () => {
			for (let chunk = 0; chunk < 100; chunk++) {
				const { promise, resolve } = Promise.withResolvers<void>();
				const channel = new MessageChannel();
				let i = 0;
				channel.port1.onmessage = () => {
					for (; i < 1000; i++) {
						window.dispatchEvent(
							new CustomEvent('boxset-spike-event', { detail: { index: chunk * 1000 + i } })
						);
					}
					resolve();
				};
				channel.port2.postMessage(0);
				await promise;
			}
		});
		for (let loop = 0; loop < 10; loop++) {
			await page.goto(base + '/');
			await page.goto(base + '/spike');
			await page.waitForSelector('[data-testid="spike-lab"]');
		}
		const cdp = await context.newCDPSession(page);
		await cdp.send('HeapProfiler.enable');
		await cdp.send('HeapProfiler.collectGarbage');
		const heap = await cdp.send('Runtime.getHeapUsage');
		return requirePositiveHeap(heap.usedSize);
	} finally {
		await context.close();
	}
}

async function acquireShell(outPath: string): Promise<number> {
	const root = repoRootFrom(process.cwd());
	const protocol = (await loadProtocol(root)) as ShellProtocol;
	const output = resolveRunOutput(root, outPath);
	const run = output.run;
	const manifestPath =
		process.env.BOXSET_FRONTEND_MANIFEST ??
		(existsSync(path.join(root, 'inputs.sha256'))
			? path.join(root, 'inputs.sha256')
			: '/usr/local/share/boxset/inputs.sha256');
	const manifest = readFileSync(manifestPath, 'utf8');
	const protocolBytes = readFileSync(path.join(root, protocol.sources.protocol_path));
	const lockBytes = readFileSync(path.join(root, protocol.sources.lock_path));
	const startUnixMs = Date.now();
	const measurements: ShellMeasurements = {
		lcp_ms: 0,
		cls: 0,
		warm_nav_ms: 0,
		inp_p75_ms: 0,
		scroll_fps: 0,
		shell_js_bytes: 0,
		heap_bytes: 0,
		locales: 0
	};

	const vite = Bun.spawn(
		['bun', '--bun', 'vite', '--port', '5199', '--strictPort', '--host', '127.0.0.1'],
		{
			cwd: path.join(root, 'web'),
			env: boundedEnv(),
			stdout: 'ignore',
			stderr: 'ignore'
		}
	);
	const base = 'http://127.0.0.1:5199';
	let browser: Browser | undefined;
	try {
		const deadline = Date.now() + 30000;
		for (;;) {
			try {
				const response = await fetch(base + '/');
				if (response.ok) break;
			} catch {
				// not ready yet
			}
			if (Date.now() > deadline) throw new Error('vite_readiness');
			await delay(200);
		}
		browser = await chromium.launch({ headless: true, env: boundedEnv() });
		const bundle = await bundleShellBytes(root);
		measurements.shell_js_bytes = bundle.bytes;
		measurements.locales = bundle.locales;
		const summary = summarizeVisits(await measureVisits(browser, base));
		measurements.lcp_ms = summary.lcp_ms;
		measurements.cls = summary.cls;
		measurements.warm_nav_ms = summary.warm_nav_ms;
		measurements.inp_p75_ms = summary.inp_p75_ms;
		measurements.scroll_fps = await measureScrollFps(browser, base);
		measurements.heap_bytes = await measureHeap(browser, base);
		const identities = buildHarnessRecord('pending');
		writeIdentityRecord(path.join(path.dirname(output.path), 'identities.json'), identities);
		console.log(
			`FRONTEND-VISITS ${summary.visits
				.map(
					(visit) =>
						`${Math.round(visit.lcp_ms)}/${visit.cls.toFixed(4)}/${Math.round(
							visit.warm_nav_ms
						)}/${Math.round(visit.inp_ms)}`
				)
				.join(' ')}`
		);
		console.log(`FRONTEND-IDENTITIES ${identitySummary(identities)}`);

		const header = {
			kind: 'frontend',
			schema: 1,
			suite: 'shell',
			run,
			golden: false,
			inputs_sha256: sha256Hex(manifest),
			protocol_sha256: sha256Hex(protocolBytes),
			sources_sha256: sourcesSubsetSha256(manifest, protocol),
			lock_sha256: sha256Hex(lockBytes),
			bun: Bun.version,
			browser: browser.version(),
			start_unix_ms: startUnixMs,
			end_unix_ms: Date.now()
		};
		const wire = buildWire(protocol, header, shellPayload(protocol, measurements, identities));
		await Bun.write(output.path, wire);
		console.log('FRONTEND-SAMPLES-WRITTEN');
		return 0;
	} catch (error) {
		const reason = error instanceof Error ? error.message : 'acquisition';
		console.error(
			`FRONTEND-SAMPLES-FAILED reason=${reason.replace(/[^a-z0-9_]/gi, '_').slice(0, 64)}`
		);
		return 1;
	} finally {
		if (browser) await Promise.race([browser.close(), delay(5000)]);
		vite.kill();
		await Promise.race([vite.exited, delay(5000)]);
	}
}

if (import.meta.main) {
	const args = process.argv.slice(2);
	let code = 2;
	if (args[0] === '--out' && args.length === 2) {
		code = await acquireShell(args[1]);
	} else {
		console.error('usage: frontend-budget.ts --out PATH');
	}
	process.exit(code);
}
