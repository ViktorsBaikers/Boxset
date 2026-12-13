import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import HandlingSettings from './HandlingSettings.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	acquisitionHandling: vi.fn(),
	saveAcquisitionHandling: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		acquisitionHandling: api.acquisitionHandling,
		saveAcquisitionHandling: api.saveAcquisitionHandling
	};
});

afterEach(async () => {
	api.acquisitionHandling.mockReset();
	api.saveAcquisitionHandling.mockReset();
	await cleanup();
});

const loaded = {
	revision: 2,
	completedHandling: false,
	provenanceDigest: 'digest',
	updatedAt: 5000
};

test('saving one choice sends only that field at the loaded revision', async () => {
	api.acquisitionHandling.mockResolvedValue(structuredClone(loaded));
	api.saveAcquisitionHandling.mockResolvedValue({
		...structuredClone(loaded),
		revision: 3,
		autoRedownloadFailed: false
	});
	render(HandlingSettings, { props: { editable: true } });
	await expect
		.element(
			page.getByText(
				'Saved for now, but not in effect yet: this choice does not change completed downloads yet.'
			)
		)
		.toBeVisible();
	await userEvent.selectOptions(
		page.getByRole('combobox', { name: 'Retry failed downloads automatically' }),
		'false'
	);
	await userEvent.click(page.getByRole('button', { name: 'Save handling' }));
	await expect.element(page.getByText('Handling saved.')).toBeVisible();
	expect(api.saveAcquisitionHandling).toHaveBeenCalledWith({
		expectedRevision: 2,
		autoRedownloadFailed: false
	});
});

test('a stale save shows the conflict message', async () => {
	api.acquisitionHandling.mockResolvedValue(structuredClone(loaded));
	api.saveAcquisitionHandling.mockRejectedValue(new ApiError(409, 'revision_conflict'));
	render(HandlingSettings, { props: { editable: true } });
	await expect.element(page.getByRole('button', { name: 'Save handling' })).toBeVisible();
	await userEvent.selectOptions(
		page.getByRole('combobox', { name: 'Retry failed downloads automatically' }),
		'false'
	);
	await userEvent.click(page.getByRole('button', { name: 'Save handling' }));
	await expect
		.element(
			page.getByText('These settings changed since you loaded them. Reload the page and try again.')
		)
		.toBeVisible();
});

test('recovering and denied accounts get their own messages', async () => {
	api.acquisitionHandling.mockRejectedValue(new ApiError(503, 'recovering'));
	render(HandlingSettings, { props: { editable: true } });
	await expect
		.element(page.getByText('Acquisition handling is unavailable while the installation recovers.'))
		.toBeVisible();
	expect(document.body.textContent).not.toContain('recovering');
	expect(api.acquisitionHandling).toHaveBeenCalledTimes(1);

	await cleanup();
	api.acquisitionHandling.mockClear();
	render(HandlingSettings, { props: { editable: false } });
	await expect
		.element(page.getByText('You do not have permission to change acquisition handling.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Save handling' }).query()).toBeNull();
	expect(api.acquisitionHandling).not.toHaveBeenCalled();
});

test('loading shows the pending message', async () => {
	api.acquisitionHandling.mockReturnValue(new Promise(() => {}));
	render(HandlingSettings, { props: { editable: true } });
	await expect.element(page.getByText('Loading acquisition handling…')).toBeVisible();
});
