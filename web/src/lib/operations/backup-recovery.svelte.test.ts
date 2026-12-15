import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import BackupRecovery from './BackupRecovery.svelte';
import { ApiError, type BackupRecovery as BackupRecoveryData } from '../api';

const api = vi.hoisted(() => ({
	backupRecovery: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		backupRecovery: api.backupRecovery
	};
});

function recovery(overrides: Partial<BackupRecoveryData> = {}): BackupRecoveryData {
	return {
		keyState: 'available',
		databaseIncluded: true,
		mediaIncluded: false,
		keyIncluded: false,
		guidance: 'create_include_key_bundle',
		...overrides
	};
}

afterEach(async () => {
	api.backupRecovery.mockReset();
	await cleanup();
});

test('available key guides the stopped include-key bundle, never a download', async () => {
	api.backupRecovery.mockResolvedValue(recovery());
	render(BackupRecovery);
	await expect.element(page.getByText(/encryption key is available/)).toBeVisible();
	await expect
		.element(page.getByText(/boxset backup create --output-dir DIR --include-key/))
		.toBeVisible();
	await expect.element(page.getByText(/never implies key or media recovery/)).toBeVisible();
	expect(page.getByRole('button').query()).toBeNull();
});

test('missing key keeps ciphertext guidance with import and re-entry, no secret form', async () => {
	api.backupRecovery.mockResolvedValue(
		recovery({ keyState: 'missing', guidance: 'key_import', reasonCode: 'key_missing' })
	);
	render(BackupRecovery);
	await expect.element(page.getByText(/key file is missing/)).toBeVisible();
	await expect.element(page.getByText(/credentials are preserved/)).toBeVisible();
	await expect.element(page.getByText(/boxset key import FILE/)).toBeVisible();
	await expect.element(page.getByText(/boxset secret reenter --id ID --from FILE/)).toBeVisible();
	await expect.element(page.getByText(/new key cannot decrypt old records/)).toBeVisible();
});

test('mismatch reads preserved, never available', async () => {
	api.backupRecovery.mockResolvedValue(
		recovery({ keyState: 'mismatch', guidance: 'secret_reenter', reasonCode: 'key_mismatch' })
	);
	render(BackupRecovery);
	await expect.element(page.getByText(/does not match/)).toBeVisible();
	expect(page.getByText(/encryption key is available/).query()).toBeNull();
});

test('denied read shows denied guidance only', async () => {
	api.backupRecovery.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(BackupRecovery);
	await expect
		.element(page.getByText('This account cannot read key recovery guidance.'))
		.toBeVisible();
});
