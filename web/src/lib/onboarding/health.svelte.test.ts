import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Health from './health.svelte';
import type {
	EverydayCorrectionRequest,
	EverydayHealthObservation,
	OnboardingHealthPage
} from '../api';

afterEach(async () => {
	await cleanup();
});

function observation(p: Partial<EverydayHealthObservation> = {}): EverydayHealthObservation {
	return {
		checkId: 'root',
		producer: 'fileplace.file_operation',
		resourceId: 'fileplace.file_operation:42',
		resourceRevision: 10,
		evidenceRevision: 8,
		state: 'failed',
		reasonCode: 'root',
		attempts: 2,
		cause: {
			id: 'root:fileplace.file_operation:8',
			revision: 3,
			verification: 'verified',
			producer: 'root',
			resourceId: 'fileplace.file_operation',
			evidenceRevision: 8,
			conditionCode: 'root',
			observedAt: 1000,
			affectedCount: 2
		},
		remedies: [
			{
				id: 'recheck_root',
				kind: 'recheck_root',
				state: 'supported',
				causeId: 'root:fileplace.file_operation:8',
				causeRevision: 3,
				evidenceRevision: 8
			}
		],
		operation: {
			operationNamespace: 'fileplace.file_operation',
			operationId: 42,
			operationRevision: 5
		},
		...p
	} as EverydayHealthObservation;
}

function page(items: EverydayHealthObservation[]): OnboardingHealthPage {
	return {
		subject: {
			kind: 'user',
			permissionKey: 'a'.repeat(64),
			installId: '0123456789ab',
			urlBase: '',
			restoreEpoch: '1'
		},
		items
	} as OnboardingHealthPage;
}

test('no page reads unchecked, never a pass', async () => {
	await render(Health, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('has not been checked yet');
	expect(document.querySelector('button')).toBeNull();
});

test('supported remedy copies exact refs and sibling stays listed', async () => {
	const calls: EverydayCorrectionRequest[] = [];
	const onCorrect = vi.fn(async (body: EverydayCorrectionRequest) => {
		calls.push(body);
	});
	const sibling = observation({
		resourceId: 'fileplace.file_operation:43',
		operation: {
			operationNamespace: 'fileplace.file_operation',
			operationId: 43,
			operationRevision: 5
		}
	});
	await render(Health, { props: { page: page([observation(), sibling]), onCorrect } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('fileplace.file_operation:43');
	expect(text).toContain('Other problems remain listed');
	const button = [...document.querySelectorAll('button')].find((b) =>
		(b.textContent ?? '').includes('Fix this operation only')
	);
	expect(button).toBeTruthy();
	button?.click();
	expect(calls).toHaveLength(1);
	expect(calls[0]).toMatchObject({
		remedyId: 'recheck_root',
		operationNamespace: 'fileplace.file_operation',
		operationId: 42,
		expectedEvidenceRevision: 8,
		expectedEnvironmentRevision: 10
	});
	expect(calls[0]?.requestId).toMatch(/^[0-9a-f]{32}$/);
});

test('config-only row navigates honestly with no invented operation', async () => {
	const row: Partial<EverydayHealthObservation> = { ...observation(), remedies: [] };
	delete row.operation;
	delete row.cause;
	await render(Health, { props: { page: page([row as EverydayHealthObservation]) } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Configuration check');
	expect(document.querySelector('button')).toBeNull();
});

test('unsupported remedy stays visible without a fix button', async () => {
	await render(Health, {
		props: {
			page: page([
				observation({
					remedies: [
						{
							id: 'review_identity',
							kind: 'review_identity',
							state: 'unsupported',
							causeId: 'root:fileplace.file_operation:8',
							causeRevision: 3,
							evidenceRevision: 8
						}
					]
				})
			])
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('No supported fix for this problem yet');
	expect(document.querySelector('button')).toBeNull();
});

test('denied read paints no rows', async () => {
	await render(Health, { props: { denied: true, page: page([observation()]) } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('needs an account that can manage the library');
	expect(text).not.toContain('fileplace.file_operation:42');
});
