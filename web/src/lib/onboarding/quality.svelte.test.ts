import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Quality from './quality.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	profiles: vi.fn(),
	updateProfile: vi.fn()
}));

vi.mock('$app/navigation', () => ({ beforeNavigate: vi.fn(), goto: vi.fn() }));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		profiles: api.profiles,
		updateProfile: api.updateProfile
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const seeded = [
	{
		name: 'HD-1080p',
		cutoff: 'bluray-1080p',
		sizeMinMiB: 500,
		sizeMaxMiB: 20000,
		revision: 1,
		items: [
			{ quality: 'web-dl-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 }
		]
	}
];

test('ordinary editor save reloads the recipe at the newer revision', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockImplementation(async (_name: string, patch: unknown) => ({
		...structuredClone(seeded[0]),
		revision: 2,
		...(patch as object)
	}));

	await render(Quality, { props: { editable: true } });

	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();

	await userEvent.click(page.getByRole('button', { name: 'Move bluray-1080p up' }));
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Minimum size (MiB)' }), '650');
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));

	await expect.element(page.getByText('Saved HD-1080p.')).toBeVisible();
	// The save is the ordinary editor's exact revision-checked patch.
	expect(api.updateProfile).toHaveBeenCalledWith('HD-1080p', {
		expectedRevision: 1,
		cutoff: 'bluray-1080p',
		sizeMinMiB: 650,
		sizeMaxMiB: 20000,
		items: [
			{ quality: 'web-dl-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 },
			{ quality: 'bluray-720p', allowed: false, customFormatScore: 0 }
		]
	});
	await expect.element(page.getByText('Revision 2')).toBeVisible();
});

test('a stale save refuses and keeps the loaded revision', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(409, 'revision_conflict'));

	await render(Quality, { props: { editable: true } });

	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));

	await expect
		.element(page.getByText('This profile changed elsewhere. Reload before saving again.'))
		.toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();
});

test('without edit rights the recipe renders read-only with no save', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));

	await render(Quality, { props: { editable: false } });

	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	expect(page.getByRole('button', { name: 'Save profile' }).query()).toBeNull();
	expect(api.updateProfile).not.toHaveBeenCalled();
});

test('comparison section reads unavailable and touches no profile save', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));

	await render(Quality, { props: { editable: true } });

	await expect
		.element(
			page.getByText('Comparison is not available yet. Nothing was compared and nothing changed.')
		)
		.toBeVisible();
	expect(api.updateProfile).not.toHaveBeenCalled();
});
