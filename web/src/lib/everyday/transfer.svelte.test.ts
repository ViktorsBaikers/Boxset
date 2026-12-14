import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Transfer from './transfer.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type EverydayCorrectionResult } from '../api';

const api = vi.hoisted(() => ({
	getCorrection: vi.fn(),
	correctEverydayTransfer: vi.fn()
}));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const props = {
	operationNamespace: 'client.removal',
	operationId: 905,
	evidenceRevision: 7,
	environmentRevision: 10
};

function attempt(p: Partial<EverydayCorrectionResult>): EverydayCorrectionResult {
	return {
		operationNamespace: props.operationNamespace,
		operationId: 905,
		correctionId: 1,
		blockerKind: 'incomplete',
		evidenceRevision: 7,
		environmentRevision: 10,
		revision: 1,
		state: 'reserved',
		dueAt: 1001,
		charged: true,
		exhausted: false,
		nextAction: 'retry_affected',
		...p
	} as EverydayCorrectionResult;
}

test('inspection precedes reconciliation; charge names only this operation', async () => {
	api.getCorrection.mockResolvedValue({
		attempts: [attempt({ blockerKind: 'root' })],
		latestAcceptedCorrection: attempt({ blockerKind: 'root' })
	});
	api.correctEverydayTransfer.mockResolvedValue(attempt({}));

	render(Transfer, { props });
	await expect.element(page.getByText(m.transfer_none())).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.transfer_reconcile() }));

	await expect.element(page.getByText(m.transfer_state_reserved())).toBeVisible();
	const body = api.correctEverydayTransfer.mock.calls[0]?.[0];
	expect(body).toMatchObject({
		remedyId: 'reconcile_client',
		operationNamespace: 'client.removal',
		operationId: 905,
		expectedEvidenceRevision: 7,
		expectedEnvironmentRevision: 10
	});
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
});

test('stale evidence hides charge button and names current revision', async () => {
	api.getCorrection.mockResolvedValue({
		attempts: [attempt({ evidenceRevision: 9 })],
		latestAcceptedCorrection: attempt({ evidenceRevision: 9 })
	});

	render(Transfer, { props });
	await expect
		.element(page.getByText(m.transfer_stale_evidence({ evidenceRevision: 9 })))
		.toBeVisible();
	expect(page.getByRole('button', { name: m.transfer_reconcile() }).query()).toBeNull();
});

test('held cleanup conflict is visible', async () => {
	api.getCorrection.mockResolvedValue({ attempts: [], latestAcceptedCorrection: null });
	api.correctEverydayTransfer.mockRejectedValue(new ApiError(409, 'revision_conflict'));

	render(Transfer, { props });
	await expect.element(page.getByText(m.transfer_none())).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.transfer_reconcile() }));
	await expect.element(page.getByText(m.transfer_conflict())).toBeVisible();
});

test('denied inspection is visible and offers no command', async () => {
	api.getCorrection.mockRejectedValue(new ApiError(403, 'forbidden'));

	render(Transfer, { props });
	await expect.element(page.getByText(m.transfer_denied())).toBeVisible();
	expect(page.getByRole('button', { name: m.transfer_reconcile() }).query()).toBeNull();
});
