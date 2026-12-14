import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../+layout.svelte';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/notifications?outcome=connection-attempt%3A9') }
}));

vi.mock('../../lib/api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../../lib/api')>();
	return {
		...actual,
		session: async () => ({
			user: {
				id: 7,
				username: 'owner',
				role: 'owner',
				revision: 1,
				disabled: false,
				createdAt: '2026-10-24T00:00:00Z'
			},
			rights: ['connections:read', 'status:read'],
			credential: 'cookie',
			installId: 'abcdef123456',
			permissionKey: 'b'.repeat(64),
			restoreEpoch: 1,
			expiresAt: '2026-11-23T00:00:00Z',
			localBypassEnabled: false,
			canLogout: true
		}),
		listOutcomes: async () => [
			{
				id: 9,
				identity: 'connection-attempt:9',
				kind: 'test',
				state: 'delivered',
				destinationId: 3,
				destinationName: 'Front desk',
				selected: 1,
				completed: 1,
				skipped: 0,
				remaining: 0,
				correlationKnown: false,
				symptomClosed: false,
				deepLink: '/notifications?outcome=connection-attempt%3A9',
				at: '2026-12-14T12:00:00Z'
			}
		]
	};
});

afterEach(async () => {
	await cleanup();
});

test('owner sees delivered history and the deep-linked row is current', async () => {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('Delivered')).toBeVisible();
	await expect.element(page.getByText('Front desk')).toBeVisible();
	const link = page.getByRole('link', { name: 'Open this outcome' });
	expect(link.element().getAttribute('aria-current')).toBe('true');
});
