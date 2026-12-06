import { lstat, readFile } from 'node:fs/promises';
import { paraglideVitePlugin } from '@inlang/paraglide-js';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import { playwright } from '@vitest/browser-playwright';
import { defaultExclude, defineConfig } from 'vitest/config';
import type { BrowserCommand } from 'vitest/node';

declare const process: { env: Record<string, string | undefined> };

// The production build is written under a placeholder base that the server rewrites to its
// runtime base at startup. Dev, preview and tests keep the root base.
const base = process.env.NODE_ENV === 'production' ? '/__boxset_base__' : '';

// The inlang project directory is written when it is loaded (its .lix store). The dev service
// mounts the source read-only, so deploy/dev/watch.ts points it at a writable copy.
const i18n = process.env.BOXSET_I18N_DIR ?? '.';

// A measured build pins its app version so the embedded shell is byte-identical
// across runs; an ordinary build keeps SvelteKit's per-build timestamp. The pin is a
// short opaque token: anything else is refused rather than written into the shell.
const buildVersion = process.env.BOXSET_BUILD_VERSION;
if (buildVersion && !/^[A-Za-z0-9._-]{1,64}$/.test(buildVersion)) {
	throw new Error(
		`BOXSET_BUILD_VERSION must be 1-64 characters of [A-Za-z0-9._-], got ${JSON.stringify(buildVersion)}`
	);
}
const version = buildVersion ? { name: buildVersion } : undefined;

// The one canonical API contract, fixed server-side. Browser tests reach it only through
// the no-argument statusContract command; host proof tests import the reader to exercise
// its refusal branches against disposable fixtures.
const OPENAPI_PATH = '/src/internal/api/openapi.json';
const OPENAPI_MAX_BYTES = 2 * 1024 * 1024;

type OpenApiDocument = Record<string, unknown>;

export async function readCanonicalOpenApiDocument(path: string): Promise<OpenApiDocument> {
	const stat = await lstat(path);
	if (stat.isSymbolicLink()) throw new Error(`statusContract: linked file refused: ${path}`);
	if (!stat.isFile()) throw new Error(`statusContract: non-regular file refused: ${path}`);
	if (stat.size > OPENAPI_MAX_BYTES)
		throw new Error(`statusContract: oversize file refused: ${path}`);
	let doc: unknown;
	try {
		doc = JSON.parse(await readFile(path, 'utf8'));
	} catch {
		throw new Error(`statusContract: malformed document refused: ${path}`);
	}
	const { components } = (doc ?? {}) as {
		components?: { schemas?: { Status?: { properties?: { state?: { enum?: unknown } } } } };
	};
	const stateEnum = components?.schemas?.Status?.properties?.state?.enum;
	if (
		typeof doc !== 'object' ||
		doc === null ||
		Array.isArray(doc) ||
		!Array.isArray(stateEnum) ||
		stateEnum.length === 0 ||
		!stateEnum.every((word) => typeof word === 'string')
	) {
		throw new Error(`statusContract: malformed document refused: ${path}`);
	}
	return doc as OpenApiDocument;
}

export const statusContract: BrowserCommand<[]> = async (_ctx, ...args: unknown[]) => {
	if (args.length > 0) throw new Error('statusContract: arguments refused');
	return readCanonicalOpenApiDocument(OPENAPI_PATH);
};

declare module 'vitest/browser' {
	interface BrowserCommands {
		statusContract: () => Promise<OpenApiDocument>;
	}
}

export default defineConfig({
	// Keep component IDs logical so relative generated imports reach the .svelte-kit volume.
	// Native config imports use Bun's default canonicalization before this option is loaded.
	resolve: { preserveSymlinks: true },
	// The test-only transitive package ships a legacy-mode component; pre-bundling it crashes the
	// dev optimizer under runes, so it stays out of dependency optimization.
	optimizeDeps: { exclude: ['@testing-library/svelte-core'] },
	plugins: [
		tailwindcss(),
		sveltekit({
			adapter: adapter({
				pages: '../internal/server/dist',
				assets: '../internal/server/dist',
				fallback: '200.html',
				precompress: false
			}),
			paths: { base },
			version,
			compilerOptions: { runes: true }
		}),
		paraglideVitePlugin({ project: `${i18n}/project.inlang`, outdir: './.svelte-kit/paraglide' })
	],
	test: {
		expect: { requireAssertions: true },
		projects: [
			{
				test: {
					name: 'components',
					include: ['src/**/*.svelte.test.ts'],
					browser: {
						enabled: true,
						headless: true,
						provider: playwright(),
						instances: [{ browser: 'chromium' }],
						commands: { statusContract }
					}
				}
			},
			{
				test: {
					name: 'host',
					include: ['src/**/*.test.ts', 'scripts/**/*.test.ts'],
					// api.contract.test.ts is a type-level contract checked by check:api
					// (svelte-check); it declares no runtime suite for the host runner.
					exclude: [...defaultExclude, 'src/**/*.svelte.test.ts', 'src/lib/api.contract.test.ts'],
					environment: 'node',
					browser: { enabled: false }
				}
			}
		]
	}
});
