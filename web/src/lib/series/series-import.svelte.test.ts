import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import SeriesImport from './SeriesImport.svelte';
import { ApiError, type SeriesSelection } from '../api';

const api = vi.hoisted(() => ({
	getSeriesSelection: vi.fn(),
	skipSeriesSelectionMember: vi.fn(),
	completeSeriesSelection: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		getSeriesSelection: api.getSeriesSelection,
		skipSeriesSelectionMember: api.skipSeriesSelectionMember,
		completeSeriesSelection: api.completeSeriesSelection
	};
});

afterEach(async () => {
	api.getSeriesSelection.mockReset();
	api.skipSeriesSelectionMember.mockReset();
	api.completeSeriesSelection.mockReset();
	await cleanup();
});

function selection(overrides: Record<string, unknown> = {}): SeriesSelection {
	return {
		selectedWorkId: 1,
		titleId: 1,
		workState: 'submitted',
		remainingWanted: 8,
		members: [
			{
				slotId: 11,
				titleId: 1,
				ordinal: 1,
				state: 'published',
				reason: '',
				outcomeState: 'imported',
				outcomeReason: '',
				targets: 1,
				attested: 1,
				skipped: false
			},
			{
				slotId: 12,
				titleId: 1,
				ordinal: 2,
				state: 'pending',
				reason: '',
				outcomeState: 'pending',
				outcomeReason: '',
				targets: 1,
				attested: 0,
				skipped: false
			}
		],
		...overrides
	} as SeriesSelection;
}

const props = { titleId: 1, workId: 1, executionId: 7, canManage: true };

test('member list shows state words and remaining wanted separate from completion', async () => {
	api.getSeriesSelection.mockResolvedValue(selection());
	await render(SeriesImport, { props });
	await expect.element(page.getByText(/8 episodes still wanted/)).toBeVisible();
	await expect.element(page.getByText(/1\. imported/)).toBeVisible();
	await expect.element(page.getByText(/1 of 1 episodes verified/)).toBeVisible();
	expect(api.getSeriesSelection.mock.calls[0]).toEqual([1, 1]);
});

test('skip sends the authored reason with a sha256 evidence digest and no coverage claim', async () => {
	api.getSeriesSelection.mockResolvedValue(selection());
	api.skipSeriesSelectionMember.mockResolvedValue(
		selection({
			members: [
				selection().members[0],
				{ ...selection().members[1], outcomeState: 'ignored', skipped: true }
			]
		})
	);
	await render(SeriesImport, { props });
	await expect.element(page.getByText(/8 episodes still wanted/)).toBeVisible();
	await userEvent.type(page.getByLabelText('Skip reason'), 'unreachable_member');
	await userEvent.click(page.getByRole('button', { name: 'Skip member' }));
	expect(api.skipSeriesSelectionMember.mock.calls[0][0]).toBe(1);
	expect(api.skipSeriesSelectionMember.mock.calls[0][1]).toBe(1);
	expect(api.skipSeriesSelectionMember.mock.calls[0][2]).toBe(12);
	const body = api.skipSeriesSelectionMember.mock.calls[0][3];
	expect(body.reason).toBe('unreachable_member');
	expect(body.evidenceSha256).toMatch(/^[0-9a-f]{64}$/);
	await expect.element(page.getByText(/2\. Skipped/)).toBeVisible();
});

test('complete sends the execution id and remaining wanted stays visible', async () => {
	api.getSeriesSelection.mockResolvedValue(selection());
	api.completeSeriesSelection.mockResolvedValue({
		selectedWorkId: 1,
		titleId: 1,
		completed: true,
		alreadyComplete: false,
		totalMembers: 2,
		importedMembers: 1,
		skippedMembers: 1,
		remainingWanted: 8,
		cleanupVariant: 'no_client_cleanup'
	});
	await render(SeriesImport, { props });
	await expect.element(page.getByText(/8 episodes still wanted/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Mark selection complete' }));
	expect(api.completeSeriesSelection.mock.calls[0]).toEqual([1, 1, { executionId: 7 }]);
});

test('denied load withholds member rows', async () => {
	api.getSeriesSelection.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(SeriesImport, { props });
	await expect.element(page.getByText('This account cannot view this import.')).toBeVisible();
	expect(page.getByText(/episodes verified/).query()).toBeNull();
});
