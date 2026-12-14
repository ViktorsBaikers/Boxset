import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Diagnostics from './diagnostics.svelte';
import type { SettingsOperation } from '../api';

afterEach(async () => {
	await cleanup();
});

const subject = {
	kind: 'user' as const,
	permissionKey: 'a'.repeat(64),
	installId: '123456abcdef',
	urlBase: '',
	restoreEpoch: '1',
	subjectId: '7',
	userRevision: '2',
	role: 'admin' as const
};

function operation(state: SettingsOperation['state'], id = '9'): SettingsOperation {
	return {
		subject,
		id,
		revision: '1',
		resourceKind: 'client',
		resourceId: 'cinema',
		requestId: 'b'.repeat(32),
		state,
		effect: state === 'committed' ? 'accepted' : 'not_started',
		origin: 'settings.downloaders',
		decisions: [
			{
				sequence: 1,
				origin: 'settings.downloaders',
				phase: state === 'committed' ? 'commit' : 'refuse',
				reasonCode: state === 'committed' ? 'config_committed' : 'revision_conflict',
				outcome: state === 'committed' ? 'committed' : 'refused',
				observedAt: 1,
				boundaryId: 'settings.client_save'
			}
		],
		createdAt: 1,
		updatedAt: 1
	};
}

test('diagnostics shows committed and refused outcomes with their reason codes', async () => {
	await render(Diagnostics, {
		props: { operations: [operation('committed', '9'), operation('refused', 'refused-1')] }
	});
	await expect.element(page.getByText(/Saved/)).toBeVisible();
	await expect.element(page.getByText(/Refused/)).toBeVisible();
	await expect.element(page.getByText(/config_committed/)).toBeVisible();
	await expect.element(page.getByText(/revision_conflict/)).toBeVisible();
});

test('diagnostics shows an honest empty state', async () => {
	await render(Diagnostics, { props: { operations: [] } });
	await expect.element(page.getByText(/No saves yet/)).toBeVisible();
});
