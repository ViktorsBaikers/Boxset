import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../+layout.svelte';
import Page from './+page.svelte';
import type { Session } from '../../../lib/api';

const route = vi.hoisted(() => ({
	id: '7',
	url: new URL('http://localhost/movies/7')
}));

vi.mock('$app/state', () => ({
	page: {
		params: route,
		get url() {
			return route.url;
		}
	}
}));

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
	management?: () => Response;
	rename?: () => Response;
	importReview?: () => Response;
	importCorrection?: () => Response;
	mediaState?: string;
};

const importReview = {
	operationId: 5,
	revision: 1,
	total: 2,
	items: [
		{ slotId: 1, ordinal: 1, state: 'admitted', kind: 'matched' },
		{
			slotId: 2,
			ordinal: 2,
			state: 'pending',
			kind: 'technical_unknown',
			reason: 'probe_admission_missing'
		}
	]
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
		if (path.endsWith('/management')) {
			return routes.management
				? routes.management()
				: Response.json({
						libraryId: 1,
						titleId: 7,
						slotId: 9,
						revision: 2,
						addedAt: 100,
						policy: {
							profile: 'HD-1080p',
							monitored: true,
							minimumAvailability: 'released',
							namingRevision: 1,
							rootId: 'media',
							rootRevision: 1
						},
						destination: {
							rootId: 'media',
							relativePath: 'Library/The Matrix (1999)/The Matrix.mkv',
							rootRevision: 1,
							namingRevision: 1
						}
					});
		}
		if (path.endsWith('/rename')) {
			return routes.rename
				? routes.rename()
				: Response.json({
						preview: { id: 7, revision: 1, renameEnabled: true, changedCount: 0, items: [] }
					});
		}
		if (path === '/api/v1/import') {
			const params = new URL(request.url).searchParams;
			if (params.get('correctionId')) {
				return (
					routes.importCorrection?.() ??
					Response.json({
						operationId: 5,
						revision: 1,
						total: 0,
						items: [],
						correction: {
							id: 9,
							namespace: 'grab',
							operationId: 5,
							memberDenominator: 1,
							state: 'accepted',
							members: [{ slotId: 2, outcome: 'succeeded', evidence: 'checked' }]
						}
					})
				);
			}
			return routes.importReview?.() ?? Response.json(importReview);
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
	route.url = new URL('http://localhost/movies/7');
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

test('a manager sees the management surface and the unchanged rename preview', async () => {
	fixture({ rights: ['status:read', 'library:read', 'library:manage'] });
	await renderPage();
	await expect.element(page.getByRole('heading', { name: 'Manage movie files' })).toBeVisible();
	await expect.element(page.getByText('Library/The Matrix (1999)/The Matrix.mkv')).toBeVisible();
	await expect
		.element(page.getByText('No file path changes under the current naming template.'))
		.toBeVisible();
});

test('a reader is told management is denied instead of seeing its fields', async () => {
	fixture({});
	await renderPage();
	await expect
		.element(page.getByText('You do not have permission to manage this movie.'))
		.toBeVisible();
	expect(page.getByText('Library/The Matrix (1999)/The Matrix.mkv').query()).toBeNull();
});

test('a refused management read keeps its own message', async () => {
	fixture({
		rights: ['status:read', 'library:read', 'library:manage'],
		management: () => Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
	});
	await renderPage();
	await expect
		.element(page.getByText('The movie management view could not be loaded.'))
		.toBeVisible();
	expect(document.body.textContent).not.toContain('internal_error');
});

test('the mounted detail shows the import review and selects a row', async () => {
	fixture({ rights: ['status:read', 'library:read', 'library:manage'] });
	route.url = new URL('http://localhost/movies/7?operationId=5');
	await renderPage();
	await expect.element(page.getByText('Showing 2 of 2 selected files')).toBeVisible();
	await expect.element(page.getByText('Technical fields unknown')).toBeVisible();
	const buttons = page.getByRole('button').elements();
	const selected = buttons[1];
	await userEvent.click(selected);
	await expect.element(page.getByRole('button').nth(1)).toHaveAttribute('aria-pressed', 'true');
});

test('the mounted detail reads one accepted correction by its unique id', async () => {
	fixture({ rights: ['status:read', 'library:read', 'library:manage'] });
	route.url = new URL('http://localhost/movies/7?operationId=5&correctionId=9&namespace=grab');
	await renderPage();
	await expect.element(page.getByText('Correction 9 was accepted.')).toBeVisible();
	await expect.element(page.getByText(/done/)).toBeVisible();
});
