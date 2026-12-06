import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../+layout.svelte';
import Page from './+page.svelte';
import type { Session } from '../../../lib/api';

const route = vi.hoisted(() => ({ id: '7' }));

vi.mock('$app/state', () => ({ page: { params: route } }));

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch } = {};
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && path.includes('/api/')) return fixture.handle(...args);
		return original(...args);
	};
	return { fixture, restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());

function session(rights: string[]): Session {
	return {
		user: {
			id: 1,
			username: 'owner',
			role: 'admin',
			revision: 1,
			disabled: false,
			createdAt: '2026-10-24T00:00:00Z'
		},
		rights,
		credential: 'cookie',
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
}

type Routes = {
	sessionStatus?: number;
	rights?: string[];
	detail?: () => Response;
	mediaState?: string;
};

function fixture(routes: Routes) {
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const path = new URL(request.url).pathname;
		if (path === '/api/v1/session') {
			const status = routes.sessionStatus ?? 200;
			return status === 200
				? Response.json(session(routes.rights ?? ['status:read', 'library:read']))
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		if (path.startsWith('/api/v1/movies/')) {
			return routes.detail
				? routes.detail()
				: Response.json({
						id: 7,
						name: 'The Matrix',
						metadataState: 'stale',
						revision: 1,
						slotId: 9,
						profile: 'HD-1080p',
						monitored: true,
						mediaState: routes.mediaState ?? 'on_disk',
						sizeBytes: 1000,
						onDisk: 1,
						missing: 0,
						files: [
							{
								id: 3,
								rootKey: 'movies',
								relativePath: 'The Matrix (1999)/The Matrix.mkv',
								sizeBytes: 1000,
								quality: 'Bluray-1080p',
								edition: 'Extended',
								releaseGroup: 'GRP'
							}
						],
						history: [{ id: 4, kind: 'added', detail: 'publisher=603', createdAt: 1 }],
						tags: [{ id: 5, name: 'rewatch', createdAt: 1 }],
						reasons: ['metadata_stale']
					});
		}
		throw new Error(`unexpected request: ${path}`);
	};
}

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	route.id = '7';
	vi.restoreAllMocks();
});

test('the mounted detail shows files, quality, history, tags and why', async () => {
	fixture({});
	await renderPage();
	await expect.element(page.getByRole('heading', { level: 1, name: /The Matrix/ })).toBeVisible();
	await expect.element(page.getByText(/The Matrix \(1999\)\/The Matrix\.mkv/)).toBeVisible();
	await expect.element(page.getByText('Bluray-1080p')).toBeVisible();
	await expect.element(page.getByText('added · publisher=603')).toBeVisible();
	await expect.element(page.getByText('rewatch')).toBeVisible();
	await expect.element(page.getByText('On disk')).toBeVisible();
	const why = page.getByRole('list', { name: 'Why this state' }).query();
	expect(why?.textContent).toContain('Provider details may be out of date.');
});

test('an invalid id names the missing movie without requesting it', async () => {
	route.id = 'not-a-number';
	fixture({});
	await renderPage();
	await expect.element(page.getByText('This movie is not in the library.')).toBeVisible();
});

test('a denied reader is told the library is denied', async () => {
	fixture({ rights: ['status:read'] });
	await renderPage();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
});

test('a missing movie is its own state, never a blank page', async () => {
	fixture({
		detail: () => Response.json({ status: 404, code: 'movie_not_found' }, { status: 404 })
	});
	await renderPage();
	await expect.element(page.getByText('This movie is not in the library.')).toBeVisible();
});

test('a missing slot names the localized missing state, not the raw enum', async () => {
	fixture({ mediaState: 'missing' });
	await renderPage();
	await expect.element(page.getByText('Missing', { exact: true })).toBeVisible();
});

test('an upgradable slot names the localized upgrade state, not the raw enum', async () => {
	fixture({ mediaState: 'upgrade' });
	await renderPage();
	await expect.element(page.getByText('Upgrade available', { exact: true })).toBeVisible();
});
