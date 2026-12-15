import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import BackupSchedule from './BackupSchedule.svelte';
import { ApiError, type BackupScheduleSettings } from '../api';

const api = vi.hoisted(() => ({
	backupSchedule: vi.fn(),
	saveBackupSchedule: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		backupSchedule: api.backupSchedule,
		saveBackupSchedule: api.saveBackupSchedule
	};
});

function settings(overrides: Partial<BackupScheduleSettings> = {}): BackupScheduleSettings {
	return {
		revision: 0,
		enabled: false,
		state: 'unconfigured',
		rule: 'unconfigured',
		...overrides
	};
}

afterEach(async () => {
	api.backupSchedule.mockReset();
	api.saveBackupSchedule.mockReset();
	await cleanup();
});

test('unconfigured state offers the form and saving sends the whole union', async () => {
	api.backupSchedule.mockResolvedValue(settings());
	api.saveBackupSchedule.mockResolvedValue(
		settings({
			revision: 1,
			enabled: true,
			state: 'enabled',
			rule: 'interval',
			intervalSeconds: 86400,
			nextDueAt: '2026-12-16T04:00:00Z'
		})
	);
	render(BackupSchedule);
	await expect.element(page.getByText(/Not set up yet/)).toBeVisible();
	await page.getByRole('checkbox', { name: 'Run automatic backups' }).click();
	await page.getByRole('button', { name: 'Save schedule' }).click();
	await expect.element(page.getByText(/Schedule saved/)).toBeVisible();
	expect(api.saveBackupSchedule).toHaveBeenCalledWith({
		expectedRevision: 0,
		enabled: true,
		rule: 'interval',
		intervalSeconds: 86400
	});
});

test('a conflict reloads the saved schedule instead of overwriting it', async () => {
	api.backupSchedule.mockResolvedValueOnce(settings()).mockResolvedValueOnce(
		settings({
			revision: 3,
			enabled: false,
			state: 'disabled',
			rule: 'interval',
			intervalSeconds: 7200
		})
	);
	api.saveBackupSchedule.mockRejectedValue(new ApiError(409, 'revision_conflict'));
	render(BackupSchedule);
	await expect.element(page.getByText(/Not set up yet/)).toBeVisible();
	await page.getByRole('checkbox', { name: 'Run automatic backups' }).click();
	await page.getByRole('button', { name: 'Save schedule' }).click();
	await expect.element(page.getByText(/schedule changed since you opened/)).toBeVisible();
	await expect.element(page.getByText(/Automatic backups are off/)).toBeVisible();
});

test('save stays disabled until the form differs from the saved schedule', async () => {
	api.backupSchedule.mockResolvedValue(
		settings({
			revision: 2,
			enabled: true,
			state: 'enabled',
			rule: 'daily',
			localTime: '04:00',
			zone: 'Europe/London',
			nextDueAt: '2026-12-16T04:00:00Z'
		})
	);
	render(BackupSchedule);
	await expect.element(page.getByText(/Automatic backups are on/)).toBeVisible();
	const button = page.getByRole('button', { name: 'Save schedule' });
	expect((button.element() as HTMLButtonElement).disabled).toBe(true);
});

test('denied read shows no form', async () => {
	api.backupSchedule.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(BackupSchedule);
	await expect.element(page.getByText(/cannot read backups/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Save schedule' }).query()).toBeNull();
});
