import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Profiles from './profiles.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({ profiles: vi.fn(), updateProfile: vi.fn() }));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, profiles: api.profiles, updateProfile: api.updateProfile };
});

afterEach(async () => {
	api.profiles.mockReset();
	api.updateProfile.mockReset();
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

function renderedOrder(): string[] {
	return Array.from(document.querySelectorAll('ol li span')).map((node) => node.textContent ?? '');
}

test('profiles load, edit order, cutoff and sizes, then save the exact patch', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockImplementation(async (_name: string, patch: unknown) => ({
		...structuredClone(seeded[0]),
		revision: 2,
		...(patch as object)
	}));

	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-720p', 'bluray-1080p']);

	await userEvent.selectOptions(page.getByRole('combobox'), 'bluray-720p');
	await userEvent.click(page.getByRole('button', { name: 'Move bluray-1080p up' }));
	await userEvent.click(page.getByRole('checkbox').first());
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Minimum size (MiB)' }), '650');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Maximum size (MiB)' }), '18000');
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);

	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('Saved HD-1080p.')).toBeVisible();
	expect(api.updateProfile).toHaveBeenCalledWith('HD-1080p', {
		expectedRevision: 1,
		cutoff: 'bluray-720p',
		sizeMinMiB: 650,
		sizeMaxMiB: 18000,
		items: [
			{ quality: 'web-dl-720p', allowed: true, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 },
			{ quality: 'bluray-720p', allowed: false, customFormatScore: 0 }
		]
	});
	await expect.element(page.getByText('Revision 2')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);
});

test('a stale save after a move reports the conflict and keeps the order', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(409, 'revision_conflict'));

	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Move bluray-1080p up' }));
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect
		.element(page.getByText('This profile changed elsewhere. Reload before saving again.'))
		.toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);
});

test('a denied load and a denied save both name the permission refusal', async () => {
	api.profiles.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();

	await cleanup();
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
});

test('empty, other load errors and other save errors stay localized', async () => {
	api.profiles.mockResolvedValue([]);
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('No quality profile is installed yet.')).toBeVisible();

	await cleanup();
	api.profiles.mockRejectedValue(new ApiError(500, 'internal_error'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(document.body.textContent).not.toContain('internal_error');

	await cleanup();
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(500, 'internal_error'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(document.body.textContent).not.toContain('internal_error');
});

test('a reader sees the profiles without edit controls', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	await render(Profiles, { props: { editable: false } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Save profile' }).query()).toBeNull();
	expect(page.getByRole('combobox').element()).toBeDisabled();
});
