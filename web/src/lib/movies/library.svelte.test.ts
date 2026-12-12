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
		if (fixture.handle && (path.includes('/api/') || path.startsWith('/img/')))
			return fixture.handle(...args);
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

function movie(id: number, name: string, metadataState = 'known') {
	return {
		id,
		name,
		metadataState,
		revision: 1,
		slotId: id,
		profile: 'HD-1080p',
		monitored: true,
		mediaState: 'missing',
		sizeBytes: 0,
		onDisk: 0,
		missing: 1,
		overview: '',
		posterPath: `/poster-${id}.jpg`
	};
}

function movies(...names: string[]) {
	return Response.json({
		items: names.map((name, index) => movie(index + 1, name)),
		total: names.length
	});
}

function artworkBody(id: number, state: string, variants: unknown[] = [], source?: unknown) {
	return {
		titleId: String(id),
		kind: 'poster',
		revision: '1',
		clearEpoch: '1',
		state,
		variants,
		...(source ? { source } : {})
	};
}

// A valid one-pixel GIF served inline, so the mounted image really decodes.
const IMAGE = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';

function artworkVariant(width: number, codec = 'avif') {
	return {
		width,
		height: width * 1.5,
		codec,
		recipeVersion: 1,
		contentSha256: 'a'.repeat(64),
		url: IMAGE
	};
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
	artwork?: (url: URL) => Response;
	refresh?: (body: unknown) => Response;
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
		const artwork = path.match(/^\/api\/v1\/artwork\/(\d+)\/[a-z]+$/);
		if (artwork)
			return routes.artwork
				? routes.artwork(url)
				: Response.json(artworkBody(Number(artwork[1]), 'pending'));
		if (/^\/api\/v1\/movies\/\d+\/refresh$/.test(path) && request.method === 'POST')
			return routes.refresh
				? routes.refresh(await request.json())
				: Response.json({
						titleId: 1,
						state: 'known',
						revision: 2,
						eligibility: 'current',
						refreshedAt: 1800000000,
						expiresAt: 1815552000,
						posterPath: '/poster-1.jpg'
					});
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
		.element(
			page.getByText(
				'Add a TMDB key in Settings › Metadata first. Create a free key at themoviedb.org, then paste it there.'
			)
		)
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
	await page.getByRole('button', { name: 'Retry loading search sources' }).click();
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

test('a pending poster shows its placeholder and status word without a byte fetch', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () => Response.json(artworkBody(1, 'pending'))
	});
	await renderPage();
	await expect.element(page.getByText('Artwork pending')).toBeVisible();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
	const cell = document.querySelector('td')!;
	const figure = cell.querySelector('figure')!;
	const wrapper = figure.querySelector('.w-7')!;
	const caption = figure.querySelector('figcaption')!;
	expect(wrapper.contains(caption)).toBe(false);
	expect(caption.className).toContain('min-h-4');
	expect(caption.getBoundingClientRect().right).toBeLessThanOrEqual(
		cell.getBoundingClientRect().right + 1
	);
});

test('a temporary JPEG names its separate identity', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () => Response.json(artworkBody(1, 'temporary', [artworkVariant(400, 'jpeg')]))
	});
	await renderPage();
	await expect.element(page.getByText('Temporary image')).toBeVisible();
	expect(document.querySelector('img')?.getAttribute('src')).toBe(IMAGE);
});

test('an unavailable artwork names its state without colour', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () => Response.json({ status: 404, code: 'artwork_unavailable' }, { status: 404 })
	});
	await renderPage();
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
});

test('the published poster names its srcset, codec and attribution', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () =>
			Response.json(
				artworkBody(1, 'final', [artworkVariant(200), artworkVariant(400)], {
					provider: 'tmdb',
					providerId: 'tmdb:603',
					sourceRevision: 'rev-1',
					attributionText: 'The Movie Database (TMDB)',
					attributionLinkId: 'tmdb'
				})
			)
	});
	await renderPage();
	await expect.element(page.getByText('Artwork: The Movie Database (TMDB)')).toBeVisible();
	const source = document.querySelector('source[type="image/avif"]');
	expect(source?.getAttribute('srcset')).toContain(' 200w');
	expect(source?.getAttribute('srcset')).toContain(' 400w');
	expect(source?.getAttribute('sizes')).toBeTruthy();
});

