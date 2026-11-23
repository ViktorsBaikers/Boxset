// The host runner is the pinned Bun binary; declare only the surface this proof reads,
// without pulling @types/bun's global fetch overrides into the app program.
declare const Bun: {
	version: string;
	file(path: string): { exists(): Promise<boolean>; text(): Promise<string> };
};
// R0 admission: the pinned Bun runtime, the canonical fixed-file command and the exact
// Docker fixture closure must be positively observable before dependent consumers run.
import { lstat, mkdir, mkdtemp, rm, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterAll, expect, test } from 'vitest';
import type { BrowserCommandContext } from 'vitest/node';
import { readCanonicalOpenApiDocument, statusContract } from '../../../vite.config';

const OPENAPI_PATH = '/src/internal/api/openapi.json';
const ctx = {} as BrowserCommandContext;
// The command is typed no-argument; the refusal proof deliberately passes one.
const call = statusContract as (ctx: unknown, ...args: unknown[]) => Promise<unknown>;

function stateWords(doc: Record<string, unknown>): unknown {
	const { components } = doc as {
		components?: { schemas?: { Status?: { properties?: { state?: { enum?: unknown } } } } };
	};
	return components?.schemas?.Status?.properties?.state?.enum;
}

test('the runtime is the admitted Bun 1.4.3', () => {
	expect(Bun.version).toBe('1.4.3');
});

test('statusContract reads the canonical OpenAPI document and derives the status words', async () => {
	const doc = await statusContract(ctx);
	const words = stateWords(doc);
	expect(Array.isArray(words)).toBe(true);
	expect(words).toContain('ready');
	expect((words as string[]).length).toBeGreaterThan(0);
});

test('statusContract refuses arguments', async () => {
	await expect(call(ctx, OPENAPI_PATH)).rejects.toThrow('arguments refused');
	await expect(call(ctx, { path: OPENAPI_PATH })).rejects.toThrow('arguments refused');
});

// The admitted fixture closure that exists at this milestone: the prototype leaves,
// DESIGN.md, the canonical contract and the sealed synthetic bench seed. The workflow
// leaves are admitted by .dockerignore but land with their owning slice.
const CLOSURE = [
	'/src/DESIGN.md',
	'/src/design/prototype/library.html',
	'/src/design/prototype/tokens.css',
	'/src/design/prototype/app.css',
	'/src/design/prototype/navigation.js',
	'/src/design/prototype/assets/boxset-icon.svg',
	'/src/design/prototype/fonts/archivo-latin.woff2',
	'/src/design/prototype/fonts/archivo-latin-ext.woff2',
	'/src/design/prototype/fonts/OFL.txt',
	'/src/internal/api/openapi.json',
	'/src/docs/spikes/data/bench-20000101T000000Z/before.json',
	'/src/docs/spikes/data/bench-20000101T000000Z/during.json',
	'/src/docs/spikes/data/bench-20000101T000000Z/after.json',
	'/src/docs/spikes/data/bench-20000101T000000Z/samples/samples.jsonl'
];

test('the exact Docker fixture closure is readable through Bun file APIs', async () => {
	expect(CLOSURE.length).toBeGreaterThan(0);
	for (const path of CLOSURE) {
		const file = Bun.file(path);
		expect(await file.exists()).toBe(true);
		const stat = await lstat(path);
		expect(stat.isFile()).toBe(true);
		expect(stat.isSymbolicLink()).toBe(false);
		expect((await file.text()).length).toBeGreaterThan(0);
	}
});

let fixtureDir = '';
afterAll(async () => {
	if (fixtureDir) await rm(fixtureDir, { recursive: true, force: true });
});

test('the canonical reader refuses link, non-regular, oversize and malformed fixtures', async () => {
	fixtureDir = await mkdtemp(join(tmpdir(), 'boxset-proof-'));
	const target = join(fixtureDir, 'target.json');
	await writeFile(target, '{}');

	const link = join(fixtureDir, 'link.json');
	await symlink(target, link);
	await expect(readCanonicalOpenApiDocument(link)).rejects.toThrow('linked file refused');

	const dir = join(fixtureDir, 'directory');
	await mkdir(dir);
	await expect(readCanonicalOpenApiDocument(dir)).rejects.toThrow('non-regular file refused');

	const oversize = join(fixtureDir, 'oversize.json');
	await writeFile(oversize, 'x'.repeat(2 * 1024 * 1024 + 1));
	await expect(readCanonicalOpenApiDocument(oversize)).rejects.toThrow('oversize file refused');

	const malformed = join(fixtureDir, 'malformed.json');
	await writeFile(malformed, '{');
	await expect(readCanonicalOpenApiDocument(malformed)).rejects.toThrow(
		'malformed document refused'
	);

	const emptyShape = join(fixtureDir, 'empty-shape.json');
	await writeFile(emptyShape, '{}');
	await expect(readCanonicalOpenApiDocument(emptyShape)).rejects.toThrow(
		'malformed document refused'
	);
});
