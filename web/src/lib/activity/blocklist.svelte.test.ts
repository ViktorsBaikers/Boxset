import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Blocklist from './blocklist.svelte';

afterEach(async () => {
	await cleanup();
});

test('blocklist shows origin, state, release and reason as text', async () => {
	await render(Blocklist, {
		props: {
			rows: [
				{
					id: 1,
					releaseKey: 'rel-1',
					title: 'The Matrix',
					protocol: 'torrent',
					indexer: 'News',
					infohash: 'abc',
					reason: 'wrong_movie',
					origin: 'imported',
					state: 'active',
					createdAt: 1
				}
			],
			total: 1
		}
	});
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await expect.element(page.getByText('Imported · Active')).toBeVisible();
	await expect.element(page.getByText('Reason: wrong_movie')).toBeVisible();
	await expect.element(page.getByText('Indexer: News')).toBeVisible();
});

test('blocklist distinguishes empty, loading, denied and retryable error', async () => {
	await render(Blocklist, { props: { rows: [] } });
	await expect.element(page.getByText('Nothing is blocked.')).toBeVisible();
	await cleanup();
	await render(Blocklist, { props: { rows: [], loading: true } });
	await expect.element(page.getByText('Loading activity…')).toBeVisible();
	await cleanup();
	await render(Blocklist, { props: { rows: [], denied: true } });
	await expect
		.element(page.getByText('You do not have permission to read activity.'))
		.toBeVisible();
	await cleanup();
	await render(Blocklist, {
		props: { rows: [], error: 'Activity could not be read.', onretry: () => {} }
	});
	await expect.element(page.getByRole('button', { name: 'Retry' })).toBeVisible();
});

test('blocklist tags an Arabic title with its language', async () => {
	await render(Blocklist, {
		props: {
			rows: [
				{
					id: 2,
					releaseKey: 'rel-2',
					title: 'فيلم',
					protocol: 'torrent',
					reason: 'wrong_movie',
					origin: 'native',
					state: 'active',
					createdAt: 1
				}
			],
			total: 1
		}
	});
	expect(page.getByText('فيلم').element().getAttribute('lang')).toBe('ar');
});

test('blocklist current revision and unmapped provenance', async () => {
	await render(Blocklist, {
		props: {
			rows: [
				{
					id: 7,
					releaseKey: 'rel-9',
					title: 'Imported Release',
					protocol: 'torrent',
					reason: 'rejected',
					origin: 'imported',
					state: 'active',
					createdAt: 5
				}
			],
			total: 1
		}
	});
	await expect.element(page.getByText('Imported Release')).toBeVisible();
	await expect.element(page.getByText('Imported · Active')).toBeVisible();
	await expect.element(page.getByText('Current entry')).toBeVisible();
	await expect.element(page.getByText('Reason: rejected')).toBeVisible();
});
