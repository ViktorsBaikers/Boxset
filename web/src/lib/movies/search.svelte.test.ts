import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import { tick } from 'svelte';
import SearchModal from './search-modal.svelte';
import { ApiError, type Release, type ReleaseSearchResult } from '../api';

const api = vi.hoisted(() => ({
	searchReleases: vi.fn(),
	grabRelease: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, searchReleases: api.searchReleases, grabRelease: api.grabRelease };
});

afterEach(async () => {
	api.searchReleases.mockReset();
	api.grabRelease.mockReset();
	await cleanup();
});

const indexers = [
	{ id: 1, name: 'News' },
	{ id: 2, name: 'Torrents' }
];

function release(): Release {
	return {
		ref: { id: 11, sourceId: 1, searchId: 21, queryId: 31, key: 'rel-11', revision: 2 },
		key: 'rel-11',
		title: 'Dune 2021 1080p',
		protocol: 'torrent',
		indexerName: 'News',
		sizeBytes: 8 << 30,
		artifact: { id: 41, kind: 'torrent', sizeBytes: 8 << 30 }
	} as unknown as Release;
}

function result(
	indexerId: number,
	state: 'complete' | 'unavailable',
	releases: Release[] = []
): ReleaseSearchResult {
	return { indexerId, state, releases };
}

test('pending, partial, per-indexer status and both viewports', async () => {
	const pending = Promise.withResolvers<ReleaseSearchResult>();
	api.searchReleases.mockImplementation((id: number) =>
		id === 1 ? pending.promise : Promise.resolve(result(2, 'unavailable'))
	);
	await page.viewport(1440, 900);
	await render(SearchModal, {
		props: { query: 'Dune', indexers, clientId: 'cinema', slots: [1], executionId: 7 }
	});
	await expect.element(page.getByText('Searching Dune…')).toBeVisible();
	await expect.element(page.getByText('News: searching…')).toBeVisible();
	await expect.element(page.getByText('Torrents: searching…')).toBeVisible();
	expect(page.getByText(/Torrents: unavailable/).query()).toBeNull();
	pending.resolve(result(1, 'complete', [release()]));
	await expect
		.element(page.getByText('Some sources did not answer. Results from the rest are shown.'))
		.toBeVisible();
	await expect.element(page.getByText('News: 1 release')).toBeVisible();
	await expect.element(page.getByText('Torrents: unavailable')).toBeVisible();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();

	await page.viewport(390, 844);
	await expect.element(page.getByRole('button', { name: 'Grab Dune 2021 1080p' })).toBeVisible();
});

test('a result without an execution identity stays search-only', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }).query()).toBeNull();
});

test('results, no-result, unavailable, exhausted and denied states', async () => {
	api.searchReleases.mockImplementation((id: number) =>
		Promise.resolve(result(id, 'complete', id === 1 ? [release()] : []))
	);
	await render(SearchModal, {
		props: {
			query: 'Dune',
			indexers: [indexers[0]],
			clientId: 'cinema',
			slots: [1],
			executionId: 7
		}
	});
	await expect.element(page.getByRole('button', { name: 'Grab Dune 2021 1080p' })).toBeVisible();

	await cleanup();
	api.searchReleases.mockResolvedValue(result(1, 'complete'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect
		.element(page.getByText('No source returned a release for this search.'))
		.toBeVisible();

	await cleanup();
	api.searchReleases.mockResolvedValue(result(1, 'unavailable'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect.element(page.getByText('No source can answer this search right now.')).toBeVisible();

	await cleanup();
	api.searchReleases.mockRejectedValue(new ApiError(429, 'budget_exhausted'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect
		.element(page.getByText('The search budget is spent. Wait before searching again.'))
		.toBeVisible();

	await cleanup();
	api.searchReleases.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect.element(page.getByText('This account cannot search for releases.')).toBeVisible();
});

test('one source budget refusal keeps the other sources and their results', async () => {
	api.searchReleases.mockImplementation((id: number) =>
		id === 1
			? Promise.reject(new ApiError(429, 'budget_exhausted'))
			: Promise.resolve(result(2, 'complete', [release()]))
	);
	await render(SearchModal, {
		props: { query: 'Dune', indexers, clientId: 'cinema', slots: [1], executionId: 7 }
	});
	await expect.element(page.getByText('News: search budget spent')).toBeVisible();
	await expect.element(page.getByText('Torrents: 1 release')).toBeVisible();
	await expect
		.element(page.getByText('Some sources did not answer. Results from the rest are shown.'))
		.toBeVisible();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(document.body.textContent).not.toContain('budget_exhausted');
});

test('an expired grab offers the exact targeted re-search and never echoes the client', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	api.grabRelease.mockRejectedValue(
		new ApiError(410, 'release_expired', [], { query: 'Dune 2021 1080p (retained)' })
	);
	await render(SearchModal, {
		props: {
			query: 'Dune rewritten',
			indexers: [indexers[0]],
			clientId: 'cinema',
			slots: [1],
			executionId: 7
		}
	});
	await userEvent.click(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }));
	await expect
		.element(
			page.getByText(
				'That release is no longer stored. Search again for the title to fetch it fresh.'
			)
		)
		.toBeVisible();
	const again = page.getByRole('button', { name: 'Search again for Dune 2021 1080p (retained)' });
	await expect.element(again).toBeVisible();
	api.searchReleases.mockClear();
	await userEvent.click(again);
	expect(api.searchReleases).toHaveBeenCalledWith(1, 'Dune 2021 1080p (retained)');
});

test('a grab budget refusal keeps the visible results', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	api.grabRelease.mockRejectedValue(new ApiError(429, 'budget_exhausted'));
	await render(SearchModal, {
		props: {
			query: 'Dune',
			indexers: [indexers[0]],
			clientId: 'cinema',
			slots: [1],
			executionId: 7
		}
	});
	await userEvent.click(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }));
	await expect
		.element(page.getByText('The search budget is spent. Wait before searching again.'))
		.toBeVisible();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
});