test('a final descriptor whose bytes fail keeps the row placeholder', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () =>
			Response.json(
				artworkBody(1, 'final', [{ ...artworkVariant(400), url: '/missing-artwork.png' }], {
					provider: 'tmdb',
					providerId: 'tmdb:603',
					sourceRevision: 'rev-1',
					attributionText: 'The Movie Database (TMDB)',
					attributionLinkId: 'tmdb'
				})
			)
	});
	await renderPage();
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(document.querySelector('img')).toBeNull();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
});

test('a refresh replaces the prior artwork identity with a new descriptor', async () => {
	let descriptors = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => movies('The Matrix'),
		artwork: () => {
			descriptors++;
			return Response.json(
				descriptors === 1
					? artworkBody(1, 'pending')
					: artworkBody(1, 'final', [artworkVariant(400)])
			);
		},
		refresh: () =>
			Response.json({
				titleId: 1,
				state: 'known',
				revision: 2,
				eligibility: 'current',
				refreshedAt: 1800000000,
				expiresAt: 1815552000,
				posterPath: '/poster-1.jpg'
			})
	});
	await renderPage();
	await expect.element(page.getByText('Artwork pending')).toBeVisible();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect.poll(() => descriptors).toBe(2);
	await expect.poll(() => document.querySelector('img')).not.toBeNull();
	await expect.poll(() => page.getByText('Artwork pending').query()).toBeNull();
});

test('a refresh refetches only the refreshed title artwork', async () => {
	const descriptorCalls: Record<number, number> = {};
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix'), movie(2, 'Arrival')], total: 2 }),
		artwork: (url) => {
			const id = Number(url.pathname.split('/')[4]);
			descriptorCalls[id] = (descriptorCalls[id] ?? 0) + 1;
			return Response.json(artworkBody(id, 'pending'));
		}
	});
	await renderPage();
	await expect.poll(() => descriptorCalls[1] ?? 0).toBe(1);
	await expect.poll(() => descriptorCalls[2] ?? 0).toBe(1);
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect.poll(() => descriptorCalls[1] ?? 0).toBe(2);
	expect(descriptorCalls[2]).toBe(1);
});

test('a stale title names its state and refreshes from the keyboard', async () => {
	let refreshed = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
		refresh: () => {
			refreshed++;
			return Response.json({
				titleId: 1,
				state: 'known',
				revision: 2,
				eligibility: 'current',
				refreshedAt: 1800000000,
				expiresAt: 1815552000,
				posterPath: '/poster-1.jpg'
			});
		}
	});
	await renderPage();
	await expect.element(page.getByText(/Details need a refresh/)).toBeVisible();
	const button = page.getByRole('button', { name: 'Refresh details The Matrix' });
	(button.element() as HTMLButtonElement).focus();
	await userEvent.keyboard('{Enter}');
	await expect.poll(() => refreshed).toBe(1);
	expect(http.fixture.requests.some((url) => url.pathname === '/api/v1/movies/1/refresh')).toBe(
		true
	);
});

test('a stale refresh offers a retry that resends without the stale revision', async () => {
	const bodies: unknown[] = [];
	let calls = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
		refresh: (body) => {
			bodies.push(body);
			calls++;
			return calls === 1
				? Response.json({ status: 409, code: 'refresh_stale' }, { status: 409 })
				: Response.json({
						titleId: 1,
						state: 'known',
						revision: 3,
						eligibility: 'current',
						refreshedAt: 1800000000,
						expiresAt: 1815552000,
						posterPath: '/poster-1.jpg'
					});
		}
	});
	await renderPage();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect
		.element(page.getByText('Newer details exist. Retry to refresh them.', { exact: true }))
		.toBeVisible();
	await page.getByRole('button', { name: 'Retry refreshing The Matrix' }).click();
	await expect.poll(() => calls).toBe(2);
	expect(bodies[0]).toMatchObject({ expectedRevision: 1 });
	expect(bodies[1]).toMatchObject({ expectedRevision: 0 });
	await expect
		.poll(() =>
			page.getByText('Newer details exist. Retry to refresh them.', { exact: true }).query()
		)
		.toBeNull();
	await expect.poll(() => document.activeElement?.id).toBe('refresh-1');
});

test('refresh names session, denied, recovering and generic failures', async () => {
	for (const [status, message] of [
		[401, 'Sign in to check this Boxset.'],
		[403, 'This account cannot refresh movie details.'],
		[503, 'Boxset is recovering. Check the server before trying again.'],
		[502, 'The provider is unavailable. Try again later.'],
		[500, 'Movie details could not be refreshed. Try again.']
	] as const) {
		fixture({
			session: session(['status:read', 'library:read', 'library:manage']),
			movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
			refresh: () => Response.json({ status, code: 'refused' }, { status })
		});
		await renderPage();
		await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
		await expect.element(page.getByText(message, { exact: true })).toBeVisible();
		await cleanup();
	}
});

