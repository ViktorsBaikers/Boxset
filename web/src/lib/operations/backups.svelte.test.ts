import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Backups from './Backups.svelte';
import { ApiError, type BackupRecord } from '../api';

const api = vi.hoisted(() => ({
	backupList: vi.fn(),
	createBackup: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		backupList: api.backupList,
		createBackup: api.createBackup
	};
});

function record(overrides: Partial<BackupRecord> = {}): BackupRecord {
	return {
		id: 'a'.repeat(32),
		class: 'manual',
		state: 'ready',
		createdAt: '2026-12-12T00:00:00Z',
		publishedAt: '2026-12-12T00:00:00Z',
		sha256: 'b'.repeat(64),
		sizeBytes: '4096',
		validation: 'valid',
		keyState: 'unknown',
		presence: 'present',
		restoreTest: 'never',
		databaseIncluded: true,
		mediaIncluded: false,
		keyIncluded: false,
		...overrides
	};
}

afterEach(async () => {
	api.backupList.mockReset();
	api.createBackup.mockReset();
	await cleanup();
});

test('shows a validated copy with its contents, key and restore-test truth', async () => {
	api.backupList.mockResolvedValue({ items: [record()] });
	render(Backups, { props: { canCreate: true } });
	await expect.element(page.getByText(/Checks passed/)).toBeVisible();
	await expect.element(page.getByText(/Database only/)).toBeVisible();
	await expect.element(page.getByText(/Encryption key: not checked/)).toBeVisible();
	await expect.element(page.getByText(/Restore test: never run/)).toBeVisible();
});

test('an invalid copy reads needs review, never ready', async () => {
	api.backupList.mockResolvedValue({
		items: [record({ validation: 'invalid', state: 'review' })]
	});
	render(Backups, { props: { canCreate: true } });
	await expect.element(page.getByText(/Needs review/)).toBeVisible();
	await expect.element(page.getByText(/Checks failed/)).toBeVisible();
});

test('creating admits one job and says the copy appears after its checks', async () => {
	api.backupList.mockResolvedValue({ items: [] });
	api.createBackup.mockResolvedValue({ id: 7 });
	render(Backups, { props: { canCreate: true } });
	await expect.element(page.getByText(/No backups yet/)).toBeVisible();
	await page.getByRole('button', { name: 'Back up now' }).click();
	await expect.element(page.getByText(/Backup accepted/)).toBeVisible();
	expect(api.createBackup).toHaveBeenCalledTimes(1);
});

test('create button stays disabled when this account cannot create', async () => {
	api.backupList.mockResolvedValue({ items: [record()] });
	render(Backups, { props: { canCreate: false } });
	await expect.element(page.getByText(/Checks passed/)).toBeVisible();
	const button = page.getByRole('button', { name: 'Back up now' });
	expect((button.element() as HTMLButtonElement).disabled).toBe(true);
});

test('denied read shows the denied state, never a copy', async () => {
	api.backupList.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Backups, { props: { canCreate: true } });
	await expect.element(page.getByText('This account cannot read backups.')).toBeVisible();
	expect(page.getByText(/Checks passed/).query()).toBeNull();
});
