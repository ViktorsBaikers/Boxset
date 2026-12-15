import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Recovery from './Recovery.svelte';
import { ApiError, type ScopedRecovery as ScopedRecoveryData } from '../api';

const api = vi.hoisted(() => ({
	scopedRecovery: vi.fn(),
	historicalHorizon: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		scopedRecovery: api.scopedRecovery,
		historicalHorizon: api.historicalHorizon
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
	api.historicalHorizon.mockReset();
	api.historicalHorizon.mockRejectedValue(new ApiError(403, 'forbidden'));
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

test('dated horizon shows checked excluded and retained unknown counts', async () => {
	api.scopedRecovery.mockResolvedValue(recovery({ overallReady: false }));
	api.historicalHorizon.mockResolvedValue({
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
		]
	});
	render(Recovery);
	await expect.element(page.getByText(/Recovery horizon/)).toBeVisible();
	await expect.element(page.getByText(/Checked: 1 — covered by the backup/)).toBeVisible();
	await expect.element(page.getByText(/Excluded: 0 — retired, never revived/)).toBeVisible();
	await expect
		.element(page.getByText(/Unknown: 1 — newer work kept for review, not checked/))
		.toBeVisible();
});

test('member horizon refusal hides the horizon without private counts', async () => {
	api.scopedRecovery.mockResolvedValue(recovery({ overallReady: false, reviewRequired: true }));
	api.historicalHorizon.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Recovery);
	await expect.element(page.getByText(/Some work still needs checking/)).toBeVisible();
	expect(page.getByText(/Recovery horizon/).query()).toBeNull();
	expect(page.getByText(/Unknown:/).query()).toBeNull();
});

test('retained pending work shows exact identity spend and review', async () => {
	api.scopedRecovery.mockResolvedValue(
		recovery({
			overallReady: false,
			reviewRequired: true,
			pending: [
				{
					family: 'job',
					name: 'future.import',
					state: 'review',
					id: 7102,
					attempts: 1,
					maxAttempts: 3,
					revision: 2,
					review: true
				},
				{
					family: 'recovery_attempt',
					name: 'root',
					state: 'unknown',
					id: 501,
					operationNamespace: 'fileplace.file_operation',
					attempts: 2,
					maxAttempts: 3,
					revision: 1,
					review: true
				}
			],
			pendingTotal: 2
		})
	);
	render(Recovery);
	await expect
		.element(page.getByText(/Task future\.import — Needs review, attempt 1 of 3/))
		.toBeVisible();
	await expect
		.element(page.getByText(/Recovery attempt fileplace\.file_operation #501 — Root/))
		.toBeVisible();
});

test('capped pending page discloses the full denominator', async () => {
	api.scopedRecovery.mockResolvedValue(
		recovery({
			overallReady: false,
			reviewRequired: true,
			pending: [
				{
					family: 'job',
					name: 'backup.create',
					state: 'queued',
					id: 81001,
					attempts: 0,
					maxAttempts: 3,
					revision: 1,
					review: false
				}
			],
			pendingTotal: 1101
		})
	);
	render(Recovery);
	await expect
		.element(page.getByText(/Showing the first 1 of 1101 items still being checked/))
		.toBeVisible();
	await expect.element(page.getByText(/Some work still needs checking/)).toBeVisible();
});

test('adopted bin summary shows retention buckets and holds, with no purge action', async () => {
	api.scopedRecovery.mockResolvedValue(
		recovery({
			overallReady: false,
			reviewRequired: true,
			bin: {
				adopted: 5,
				protected: 2,
				pressureEligible: 1,
				eligible: 1,
				unknownOrigin: 1,
				unavailableRoots: 1
			}
		})
	);
	render(Recovery);
	await expect.element(page.getByText(/Recycle bin entries kept after a restore/)).toBeVisible();
	await expect
		.element(page.getByText(/5 adopted entries are being kept under their recorded start time/))
		.toBeVisible();
	await expect
		.element(page.getByText(/could only be removed early under explicit low-space pressure/))
		.toBeVisible();
	await expect
		.element(
			page.getByText(/no trustworthy start time yet, so they are kept and never treated as expired/)
		)
		.toBeVisible();
	await expect
		.element(
			page.getByText(/bin whose location is currently unavailable, so nothing there can be removed/)
		)
		.toBeVisible();
	expect(page.getByRole('button', { name: /purge|remove now|empty bin/i }).query()).toBeNull();
});
