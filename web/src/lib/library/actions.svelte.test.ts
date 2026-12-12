import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Actions from './actions.svelte';
import type { VersionSummary } from '../api';

afterEach(async () => {
	vi.unstubAllGlobals();
	await cleanup();
});

function summary(slotId: number, revision: number): VersionSummary {
	return {
		policy: {
			slotId,
			titleId: 3,
			key: 'hd',
			label: 'Main',
			revision,
			profileName: 'any',
			profile: { ID: 1, Revision: 1, Name: 'any' },
			edition: { state: 'unknown' },
			monitored: true,
			namingLanguage: 'en',
			searchLanguage: 'en',
			wanted: { kind: 'movie', existing: true, future: false },
			stopping: {
				upgradesAllowed: true,
				cutoffPolicyId: 1,
				cutoffRevision: 1,
				finiteState: 'none'
			},
			ownership: { state: 'local', revision: 1 },
			restrictionRevision: 1,
			retirementRevision: 1
		}
	};
}

test('unmonitor selected sends one batch and names a retirement refusal in words', async () => {
	const requests: { url: string; body: string }[] = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const request = input instanceof Request ? input : undefined;
			requests.push({
				url: String(request?.url ?? input),
				body: String(init?.body ?? (request ? await request.clone().text() : ''))
			});
			return Response.json(
				{ title: 'Conflict', status: 409, code: 'retirement_required' },
				{ status: 409 }
			);
		})
	);
	await render(Actions, {
		props: { versions: [summary(7, 2), summary(8, 1)], selected: [7] }
	});
	await page.getByRole('button', { name: 'Unmonitor selected versions' }).click();
	await expect
		.element(page.getByText(/Lowering this version's wanted scope needs retirement/))
		.toBeVisible();
	expect(requests).toHaveLength(1);
	expect(requests[0]?.url).toContain('/api/v1/versions/patch-batch');
	const body = JSON.parse(requests[0]?.body ?? '{}') as {
		items: { slotId: number; patch: { monitored: boolean; expectedRevision: number } }[];
	};
	expect(body.items).toHaveLength(1);
	expect(body.items[0]?.slotId).toBe(7);
	expect(body.items[0]?.patch.monitored).toBe(false);
	expect(body.items[0]?.patch.expectedRevision).toBe(2);
});
