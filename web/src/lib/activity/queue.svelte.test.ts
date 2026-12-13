import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Queue from './queue.svelte';

afterEach(async () => {
	await cleanup();
});

const rows = [
	{
		id: 1,
		clientId: 'cinema',
		itemId: 'item-1',
		protocol: 'torrent',
		name: 'Dune 2021 1080p',
		sizeBytes: 100,
		state: 'import_pending',
		completedAt: 100,
		updatedAt: 100
	},
	{
		id: 2,
		clientId: 'news',
		itemId: 'nzo-1',
		protocol: 'usenet',
		name: 'Broken',
		sizeBytes: 10,
		state: 'failed',
		reason: 'client_failed',
		updatedAt: 90
	}
];

test('queue names every state and reason as text', async () => {
	await render(Queue, { props: { rows, total: 2 } });
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	await expect.element(page.getByText('Import pending')).toBeVisible();
	await expect.element(page.getByText('Failed')).toBeVisible();
	await expect.element(page.getByText('Reason: client_failed')).toBeVisible();
});

test('queue shows the completion-to-import delay when both instants exist', async () => {
	await render(Queue, {
		props: { rows: [{ ...rows[0], state: 'importing', importStartedAt: 104 }] }
	});
	await expect.element(page.getByText('4 s from completion to import')).toBeVisible();
});

test('queue surfaces an unknown restored item without inventing a title', async () => {
	await render(Queue, {
		props: {
			rows: [],
			review: [
				{
					clientId: 'cinema',
					itemId: 'restored-item-9',
					state: 'completed',
					code: 'unknown_after_restore',
					reason: 'no_tracked_work',
					review: true,
					reconcile: true
				}
			]
		}
	});
	await expect.element(page.getByRole('heading', { name: 'Unknown after restore' })).toBeVisible();
	await expect.element(page.getByText('restored-item-9')).toBeVisible();
	await expect.element(page.getByText('Reason: no_tracked_work')).toBeVisible();
	await expect
		.element(page.getByText('Reconciles through the client before automation resumes.'))
		.toBeVisible();
	await expect
		.element(page.getByText('Nothing is downloading or waiting to import.'))
		.not.toBeInTheDocument();
});

test('queue offers the next restored page while more remain', async () => {
	let requested = 0;
	await render(Queue, {
		props: {
			rows: [],
			review: [
				{
					clientId: 'cinema',
					itemId: 'restored-item-9',
					state: 'completed',
					code: 'unknown_after_restore',
					review: true,
					reconcile: true
				}
			],
			reviewMore: true,
			onreviewmore: () => (requested += 1)
		}
	});
	await page.getByRole('button', { name: 'Load more' }).click();
	expect(requested).toBe(1);
});

test('queue distinguishes empty, loading, denied and a retryable error', async () => {
	await render(Queue, { props: { rows: [] } });
	await expect
		.element(page.getByText('Nothing is downloading or waiting to import.'))
		.toBeVisible();
	await cleanup();
	await render(Queue, { props: { rows: [], loading: true } });
	await expect.element(page.getByText('Loading activity…')).toBeVisible();
	await cleanup();
	await render(Queue, { props: { rows: [], denied: true } });
	await expect
		.element(page.getByText('You do not have permission to read activity.'))
		.toBeVisible();
	await cleanup();
	await render(Queue, {
		props: { rows: [], error: 'Activity could not be read.', onretry: () => {} }
	});
	await expect.element(page.getByText('Activity could not be read.')).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Retry' })).toBeVisible();
});

test('queue tags a Cyrillic title with its language', async () => {
	await render(Queue, { props: { rows: [{ ...rows[0], name: 'Брат' }], total: 1 } });
	const title = page.getByText('Брат').element();
	expect(title.getAttribute('lang')).toBe('ru');
});

test('queue shows typed cleanup variants beside the completed import', async () => {
	await render(Queue, {
		props: {
			rows: [{ ...rows[0], state: 'imported' }],
			total: 1,
			cleanups: [
				{ selectedWorkId: 7, variant: 'no_client_cleanup' },
				{ selectedWorkId: 8, variant: 'waiting', state: 'waiting_eligibility', cleanupIntentId: 3 }
			]
		}
	});
	await expect.element(page.getByRole('heading', { name: 'Cleanup' })).toBeVisible();
	await expect.element(page.getByText('No client cleanup needed')).toBeVisible();
	await expect.element(page.getByText('Cleanup waiting')).toBeVisible();
	await expect.element(page.getByText('waiting_eligibility')).toBeVisible();
});
