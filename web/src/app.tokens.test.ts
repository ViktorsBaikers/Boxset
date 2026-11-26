// AC-002 token gate: the DESIGN.md Known Issues raw values must be tokens or scale steps in
// the real app.css, and the real web check must reject raw colours and arbitrary lengths.
// The gate line prints only when every test in this file passed.
declare const Bun: {
	file(path: string): { text(): Promise<string> };
};
import { execFile } from 'node:child_process';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { promisify } from 'node:util';
import { compile } from 'tailwindcss';
import { afterAll, afterEach, beforeAll, expect, test } from 'vitest';

const execFileAsync = promisify(execFile);
const WEB = '/src/web';

let design = '';
let css = '';

let everyTestPassed = true;
afterEach(({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
});

let fixtureDir = '';
beforeAll(async () => {
	design = await Bun.file('/src/DESIGN.md').text();
	css = await Bun.file(`${WEB}/src/app.css`).text();
	// The check script's own first step: generate .svelte-kit before the type-aware lint.
	await execFileAsync('bun', ['--bun', 'svelte-kit', 'sync'], { cwd: WEB });
	fixtureDir = await mkdtemp(join(WEB, 'src', 'token-gate-'));
	await writeFile(join(fixtureDir, 'raw-colour.svelte'), '<div class="bg-[#c2341f]"></div>\n');
	await writeFile(join(fixtureDir, 'arbitrary-length.svelte'), '<div class="p-[34px]"></div>\n');
	await writeFile(join(fixtureDir, 'default-palette.svelte'), '<div class="text-red-500"></div>\n');
	await writeFile(
		join(fixtureDir, 'token-only.svelte'),
		'<div class="bg-ground p-2 text-wordmark rounded-badge tracking-group-label"></div>\n'
	);
});
afterAll(async () => {
	if (fixtureDir) await rm(fixtureDir, { recursive: true, force: true });
	if (everyTestPassed) console.log('GATE AC-002 raw-rejected');
});

test('DESIGN.md still lists the known-issue raw values this gate tokenises', () => {
	for (const fragment of [
		'wordmark size (1.5rem)',
		'stretch (70%,',
		'group-label stretch (75%)',
		'tracking (0.14em)',
		'radius (3px)',
		'6, 7, 9, and 10px paddings',
		'quick-action inset (34px)',
		'A–Z sticky offset (76px)'
	]) {
		expect(design).toContain(fragment);
	}
});

test('app.css carries every known-issue value as a token or scale step', () => {
	// px values are the DESIGN.md Known Issues sizes; rem steps sit on the existing 4px scale.
	const tokens: Array<[declaration: string, knownIssue: string]> = [
		['--text-wordmark: 1.5rem', 'wordmark size 1.5rem (24px)'],
		["--font-variation-wordmark: 'wdth' 70", 'wordmark stretch 70%'],
		["--font-variation-group-label: 'wdth' 75", 'group-label stretch 75%'],
		['--tracking-group-label: 0.14em', 'group-label tracking 0.14em'],
		['--radius-badge: 3px', 'kind-badge and meter radius 3px'],
		['--spacing-1.5: 0.375rem', '6px padding'],
		['--spacing-1.75: 0.4375rem', '7px padding'],
		['--spacing-2.25: 0.5625rem', '9px padding'],
		['--spacing-2.5: 0.625rem', '10px padding'],
		['--spacing-8.5: 2.125rem', '34px quick-action inset'],
		['--spacing-19: 4.75rem', '76px A–Z offset']
	];
	for (const [declaration, knownIssue] of tokens) {
		expect(css, `${knownIssue} must be a token or scale step`).toContain(declaration);
	}
});

test('Tailwind resolves the new tokens and keeps the default palette unloaded', async () => {
	const compiler = await compile(css, {
		base: WEB,
		loadStylesheet: async (id, base) => {
			const path = id.startsWith('.') ? join(base, id) : join(WEB, 'node_modules', id);
			return { path, base: dirname(path), content: await Bun.file(path).text() };
		}
	});
	const built = compiler.build([
		'p-1.5',
		'p-1.75',
		'p-2.25',
		'p-2.5',
		'top-8.5',
		'top-19',
		'rounded-badge',
		'tracking-group-label',
		'text-wordmark'
	]);
	for (const cls of [
		'.p-1\\.5',
		'.p-1\\.75',
		'.p-2\\.25',
		'.p-2\\.5',
		'.top-8\\.5',
		'.top-19',
		'.rounded-badge',
		'.tracking-group-label',
		'.text-wordmark'
	]) {
		expect(built).toContain(cls);
	}
	const existing = compiler.build(['p-2', 'bg-ground', 'bg-red-500']);
	expect(existing).toContain('.p-2');
	expect(existing).toContain('.bg-ground');
	expect(existing).not.toContain('.bg-red-500');
}, 60_000);

async function lintFixture(name: string): Promise<{ code: number; stdout: string }> {
	try {
		const { stdout } = await execFileAsync(
			'bun',
			['--bun', 'eslint', '--max-warnings', '0', join(fixtureDir, name)],
			{ cwd: WEB }
		);
		return { code: 0, stdout };
	} catch (error) {
		const failure = error as { code?: unknown; stdout?: string };
		if (typeof failure.code !== 'number') throw error;
		return { code: failure.code, stdout: failure.stdout ?? '' };
	}
}

test('the check script runs ESLint, which carries the raw-value bans', async () => {
	const pkg = JSON.parse(await Bun.file(`${WEB}/package.json`).text()) as {
		scripts?: Record<string, string>;
	};
	expect(pkg.scripts?.check).toMatch(/\beslint\b/);
});

test('the web check rejects a raw colour utility', async () => {
	const { code, stdout } = await lintFixture('raw-colour.svelte');
	expect(code).toBe(1);
	expect(stdout).toContain('No raw colours; use a Boxset token');
}, 60_000);

test('the web check rejects an arbitrary length utility', async () => {
	const { code, stdout } = await lintFixture('arbitrary-length.svelte');
	expect(code).toBe(1);
	expect(stdout).toContain('No arbitrary Tailwind values; use a Boxset token');
}, 60_000);

test('the web check rejects the default palette', async () => {
	const { code, stdout } = await lintFixture('default-palette.svelte');
	expect(code).toBe(1);
	expect(stdout).toContain("No Tailwind's default palette; use a Boxset token");
}, 60_000);

test('the web check accepts token utilities', async () => {
	const { code, stdout } = await lintFixture('token-only.svelte');
	expect(stdout).toBe('');
	expect(code).toBe(0);
}, 60_000);
