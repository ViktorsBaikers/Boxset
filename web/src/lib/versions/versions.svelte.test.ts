import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Destination from './Destination.svelte';
import type { DestinationBinding } from '../api';
import Libraries from './Libraries.svelte';
import VersionEditor from './VersionEditor.svelte';
import VersionState from './VersionState.svelte';
import type { VersionState as VersionStateT } from '../api';
import Assignment from './Assignment.svelte';
import type { AssignmentOutcome } from '../api';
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

function vstate(status: string, extra?: Partial<VersionStateT>): VersionStateT {
	return {
		policy: {
			slotId: 7,
			titleId: 3,
			key: 'hd',
			label: 'Main',
			revision: 2,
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
		},
		status,
		standing: true,
		satisfied: status === 'satisfied',
		episodes: 1,
		monitoredMarks: 1,
		onDisk: status === 'satisfied' ? 1 : 0,
		missing: status === 'satisfied' ? 0 : 1,
		live: 0,
		upgrade: 0,
		files: 1,
		sizeBytes: 10,
		spine: 'F',
		spineFull: 1,
		spineOmitted: 0,
		rollupRevision: 3,
		restrictions: { restricted: false, paused: false, allowed: [], revision: 1, causes: [] },
		...extra
	};
}

test('VersionState names satisfied and wanted counts for the one slot', async () => {
	await render(VersionState, { props: { state: vstate('satisfied') } });
	await expect
		.element(page.getByText('Satisfied — this version has what it stands for'))
		.toBeVisible();
	await expect.element(page.getByText('1 on disk · 0 missing · 1 files')).toBeVisible();
	await cleanup();
	await render(VersionState, { props: { state: vstate('wanted') } });
	await expect.element(page.getByText('Wanted — this version is still missing')).toBeVisible();
	await expect.element(page.getByText('0 on disk · 1 missing · 1 files')).toBeVisible();
});

test('VersionState names a restriction pause and its allowed indexers', async () => {
	await render(VersionState, {
		props: {
			state: vstate('restricted', {
				restrictions: {
					restricted: true,
					paused: true,
					allowed: ['idx-b'],
					revision: 1,
					causes: []
				}
			})
		}
	});
	await expect
		.element(
			page.getByText('Paused by restrictions — acquisition for this version only is stopped')
		)
		.toBeVisible();
	await expect.element(page.getByText('Allowed indexers: idx-b')).toBeVisible();
});

test('VersionState loading, denied and failed states are explicit', async () => {
	await render(VersionState, { props: { loading: true } });
	await expect.element(page.getByText('Checking this version…')).toBeVisible();
	await cleanup();
	await render(VersionState, { props: { denied: true } });
	await expect
		.element(page.getByText('You do not have access to check this version.'))
		.toBeVisible();
	await cleanup();
	await render(VersionState, { props: { failed: true } });
	await expect
		.element(page.getByText("This version's state could not be checked. Nothing was changed."))
		.toBeVisible();
});

test('Assignment shows assigned only with its receipt and keeps review explicit', async () => {
	const outcomes: AssignmentOutcome[] = [
		{
			state: 'assigned',
			slotId: 11,
			relativePath: 'Movies/Film/FilmUHD.mkv',
			fileId: 7,
			receipt: 'media/Movies/Film/FilmUHD.mkv@2'
		},
		{
			state: 'ambiguous',
			slotId: 12,
			relativePath: 'Movies/Film/Guessed.mkv',
			reason: 'correspondence_unverified'
		}
	];
	await render(Assignment, { props: { outcomes } });
	await expect.element(page.getByText('Assigned to this version')).toBeVisible();
	await expect.element(page.getByText('Receipt media/Movies/Film/FilmUHD.mkv@2')).toBeVisible();
	await expect
		.element(page.getByText('Needs review — this file is not assigned yet'))
		.toBeVisible();
	await expect.element(page.getByText('correspondence_unverified')).toBeVisible();
});

test('Assignment loading, denied and failed states are explicit', async () => {
	await render(Assignment, { props: { loading: true } });
	await expect.element(page.getByText('Checking file assignments…')).toBeVisible();
	await cleanup();
	await render(Assignment, { props: { denied: true } });
	await expect.element(page.getByText('You do not have access to assign files.')).toBeVisible();
	await cleanup();
	await render(Assignment, { props: { failed: true } });
	await expect
		.element(page.getByText('Assignments could not be checked. Nothing was assigned or moved.'))
		.toBeVisible();
});
