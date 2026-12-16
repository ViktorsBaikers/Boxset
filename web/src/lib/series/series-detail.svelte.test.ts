import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { SeriesDetail, SeriesEpisodePage } from '../api';
import SeriesDetailView from './SeriesDetail.svelte';

afterEach(async () => {
	await cleanup();
});

const stats: SeriesDetail['stats'] = {
	totalEpisodes: 2,
	monitoredEpisodes: 2,
	downloadedEpisodes: 0,
	missingMonitoredReleased: 1,
	unairedEpisodes: 0,
	unknownAirEpisodes: 1,
	conflictingAirEpisodes: 0,
	queuedEpisodes: 0,
	fileCount: 0,
	seasonCount: 1,
	progressKnown: true,
	progressNumerator: 0,
	progressDenominator: 1,
	mappingRevision: 1,
	scopeRevision: 1,
	coverageRevision: 1,
	collectionRevision: 3
};

function detail(overrides: Partial<SeriesDetail> = {}): SeriesDetail {
	return {
		titleId: 7,
		name: 'Wanted Show',
		metadataId: 'tmdb:101',
		slotId: 10,
		slotLabel: 'HD',
		slotProfile: 'hd',
		primary: true,
		provider: 'tmdb',
		providerId: '101',
		sourceState: 'current',
		headerDenied: false,
		partial: false,
		authorityRevision: 3,
		mappingRevision: 1,
		seasons: [
			{
				season: 1,
				total: 2,
				monitored: 2,
				available: 0,
				remaining: 2,
				unknownAir: 1,
				conflictingAir: 0
			}
		],
		cast: [],
		castKnown: false,
		stats,
		...overrides
	};
}

function episodes(overrides: Partial<SeriesEpisodePage> = {}): SeriesEpisodePage {
	return {
		items: [
			{
				episodeId: 1,
				rowRevision: 1,
				season: 1,
				number: 1,
				name: 'Pilot',
				air: { precision: 'unknown', evidencePresent: false },
				desired: true,
				available: false,
				remaining: true,
				state: 'unknown_air',
				premiere: { known: true, value: true },
				finale: { known: false, value: false },
				special: { known: false, value: false },
				airConflict: false,
				headerDenied: false
			}
		],
		total: 1,
		slotId: 10,
		headerDenied: false,
		...overrides
	};
}

test('ready state shows slot counts, episode name and premiere', async () => {
	render(SeriesDetailView, { props: { status: 'ready', detail: detail(), episodes: episodes() } });
	await expect.element(page.getByText('Wanted Show')).toBeVisible();
	await expect.element(page.getByText('Pilot', { exact: true })).toBeVisible();
	await expect.element(page.getByText(/Premiere/)).toBeVisible();
	await expect.element(page.getByText(/Air date unknown/).first()).toBeVisible();
});

test('loading, error and denied states are distinct', async () => {
	render(SeriesDetailView, { props: { status: 'loading' } });
	await expect.element(page.getByText(/Loading the series/)).toBeVisible();
	await cleanup();
	const retry = vi.fn();
	render(SeriesDetailView, { props: { status: 'error', onRetry: retry } });
	const btn = page.getByRole('button');
	await expect.element(btn).toBeVisible();
	await userEvent.click(btn);
	expect(retry).toHaveBeenCalledTimes(1);
	await cleanup();
	render(SeriesDetailView, { props: { status: 'denied' } });
	await expect.element(page.getByText(/cannot read the library/)).toBeVisible();
});

test('partial and denied source states stay labelled, names withheld', async () => {
	const pageData = episodes({
		items: episodes().items.map((ep) => ({ ...ep, name: undefined, headerDenied: true })),
		headerDenied: true
	});
	render(SeriesDetailView, {
		props: {
			status: 'ready',
			detail: detail({
				headerDenied: true,
				partial: true,
				providerId: undefined,
				sourceState: 'denied'
			}),
			episodes: pageData
		}
	});
	await expect.element(page.getByText(/Source details are unavailable/)).toBeVisible();
	await expect.element(page.getByText(/Episode title unknown/)).toBeVisible();
});

test('empty state says why and long content wraps', async () => {
	const long =
		'A very long episode title that must wrap inside the card instead of overflowing the page layout at any width '.repeat(
			4
		);
	render(SeriesDetailView, {
		props: {
			status: 'ready',
			detail: detail({ seasons: [] }),
			episodes: episodes({
				items: episodes().items.map((ep) => ({ ...ep, name: long })),
				total: 1
			})
		}
	});
	await expect.element(page.getByText(/No episodes are loaded/)).toBeVisible();
	await expect.element(page.getByText(/very long episode title/)).toBeVisible();
	expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
		document.documentElement.clientWidth + 1
	);
});
