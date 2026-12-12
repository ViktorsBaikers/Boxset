import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Updates from './Updates.svelte';
import { ApiError, type UpdateStatus } from '../api';

const api = vi.hoisted(() => ({
	updateStatus: vi.fn(),
	checkUpdate: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		updateStatus: api.updateStatus,
		checkUpdate: api.checkUpdate
	};
});

function status(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
	return {
		installationId: 'install-1',
		restoreEpoch: '1',
		permissionRevision: '1',
		revision: '1',
		currentVersion: '1.2.3',
		channel: 'stable',
		state: 'unchecked',
		source: 'github_releases',
		...overrides
	};
}

afterEach(async () => {
	api.updateStatus.mockReset();
	api.checkUpdate.mockReset();
	await cleanup();
});

test('shows the durable status and runs a check with the current revision', async () => {
	api.updateStatus.mockResolvedValue(status());
	api.checkUpdate.mockResolvedValue(
		status({
			revision: '3',
			state: 'available',
			availableVersion: '1.3.0',
			checkedAt: '2026-12-12T00:00:00Z',
			sourceRevision: 'v1.3.0'
		})
	);
	render(Updates, { props: { canCheck: true } });
	await expect.element(page.getByText('Not checked yet.')).toBeVisible();
	await page.getByRole('button', { name: 'Check for updates' }).click();
	await expect.element(page.getByText('Version 1.3.0 is available.')).toBeVisible();
	expect(api.checkUpdate).toHaveBeenCalledTimes(1);
	const body = api.checkUpdate.mock.calls[0][0];
	expect(body.channel).toBe('stable');
	expect(body.expectedRevision).toBe('1');
	expect(body.restoreEpoch).toBe('1');
	expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
});

test('denied read shows the denied state, never a version', async () => {
	api.updateStatus.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Updates, { props: { canCheck: true } });
	await expect.element(page.getByText('This account cannot read update status.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Check for updates' }).query()).toBeNull();
});

test('check button stays disabled when this account cannot check', async () => {
	api.updateStatus.mockResolvedValue(status({ state: 'current' }));
	render(Updates, { props: { canCheck: false } });
	await expect.element(page.getByText('You are on the latest Stable version.')).toBeVisible();
	const button = page.getByRole('button', { name: 'Check for updates' });
	expect((button.element() as HTMLButtonElement).disabled).toBe(true);
});

test('honest failure state is shown after a failed check', async () => {
	api.updateStatus.mockResolvedValue(status());
	api.checkUpdate.mockResolvedValue(
		status({ revision: '3', state: 'unavailable', reasonCode: 'update_timeout' })
	);
	render(Updates, { props: { canCheck: true } });
	await expect.element(page.getByText('Not checked yet.')).toBeVisible();
	await page.getByRole('button', { name: 'Check for updates' }).click();
	await expect.element(page.getByText('Update status is unavailable right now.')).toBeVisible();
});
