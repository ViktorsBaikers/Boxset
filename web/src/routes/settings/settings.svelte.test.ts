import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../+layout.svelte';
import Page from './+page.svelte';
import type { Session } from '../../lib/api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch } = {};
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && path.includes('/api/')) return fixture.handle(...args);
		return original(...args);
	};
	return {
		fixture,
		restore: () => {
			globalThis.fetch = original;
		}
	};
});

afterAll(() => http.restore());

const seeds = [
	{
		name: 'HD-1080p',
		cutoff: 'bluray-1080p',
		sizeMinMiB: 500,
		sizeMaxMiB: 20000,
		revision: 1,
		items: [
			{ quality: 'web-dl-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 }
		]
	}
];

function confirmedSession(rights: string[]): Session {
	return {
		user: {
			id: 1,
			username: 'private-owner',
			role: 'admin',
			revision: 1,
			disabled: false,
			createdAt: '2026-10-24T00:00:00Z'
		},
		rights,
		credential: 'cookie',
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
}

type Phase = {
	session?: Session;
	sessionStatus?: number;
	profiles?: unknown[];
	profilesStatus?: number;
};
const calls: string[] = [];

function fixture(phase: Phase) {
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const path = new URL(request.url).pathname;
		calls.push(path);
		if (path === '/api/v1/session') {
			const status = phase.sessionStatus ?? 200;
			return status === 200
				? Response.json(phase.session)
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		if (path === '/api/v1/settings/profiles') {
			const status = phase.profilesStatus ?? 200;
			return status === 200
				? Response.json(phase.profiles ?? seeds)
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		throw new Error(`unexpected request: ${path}`);
	};
}

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	calls.length = 0;
	vi.restoreAllMocks();
});

test('an admin sees the mounted profile surface with edit controls', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage', 'users:read'])
	});
	await renderPage();
	await expect
		.element(page.getByRole('heading', { level: 1, name: 'Quality profiles' }))
		.toBeVisible();
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Save profile' })).toBeVisible();
	expect(calls).toContain('/api/v1/settings/profiles');
});

test('a reader sees the profiles without edit controls', async () => {
	fixture({ session: confirmedSession(['status:read', 'library:read']) });
	await renderPage();
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Save profile' }).query()).toBeNull();
});

test('a session without library read never asks for profiles', async () => {
	fixture({ session: confirmedSession(['status:read']) });
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
	expect(document.body.textContent).not.toContain('private-owner');
});

test('an unauthenticated session paints no profile data', async () => {
	fixture({ sessionStatus: 401 });
	await renderPage();
	await expect.element(page.getByText('Sign in to check this Boxset.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
	expect(document.body.textContent).not.toContain('HD-1080p');
});

test('a denied session and a failed session get their own message', async () => {
	fixture({ sessionStatus: 403 });
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');

	await cleanup();
	calls.length = 0;
	fixture({ sessionStatus: 500 });
	await renderPage();
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
});

test('empty, denied and failed profile loads keep their own state', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profiles: []
	});
	await renderPage();
	await expect.element(page.getByText('No quality profile is installed yet.')).toBeVisible();

	await cleanup();
	calls.length = 0;
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profilesStatus: 403
	});
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();

	await cleanup();
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profilesStatus: 500
	});
	await renderPage();
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
});
