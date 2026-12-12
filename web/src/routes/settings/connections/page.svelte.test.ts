import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../+layout.svelte';
import Page from './+page.svelte';
import type { Connection, Session } from '../../../lib/api';

const apiState = vi.hoisted(() => ({
	rights: [] as string[],
	rows: [] as Connection[]
}));

vi.mock('../../../lib/api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../../../lib/api')>();
	return {
		...actual,
		session: async () => ({
			user: {
				id: 1,
				username: 'owner',
				role: 'admin',
				revision: 1,
				disabled: false,
				createdAt: '2026-10-24T00:00:00Z'
			},
			rights: apiState.rights,
			credential: 'cookie',
			restoreEpoch: 1,
			expiresAt: '2026-11-23T00:00:00Z',
			localBypassEnabled: false,
			canLogout: true
		}),
		connections: async () => apiState.rows
	};
});

afterEach(async () => {
	await cleanup();
	apiState.rights = [];
	apiState.rows = [];
});

const destination: Connection = {
	id: 1,
	kind: 'webhook',
	name: 'Front desk',
	url: 'https://hooks.example.com/notify',
	private: false,
	enabled: true,
	revision: 1,
	credentialSet: false,
	pinConfigured: false,
	origin: { scheme: 'https', host: 'hooks.example.com', port: 443 }
};

test('an owner with both rights sees the registry and the form', async () => {
	apiState.rights = ['connections:read', 'connections:write', 'status:read', 'library:read'];
	apiState.rows = [destination];
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Add destination' })).toBeVisible();
});

test('without the read right the page denies and shows no destination', async () => {
	apiState.rights = ['status:read'];
	apiState.rows = [destination];
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByText('Your account cannot read connections.')).toBeVisible();
	expect(page.getByRole('heading', { name: 'Front desk' }).query()).toBeNull();
});

test('a read-only owner sees destinations without write actions', async () => {
	apiState.rights = ['connections:read', 'status:read'];
	apiState.rows = [destination];
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	expect(page.getByRole('button', { name: 'Test delivery' }).query()).toBeNull();
	expect(page.getByRole('button', { name: 'Add destination' }).query()).toBeNull();
});

// Keep the Session type honest against the mock shape above.
export type { Session };
