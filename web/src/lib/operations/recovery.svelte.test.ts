import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Recovery from './Recovery.svelte';
import { ApiError, type ScopedRecovery as ScopedRecoveryData } from '../api';

const api = vi.hoisted(() => ({
	scopedRecovery: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		scopedRecovery: api.scopedRecovery
	};
});

function recovery(overrides: Partial<ScopedRecoveryData> = {}): ScopedRecoveryData {
	return {
		state: 'ready',
		readReady: true,
		overallReady: true,
		reviewRequired: false,
		...overrides
	};
}

afterEach(async () => {
	api.scopedRecovery.mockReset();
	await cleanup();
});

test('overall ready recovery reads recovered', async () => {
	api.scopedRecovery.mockResolvedValue(recovery());
	render(Recovery);
	await expect.element(page.getByText(/Recovered — everything is checked/)).toBeVisible();
});

test('unresolved divergence stays partial with grouped reason and action', async () => {
	api.scopedRecovery.mockResolvedValue(
		recovery({
			overallReady: false,
			reviewRequired: true,
			groups: [{ blockerKind: 'root', state: 'unknown', nextAction: 'reconciling', count: 2 }]
		})
	);
	render(Recovery);
	await expect.element(page.getByText(/Some work still needs checking/)).toBeVisible();
	await expect.element(page.getByText(/Some work needs your review/)).toBeVisible();
	await expect.element(page.getByText(/Root — Outcome unknown/)).toBeVisible();
	await expect.element(page.getByText(/reconciling before anything new is sent/)).toBeVisible();
});

test('member safe view shows partial truth without any group count', async () => {
	api.scopedRecovery.mockResolvedValue(recovery({ overallReady: false, reviewRequired: true }));
	render(Recovery);
	await expect.element(page.getByText(/Some work still needs checking/)).toBeVisible();
	expect(page.getByText(/Root —/).query()).toBeNull();
	expect(page.getByText(/: 2/).query()).toBeNull();
});

test('not read-ready never reads as recovered', async () => {
	api.scopedRecovery.mockResolvedValue(
		recovery({ state: 'recovering', readReady: false, overallReady: false })
	);
	render(Recovery);
	await expect.element(page.getByText(/not ready to read yet/)).toBeVisible();
	expect(page.getByText(/Recovered — everything is checked/).query()).toBeNull();
});

test('denied read shows denied guidance only', async () => {
	api.scopedRecovery.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Recovery);
	await expect
		.element(page.getByText('This account cannot read recovery readiness.'))
		.toBeVisible();
});
