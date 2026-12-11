import { afterAll, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/wanted/+page.svelte';
import type { Movie, Session } from '../api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: {
		handle?: typeof fetch;
		requests: URL[];
		searches: string[];
		autoBodies: { slotId?: number; mode?: string; requestId?: string }[];
	} = {
		requests: [],
		searches: [],
		autoBodies: []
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
	libraries?: () => Response;
	pages?: (url: URL) => Response;
	indexers?: () => Response;
	search?: (body: { indexerId: number; query: string }) => Response;
	auto?: (body: { slotId?: number; mode?: string; requestId?: string }) => Response;
	autoPage?: (url: URL) => Response;
}) {
	http.fixture.requests = [];
	http.fixture.searches = [];
	http.fixture.autoBodies = [];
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
		if (path === '/api/v1/libraries')
			return options.libraries ? options.libraries() : Response.json([{ id: 1, name: 'Movies' }]);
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
		if (/^\/api\/v1\/movies\/\d+\/search$/.test(path) && request.method === 'POST') {
			const body = (await request.json()) as {
				slotId?: number;
				mode?: string;
				requestId?: string;
			};
			http.fixture.autoBodies.push(body);
			return options.auto
				? options.auto(body)
				: Response.json(
						{
							id: 5,
							revision: 1,
							state: 'complete',
							outcome: 'results',
							completedQueries: 1,
							totalQueries: 1,
							physicalReserved: 1,
							physicalFinished: 1,
							searches: [5],
							queries: [
								{
									queryId: 11,
									searchId: 5,
									sourceId: 4,
									state: 'complete',
									resultCount: 1,
									physicalUsed: 1
								}
							]
						},
						{ status: 202 }
					);
		}
		if (/^\/api\/v1\/movies\/\d+\/searches\/\d+$/.test(path)) {
			return options.autoPage
				? options.autoPage(url)
				: Response.json({
						searchId: 5,
						revision: 1,
						total: 1,
						items: [
							{
								id: 21,
								sourceId: 4,
								searchId: 5,
								queryId: 11,
								key: 'g-1',
								revision: 1,
								name: 'Good.Movie.2024.1080p.WEB-DL',
								protocol: 'usenet',
								sizeBytes: 1000
							}
						],
						checkpoint: {
							id: 5,
							revision: 1,
							state: 'complete',
							outcome: 'results',
							completedQueries: 1,
							totalQueries: 1,
							physicalReserved: 1,
							physicalFinished: 1,
							searches: [5],
							queries: [
								{
									queryId: 11,
									searchId: 5,
									sourceId: 4,
									state: 'complete',
									resultCount: 1,
									physicalUsed: 1
								}
							]
						}
					});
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

test('previous from page three returns to page two', async () => {
	fixture({
		pages: (url) => {
			const cursor = url.searchParams.get('cursor');
			if (cursor === 'next-2') return wanted([movie(3, 'Third')]);
			if (cursor === 'next-1') return wanted([movie(2, 'Second')], 'next-2');
			return wanted([movie(1, 'The Matrix')], 'next-1');
		}
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(await page.getByRole('button', { name: 'Next page' }).element());
	await expect.element(page.getByText('Second')).toBeVisible();
	await userEvent.click(await page.getByRole('button', { name: 'Next page' }).element());
	await expect.element(page.getByText('Third')).toBeVisible();
	await userEvent.click(await page.getByRole('button', { name: 'Previous page' }).element());
	await expect.element(page.getByText('Second')).toBeVisible();
	const cursors = http.fixture.requests
		.filter((url) => url.pathname === '/api/v1/movies/wanted')
		.map((url) => url.searchParams.get('cursor'));
	expect(cursors).toEqual([null, 'next-1', 'next-2', 'next-1']);
	await cleanup();
});

test('row search triggers each configured indexer through the served search', async () => {
	fixture({});
	await mount();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search releases for The Matrix' }).element()
	);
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

test('automatic search shows per-indexer states and retained results', async () => {
	const checkpoint = {
		id: 5,
		revision: 2,
		state: 'partial',
		outcome: 'partial',
		completedQueries: 2,
		totalQueries: 2,
		physicalReserved: 2,
		physicalFinished: 2,
		searches: [5, 6],
		queries: [
			{ queryId: 11, searchId: 5, sourceId: 4, state: 'complete', resultCount: 1, physicalUsed: 1 },
			{
				queryId: 12,
				searchId: 6,
				sourceId: 9,
				state: 'unavailable',
				resultCount: 0,
				physicalUsed: 1
			}
		]
	};
	fixture({
		auto: () => Response.json(checkpoint, { status: 202 }),
		autoPage: () =>
			Response.json({
				searchId: 5,
				revision: 2,
				total: 1,
				items: [
					{
						id: 21,
						sourceId: 4,
						searchId: 5,
						queryId: 11,
						key: 'g-1',
						revision: 1,
						name: 'Good.Movie.2024.1080p.WEB-DL',
						protocol: 'usenet',
						sizeBytes: 1000
					}
				],
				checkpoint
			})
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect
		.element(page.getByText('Partial search for The Matrix. Some indexers did not answer.'))
		.toBeVisible();
	await expect.element(page.getByText('Fixture: complete · 1 releases')).toBeVisible();
	await expect.element(page.getByText('#9: unavailable · 0 releases')).toBeVisible();
	await expect.element(page.getByText('Good.Movie.2024.1080p.WEB-DL')).toBeVisible();
	expect(http.fixture.autoBodies).toHaveLength(1);
	expect(http.fixture.autoBodies[0].mode).toBe('automatic');
	expect(http.fixture.autoBodies[0].slotId).toBe(1);
	expect(http.fixture.autoBodies[0].requestId).toMatch(/^[0-9a-f]{32}$/);
	await cleanup();
});

test('automatic search denied keeps the provisional search untouched', async () => {
	fixture({
		auto: () => Response.json({ status: 403, code: 'forbidden' }, { status: 403 })
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect.element(page.getByText('This account cannot run searches.')).toBeVisible();
	expect(http.fixture.searches).toEqual([]);
	await cleanup();
});
// Every non-complete headline carries its own words; none of them may read
// as the complete wording.
const headlineCases: Array<{
	state: string;
	outcome?: string;
	word: string;
	queryState: string;
	queryWord?: string;
}> = [
	{
		state: 'unavailable',
		outcome: 'unavailable',
		word: 'Search unavailable for The Matrix. No indexer answered.',
		queryState: 'unavailable'
	},
	{
		state: 'exhausted',
		outcome: 'exhausted',
		word: 'Search limit reached for The Matrix. Try again later.',
		queryState: 'exhausted'
	},
	{
		state: 'cancelled',
		outcome: 'cancelled',
		word: 'Search cancelled for The Matrix.',
		queryState: 'cancelled'
	},
	{ state: 'running', word: 'Searching for The Matrix…', queryState: 'in_flight' },
	{
		state: 'accepted',
		word: 'Search accepted for The Matrix. Waiting to run.',
		queryState: 'pending'
	},
	{
		state: 'reconciling',
		word: 'Still checking the result for The Matrix.',
		queryState: 'in_flight'
	},
	{
		state: 'decision_failed',
		outcome: 'decision_failed',
		word: 'Search finished for The Matrix, but the results could not be checked.',
		queryState: 'decision_failed',
		queryWord: 'Fixture: results could not be checked · 0 releases'
	}
];

for (const headlineCase of headlineCases) {
	test(`automatic headline for ${headlineCase.state} is its own wording, never complete`, async () => {
		const checkpoint = {
			id: 5,
			revision: 2,
			state: headlineCase.state,
			...(headlineCase.outcome ? { outcome: headlineCase.outcome } : {}),
			completedQueries: 0,
			totalQueries: 1,
			physicalReserved: 1,
			physicalFinished: 0,
			searches: [5],
			queries: [
				{
					queryId: 11,
					searchId: 5,
					sourceId: 4,
					state: headlineCase.queryState,
					resultCount: 0,
					physicalUsed: 1
				}
			]
		};
		fixture({
			auto: () => Response.json(checkpoint, { status: 202 }),
			autoPage: () => Response.json({ searchId: 5, revision: 2, total: 0, items: [], checkpoint })
		});
		await render(Layout, { props: { children: Page as unknown as Snippet } });
		await expect.element(page.getByText('The Matrix')).toBeVisible();
		await userEvent.click(
			await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
		);
		await expect.element(page.getByText(headlineCase.word)).toBeVisible();
		if (headlineCase.queryWord) {
			await expect.element(page.getByText(new RegExp(headlineCase.queryWord))).toBeVisible();
			expect(document.body.textContent).not.toContain(': cancelled');
		}
		expect(document.body.textContent).not.toContain('Search complete for The Matrix.');
		await cleanup();
	});
}

test('automatic search generic failure shows the error and a retry that reruns', async () => {
	let attempts = 0;
	fixture({
		auto: () => {
			attempts++;
			if (attempts === 1) return Response.json({ status: 500, code: 'internal' }, { status: 500 });
			return Response.json(
				{
					id: 5,
					revision: 1,
					state: 'complete',
					outcome: 'no_result',
					completedQueries: 1,
					totalQueries: 1,
					physicalReserved: 1,
					physicalFinished: 1,
					searches: [5],
					queries: [
						{
							queryId: 11,
							searchId: 5,
							sourceId: 4,
							state: 'complete',
							resultCount: 0,
							physicalUsed: 1
						}
					]
				},
				{ status: 202 }
			);
		},
		autoPage: () =>
			Response.json({
				searchId: 5,
				revision: 1,
				total: 0,
				items: [],
				checkpoint: {
					id: 5,
					revision: 1,
					state: 'complete',
					outcome: 'no_result',
					completedQueries: 1,
					totalQueries: 1,
					physicalReserved: 1,
					physicalFinished: 1,
					searches: [5],
					queries: [
						{
							queryId: 11,
							searchId: 5,
							sourceId: 4,
							state: 'complete',
							resultCount: 0,
							physicalUsed: 1
						}
					]
				}
			})
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect
		.element(page.getByText('The release search failed. Nothing was grabbed.'))
		.toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Retry search for The Matrix' }).element()
	);
	await expect.element(page.getByText('No results for The Matrix.')).toBeVisible();
	expect(http.fixture.autoBodies).toHaveLength(2);
	await cleanup();
});

test('automatic results page beyond fifty through load-more with the cursor', async () => {
	const firstItems = Array.from({ length: 50 }, (_, i) => ({
		id: 100 + i,
		sourceId: 4,
		searchId: 5,
		queryId: 11,
		key: `g-${i}`,
		revision: 1,
		name: `Release.${i}.2024.1080p.WEB-DL`,
		protocol: 'usenet',
		sizeBytes: 1000
	}));
	const checkpoint = {
		id: 5,
		revision: 1,
		state: 'complete',
		outcome: 'results',
		completedQueries: 1,
		totalQueries: 1,
		physicalReserved: 1,
		physicalFinished: 1,
		searches: [5],
		queries: [
			{ queryId: 11, searchId: 5, sourceId: 4, state: 'complete', resultCount: 51, physicalUsed: 1 }
		]
	};
	fixture({
		auto: () => Response.json(checkpoint, { status: 202 }),
		autoPage: (url) =>
			url.searchParams.get('cursor')
				? Response.json({
						searchId: 5,
						revision: 1,
						total: 51,
						items: [
							{ ...firstItems[0], id: 999, key: 'g-50', name: 'Release.50.2024.1080p.WEB-DL' }
						],
						checkpoint
					})
				: Response.json({
						searchId: 5,
						revision: 1,
						total: 51,
						nextCursor: 'cur-1',
						items: firstItems,
						checkpoint
					})
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect.element(page.getByText(/50 of 51 releases/)).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Load more results for The Matrix' }).element()
	);
	await expect.element(page.getByText('Release.50.2024.1080p.WEB-DL')).toBeVisible();
	await expect.element(page.getByText(/51 of 51 releases/)).toBeVisible();
	const cursors = http.fixture.requests
		.filter((url) => url.pathname === '/api/v1/movies/1/searches/5')
		.map((url) => url.searchParams.get('cursor'));
	expect(cursors).toContain('cur-1');
	await cleanup();
});

test('page failure after acceptance keeps the checkpoint and retry re-reads it without a new search', async () => {
	const checkpoint = {
		id: 5,
		revision: 1,
		state: 'complete',
		outcome: 'results',
		completedQueries: 1,
		totalQueries: 1,
		physicalReserved: 1,
		physicalFinished: 1,
		searches: [5],
		queries: [
			{ queryId: 11, searchId: 5, sourceId: 4, state: 'complete', resultCount: 1, physicalUsed: 1 }
		]
	};
	let pageAttempts = 0;
	fixture({
		auto: () => Response.json(checkpoint, { status: 202 }),
		autoPage: () => {
			pageAttempts++;
			if (pageAttempts === 1)
				return Response.json({ status: 500, code: 'internal' }, { status: 500 });
			return Response.json({
				searchId: 5,
				revision: 1,
				total: 1,
				items: [
					{
						id: 21,
						sourceId: 4,
						searchId: 5,
						queryId: 11,
						key: 'g-1',
						revision: 1,
						name: 'Good.Movie.2024.1080p.WEB-DL',
						protocol: 'usenet',
						sizeBytes: 1000
					}
				],
				checkpoint
			});
		}
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect.element(page.getByText('Search complete for The Matrix.')).toBeVisible();
	await expect
		.element(page.getByText('Loading the results failed. Nothing was grabbed.'))
		.toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Retry loading results for The Matrix' }).element()
	);
	await expect.element(page.getByText('Good.Movie.2024.1080p.WEB-DL')).toBeVisible();
	expect(http.fixture.autoBodies).toHaveLength(1);
	await cleanup();
});

test('load-more failure keeps loaded results and retry loads the next page', async () => {
	const checkpoint = {
		id: 5,
		revision: 1,
		state: 'complete',
		outcome: 'results',
		completedQueries: 1,
		totalQueries: 1,
		physicalReserved: 1,
		physicalFinished: 1,
		searches: [5],
		queries: [
			{ queryId: 11, searchId: 5, sourceId: 4, state: 'complete', resultCount: 2, physicalUsed: 1 }
		]
	};
	const item = (id: number, name: string) => ({
		id,
		sourceId: 4,
		searchId: 5,
		queryId: 11,
		key: `g-${id}`,
		revision: 1,
		name,
		protocol: 'usenet',
		sizeBytes: 1000
	});
	let moreAttempts = 0;
	fixture({
		auto: () => Response.json(checkpoint, { status: 202 }),
		autoPage: (url) => {
			if (!url.searchParams.get('cursor'))
				return Response.json({
					searchId: 5,
					revision: 1,
					total: 2,
					nextCursor: 'cur-1',
					items: [item(21, 'First.Movie.2024.1080p.WEB-DL')],
					checkpoint
				});
			moreAttempts++;
			if (moreAttempts === 1)
				return Response.json({ status: 500, code: 'internal' }, { status: 500 });
			return Response.json({
				searchId: 5,
				revision: 1,
				total: 2,
				items: [item(22, 'Second.Movie.2024.1080p.WEB-DL')],
				checkpoint
			});
		}
	});
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Search now for The Matrix' }).element()
	);
	await expect.element(page.getByText('First.Movie.2024.1080p.WEB-DL')).toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Load more results for The Matrix' }).element()
	);
	await expect.element(page.getByText('First.Movie.2024.1080p.WEB-DL')).toBeVisible();
	await expect
		.element(page.getByText('Loading more results failed. The results shown are unchanged.'))
		.toBeVisible();
	await userEvent.click(
		await page.getByRole('button', { name: 'Retry loading results for The Matrix' }).element()
	);
	await expect.element(page.getByText('Second.Movie.2024.1080p.WEB-DL')).toBeVisible();
	await expect.element(page.getByText(/2 of 2 releases/)).toBeVisible();
	await cleanup();
});

test('with no libraries the kind toggle is disabled until a library exists', async () => {
	fixture({ libraries: () => Response.json([]) });
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByRole('heading', { name: 'Wanted' })).toBeVisible();
	for (const name of ['Missing', 'Upgrades available']) {
		const toggle = page.getByRole('button', { name }).element() as HTMLButtonElement;
		expect(toggle.disabled).toBe(true);
	}
	await cleanup();
});

test('a movie whose name is unavailable disables manual search and names the reason', async () => {
	const unnamed = { ...movie(1, ''), nameUnavailableReason: 'rights_unavailable' as const };
	fixture({ pages: () => wanted([unnamed]) });
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('Unavailable')).toBeVisible();
	const search = page
		.getByRole('button', { name: 'The source cannot show this name here.' })
		.element() as HTMLButtonElement;
	expect(search.disabled).toBe(true);
	expect(http.fixture.searches).toEqual([]);
	await cleanup();
});

test('with no enabled sources the manual search is described by the unavailable note', async () => {
	fixture({ indexers: () => Response.json([]) });
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	const search = page
		.getByRole('button', { name: 'Search releases for The Matrix' })
		.element() as HTMLButtonElement;
	expect(search.disabled).toBe(true);
	expect(search.getAttribute('aria-describedby')).toBe('wanted-search-unavailable');
	await expect.element(page.getByText(/no indexer|unavailable/i)).toBeVisible();
	await cleanup();
});
