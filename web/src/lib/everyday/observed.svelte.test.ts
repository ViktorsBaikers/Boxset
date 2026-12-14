import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Observed from './observed.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type EverydayObservedRow } from '../api';

const api = vi.hoisted(() => ({ activityObserved: vi.fn() }));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

function row(p: Partial<EverydayObservedRow>): EverydayObservedRow {
	return {
		kind: 'client_observation',
		clientId: 'cinema',
		itemId: 'item-1',
		state: 'completed',
		observedState: 'historical_unknown',
		review: true,
		reconcile: true,
		...p
	} as EverydayObservedRow;
}

test('restored unknown row stays review with no invented assignment', async () => {
	api.activityObserved.mockResolvedValue({
		items: [],
		review: [row({})],
		total: 0,
		more: false,
		reviewTotal: 1,
		reviewMore: false
	});

	render(Observed, {});
	await expect.element(page.getByText(m.observed_state_historical_unknown())).toBeVisible();
	await expect.element(page.getByText(m.observed_needs_review())).toBeVisible();
	expect(page.getByRole('button', { name: m.observed_title() }).query()).toBeNull();
});

test('importing tracked row shows importing without review note', async () => {
	api.activityObserved.mockResolvedValue({
		items: [
			row({
				kind: 'acquisition',
				id: 7,
				name: 'Example Release',
				state: 'importing',
				observedState: 'importing',
				review: false,
				reconcile: false
			})
		],
		review: [],
		total: 1,
		more: false,
		reviewTotal: 0,
		reviewMore: false
	});

	render(Observed, {});
	await expect.element(page.getByText('Example Release')).toBeVisible();
	await expect.element(page.getByText(m.observed_state_importing())).toBeVisible();
	expect(page.getByText(m.observed_needs_review()).query()).toBeNull();
});

test('empty observed page is truthful', async () => {
	api.activityObserved.mockResolvedValue({
		items: [],
		review: [],
		total: 0,
		more: false,
		reviewTotal: 0,
		reviewMore: false
	});

	render(Observed, {});
	await expect.element(page.getByText(m.observed_none())).toBeVisible();
});

test('denied read is visible', async () => {
	api.activityObserved.mockRejectedValue(new ApiError(403, 'forbidden'));

	render(Observed, {});
	await expect.element(page.getByText(m.observed_denied())).toBeVisible();
});