test('a grab whose outcome is unknown says it is reconciling', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	api.grabRelease.mockResolvedValue({
		receipt: {},
		reconciling: true
	} as never);
	await render(SearchModal, {
		props: {
			query: 'Dune',
			indexers: [indexers[0]],
			clientId: 'cinema',
			slots: [1],
			executionId: 7
		}
	});
	await userEvent.click(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }));
	await expect
		.element(
			page.getByText('Dune 2021 1080p has an unknown client outcome. Boxset is reconciling it.')
		)
		.toBeVisible();
});

test('a second submitted query re-searches the open panel', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	const view = await render(SearchModal, {
		props: { query: 'Dune', indexers: [indexers[0]] }
	});
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(api.searchReleases).toHaveBeenCalledWith(1, 'Dune');
	api.searchReleases.mockClear();
	await view.rerender({ query: 'Arrival', indexers: [indexers[0]] });
	await expect.poll(() => api.searchReleases.mock.calls.length).toBe(1);
	expect(api.searchReleases).toHaveBeenCalledWith(1, 'Arrival');
});

test('a late answer for an older query never replaces the newer one', async () => {
	const stale = Promise.withResolvers<ReleaseSearchResult>();
	api.searchReleases.mockImplementationOnce(() => stale.promise);
	const view = await render(SearchModal, {
		props: { query: 'Dune', indexers: [indexers[0]] }
	});
	await expect.element(page.getByText('Searching Dune…')).toBeVisible();
	api.searchReleases.mockResolvedValueOnce(result(1, 'complete', []));
	await view.rerender({ query: 'Arrival', indexers: [indexers[0]] });
	await expect
		.element(page.getByText('No source returned a release for this search.'))
		.toBeVisible();
	stale.resolve(result(1, 'complete', [release()]));
	await stale.promise;
	await tick();
	expect(page.getByText('Dune 2021 1080p').query()).toBeNull();
});

test('one empty answer and one unavailable answer stay partial, never no-result', async () => {
	api.searchReleases.mockImplementation((id: number) =>
		Promise.resolve(id === 1 ? result(1, 'complete') : result(2, 'unavailable'))
	);
	await render(SearchModal, {
		props: { query: 'Dune', indexers, clientId: 'cinema', slots: [1], executionId: 7 }
	});
	await expect
		.element(page.getByText('Some sources did not answer. Results from the rest are shown.'))
		.toBeVisible();
	expect(page.getByText('No source returned a release for this search.').query()).toBeNull();
});

test('another failure names its reason and retry returns focus', async () => {
	api.searchReleases
		.mockRejectedValueOnce(new ApiError(500, 'internal_error'))
		.mockResolvedValueOnce(result(1, 'complete', [release()]));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	await expect.element(page.getByText('The search could not be completed.')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Retry' }));
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(api.searchReleases).toHaveBeenCalledTimes(2);
	expect((document.activeElement as HTMLElement | null)?.getAttribute('aria-live')).toBe('polite');
});

test('a 410 release_expired body lands its retained query on ApiError', async () => {
	const actual = await vi.importActual<typeof import('../api')>('../api');
	const original = globalThis.fetch;
	globalThis.fetch = (async () =>
		new Response(
			JSON.stringify({
				status: 410,
				code: 'release_expired',
				params: { query: 'Dune (retained)' }
			}),
			{ status: 410, headers: { 'Content-Type': 'application/problem+json' } }
		)) as typeof fetch;
	try {
		const error = await actual.grabRelease({} as never).then(
			() => {
				throw new Error('grabRelease accepted a 410');
			},
			(refused: unknown) => refused
		);
		expect(error).toBeInstanceOf(actual.ApiError);
		const refused = error as InstanceType<typeof actual.ApiError>;
		expect(refused.status).toBe(410);
		expect(refused.code).toBe('release_expired');
		expect(refused.params.query).toBe('Dune (retained)');
	} finally {
		globalThis.fetch = original;
	}
});

test('the panel is a modal dialog with a scrim', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]] } });
	const dialog = page.getByRole('dialog').element() as HTMLDialogElement;
	expect(dialog.open).toBe(true);
	expect(dialog.matches(':modal')).toBe(true);
	expect(getComputedStyle(dialog, '::backdrop').backgroundColor).not.toBe('rgba(0, 0, 0, 0)');
});

test('Escape closes and focus returns to the opener', async () => {
	const opener = document.createElement('button');
	opener.textContent = 'Open search';
	document.body.append(opener);
	opener.focus();
	const closed = vi.fn();
	api.searchReleases.mockResolvedValue(result(1, 'complete'));
	await render(SearchModal, { props: { query: 'Dune', indexers: [indexers[0]], onclose: closed } });
	await expect.element(page.getByRole('dialog')).toBeVisible();
	await userEvent.keyboard('{Escape}');
	expect(closed).toHaveBeenCalledOnce();
	await cleanup();
	expect(document.activeElement).toBe(opener);
	opener.remove();
});
