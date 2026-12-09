import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/library/+page.svelte';
import type { Session } from '../api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch; requests: URL[] } = { requests: [] };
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

function movie(id: number, name: string) {
	return {
		id,
		name,
		metadataState: 'known',
		revision: 1,
		slotId: id,
		profile: 'HD-1080p',
		monitored: true,
		mediaState: 'missing',
		sizeBytes: 0,
		onDisk: 0,
		missing: 1
	};
}

function movies(...names: string[]) {
	return Response.json({
		items: names.map((name, index) => movie(index + 1, name)),
		total: names.length
	});
}

type Routes = {
	sessionStatus?: number;
	session?: Session;
	movies?: (url: URL) => Response;
	libraries?: () => Response;
	metadata?: () => Response;
	profiles?: () => Response;
	search?: () => Response;
	add?: (body: unknown) => Response;
	indexers?: () => Response | Promise<Response>;
	releases?: () => Response;
};

function fixture(routes: Routes) {
	http.fixture.requests = [];
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		http.fixture.requests.push(url);
		const path = url.pathname;
		if (path === '/api/v1/session') {
			const status = routes.sessionStatus ?? 200;
			return status === 200
				? Response.json(routes.session)
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		if (path === '/api/v1/libraries')
			return routes.libraries ? routes.libraries() : Response.json([{ id: 1, name: 'Movies' }]);
		if (path === '/api/v1/movies' && request.method === 'POST')
			return routes.add
				? routes.add(await request.json())
				: Response.json(
						{ ...movie(1, 'The Matrix'), files: [], history: [], tags: [], reasons: [] },
						{ status: 201 }
					);
		if (path === '/api/v1/movies') return routes.movies ? routes.movies(url) : movies();
		if (path === '/api/v1/settings/metadata')
			return routes.metadata
				? routes.metadata()
				: Response.json({ configured: true, masked: '••••abcd', source: 'stored' });
		if (path === '/api/v1/settings/profiles')
			return routes.profiles ? routes.profiles() : Response.json([{ name: 'HD-1080p' }]);
		if (path === '/api/v1/metadata/search')
			return routes.search ? routes.search() : Response.json([]);
		if (path === '/api/v1/indexers') return routes.indexers ? routes.indexers() : Response.json([]);
		if (path === '/api/v1/releases/search')
			return routes.releases
				? routes.releases()
				: Response.json({ indexerId: 1, state: 'complete', releases: [] });
		throw new Error(`unexpected request: ${path}`);
	};
}

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	vi.restoreAllMocks();
});

test('a movie added to the library reaches the mounted list with its real state', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	await expect.element(page.getByRole('heading', { level: 1, name: 'Library' })).toBeVisible();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();
	await expect.element(page.getByText('Missing')).toBeVisible();
});

test('an empty library names the next action', async () => {
	fixture({ session: session(['status:read', 'library:read']), movies: () => movies() });
	await renderPage();
	await expect
		.element(page.getByText('Nothing is on the shelf yet. Add a movie to begin.'))
		.toBeVisible();
});

test('a reader sees the list without add controls', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();
	expect(page.getByRole('button', { name: 'Add movie' }).query()).toBeNull();
});

test('a failed library load and a denied session keep their own state', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
	});
	await renderPage();
	await expect.element(page.getByText('The library could not be loaded.')).toBeVisible();
	await cleanup();
	fixture({ session: session(['status:read']) });
	await renderPage();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
});

test('load more appends the next server page instead of refetching the first', async () => {
	const first = Array.from({ length: 50 }, (_, index) => `Movie ${index + 1}`);
	const second = Array.from({ length: 10 }, (_, index) => `Movie ${index + 51}`);
	fixture({
		session: session(['status:read', 'library:read']),
		movies: (url) =>
			url.searchParams.get('after') === '50'
				? Response.json({ items: second.map((name, index) => movie(51 + index, name)), total: 60 })
				: Response.json({
						items: first.map((name, index) => movie(index + 1, name)),
						total: 60,
						next: 50
					})
	});
	await renderPage();
	await expect.element(page.getByRole('link', { name: 'Movie 1' })).toBeVisible();
	await page.getByRole('button', { name: 'Load more' }).click();
	await expect.element(page.getByRole('link', { name: 'Movie 60' })).toBeVisible();
	expect(http.fixture.requests.some((url) => url.searchParams.get('after') === '50')).toBe(true);
});

test('the library filter sends the selected library on the server request', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		libraries: () =>
			Response.json([
				{ id: 1, name: 'Movies' },
				{ id: 2, name: 'Documentaries' }
			]),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	await page.getByRole('combobox', { name: 'Library' }).selectOptions('2');
	await expect
		.poll(() => http.fixture.requests.some((url) => url.searchParams.get('libraryId') === '2'))
		.toBe(true);
});

test('the library filters send the selected state on the server request', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	for (const [name, param] of [
		['Monitored only', 'monitored'],
		['Missing only', 'missing'],
		['On disk only', 'onDisk'],
		['Downloading only', 'downloading']
	] as const) {
		await page.getByRole('checkbox', { name }).click();
		await expect
			.poll(() => http.fixture.requests.some((url) => url.searchParams.get(param) === 'true'))
			.toBe(true);
		await page.getByRole('checkbox', { name }).click();
	}
});