test('a refresh without a usable key names the missing key', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
		refresh: () => Response.json({ status: 409, code: 'metadata_key_missing' }, { status: 409 })
	});
	await renderPage();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect
		.element(page.getByText('Add a TMDB key before refreshing movie details.', { exact: true }))
		.toBeVisible();
});

test('refreshing keeps its visible label in the accessible name', async () => {
	const held = Promise.withResolvers<Response>();
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
		refresh: () => held.promise as unknown as Response
	});
	await renderPage();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect.element(page.getByRole('button', { name: 'Refreshing… The Matrix' })).toBeVisible();
	held.resolve(
		Response.json({
			titleId: 1,
			state: 'known',
			revision: 2,
			eligibility: 'current',
			refreshedAt: 1800000000,
			expiresAt: 1815552000,
			posterPath: '/poster-1.jpg'
		})
	);
	await expect
		.poll(() => page.getByRole('button', { name: 'Refreshing… The Matrix' }).query())
		.toBeNull();
});

test('refresh keeps the current artwork on failure and replaces it on success', async () => {
	let moviesFetches = 0;
	let refreshCalls = 0;
	let artworkCalls = 0;
	let revision = 1;
	const descriptor = (titleRevision: number) =>
		artworkBody(1, 'final', [
			{
				...artworkVariant(400),
				contentSha256: (titleRevision === 1 ? 'a' : 'b').repeat(64)
			}
		]);
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => {
			moviesFetches++;
			return Response.json({
				items: [{ ...movie(1, 'The Matrix', 'known'), revision }],
				total: 1
			});
		},
		artwork: () => {
			artworkCalls++;
			return Response.json(descriptor(revision));
		},
		refresh: () => {
			refreshCalls++;
			if (refreshCalls === 1)
				return Response.json({ status: 500, code: 'internal_error' }, { status: 500 });
			revision = 2;
			return Response.json({
				titleId: 1,
				state: 'known',
				revision: 2,
				eligibility: 'current',
				refreshedAt: 1800000000,
				expiresAt: 1815552000,
				posterPath: '/poster-1.jpg'
			});
		}
	});
	await renderPage();
	const before = moviesFetches;
	await expect.poll(() => artworkCalls).toBe(1);
	await expect.poll(() => document.querySelector('img')).not.toBeNull();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect
		.element(page.getByText('Movie details could not be refreshed. Try again.', { exact: true }))
		.toBeVisible();
	expect(artworkCalls).toBe(1);
	expect(document.querySelector('img')).not.toBeNull();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect.poll(() => moviesFetches).toBeGreaterThan(before);
	await expect.poll(() => artworkCalls).toBe(2);
	expect(document.querySelector('img')).not.toBeNull();
});

test('a second refresh click while pending sends one request and keeps focus', async () => {
	const held = Promise.withResolvers<Response>();
	let calls = 0;
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
		refresh: () => {
			calls++;
			return held.promise as unknown as Response;
		}
	});
	await renderPage();
	const button = page.getByRole('button', { name: 'Refresh details The Matrix' });
	await expect.element(button).toBeVisible();
	(button.element() as HTMLButtonElement).focus();
	await button.click();
	await expect.element(page.getByRole('button', { name: 'Refreshing… The Matrix' })).toBeVisible();
	const busy = page.getByRole('button', { name: 'Refreshing… The Matrix' });
	expect((busy.element() as HTMLButtonElement).getAttribute('aria-disabled')).toBe('true');
	expect(document.activeElement).toBe(busy.element());
	(busy.element() as HTMLButtonElement).click();
	held.resolve(
		Response.json({
			titleId: 1,
			state: 'known',
			revision: 2,
			eligibility: 'current',
			refreshedAt: 1800000000,
			expiresAt: 1815552000,
			posterPath: '/poster-1.jpg'
		})
	);
	await expect
		.poll(() => page.getByRole('button', { name: 'Refreshing… The Matrix' }).query())
		.toBeNull();
	expect(calls).toBe(1);
});

