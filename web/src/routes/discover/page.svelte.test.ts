import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../+layout.svelte';
import Page from './+page.svelte';
import type { DiscoverPage, DiscoverQuery } from '../../lib/api';

const apiState = vi.hoisted(() => ({
	queries: [] as DiscoverQuery[],
	pageData: null as DiscoverPage | null
}));

vi.mock('../../lib/api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../../lib/api')>();
	return {
		...actual,
		session: async () => ({
			user: {
				id: 7,
				username: 'member',
				role: 'member',
				revision: 1,
				disabled: false,
				createdAt: '2026-10-24T00:00:00Z'
			},
			rights: ['library:read', 'status:read'],
			credential: 'cookie',
			installId: 'abcdef123456',
			permissionKey: 'b'.repeat(64),
			restoreEpoch: 1,
			expiresAt: '2026-11-23T00:00:00Z',
			localBypassEnabled: false,
			canLogout: true
		}),
		discover: async (query: DiscoverQuery) => {
			apiState.queries.push(query);
			return apiState.pageData;
		}
	};
});

afterEach(async () => {
	await cleanup();
	apiState.queries = [];
	apiState.pageData = null;
});

test('member browses trending and the request carries no identity filter', async () => {
	apiState.pageData = {
		mode: 'trending',
		total: 1,
		items: [
			{
				key: 'trend-top',
				slotId: 1,
				title: 'Trending Top',
				kind: 'movie',
				trendScore: 90,
				popularity: 10,
				owned: false,
				requested: true
			}
		]
	};
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('Trending Top')).toBeVisible();
	await expect.element(page.getByText('You requested this')).toBeVisible();
	expect(apiState.queries.length).toBeGreaterThan(0);
	for (const q of apiState.queries) {
		expect(q.mode).toBe('trending');
		const serialized = JSON.stringify(q);
		expect(serialized).not.toContain('member-b');
		expect(serialized).not.toContain('actor');
		expect(serialized).not.toContain('user');
	}
});
