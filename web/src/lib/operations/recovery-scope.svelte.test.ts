import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import RecoveryScope from './RecoveryScope.svelte';
import { ApiError, type Horizon } from '../api';

const api = vi.hoisted(() => ({
	chooseRecoveryScope: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		chooseRecoveryScope: api.chooseRecoveryScope
	};
});

function horizon(overrides: Partial<Horizon> = {}): Horizon {
	return {
		restoreEpoch: 2,
		mode: 'historical',
		checkedAt: 1767225600,
		checked: [
			{
				id: 7,
				titleId: 1,
				status: 'approved',
				reasonCode: '',
				bucket: 'checked',
				createdAt: 1,
				updatedAt: 2
			}
		],
		excluded: [],
		unknown: [
			{
				id: 9,
				titleId: 2,
				status: 'requested',
				reasonCode: '',
				bucket: 'unknown',
				createdAt: 1,
				updatedAt: 2
			}
		],
		...overrides
	};
}

afterEach(async () => {
	api.chooseRecoveryScope.mockReset();
	await cleanup();
});

test('activating forwards exactly the checked set and shows acceptance', async () => {
	api.chooseRecoveryScope.mockResolvedValue({
		id: 41,
		kind: 'recovery.scope',
		class: 'required',
		lane: 'background',
		state: 'queued',
		attempts: 0,
		maxAttempts: 1,
		dueAt: '2026-01-01T00:00:00Z',
		createdAt: '2026-01-01T00:00:00Z',
		updatedAt: '2026-01-01T00:00:00Z',
		revision: 1
	});
	render(RecoveryScope, { props: { horizon: horizon() } });
	await page.getByRole('button', { name: 'Activate checked scope' }).click();
	await expect.element(page.getByText(/Scope activation accepted/)).toBeVisible();
	expect(api.chooseRecoveryScope).toHaveBeenCalledTimes(1);
	const choice = api.chooseRecoveryScope.mock.calls[0][0] as Record<string, unknown>;
	expect(choice.restoreEpoch).toBe('2');
	expect(choice.checkedAt).toBe(1767225600);
	expect(choice.checkedIds).toEqual([7]);
	expect(String(choice.requestId)).toMatch(/^[0-9a-f]{32}$/);
});

test('stale horizon refuses visibly and offers refresh without submitting again', async () => {
	api.chooseRecoveryScope.mockRejectedValue(new ApiError(409, 'horizon_stale'));
	const onRefresh = vi.fn();
	render(RecoveryScope, { props: { horizon: horizon(), onRefresh } });
	await page.getByRole('button', { name: 'Activate checked scope' }).click();
	await expect.element(page.getByText(/This horizon is out of date/)).toBeVisible();
	await page.getByRole('button', { name: 'Refresh horizon' }).click();
	expect(onRefresh).toHaveBeenCalledTimes(1);
	expect(api.chooseRecoveryScope).toHaveBeenCalledTimes(1);
});

test('nothing checked means no activation affordance', async () => {
	render(RecoveryScope, { props: { horizon: horizon({ checked: [] }) } });
	await expect.element(page.getByText(/Nothing is checked in this horizon/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Activate checked scope' }).query()).toBeNull();
	expect(api.chooseRecoveryScope).not.toHaveBeenCalled();
});
