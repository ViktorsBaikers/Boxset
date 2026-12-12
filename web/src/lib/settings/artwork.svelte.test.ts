import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import ArtworkCache from './artwork.svelte';

const api = vi.hoisted(() => ({
	artworkCache: vi.fn(),
	saveArtworkCacheCap: vi.fn(),
	clearArtworkCache: vi.fn(),
	evictArtworkCache: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		artworkCache: api.artworkCache,
		saveArtworkCacheCap: api.saveArtworkCacheCap,
		clearArtworkCache: api.clearArtworkCache,
		evictArtworkCache: api.evictArtworkCache
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const inventory = {
	finalBytes: 12345,
	finalFiles: 2,
	temporaryBytes: 678,
	temporaryFiles: 1,
	otherBytes: 9,
	otherFiles: 1,
	finalCapBytes: 536870912,
	temporaryCapBytes: 67108864,
	pinnedGenerations: 1,
	generations: 3
};

test('actual tier usage renders with caps and generation counts', async () => {
	api.artworkCache.mockResolvedValue(inventory);
	render(ArtworkCache, { editable: true });
	await expect.element(page.getByText(/12,345 \/ 536,870,912/)).toBeVisible();
	await expect.element(page.getByText(/678 \/ 67,108,864/)).toBeVisible();
});

test('clear reports a partial outcome as partial, never complete', async () => {
	api.artworkCache.mockResolvedValue(inventory);
	api.clearArtworkCache.mockResolvedValue({
		epoch: 4,
		filesRemoved: 3,
		filesFailed: 1,
		generations: 2,
		temporaries: 1,
		complete: false,
		firstError: 'remove boom'
	});
	render(ArtworkCache, { editable: true });
	await userEvent.click(page.getByRole('button', { name: 'Clear cache' }));
	await expect.element(page.getByText(/finished partially/)).toBeVisible();
	await expect
		.element(page.getByText(/finished partially/))
		.not.toHaveTextContent('Cache cleared.');
});

test('saving a cap submits the entered final cap', async () => {
	api.artworkCache.mockResolvedValue(inventory);
	api.saveArtworkCacheCap.mockResolvedValue({ finalBytes: 777, temporaryBytes: 67108864 });
	render(ArtworkCache, { editable: true });
	await userEvent.clear(page.getByLabelText('Final cache cap (bytes)'));
	await userEvent.type(page.getByLabelText('Final cache cap (bytes)'), '777');
	await userEvent.click(page.getByRole('button', { name: 'Save cap' }));
	await expect.element(page.getByText('Cap saved.')).toBeVisible();
	expect(api.saveArtworkCacheCap).toHaveBeenCalledWith({
		finalBytes: 777,
		temporaryBytes: 67108864
	});
});
