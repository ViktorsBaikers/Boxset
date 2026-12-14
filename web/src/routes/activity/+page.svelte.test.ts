import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../+layout.svelte';
import Page from './+page.svelte';
import type { Session } from '../../lib/api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch; requests: URL[] } = { requests: [] };
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && path.includes('/api/')) return fixture.handle(...args);
		return original(...args);
	};
	return { fixture, restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());

function session(rights: string[]): Session {
	return {
		user: {
			id: 1,
			username: 'owner',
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

function fixture(rights: string[], queue?: (url: URL) => Response | Promise<Response>) {
	http.fixture.requests = [];
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		http.fixture.requests.push(url);
		switch (url.pathname) {
			case '/api/v1/session':
				return Response.json(session(rights));
			case '/api/v1/activity/queue':
				if (queue) return queue(url);
				return Response.json({
					group: 'queue',
					queue: {
						group: 'queue',
						items: [
							{
								kind: 'acquisition',
								id: 1,
								clientId: 'cinema',
								itemId: 'item-1',
								protocol: 'torrent',
								name: 'Dune 2021 1080p',
								sizeBytes: 10,
								state: 'importing',
								review: false,
								reconcile: false,
								targets: {},
								seeding: 'unknown',
								cleanup: 'unknown',
								completionKnown: false,
								updatedAt: 1
							}
						],
						review: [
							{
								kind: 'client_observation',
								clientId: 'cinema',
								itemId: 'restored-item-9',
								state: 'completed',
								code: 'unknown_after_restore',
								reason: 'no_tracked_work',
								review: true,
								reconcile: true,
								targets: {},
								seeding: 'unknown',
								cleanup: 'unknown',
								completionKnown: false
							}
						],
						total: 1,
						more: false,
						reviewTotal: 1,
						reviewMore: false
					}
				});
			case '/api/v1/activity/history':
				return Response.json({
					group: 'history',
					history: {
						group: 'history',
						items: [
							{
								id: 1,
								kind: 'imported_source',
								origin: 'imported',
								titleId: 1,
								eventKey: 'imported:event-1',
								eventTime: 1000,
								observedAt: 1000,
								outcome: 'imported',
								indexerName: 'News',
								detail: {
									origin: { source: 'manual', sourceId: 'event-1' },
									release: { title: 'The Matrix' },
									download: { client: 'cinema' },
									mappings: [{ filePath: 'matrix.mkv' }]
								},
								createdAt: 1000
							}
						],
						total: 1,
						more: false
					}
				});
			case '/api/v1/activity/blocklist':
				return Response.json({
					group: 'blocklist',
					blocklist: {
						group: 'blocklist',
						items: [
							{
								id: 1,
								releaseKey: 'rel-1',
								title: 'Dune',
								protocol: 'torrent',
								reason: 'checksum',
								origin: 'native',
								state: 'active',
								createdAt: 1
							}
						],
						total: 1,
						more: false
					}
				});
		}
		throw new Error(`unexpected request: ${url.pathname}`);
	};
}

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	vi.restoreAllMocks();
});

test('a manager sees the queue, history and blocklist from the generated reads', async () => {
	fixture(['library:read', 'library:manage']);
	await renderPage();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	await expect.element(page.getByRole('heading', { name: 'Unknown after restore' })).toBeVisible();
	await expect.element(page.getByText('restored-item-9')).toBeVisible();
	await expect.element(page.getByText('The Matrix')).toBeVisible();
	await expect.element(page.getByText(/checksum/)).toBeVisible();
	const paths = http.fixture.requests.map((url) => url.pathname);
	for (const path of [
		'/api/v1/activity/queue',
		'/api/v1/activity/history',
		'/api/v1/activity/blocklist'
	])
		expect(paths).toContain(path);
});

test('a manager pages beyond fifty restored reviews through reviewNext', async () => {
	fixture(['library:read', 'library:manage'], (url) => {
		const after = Number(url.searchParams.get('reviewAfter') ?? '0');
		const all = Array.from({ length: 52 }, (_, index) => ({
			clientId: 'cinema',
			itemId: `restored-${index + 1}`,
			state: 'completed',
			code: 'unknown_after_restore',
			review: true,
			reconcile: true
		}));
		const page = all.slice(after, after + 50);
		return Response.json({
			group: 'queue',
			queue: {
				group: 'queue',
				items: [],
				review: page,
				total: 0,
				more: false,
				reviewTotal: all.length,
				reviewMore: after + page.length < all.length,
				reviewNext: after + page.length
			}
		});
	});
	await renderPage();
	await expect.element(page.getByText('restored-50')).toBeVisible();
	await expect.element(page.getByText('restored-51')).not.toBeInTheDocument();
	await page.getByRole('button', { name: 'Load more' }).click();
	await expect.element(page.getByText('restored-52')).toBeVisible();
	const cursors = http.fixture.requests
		.filter((url) => url.pathname === '/api/v1/activity/queue')
		.map((url) => url.searchParams.get('reviewAfter'));
	expect(cursors).toEqual(['0', '50']);
});

test('a member without manage sees the denial and no activity read', async () => {
	fixture(['status:read', 'library:read']);
	await renderPage();
	await expect
		.element(page.getByText('You do not have permission to read activity.'))
		.toBeVisible();
	const paths = http.fixture.requests.map((url) => url.pathname);
	expect(paths.some((path) => path.startsWith('/api/v1/activity/'))).toBe(false);
});
