import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import Browse from './browse.svelte';
import type { Session } from '../api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: {
		handle?: typeof fetch;
		requests: { url: URL; method: string }[];
	} = { requests: [] };
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && (path.includes('/api/') || path.startsWith('/img/')))
			return fixture.handle(...args);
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
		installId: 'abcdef123456',
		permissionKey: 'a'.repeat(64),
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
}

function title(id: number, name: string, extra: Record<string, unknown> = {}) {
	return {
		id,
		name,
		kind: 'movie',
		slotId: id,
		revision: 1,
		monitored: true,
		profile: 'HD-1080p',
		mediaState: 'on_disk',
		sizeBytes: 100,
		spine: { fullCount: 1, omittedCount: 0, marks: [{ id: `slot:${id}:0`, state: 'on_disk' }] },
		...extra
	};
}

function titlesPage(items: unknown[], nextCursor?: string) {
	return Response.json({
		items,
		total: items.length,
		collectionRevision: 4,
		changed: false,
		projectionVersion: 1,
		queryFingerprint: 'b'.repeat(64),
		resolvedLanguage: 'en',
		nextCursor
	});
}

function fixture(routes: {
	session?: Session;
	titles?: (url: URL) => Response;
	search?: (url: URL) => Response;
}) {
	http.fixture.requests = [];
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		http.fixture.requests.push({ url, method: request.method });
		if (url.pathname === '/api/v1/session')
			return Response.json(routes.session ?? session(['status:read', 'library:read']));
		if (url.pathname === '/api/v1/library/titles') return routes.titles?.(url) ?? titlesPage([]);
		if (url.pathname === '/api/v1/metadata/search')
			return routes.search?.(url) ?? Response.json([]);
		return Response.json({ code: 'not_found' }, { status: 404 });
	};
}

