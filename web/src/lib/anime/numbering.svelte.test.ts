import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { AnimeView } from '../api';
import AnimeEvidence from './AnimeEvidence.svelte';
import AnimeNumbering from './AnimeNumbering.svelte';

afterEach(async () => {
	await cleanup();
});

const source = {
	family: 'fribb_anime_lists' as const,
	release: '2026-01',
	schema: 'v1',
	payloadSha256: 'a'.repeat(64)
};

function view(overrides: Partial<AnimeView> = {}): AnimeView {
	return {
		titleId: '9007199254740993',
		slotId: '42',
		revision: '1',
		anime: true,
		preferredOrder: 'seasonal',
		crossIds: [],
		aliases: [],
		attributions: [],
		...overrides
	};
}

test('choosing the other numbering calls back once with that order', async () => {
	const onSave = vi.fn();
	await render(AnimeNumbering, { props: { view: view(), onSave } });
	await page.getByRole('radio', { name: /Absolute numbering/ }).click();
	expect(onSave).toHaveBeenCalledTimes(1);
	expect(onSave).toHaveBeenCalledWith('absolute');
});

test('a non-anime title shows no numbering choice to save', async () => {
	const onSave = vi.fn();
	await render(AnimeNumbering, { props: { view: view({ anime: false }), onSave } });
	await expect.element(page.getByText(/not in an anime scope/)).toBeVisible();
	expect(page.getByRole('radio', { name: /Absolute numbering/ }).query()).toBeNull();
	expect(onSave).not.toHaveBeenCalled();
});

test('evidence names conflicts plainly and unknown stays unknown', async () => {
	await render(AnimeEvidence, {
		props: {
			view: view({
				crossIds: [
					{
						leftNamespace: 'anidb',
						leftId: '123',
						rightNamespace: 'anilist',
						rightId: '456',
						disposition: 'conflict',
						source
					}
				]
			})
		}
	});
	await expect.element(page.getByText(/conflicting evidence — needs review/)).toBeVisible();
	await cleanup();
	await render(AnimeEvidence, { props: { view: view() } });
	await expect.element(page.getByText(/No episode correspondence is recorded/)).toBeVisible();
});
