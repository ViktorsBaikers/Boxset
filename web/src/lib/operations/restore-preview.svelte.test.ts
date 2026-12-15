import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import RestorePreview from './RestorePreview.svelte';
import { ApiError, type BackupRecord, type RestorePreview as RestorePreviewData } from '../api';

const api = vi.hoisted(() => ({
	backupList: vi.fn(),
	restorePreview: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		backupList: api.backupList,
		restorePreview: api.restorePreview
	};
});

function record(id: string): BackupRecord {
	return {
		id,
		class: 'manual',
		state: 'ready',
		createdAt: '2026-01-01T00:00:00Z',
		publishedAt: '2026-01-01T00:00:00Z',
		validation: 'valid',
		keyState: 'unknown',
		presence: 'present',
		restoreTest: 'never',
		databaseIncluded: true,
		mediaIncluded: false,
		keyIncluded: false
	};
}

function preview(overrides: Partial<RestorePreviewData> = {}): RestorePreviewData {
	return {
		state: 'valid',
		id: 'a'.repeat(32),
		class: 'manual',
		validation: 'valid',
		...overrides
	};
}

afterEach(async () => {
	api.backupList.mockReset();
	api.restorePreview.mockReset();
	await cleanup();
});

test('valid copy guides the stopped restore command, never a live button', async () => {
	api.backupList.mockResolvedValue({ items: [record('a'.repeat(32))] });
	api.restorePreview.mockResolvedValue(preview());
	render(RestorePreview);
	await expect.element(page.getByText(/passed its checks and can be restored/)).toBeVisible();
	await expect.element(page.getByText(/boxset restore --from FILE/)).toBeVisible();
	await expect
		.element(page.getByText(/current accounts, revocations and roles are kept/))
		.toBeVisible();
	expect(page.getByRole('button').query()).toBeNull();
});

test('key-required copy keeps credentials guidance and the import command', async () => {
	api.backupList.mockResolvedValue({ items: [record('b'.repeat(32))] });
	api.restorePreview.mockResolvedValue(
		preview({ state: 'key_required', reasonCode: 'key_missing' })
	);
	render(RestorePreview);
	await expect.element(page.getByText(/needs an encryption key/)).toBeVisible();
	await expect.element(page.getByText(/boxset key import FILE/)).toBeVisible();
	await expect.element(page.getByText(/passed its checks and can be restored/).query()).toBeNull();
});

test('recovery-required copy says start Boxset to finish, changes nothing', async () => {
	api.backupList.mockResolvedValue({ items: [record('c'.repeat(32))] });
	api.restorePreview.mockResolvedValue(preview({ state: 'recovery_required' }));
	render(RestorePreview);
	await expect.element(page.getByText(/restore is already in progress/)).toBeVisible();
	expect(page.getByText(/boxset restore --from FILE/).query()).toBeNull();
});

test('denied read shows denied guidance only', async () => {
	api.backupList.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(RestorePreview);
	await expect.element(page.getByText('This account cannot preview restores.')).toBeVisible();
});
