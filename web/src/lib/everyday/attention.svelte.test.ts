import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Attention from './attention.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type EverydayHealthObservation } from '../api';

const api = vi.hoisted(() => ({
	healthObservations: vi.fn(),
	correctEverydayWork: vi.fn(),
	correctEverydayMatching: vi.fn(),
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

function observation(p: Partial<EverydayHealthObservation>): EverydayHealthObservation {
	return {
		checkId: 'root',
		producer: 'fileplace.file_operation',
		resourceId: 'fileplace.file_operation:42',
		resourceRevision: 10,
		evidenceRevision: 7,
		state: 'failed',
		reasonCode: 'root',
		attempts: 1,
		cause: {
			id: 'root:fileplace.file_operation:7',
			revision: 1,
			verification: 'verified',
			producer: 'root',
			resourceId: 'fileplace.file_operation',
			evidenceRevision: 7,
			conditionCode: 'root',
			observedAt: 1000,
			affectedCount: 2
		},
		remedies: [
			{
				id: 'recheck_root',
				kind: 'recheck_root',
				state: 'supported',
				causeId: 'root:fileplace.file_operation:7',
				causeRevision: 1,
				evidenceRevision: 7
			}
		],
		operation: {
			operationNamespace: 'fileplace.file_operation',
			operationId: 42,
			operationRevision: 1
		},
		...p
	} as EverydayHealthObservation;
}

test('shared cause and affected-only fix stay visible', async () => {
	api.healthObservations.mockResolvedValue({
		items: [
			observation({}),
			observation({
				state: 'pending',
				resourceId: 'fileplace.file_operation:43',
				operation: {
					operationNamespace: 'fileplace.file_operation',
					operationId: 43,
					operationRevision: 1
				}
			})
		]
	});
	api.correctEverydayWork.mockResolvedValue({});

	render(Attention, {});
	await expect.element(page.getByText(m.attention_state_failed())).toBeVisible();
	await expect.element(page.getByText(m.attention_cause({ count: 2 })).first()).toBeVisible();
	await expect.element(page.getByText(m.attention_sibling_remains()).first()).toBeVisible();

	await userEvent.click(page.getByRole('button', { name: m.attention_fix() }).first());
	const body = api.correctEverydayWork.mock.calls[0]?.[0];
	expect(body).toMatchObject({
		remedyId: 'recheck_root',
		operationNamespace: 'fileplace.file_operation',
		operationId: 42,
		expectedEvidenceRevision: 7,
		expectedEnvironmentRevision: 10
	});
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
	expect(api.correctEverydayMatching.mock.calls).toHaveLength(0);
});

test('quiet health never claims fulfilment', async () => {
	api.healthObservations.mockResolvedValue({ items: [] });
	render(Attention, {});
	await expect.element(page.getByText(m.attention_none())).toBeVisible();
});

test('denied read is visible with no fix', async () => {
	api.healthObservations.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Attention, {});
	await expect.element(page.getByText(m.attention_denied())).toBeVisible();
	expect(page.getByRole('button', { name: m.attention_fix() }).query()).toBeNull();
});

test('unsupported remedy stays visible without a fix button', async () => {
	api.healthObservations.mockResolvedValue({
		items: [
			observation({
				remedies: [
					{
						id: 'review_identity',
						kind: 'review_identity',
						state: 'unsupported',
						causeId: 'root:fileplace.file_operation:7',
						causeRevision: 1,
						evidenceRevision: 7
					}
				]
			})
		]
	});
	render(Attention, {});
	await expect.element(page.getByText(m.attention_unsupported())).toBeVisible();
	expect(page.getByRole('button', { name: m.attention_fix() }).query()).toBeNull();
});
