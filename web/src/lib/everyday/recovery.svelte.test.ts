import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Recovery from './recovery.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type EverydayCorrectionResult } from '../api';

const api = vi.hoisted(() => ({
	getCorrection: vi.fn(),
	correctEverydayWork: vi.fn()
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
	operationNamespace: 'fileplace.file_operation',
	operationId: 42,
	evidenceRevision: 7,
	environmentRevision: 10
};

function attempt(p: Partial<EverydayCorrectionResult>): EverydayCorrectionResult {
	return {
		operationNamespace: props.operationNamespace,
		operationId: 42,
		correctionId: 1,
		blockerKind: 'root',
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

test('inspect precedes command; recheck charges only this operation', async () => {
	api.getCorrection.mockResolvedValue({ attempts: [], latestAcceptedCorrection: null });
	api.correctEverydayWork.mockResolvedValue(attempt({}));

	render(Recovery, { props });
	await expect.element(page.getByText(m.recovery_none())).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.recovery_recheck_root() }));

	await expect.element(page.getByText(m.recovery_state_reserved())).toBeVisible();
	expect(api.getCorrection).toHaveBeenCalledWith(42, 'fileplace.file_operation');
	const body = api.correctEverydayWork.mock.calls[0]?.[0];
	expect(body).toMatchObject({
		remedyId: 'recheck_root',
		operationNamespace: 'fileplace.file_operation',
		operationId: 42,
		expectedEvidenceRevision: 7,
		expectedEnvironmentRevision: 10
	});
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
});

test('denied inspection is visible and offers no command', async () => {
	api.getCorrection.mockRejectedValue(new ApiError(403, 'forbidden'));

	render(Recovery, { props });
	await expect.element(page.getByText(m.recovery_denied())).toBeVisible();
	expect(page.getByRole('button', { name: m.recovery_recheck_root() }).query()).toBeNull();
});
