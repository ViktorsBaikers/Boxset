import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Search from './search.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import type { EverydaySearchPage } from '../api';

const api = vi.hoisted(() => ({ getEverydaySearch: vi.fn() }));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

afterEach(async () => {
	api.getEverydaySearch.mockReset();
	await cleanup();
});

function searchPage(items: EverydaySearchPage['items'], peopleState = 'ready'): EverydaySearchPage {
	return {
		query: 'up',
		items,
		kinds: [
			{ kind: 'title', state: 'ready', total: 1 },
			{ kind: 'person', state: peopleState, total: peopleState === 'ready' ? 1 : undefined },
			{ kind: 'setting', state: 'ready', total: 1 },
			{ kind: 'action', state: 'ready', total: 1 }
		]
	} as EverydaySearchPage;
}

test('four kinds render grouped with real links', async () => {
	api.getEverydaySearch.mockResolvedValue(
		searchPage([
			{ kind: 'title', id: 'title:9', label: 'Up', href: '/movies/9', titleId: 9 },
			{ kind: 'person', id: 'person:9', label: 'Uma Person', detail: 'Up Film', personId: 9 },
			{ kind: 'setting', id: 'setting:profiles', label: 'Profiles', href: '/settings' },
			{ kind: 'action', id: 'action:health', label: 'Open health', href: '/health' }
		])
	);
	render(Search);
	await page.getByRole('searchbox').fill('up');
	await expect.element(page.getByText('Up', { exact: true })).toBeVisible();
	await expect.element(page.getByText(m.global_search_kind_person())).toBeVisible();
	await expect.element(page.getByText(m.global_search_kind_setting())).toBeVisible();
	await expect.element(page.getByText(m.global_search_kind_action())).toBeVisible();
	const link = page.getByRole('link', { name: /Open Up/ }).element() as HTMLAnchorElement;
	expect(link.getAttribute('href')).toBe('/movies/9');
});

test('people outage is said in words while local kinds show', async () => {
	api.getEverydaySearch.mockResolvedValue(
		searchPage([{ kind: 'title', id: 'title:9', label: 'Up', href: '/movies/9' }], 'unavailable')
	);
	render(Search);
	await page.getByRole('searchbox').fill('up');
	await expect.element(page.getByText(m.global_search_people_unavailable())).toBeVisible();
	await expect.element(page.getByText('Up', { exact: true })).toBeVisible();
});

test('stale response cannot paint over the current term', async () => {
	const stale = Promise.withResolvers<EverydaySearchPage>();
	api.getEverydaySearch.mockImplementation((query: { q: string }) => {
		if (query.q === 'up') return stale.promise;
		return Promise.resolve(
			searchPage([{ kind: 'title', id: 'title:10', label: 'Upside', href: '/movies/10' }])
		);
	});
	render(Search);
	await page.getByRole('searchbox').fill('up');
	await vi.waitFor(() =>
		expect(api.getEverydaySearch).toHaveBeenCalledWith(
			expect.objectContaining({ q: 'up' }),
			expect.anything()
		)
	);
	await page.getByRole('searchbox').fill('ups');
	await expect.element(page.getByText('Upside')).toBeVisible();
	stale.resolve(
		searchPage([{ kind: 'title', id: 'title:9', label: 'Stale Up', href: '/movies/9' }])
	);
	await expect.element(page.getByText('Upside')).toBeVisible();
	expect(page.getByText('Stale Up').query()).toBeNull();
});