async function renderBrowse() {
	await render(Layout, { props: { children: Browse as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	vi.restoreAllMocks();
});

const titlesRequests = () =>
	http.fixture.requests.filter((r) => r.url.pathname === '/api/v1/library/titles');
const writeRequests = () =>
	http.fixture.requests.filter((r) => r.method !== 'GET' && r.url.pathname.startsWith('/api/v1/'));

test('authorized inventory reads before setup completion, with no acquisition write', async () => {
	fixture({
		titles: () =>
			titlesPage([
				title(1, 'America'),
				title(2, 'Missing Film', { mediaState: 'missing', monitored: true }),
				title(3, 'Old Film', { mediaState: 'on_disk', monitored: false })
			])
	});
	await renderBrowse();
	await expect.element(page.getByText('America')).toBeVisible();
	await expect.element(page.getByText('Missing Film')).toBeVisible();
	await expect.element(page.getByText('HD-1080p').first()).toBeVisible();
	// Wanted / available / version / language / stopping policy explained in words.
	await expect.element(page.getByText(/Wanted means/)).toBeVisible();
	await expect.element(page.getByText(/Unmonitored titles are not watched/)).toBeVisible();
	await expect.element(page.getByText(/shown in the library language/)).toBeVisible();
	expect(titlesRequests()).toHaveLength(1);
	expect(http.fixture.requests.some((r) => r.url.pathname.includes('anchor'))).toBe(false);
	expect(writeRequests()).toEqual([]);
	const spy = {
		acquisitions: writeRequests().length,
		requests: titlesRequests().length,
		totalcount: http.fixture.requests.filter((r) =>
			/total|count/.test(`${r.url.pathname} ${r.url.search}`)
		).length,
		anchor: http.fixture.requests.filter((r) => r.url.pathname.includes('anchor')).length,
		az: page.getByText(/A-Z/).query() === null ? 0 : 1,
		scrollbar: page.getByRole('scrollbar').query() === null ? 0 : 1
	};
	expect(spy).toEqual({
		acquisitions: 0,
		requests: 1,
		totalcount: 0,
		anchor: 0,
		az: 0,
		scrollbar: 0
	});
	console.log(
		`AC002-ACQUISITION-SPY acquisitions=${spy.acquisitions} requests=${spy.requests} totalcount=${spy.totalcount} anchor=${spy.anchor} az=${spy.az} scrollbar=${spy.scrollbar}`
	);
});

test('paging follows the server cursor with one request per page', async () => {
	fixture({
		titles: (url) =>
			url.searchParams.get('cursor') === 'next-page'
				? titlesPage([title(2, 'Second page film')])
				: titlesPage([title(1, 'First page film')], 'next-page')
	});
	await renderBrowse();
	await expect.element(page.getByText('First page film')).toBeVisible();
	await page.getByRole('button', { name: 'Load more' }).click();
	await expect.element(page.getByText('Second page film')).toBeVisible();
	expect(titlesRequests()).toHaveLength(2);
	expect(titlesRequests()[1].url.searchParams.get('cursor')).toBe('next-page');
	expect(writeRequests()).toEqual([]);
});

test('read-only discovery returns matches and grants no action on them', async () => {
	fixture({
		titles: () => titlesPage([title(1, 'America')]),
		search: () =>
			Response.json([
				{ tmdbId: 42, title: 'Found Film', year: 2024, overview: 'A find.', posterPath: '' }
			])
	});
	await renderBrowse();
	await expect.element(page.getByText('America')).toBeVisible();
	await page.getByRole('textbox', { name: 'Title to look up' }).fill('Found Film');
	await page.getByRole('button', { name: 'Look up' }).click();
	await expect.element(page.getByText(/Found Film/)).toBeVisible();
	// A found title carries no follow/request/grab affordance.
	expect(page.getByRole('button', { name: /Found Film/ }).query()).toBeNull();
	expect(page.getByRole('link', { name: /Found Film/ }).query()).toBeNull();
	expect(http.fixture.requests.some((r) => r.url.pathname === '/api/v1/metadata/search')).toBe(
		true
	);
	expect(writeRequests()).toEqual([]);
});

test('unavailable discovery states cause and next action, never a fake empty result', async () => {
	fixture({
		titles: () => titlesPage([title(1, 'America')]),
		search: () => Response.json({ code: 'internal_error' }, { status: 503 })
	});
	await renderBrowse();
	await expect.element(page.getByText('America')).toBeVisible();
	await page.getByRole('textbox', { name: 'Title to look up' }).fill('Nope');
	await page.getByRole('button', { name: 'Look up' }).click();
	await expect.element(page.getByText(/Lookup is unavailable/)).toBeVisible();
	await expect.element(page.getByText(/Check setup for the metadata source/)).toBeVisible();
	expect(writeRequests()).toEqual([]);
});

test('known-empty differs from unavailable; unavailable names cause and retry', async () => {
	fixture({ titles: () => Response.json({ code: 'internal_error' }, { status: 500 }) });
	await renderBrowse();
	await expect.element(page.getByText(/library is unavailable right now/)).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Retry' })).toBeVisible();
	expect(page.getByText(/library is empty so far/).query()).toBeNull();
	await cleanup();
	fixture({ titles: () => titlesPage([]) });
	await renderBrowse();
	await expect.element(page.getByText(/library is empty so far/)).toBeVisible();
	expect(page.getByText(/library is unavailable right now/).query()).toBeNull();
});

test('without library:read nothing is read and the denial names the next action', async () => {
	fixture({ session: session(['status:read']) });
	await renderBrowse();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
	await expect
		.element(page.getByText(/Sign in with an account that can read the library/))
		.toBeVisible();
	expect(titlesRequests()).toHaveLength(0);
	expect(http.fixture.requests.some((r) => r.url.pathname === '/api/v1/metadata/search')).toBe(
		false
	);
});

test('a 403 titles answer denies once with cause and next action', async () => {
	fixture({ titles: () => Response.json({ code: 'forbidden' }, { status: 403 }) });
	await renderBrowse();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
	await expect
		.element(page.getByText(/Sign in with an account that can read the library/))
		.toBeVisible();
	expect(titlesRequests()).toHaveLength(1);
	expect(writeRequests()).toEqual([]);
});