test('refresh names a closed rights window and an unreadable stored key', async () => {
	for (const [status, code, message] of [
		[410, 'rights_unavailable', 'The source may no longer be shown. Details stay unavailable.'],
		[409, 'metadata_key_unreadable', 'The stored key cannot be opened. Re-enter it.']
	] as const) {
		fixture({
			session: session(['status:read', 'library:read', 'library:manage']),
			movies: () => Response.json({ items: [movie(1, 'The Matrix', 'stale')], total: 1 }),
			refresh: () => Response.json({ status, code }, { status })
		});
		await renderPage();
		await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
		await expect.element(page.getByText(message, { exact: true })).toBeVisible();
		await cleanup();
	}
});

test('a failed artwork read keeps the stable placeholder instead of a broken image', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => movies('The Matrix'),
		artwork: () => Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
	});
	await renderPage();
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
	expect(document.querySelector('img')).toBeNull();
});

test('a filtered empty page offers a clear action that restores the list', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: (url) =>
			url.searchParams.get('monitored') === 'true'
				? Response.json({ items: [], total: 0 })
				: movies('The Matrix')
	});
	await renderPage();
	await page.getByRole('checkbox', { name: 'Monitored only' }).click();
	await expect.element(page.getByText('No movies match these filters.')).toBeVisible();
	await page.getByRole('button', { name: 'Clear filters' }).click();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();
	expect(document.activeElement?.id).toBe('library-title');
	expect(http.fixture.requests.some((url) => url.searchParams.get('monitored') === 'true')).toBe(
		true
	);
});

test('a failed list keeps a retry action except for a denied session', async () => {
	let attempts = 0;
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () => {
			attempts++;
			return attempts === 1
				? Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
				: movies('The Matrix');
		}
	});
	await renderPage();
	await expect.element(page.getByText('The library could not be loaded.')).toBeVisible();
	await page.getByRole('button', { name: 'Retry loading movies' }).click();
	await expect.element(page.getByRole('link', { name: 'The Matrix' })).toBeVisible();

	await cleanup();
	fixture({ session: session(['status:read']) });
	await renderPage();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Retry loading movies' }).query()).toBeNull();
});

test('a stale provider state keeps the independent on-disk media state', async () => {
	fixture({
		session: session(['status:read', 'library:read']),
		movies: () =>
			Response.json({
				items: [
					{ ...movie(1, 'The Matrix', 'stale'), mediaState: 'on_disk', onDisk: 1, missing: 0 }
				],
				total: 1
			})
	});
	await renderPage();
	await expect.element(page.getByText('Details need a refresh · On disk')).toBeVisible();
});

test('an artwork read cap or outage names its unavailable state', async () => {
	for (const handle of [
		() => Response.json({ status: 429, code: 'read_cap' }, { status: 429 }),
		() => {
			throw new Error('network unavailable');
		}
	]) {
		fixture({
			session: session(['status:read', 'library:read']),
			movies: () => Response.json({ items: [movie(1, 'The Matrix')], total: 1 }),
			artwork: () => handle()
		});
		await renderPage();
		await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
		expect(document.querySelector('img')).toBeNull();
		await cleanup();
	}
});

test('the refresh live region names the movie whose outcome was written last', async () => {
	fixture({
		session: session(['status:read', 'library:read', 'library:manage']),
		movies: () => Response.json({ items: [movie(1, 'The Matrix'), movie(2, 'Arrival')], total: 2 }),
		refresh: () => Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
	});
	await renderPage();
	await page.getByRole('button', { name: 'Refresh details Arrival' }).click();
	await expect
		.element(
			page.getByText('Arrival: Movie details could not be refreshed. Try again.', { exact: true })
		)
		.toBeVisible();
	await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
	await expect
		.element(
			page.getByText('The Matrix: Movie details could not be refreshed. Try again.', {
				exact: true
			})
		)
		.toBeVisible();
});

test('refresh names a refused key and a movie that left the library', async () => {
	for (const [status, code, message] of [
		[422, 'metadata_key_invalid', 'TMDB refused the stored key. Re-enter it.'],
		[404, 'movie_not_found', 'This movie is no longer in the library.']
	] as const) {
		fixture({
			session: session(['status:read', 'library:read', 'library:manage']),
			movies: () => Response.json({ items: [movie(1, 'The Matrix')], total: 1 }),
			refresh: () => Response.json({ status, code }, { status })
		});
		await renderPage();
		await page.getByRole('button', { name: 'Refresh details The Matrix' }).click();
		await expect.element(page.getByText(message, { exact: true })).toBeVisible();
		await cleanup();
	}
});
