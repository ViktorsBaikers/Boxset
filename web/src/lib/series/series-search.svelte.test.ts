import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import SeriesSearch from './SeriesSearch.svelte';
import { ApiError, type SeriesWantedRow } from '../api';

const api = vi.hoisted(() => ({
	searchSeriesReleases: vi.fn(),
	getSeriesSearch: vi.fn(),
	grabSeriesRelease: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		searchSeriesReleases: api.searchSeriesReleases,
		getSeriesSearch: api.getSeriesSearch,
		grabSeriesRelease: api.grabSeriesRelease
	};
});

afterEach(async () => {
	api.searchSeriesReleases.mockReset();
	api.getSeriesSearch.mockReset();
	api.grabSeriesRelease.mockReset();
	await cleanup();
});

function episodeRow(overrides: Partial<SeriesWantedRow> = {}): SeriesWantedRow {
	return {
		titleId: 1,
		slotId: 9,
		episodeId: 102,
		rowRevision: 1,
		season: 1,
		number: 2,
		air: { precision: 'unknown', evidencePresent: false },
		desired: true,
		available: false,
		remaining: true,
		cutoffMet: { known: false, value: false },
		released: { known: false, value: false },
		state: 'missing',
		headerDenied: false,
		...overrides
	} as SeriesWantedRow;
}

function checkpoint(overrides: Record<string, unknown> = {}) {
	return {
		id: 55,
		revision: 1,
		state: 'complete',
		outcome: 'results',
		mode: 'interactive',
		scopeKind: 'episode',
		slotId: 9,
		completedQueries: 1,
		totalQueries: 1,
		physicalReserved: 1,
		physicalFinished: 1,
		queries: [],
		targets: [{ episodeId: 102, season: 1, number: 2 }],
		...overrides
	};
}

function summary(overrides: Record<string, unknown> = {}) {
	return {
		id: 11,
		sourceId: 1,
		searchId: 55,
		queryId: 31,
		key: 'rel-11',
		revision: 2,
		name: 'Night.Court.S01E02.1080p.WEB-DL',
		protocol: 'torrent',
		sizeBytes: 1000,
		artifactId: 41,
		artifactKind: 'torrent',
		outcome: 'accepted',
		reason: 'in_scope',
		episodeIds: [102],
		...overrides
	};
}

function pageWith(items: unknown[]) {
	return { searchId: 55, revision: 1, items, total: items.length, checkpoint: checkpoint() };
}

const props = {
	titleId: 1,
	slotId: 9,
	episodes: [episodeRow()],
	canManage: true,
	clientId: 'cinema',
	executionId: 7
};

test('episode scope submit sends the exact frozen scope and shows accepted and rejected reasons', async () => {
	api.searchSeriesReleases.mockResolvedValue(checkpoint());
	api.getSeriesSearch.mockResolvedValue(
		pageWith([
			summary(),
			summary({
				id: 12,
				key: 'rel-12',
				name: 'Night.Court.S01E09.1080p.WEB-DL',
				outcome: 'rejected',
				reason: 'episode_out_of_scope',
				episodeIds: []
			})
		])
	);
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect.element(page.getByText('Night.Court.S01E02.1080p.WEB-DL')).toBeVisible();
	await expect.element(page.getByText(/In scope/)).toBeVisible();
	await expect.element(page.getByText(/Out of scope/)).toBeVisible();
	await expect.element(page.getByText(/Episode is outside the searched scope/)).toBeVisible();
	const body = api.searchSeriesReleases.mock.calls[0][1];
	expect(api.searchSeriesReleases.mock.calls[0][0]).toBe(1);
	expect(body.slotId).toBe(9);
	expect(body.mode).toBe('interactive');
	expect(body.scope).toEqual({ kind: 'episode', episodeIds: [102] });
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
	expect(api.getSeriesSearch).toHaveBeenCalledWith(1, 55, 500);
});

test('only an accepted release with an execution identity can be grabbed', async () => {
	api.searchSeriesReleases.mockResolvedValue(checkpoint());
	api.getSeriesSearch.mockResolvedValue(
		pageWith([
			summary(),
			summary({
				id: 12,
				name: 'Night.Court.S01E09.1080p.WEB-DL',
				outcome: 'rejected',
				reason: 'episode_out_of_scope',
				episodeIds: []
			})
		])
	);
	api.grabSeriesRelease.mockResolvedValue({ receipt: {}, reconciling: true });
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect
		.element(page.getByRole('button', { name: 'Grab Night.Court.S01E02.1080p.WEB-DL' }))
		.toBeVisible();
	expect(
		page.getByRole('button', { name: 'Grab Night.Court.S01E09.1080p.WEB-DL' }).query()
	).toBeNull();
	await userEvent.click(page.getByRole('button', { name: 'Grab Night.Court.S01E02.1080p.WEB-DL' }));
	await expect
		.element(
			page.getByText(
				'Night.Court.S01E02.1080p.WEB-DL has an unknown client outcome. Boxset is reconciling it.'
			)
		)
		.toBeVisible();
	expect(api.grabSeriesRelease).toHaveBeenCalledWith(1, 55, {
		clientId: 'cinema',
		executionId: 7,
		releaseId: 11,
		releaseRevision: 2,
		queryId: 31,
		artifactId: 41,
		artifactKind: 'torrent'
	});
});

test('without an execution identity the panel stays search-only', async () => {
	api.searchSeriesReleases.mockResolvedValue(checkpoint());
	api.getSeriesSearch.mockResolvedValue(pageWith([summary()]));
	await render(SeriesSearch, {
		props: { titleId: 1, slotId: 9, episodes: [episodeRow()], canManage: true }
	});
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect.element(page.getByText('Night.Court.S01E02.1080p.WEB-DL')).toBeVisible();
	expect(
		page.getByRole('button', { name: 'Grab Night.Court.S01E02.1080p.WEB-DL' }).query()
	).toBeNull();
});

test('no-result, denied and exhausted states stay distinct', async () => {
	api.searchSeriesReleases.mockResolvedValue(checkpoint({ outcome: 'no_result' }));
	api.getSeriesSearch.mockResolvedValue(pageWith([]));
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect
		.element(page.getByText('No source returned a release for this scope.'))
		.toBeVisible();

	await cleanup();
	api.searchSeriesReleases.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect.element(page.getByText('This account cannot search for releases.')).toBeVisible();

	await cleanup();
	api.searchSeriesReleases.mockRejectedValue(new ApiError(429, 'budget_exhausted'));
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect
		.element(page.getByText('The search budget is spent. Wait before searching again.'))
		.toBeVisible();
});

test('a late answer for an older submit never replaces the newer one', async () => {
	const stale = Promise.withResolvers();
	api.searchSeriesReleases.mockResolvedValue(checkpoint({ id: 56 }));
	api.searchSeriesReleases.mockImplementationOnce(() => stale.promise);
	api.getSeriesSearch.mockResolvedValue(pageWith([summary({ name: 'Fresh.Release' })]));
	await render(SeriesSearch, { props });
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect.element(page.getByRole('status').first()).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Search selected scope' }));
	await expect.element(page.getByText('Fresh.Release')).toBeVisible();
	stale.resolve(checkpoint({ id: 99 }));
	await stale.promise;
	expect(page.getByText('Night.Court.S01E02.1080p.WEB-DL').query()).toBeNull();
});
