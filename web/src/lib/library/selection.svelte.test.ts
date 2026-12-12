import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Selection from './selection.svelte';
import type { VersionSummary } from '../api';

afterEach(async () => {
	await cleanup();
});

function summary(slotId: number, key: string, monitored: boolean): VersionSummary {
	return {
		policy: {
			slotId,
			titleId: 3,
			key,
			label: key,
			revision: 1,
			profileName: 'any',
			profile: { ID: 1, Revision: 1, Name: 'any' },
			edition: { state: 'unknown' },
			monitored,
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

test('selection lists each stable version with its monitoring in words', async () => {
	await render(Selection, {
		props: { versions: [summary(7, 'hd', true), summary(8, 'uhd', false)], selected: [] }
	});
	const text = (document.body.textContent ?? '').replace(/\s+/g, ' ').trim();
	expect(text).toContain('hd · hd · any · Monitored');
	expect(text).toContain('uhd · uhd · any · Not monitored');
	const boxes = document.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
	expect(boxes).toHaveLength(2);
});
