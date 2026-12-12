import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Destination from './Destination.svelte';
import type { DestinationBinding } from '../api';
import Libraries from './Libraries.svelte';
import VersionEditor from './VersionEditor.svelte';
import type { LibraryConfiguration } from '../api';

afterEach(async () => {
	await cleanup();
});

function binding(
	state: DestinationBinding['state'],
	reason?: DestinationBinding['reason']
): DestinationBinding {
	return {
		slotId: 7,
		titleId: 3,
		rootId: 'media',
		rootRevision: 1,
		titleRelativeFolder: 'Movies/Film',
		pathKeyDigest: 'a'.repeat(64),
		revision: 1,
		state,
		...(reason ? { reason } : {})
	};
}

test('resolved destination names its root and folder', async () => {
	await render(Destination, { props: { binding: binding('resolved') } });
	await expect.element(page.getByText('Destination ready')).toBeVisible();
	await expect.element(page.getByText('media · Movies/Film')).toBeVisible();
});

test('unavailable destination keeps the last folder visible', async () => {
	await render(Destination, { props: { binding: binding('unavailable', 'root_unavailable') } });
	await expect.element(page.getByText('Root unavailable — keeping the last folder')).toBeVisible();
	await expect.element(page.getByText('media · Movies/Film')).toBeVisible();
});

test('collision is named in words, not colour alone', async () => {
	await render(Destination, {
		props: { binding: binding('review', 'destination_collision') }
	});
	await expect.element(page.getByText('Another version uses this destination')).toBeVisible();
});

test('loading, denied and failed states are explicit', async () => {
	await render(Destination, { props: { loading: true } });
	await expect.element(page.getByText('Checking the destination for this version…')).toBeVisible();
	await cleanup();
	await render(Destination, { props: { denied: true } });
	await expect
		.element(page.getByText('You do not have access to check this destination.'))
		.toBeVisible();
	await cleanup();
	await render(Destination, { props: { failed: true } });
	await expect
		.element(page.getByText('The destination could not be checked. Nothing was moved.'))
		.toBeVisible();
});

const cfg: LibraryConfiguration = {
	id: 7,
	revision: 2,
	configuration: {
		name: 'Movies',
		templates: [{ key: 'hd', primary: true }],
		defaults: { monitored: true, profileName: 'any', namingLanguage: 'en', searchLanguage: 'en' },
		restrictions: []
	}
};

test('Libraries shows retained versus proposed policy and removes membership only', async () => {
	const onRemove = vi.fn(async () => {});
	await render(Libraries, {
		props: {
			configurations: [cfg],
			canManage: true,
			comparison: [
				{
					slotId: 11,
					slotRevision: 1,
					libraryId: 7,
					libraryRevision: 2,
					differences: [{ SlotID: 11, Field: 'profile', Have: 'any', Want: 'kids' }]
				}
			],
			onCreate: () => {},
			onCompare: () => {},
			onRemoveMembership: onRemove
		}
	});
	await expect.element(document.querySelector('h3')!).toBeInTheDocument();
	expect(document.body.textContent).toContain('Retained versus proposed policy');
	expect(document.body.textContent).toContain('profile');
	expect(document.body.textContent).toContain('Remove membership only');
});

test('VersionEditor shows the retained policy and names a retirement refusal', async () => {
	const summary = {
		policy: {
			slotId: 7,
			titleId: 3,
			key: 'hd',
			label: 'Main',
			revision: 2,
			profileName: 'any',
			profile: { ID: 1, Revision: 1, Name: 'any' },
			edition: { state: 'unknown' as const },
			monitored: true,
			namingLanguage: 'en',
			searchLanguage: 'en',
			wanted: { kind: 'movie', existing: true, future: false },
			stopping: {
				upgradesAllowed: true,
				cutoffPolicyId: 1,
				cutoffRevision: 1,
				finiteState: 'none' as const
			},
			ownership: { state: 'local' as const, revision: 1 },
			restrictionRevision: 1,
			retirementRevision: 1
		}
	};
	await render(VersionEditor, {
		props: { summary, error: 'retirement_required', onsave: () => {} }
	});
	await expect.element(page.getByText('Version policy')).toBeVisible();
	await expect
		.element(page.getByText(/Lowering this version's wanted scope needs retirement/))
		.toBeVisible();
	const label = document.querySelector<HTMLInputElement>('#version-editor-label');
	expect(label?.value).toBe('Main');
	const profile = document.querySelector<HTMLInputElement>('#version-editor-profile');
	expect(profile?.value).toBe('any');
});
