import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Matching from './matching.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type EverydayCorrectionResult } from '../api';

const api = vi.hoisted(() => ({
	getCorrection: vi.fn(),
	correctEverydayMatching: vi.fn()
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
	evidenceRevision: 8,
	environmentRevision: 10
};

function attempt(p: Partial<EverydayCorrectionResult>): EverydayCorrectionResult {
	return {
		operationNamespace: props.operationNamespace,
		operationId: 42,
		correctionId: 1,
		blockerKind: 'identity',
		evidenceRevision: 8,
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

test('evidence review precedes charge; retry charges only this operation', async () => {
	api.getCorrection.mockResolvedValue({
		attempts: [attempt({ blockerKind: 'root' })],
		latestAcceptedCorrection: attempt({ blockerKind: 'root' })
	});
	api.correctEverydayMatching.mockResolvedValue(attempt({}));

	render(Matching, { props });
	await expect.element(page.getByText(m.matching_none())).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.matching_retry() }));

	await expect.element(page.getByText(m.matching_state_reserved())).toBeVisible();
	const body = api.correctEverydayMatching.mock.calls[0]?.[0];
	expect(body).toMatchObject({
		remedyId: 'retry_matching',
		operationNamespace: 'fileplace.file_operation',
		operationId: 42,
		expectedEvidenceRevision: 8,
		expectedEnvironmentRevision: 10
	});
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
});

test('stale evidence hides charge buttons and names current revision', async () => {
	api.getCorrection.mockResolvedValue({
		attempts: [attempt({ evidenceRevision: 9 })],
		latestAcceptedCorrection: attempt({ evidenceRevision: 9 })
	});

	render(Matching, { props });
	await expect
		.element(page.getByText(m.matching_stale_evidence({ evidenceRevision: 9 })))
		.toBeVisible();
	expect(page.getByRole('button', { name: m.matching_retry() }).query()).toBeNull();
});

test('conflict on charge is visible', async () => {
	api.getCorrection.mockResolvedValue({ attempts: [], latestAcceptedCorrection: null });
	api.correctEverydayMatching.mockRejectedValue(new ApiError(409, 'revision_conflict'));

	render(Matching, { props });
	await expect.element(page.getByText(m.matching_none())).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.matching_reprobe() }));
	await expect.element(page.getByText(m.matching_conflict())).toBeVisible();
});

test('denied inspection is visible and offers no command', async () => {
	api.getCorrection.mockRejectedValue(new ApiError(403, 'forbidden'));

	render(Matching, { props });
	await expect.element(page.getByText(m.matching_denied())).toBeVisible();
	expect(page.getByRole('button', { name: m.matching_retry() }).query()).toBeNull();
});