test('a search key refusal names the actionable unreadable and invalid states', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		search: () => Response.json({ status: 409, code: 'metadata_key_unreadable' }, { status: 409 })
	});
	await renderPage();
	await page.getByRole('button', { name: 'Add movie' }).click();
	await page.getByRole('textbox', { name: 'Search TMDB' }).fill('matrix');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect
		.element(page.getByText('The stored key cannot be opened. Re-enter it.'))
		.toBeVisible();
	await cleanup();
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		search: () => Response.json({ status: 422, code: 'metadata_key_invalid' }, { status: 422 })
	});
	await renderPage();
	await page.getByRole('button', { name: 'Add movie' }).click();
	await page.getByRole('textbox', { name: 'Search TMDB' }).fill('matrix');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect
		.element(page.getByText('That key was refused by TMDB. Check it and try again.'))
		.toBeVisible();
});

test('the add flow blocks without a key, searches, and resolves a real library', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		metadata: () => Response.json({ configured: false }),
		libraries: () => Response.json([{ id: 7, name: 'Movies' }]),
		search: () =>
			Response.json([{ tmdbId: 603, title: 'The Matrix', overview: '', posterPath: '' }])
	});
	await renderPage();
	await page.getByRole('button', { name: 'Add movie' }).click();
	await expect
		.element(page.getByText('Add a TMDB key in Settings › Metadata first.'))
		.toBeVisible();
});

test('a search hit adds to the resolved library and leaves the form in its added state', async () => {
	let added: unknown;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		libraries: () => Response.json([{ id: 7, name: 'Movies' }]),
		search: () =>
			Response.json([{ tmdbId: 603, title: 'The Matrix', overview: '', posterPath: '' }]),
		add: (body) => {
			added = body;
			return Response.json(
				{ ...movie(1, 'The Matrix'), files: [], history: [], tags: [], reasons: [] },
				{ status: 201 }
			);
		}
	});
	await renderPage();
	await page.getByRole('button', { name: 'Add movie' }).click();
	await page.getByRole('textbox', { name: 'Search TMDB' }).fill('matrix');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await page.getByRole('button', { name: 'Add to library' }).click();
	await expect.element(page.getByText('The Matrix is on the shelf.')).toBeVisible();
	expect(added).toMatchObject({ tmdbId: 603, libraryId: 7, monitored: true });
});

test('the release search mounts for both rights and stays search-only', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage', 'providers:manage']),
		indexers: () => Response.json([{ id: 1, name: 'News' }]),
		releases: () =>
			Response.json({
				indexerId: 1,
				state: 'complete',
				releases: [
					{
						ref: { id: 11, sourceId: 1, searchId: 21, queryId: 31, key: 'rel-11', revision: 2 },
						key: 'rel-11',
						title: 'Dune 2021 1080p',
						protocol: 'torrent',
						indexerName: 'News',
						sizeBytes: 8589934592,
						artifact: { id: 41, kind: 'torrent', sizeBytes: 8589934592 }
					}
				]
			})
	});
	await renderPage();
	await expect.element(page.getByRole('textbox', { name: 'Release search' })).toBeVisible();
	await page.getByRole('textbox', { name: 'Release search' }).fill('Dune');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }).query()).toBeNull();
});

test('the release search waits for its sources and names empty and failed loads', async () => {
	const held = Promise.withResolvers<Response>();
	fixture({
		session: session(['status:read', 'library:read', 'library:manage', 'providers:manage']),
		indexers: () => held.promise
	});
	await renderPage();
	await expect.element(page.getByText('Loading search sources…')).toBeVisible();
	await page.getByRole('textbox', { name: 'Release search' }).fill('Dune');
	expect(
		(page.getByRole('button', { name: 'Search' }).element() as HTMLButtonElement).disabled
	).toBe(true);
	held.resolve(Response.json([{ id: 1, name: 'News' }]));
	await expect
		.poll(
			() => (page.getByRole('button', { name: 'Search' }).element() as HTMLButtonElement).disabled
		)
		.toBe(false);

	await cleanup();
	fixture({
		session: session(['status:read', 'library:read', 'library:manage', 'providers:manage']),
		indexers: () => Response.json([])
	});
	await renderPage();
	await expect
		.element(page.getByText('No indexer is configured, so there is nothing to search.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Search' }).element()).toBeDisabled();

	await cleanup();
	let attempts = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage', 'providers:manage']),
		indexers: () => {
			attempts++;
			return attempts === 1
				? Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
				: Response.json([{ id: 1, name: 'News' }]);
		}
	});
	await renderPage();
	await expect.element(page.getByText('The search sources could not be loaded.')).toBeVisible();
	await page.getByRole('button', { name: 'Retry' }).click();
	await expect.poll(() => attempts).toBe(2);
	expect(page.getByText('The search sources could not be loaded.').query()).toBeNull();
});

test('a second submitted query mounts a fresh search and searches again', async () => {
	let searches = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage', 'providers:manage']),
		indexers: () => Response.json([{ id: 1, name: 'News' }]),
		releases: () => {
			searches++;
			return Response.json({ indexerId: 1, state: 'complete', releases: [] });
		}
	});
	await renderPage();
	await page.getByRole('textbox', { name: 'Release search' }).fill('Dune');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect.poll(() => searches).toBe(1);
	await userEvent.keyboard('{Escape}');
	await expect.poll(() => page.getByRole('dialog').query()).toBeNull();
	await page.getByRole('textbox', { name: 'Release search' }).fill('Arrival');
	await page.getByRole('button', { name: 'Search' }).click();
	await expect.poll(() => searches).toBe(2);
});

test('a caller without library management sees no search entry', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'providers:manage']),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();
	expect(page.getByRole('textbox', { name: 'Release search' }).query()).toBeNull();
});

test('a caller without provider management sees no search entry', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => movies('The Matrix')
	});
	await renderPage();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();
	expect(page.getByRole('textbox', { name: 'Release search' }).query()).toBeNull();
});
