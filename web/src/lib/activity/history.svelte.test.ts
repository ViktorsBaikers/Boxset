import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import History from './history.svelte';

afterEach(async () => {
	await cleanup();
});

const row = {
	id: 1,
	kind: 'imported_source',
	titleId: 1,
	eventTime: 1000,
	outcome: 'imported',
	indexerName: 'News',
	detail: {
		origin: { source: 'manual', sourceId: 'event-1' },
		release: {
			title: 'The Matrix',
			quality: 'Bluray-1080p',
			protocol: 'torrent',
			indexerName: 'Detail News'
		},
		mappings: [{ filePath: 'matrix.mkv' }],
		profile: { id: 'HD-1080p', revision: 1 }
	}
};

test('history shows the imported release, profile and file links', async () => {
	await render(History, { props: { rows: [row], total: 1 } });
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await expect.element(page.getByText('Imported')).toBeVisible();
	await expect.element(page.getByText(/HD-1080p/)).toBeVisible();
	await expect.element(page.getByText('1 file links')).toBeVisible();
	await expect.element(page.getByText('Indexer: News')).toBeVisible();
});

test('history tags a Thai release title, preferring its carried language', async () => {
	await render(History, {
		props: {
			rows: [
				{
					...row,
					detail: {
						...row.detail,
						release: { ...row.detail.release, title: 'ภาพยนตร์', language: 'lo' }
					}
				}
			],
			total: 1
		}
	});
	expect(page.getByText('ภาพยนตร์').element().getAttribute('lang')).toBe('lo');
});

test('history shows a plural series mapping with every member', async () => {
	await render(History, {
		props: {
			rows: [
				{
					...row,
					id: 4,
					detail: {
						...row.detail,
						release: { ...row.detail.release, title: 'Plural Show' },
						mappings: [
							{ episodeId: 9007199254740992, requiredPartId: 7001, filePath: 'show.mkv' },
							{ episodeId: 9007199254740994, requiredPartId: 7002, filePath: 'show.mkv' }
						]
					}
				}
			]
		}
	});
	await expect.element(page.getByText('Plural Show')).toBeVisible();
	await expect.element(page.getByText('2 file links')).toBeVisible();
});

test('history falls back to the detail indexer when the row has none', async () => {
	await render(History, {
		props: {
			rows: [
				{
					...row,
					id: 3,
					indexerName: undefined,
					detail: { ...row.detail, release: { ...row.detail.release, indexerName: 'Detail News' } }
				}
			]
		}
	});
	await expect.element(page.getByText('Indexer: Detail News')).toBeVisible();
});

test('history shows an ignored event with its reason and no release title', async () => {
	await render(History, {
		props: {
			rows: [
				{
					...row,
					id: 2,
					outcome: 'ignored',
					reason: 'non_media',
					detail: { origin: { source: 'manual', sourceId: 'event-2' } }
				}
			]
		}
	});
	await expect.element(page.getByText('Ignored')).toBeVisible();
	await expect.element(page.getByText('Reason: non_media')).toBeVisible();
	await expect.element(page.getByText('event-2')).toBeVisible();
});

test('history has empty, loading and denied states', async () => {
	await render(History, { props: { rows: [] } });
	await expect.element(page.getByText('No history yet.')).toBeVisible();
	await cleanup();
	await render(History, { props: { rows: [], loading: true } });
	await expect.element(page.getByText('Loading activity…')).toBeVisible();
	await cleanup();
	await render(History, { props: { rows: [], denied: true } });
	await expect
		.element(page.getByText('You do not have permission to read activity.'))
		.toBeVisible();
});

test('history exact failure cause and safe next action', async () => {
	await render(History, {
		props: {
			rows: [
				{
					id: 9,
					kind: 'native_operation',
					titleId: 1,
					eventTime: 3000,
					outcome: 'failed',
					reason: 'stalledDL',
					detail: { release: { title: 'Dune', protocol: 'torrent' } }
				}
			],
			total: 1
		}
	});
	await expect.element(page.getByText('Dune')).toBeVisible();
	await expect.element(page.getByText('Failed')).toBeVisible();
	await expect.element(page.getByText('Reason: stalledDL')).toBeVisible();
	await expect
		.element(page.getByText('Release blocked. A new search runs only where configured.'))
		.toBeVisible();
});
