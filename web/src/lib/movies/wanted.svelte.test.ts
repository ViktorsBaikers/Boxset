import { afterAll, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/wanted/+page.svelte';
import type { Movie, Session } from '../api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch; requests: URL[]; searches: string[] } = {
		requests: [],
		searches: []
	};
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

function movie(id: number, name: string, state: Movie['mediaState'] = 'missing'): Movie {
	return {
		id,
		name,
		metadataState: 'known',
		revision: 1,
		slotId: id,
		profile: 'HD-1080p',
		monitored: true,
		mediaState: state,
		sizeBytes: 0,
		onDisk: 0,
		missing: 1,
		overview: '',
		posterPath: ''
	};
}

function wanted(items: Movie[], nextCursor?: string) {
	return Response.json({
		items,
		total: items.length,
		collectionRevision: 1,
		changed: false,
		nextCursor
	});
}

function fixture(options: {
	rights?: string[];
	pages?: (url: URL) => Response;
	indexers?: () => Response;
	search?: (body: { indexerId: number; query: string }) => Response;
}) {
	http.fixture.requests = [];
	http.fixture.searches = [];
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		http.fixture.requests.push(url);
		const path = url.pathname;
		if (path === '/api/v1/session')
			return Response.json(
				session(options.rights ?? ['library:read', 'library:manage', 'providers:manage'])
			);
		if (path === '/api/v1/libraries') return Response.json([{ id: 1, name: 'Movies' }]);
		if (path === '/api/v1/movies/wanted')
			return options.pages ? options.pages(url) : wanted([movie(1, 'The Matrix')]);
		if (path === '/api/v1/indexers')
			return options.indexers
				? options.indexers()
				: Response.json([
						{
							id: 4,
							name: 'Fixture',
							enabled: true,
							masked: '••••',
							kind: 'torznab',
							capabilityRevision: 1
						}
					]);
		if (path === '/api/v1/releases/search') {
			const body = (await request.json()) as { indexerId: number; query: string };
			http.fixture.searches.push(`${body.indexerId}:${body.query}`);
			return options.search
				? options.search(body)
				: Response.json({ indexerId: body.indexerId, state: 'complete', releases: [] });
		}
		return Response.json({ status: 404, code: 'not_found' }, { status: 404 });
	};
}

async function mount() {
	fixture({});
	const screen = await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByRole('heading', { name: 'Wanted' })).toBeVisible();
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	return screen;
}

test('missing and cutoff lists page through the generated cursor', async () => {
	fixture({
		pages: (url) => {
			const kind = url.searchParams.get('kind');
			if (url.searchParams.get('cursor')) return wanted([movie(2, 'Second', 'upgrade')]);
			return wanted(
				[movie(1, 'The Matrix', kind === 'cutoff_unmet' ? 'upgrade' : 'missing')],
				'next-1'
			);
		}
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Upgrades available' }));
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	const kinds = http.fixture.requests
		.filter((url) => url.pathname === '/api/v1/movies/wanted')
		.map((url) => url.searchParams.get('kind'));
	expect(kinds).toContain('cutoff_unmet');
	await cleanup();
});

test('next page sends the opaque cursor', async () => {
	fixture({
		pages: (url) =>
			url.searchParams.get('cursor')
				? wanted([movie(2, 'Second')])
				: wanted([movie(1, 'The Matrix')], 'next-1')
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(await page.getByRole('button', { name: 'Next page' }).element());
	await expect.element(page.getByText('Second')).toBeVisible();
	const cursors = http.fixture.requests
		.filter((url) => url.pathname === '/api/v1/movies/wanted')
		.map((url) => url.searchParams.get('cursor'));
	expect(cursors).toContain('next-1');
	await cleanup();
});

test('row search triggers each configured indexer through the served search', async () => {
	fixture({});
	await mount();
	await userEvent.click(await page.getByRole('button', { name: 'Search releases' }).element());
	await expect.element(page.getByText('Search finished for The Matrix.')).toBeVisible();
	expect(http.fixture.searches).toEqual(['4:The Matrix']);
	await cleanup();
});

test('denied rights never query the wanted list', async () => {
	fixture({ rights: ['status:read'] });
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('This account cannot read the wanted list.')).toBeVisible();
	expect(http.fixture.requests.some((url) => url.pathname === '/api/v1/movies/wanted')).toBe(false);
	await cleanup();
});
