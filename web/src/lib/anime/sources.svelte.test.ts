import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { AnimeView } from '../api';
import AnimeSources from './AnimeSources.svelte';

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
		crossIds: [
			{
				leftNamespace: 'anidb',
				leftId: '123',
				rightNamespace: 'anilist',
				rightId: '456',
				disposition: 'corroborated',
				source
			}
		],
		aliases: [
			{
				text: '進撃の巨人',
				role: 'original',
				language: 'ja',
				script: 'Jpan',
				direction: 'ltr',
				ambiguity: 'collision',
				source
			}
		],
		attributions: [
			{
				id: 'fribb-anime-lists',
				label: 'Fribb/anime-lists',
				licenceId: 'attribution-required',
				notice: 'Title data from Fribb/anime-lists, used with attribution as its terms require.',
				linkId: 'fribb-anime-lists'
			}
		],
		...overrides
	};
}

test('recorded alias, cross-ID and attribution notice are visible with their words', async () => {
	await render(AnimeSources, { props: { view: view() } });
	await expect.element(page.getByText('進撃の巨人')).toBeVisible();
	await expect.element(page.getByText(/also recorded for another title/)).toBeVisible();
	await expect.element(page.getByText(/anidb:123 ↔ anilist:456/)).toBeVisible();
	await expect.element(page.getByText(/Fribb\/anime-lists/)).toBeVisible();
	await expect.element(page.getByText(/Seasonal numbering preferred/)).toBeVisible();
});

test('empty and non-anime scopes say so plainly, with no invented source', async () => {
	await render(AnimeSources, {
		props: { view: view({ anime: false, aliases: [], crossIds: [], attributions: [] }) }
	});
	await expect.element(page.getByText(/not in an anime scope/)).toBeVisible();
	await expect.element(page.getByText(/No recorded titles yet/)).toBeVisible();
	await expect.element(page.getByText(/No anime sources recorded yet/)).toBeVisible();
});
