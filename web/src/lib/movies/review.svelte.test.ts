import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Review from './review.svelte';

afterEach(async () => {
	await cleanup();
});

const management = {
	libraryId: 1,
	titleId: 2,
	slotId: 3,
	revision: 4,
	addedAt: 100,
	policy: {
		profile: 'HD-1080p',
		monitored: true,
		minimumAvailability: 'released' as const,
		namingRevision: 1
	}
};

test('review shows the current policy and recorded destination', async () => {
	await render(Review, {
		props: {
			management: {
				...management,
				destination: {
					rootId: 'media',
					relativePath: 'Movies/One (2026)/one.mkv',
					rootRevision: 1,
					namingRevision: 1
				}
			}
		}
	});
	await expect.element(page.getByText('HD-1080p')).toBeVisible();
	await expect.element(page.getByText('Movies/One (2026)/one.mkv')).toBeVisible();
	const added = new Date(100 * 1000).toLocaleDateString(undefined, { dateStyle: 'medium' });
	await expect.element(page.getByText(added)).toBeVisible();
	expect(page.getByText('Current operation: pending').query()).toBeNull();
});

test('review reports no destination and a blocking operation state as words', async () => {
	await render(Review, {
		props: {
			management: {
				...management,
				currentOperation: { id: 9, revision: 1, state: 'review', applied: 0, total: 1 }
			}
		}
	});
	await expect.element(page.getByText('No destination is recorded yet.')).toBeVisible();
	await expect.element(page.getByText('Current operation: needs review')).toBeVisible();
});

test('review distinguishes an unchanged preview from changed colliding paths', async () => {
	await render(Review, {
		props: {
			management,
			preview: { id: 2, revision: 4, renameEnabled: true, changedCount: 0, items: [] }
		}
	});
	await expect
		.element(page.getByText('No file path changes under the current naming template.'))
		.toBeVisible();
	await cleanup();
	await render(Review, {
		props: {
			management,
			preview: {
				id: 2,
				revision: 4,
				renameEnabled: true,
				changedCount: 1,
				items: [
					{
						fileId: 7,
						from: { rootId: 'media', relativePath: 'Old/one.mkv' },
						to: { rootId: 'media', relativePath: 'New/one.mkv' },
						reason: 'destination_collision'
					}
				]
			}
		}
	});
	await expect.element(page.getByText('Old/one.mkv')).toBeVisible();
	await expect.element(page.getByText('New/one.mkv')).toBeVisible();
	await expect
		.element(page.getByText('This destination already exists and will be preserved first.'))
		.toBeVisible();
});

test('review says renaming is off instead of reporting no changes', async () => {
	await render(Review, {
		props: {
			management,
			preview: {
				id: 2,
				revision: 4,
				renameEnabled: false,
				unavailableReason: 'rename_disabled',
				changedCount: 0,
				items: []
			}
		}
	});
	await expect.element(page.getByText('RenameMovies is off. No file is renamed.')).toBeVisible();
	expect(
		page.getByText('No file path changes under the current naming template.').query()
	).toBeNull();
});

test('review renders preview pending and preview failure as their own states', async () => {
	await render(Review, { props: { management, previewPending: true } });
	await expect.element(page.getByText('Loading the rename preview…')).toBeVisible();
	await cleanup();
	await render(Review, { props: { management, previewError: 'Preview failed.' } });
	await expect.element(page.getByText('Preview failed.')).toBeVisible();
});

test('review renders denied and loading states without a private path', async () => {
	await render(Review, { props: { denied: true } });
	await expect
		.element(page.getByText('You do not have permission to manage this movie.'))
		.toBeVisible();
	expect(page.getByText('HD-1080p').query()).toBeNull();
});
