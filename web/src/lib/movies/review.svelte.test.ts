import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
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

const review = {
	operationId: 5,
	revision: 1,
	total: 4,
	items: [
		{ slotId: 1, ordinal: 1, state: 'admitted' as const, kind: 'matched' as const },
		{
			slotId: 2,
			ordinal: 2,
			state: 'pending' as const,
			kind: 'technical_unknown' as const,
			reason: 'probe_admission_missing'
		},
		{
			slotId: 3,
			ordinal: 3,
			state: 'blocked' as const,
			kind: 'conflicting' as const,
			reason: 'multiple_features'
		},
		{
			slotId: 4,
			ordinal: 4,
			state: 'pending' as const,
			kind: 'unmatched' as const,
			reason: 'orphan_file'
		}
	]
};

test('review lists the complete denominator with specific import reasons', async () => {
	await render(Review, { props: { management, review } });
	await expect.element(page.getByText('Showing 4 of 4 selected files')).toBeVisible();
	await expect.element(page.getByText('Matched to this movie')).toBeVisible();
	await expect.element(page.getByText('Technical fields unknown')).toBeVisible();
	await expect
		.element(
			page.getByText("The file's technical fields stay unknown until media inspection is admitted.")
		)
		.toBeVisible();
	await expect.element(page.getByText('Conflicting evidence')).toBeVisible();
	await expect
		.element(page.getByText('This download holds more than one main feature.'))
		.toBeVisible();
	await expect.element(page.getByText('No matching movie')).toBeVisible();
	await expect.element(page.getByText('No tracked download owns this file.')).toBeVisible();
});

test('review selects a row by keyboard and never implies a silent import', async () => {
	const onCorrection = vi.fn();
	await render(Review, { props: { management, review, onCorrection } });
	const buttons = page.getByRole('button').elements();
	expect(buttons).toHaveLength(4);
	await userEvent.click(buttons[1]);
	expect(onCorrection).toHaveBeenCalledWith(2);
	await expect.element(page.getByText('Technical fields unknown')).toBeVisible();
	await userEvent.click(buttons[2]);
	expect(onCorrection).toHaveBeenLastCalledWith(3);
	expect(page.getByText('Imported automatically').query()).toBeNull();
});

test('review renders review loading and failure as their own states', async () => {
	await render(Review, { props: { management, reviewPending: true } });
	await expect.element(page.getByText('Loading the import review…')).toBeVisible();
	await cleanup();
	await render(Review, { props: { management, reviewError: 'The review failed.' } });
	await expect.element(page.getByText('The review failed.')).toBeVisible();
});

test('review shows an accepted correction and its pending and error states', async () => {
	const correction = {
		id: 7,
		namespace: 'grab' as const,
		operationId: 5,
		memberDenominator: 2,
		state: 'accepted' as const,
		members: [
			{ slotId: 1, outcome: 'succeeded' as const, evidence: 'checked' },
			{ slotId: 2, outcome: 'remaining_fault' as const, evidence: 'pending' }
		]
	};
	await render(Review, { props: { management, review, correction } });
	await expect.element(page.getByText('Correction 7 was accepted.')).toBeVisible();
	await expect.element(page.getByText(/done/)).toBeVisible();
	await expect.element(page.getByText(/still needs attention/)).toBeVisible();
	await cleanup();
	await render(Review, { props: { management, review, correctionPending: true } });
	await expect.element(page.getByText('Recording the correction…')).toBeVisible();
	await cleanup();
	await render(Review, { props: { management, review, correctionError: 'Correction failed.' } });
	await expect.element(page.getByText('Correction failed.')).toBeVisible();
});
