import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Catalogue from './Catalogue.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	catalogue: vi.fn(),
	scanCatalogue: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		catalogue: api.catalogue,
		scanCatalogue: api.scanCatalogue
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const generation = {
	id: 7,
	rootPath: '/media',
	state: 'complete',
	entryCount: 2,
	candidateCount: 1,
	unknownCount: 1,
	createdAt: 1705028645,
	completedAt: 1705028645,
	activatedAt: 1705028645
};

const inventoried = {
	generation,
	observations: [
		{
			id: 1,
			generationId: 7,
			rawRelativePath: 'Movie.2024.mkv',
			sizeBytes: 1234,
			mtimeNs: 42,
			kind: 'media',
			classification: 'candidate',
			observedAt: 1705028645
		},
		{
			id: 2,
			generationId: 7,
			rawRelativePath: 'notes.txt',
			sizeBytes: 6,
			mtimeNs: 42,
			kind: 'unknown',
			classification: 'unmatched',
			observedAt: 1705028645
		}
	]
};

test('an empty catalogue explains that nothing was scanned yet', async () => {
	api.catalogue.mockResolvedValue({ observations: [] });
	render(Catalogue, { editable: true });
	await expect.element(page.getByText(/Nothing has been catalogued yet/)).toBeVisible();
	await expect.element(page.getByLabelText('Folder to scan')).toBeVisible();
});

test('a complete catalogue lists candidates and unmatched files by name', async () => {
	api.catalogue.mockResolvedValue(inventoried);
	render(Catalogue, { editable: true });
	await expect.element(page.getByText('Movie.2024.mkv')).toBeVisible();
	await expect.element(page.getByText(/media · Candidate/)).toBeVisible();
	await expect.element(page.getByText('notes.txt')).toBeVisible();
	await expect.element(page.getByText(/unknown · Unmatched/)).toBeVisible();
	await expect.element(page.getByText(/2 files · 1 candidates · 1 unmatched/)).toBeVisible();
});

test('scanning reloads the inventory, and an unavailable root keeps it', async () => {
	api.catalogue.mockResolvedValueOnce({ observations: [] }).mockResolvedValue(inventoried);
	api.scanCatalogue.mockResolvedValueOnce(generation);
	render(Catalogue, { editable: true });
	await userEvent.type(page.getByLabelText('Folder to scan'), '/media');
	await userEvent.click(page.getByRole('button', { name: 'Scan folder' }));
	await expect.element(page.getByText('Movie.2024.mkv')).toBeVisible();
	expect(api.scanCatalogue).toHaveBeenCalledWith('/media');

	api.scanCatalogue.mockRejectedValueOnce(new ApiError(422, 'root_unavailable'));
	await userEvent.click(page.getByRole('button', { name: 'Scan folder' }));
	await expect
		.element(
			page.getByText('That folder could not be opened. The last complete catalogue is unchanged.')
		)
		.toBeVisible();
	await expect.element(page.getByText('Movie.2024.mkv')).toBeVisible();
});
