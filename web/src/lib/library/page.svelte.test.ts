import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/library/+page.svelte';
import type { Session } from '../api';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch; requests: URL[] } = { requests: [] };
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

function poster(id: number, name?: string, extra: Record<string, unknown> = {}) {
	return {
		id,
		...(name ? { name } : {}),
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

function posterPage(items: unknown[], nextCursor?: string) {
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
	sessionStatus?: number;
	session?: Session;
	titles?: (url: URL) => Response;
	movies?: () => Response;
}) {
	http.fixture.requests = [];
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		http.fixture.requests.push(url);
		if (url.pathname === '/api/v1/session') {
			const status = routes.sessionStatus ?? 200;
			if (status !== 200) return Response.json({ code: 'unauthenticated' }, { status });
			return Response.json(routes.session ?? session(['status:read', 'library:read']));
		}
		if (url.pathname === '/api/v1/library/titles') return routes.titles?.(url) ?? posterPage([]);
		if (url.pathname === '/api/v1/movies')
			return routes.movies?.() ?? Response.json({ items: [], total: 0 });
		if (url.pathname === '/api/v1/libraries') return Response.json([]);
		return Response.json({ code: 'not_found' }, { status: 404 });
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

test('the mounted Library page lists posters in server order with a real total', async () => {
	fixture({
		titles: () =>
			posterPage([
				poster(1, 'America'),
				poster(2, 'Ялта'),
				poster(3, undefined, {
					nameUnavailable: true,
					nameUnavailableReason: 'rights_unavailable'
				})
			])
	});
	await renderPage();
	await expect.element(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
	await expect.element(page.getByText('3 titles')).toBeVisible();
	await expect.element(page.getByRole('link', { name: 'America' })).toBeVisible();
	await expect.element(page.getByRole('link', { name: 'Ялта' })).toBeVisible();
	await expect.element(page.getByText('The source cannot show this name here.')).toBeVisible();
	const names = page
		.getByRole('link')
		.elements()
		.map((element) => element.textContent?.trim());
	expect(names.slice(0, 2)).toEqual(['America', 'Ялта']);
	expect(http.fixture.requests.some((url) => url.pathname === '/api/v1/library/titles')).toBe(true);
});

test('the poster page follows the server continuation and never downloads all ids', async () => {
	const first = Array.from({ length: 50 }, (_, index) => poster(index + 1, `Title ${index + 1}`));
	fixture({
		titles: (url) =>
			url.searchParams.get('cursor') === 'next-page'
				? posterPage([poster(51, 'Last title')])
				: posterPage(first, 'next-page')
	});
	await renderPage();
	await expect.element(page.getByRole('link', { name: 'Title 1' })).toBeVisible();
	await page.getByRole('button', { name: 'Load more posters' }).click();
	await expect.element(page.getByRole('link', { name: 'Last title' })).toBeVisible();
	expect(http.fixture.requests.some((url) => url.searchParams.get('cursor') === 'next-page')).toBe(
		true
	);
});

test('the poster page names its own loading failure and empty state', async () => {
	fixture({
		titles: () => Response.json({ code: 'internal_error' }, { status: 500 })
	});
	await renderPage();
	await expect.element(page.getByText('The poster page could not be loaded.')).toBeVisible();
	await cleanup();
	fixture({ titles: () => posterPage([]) });
	await renderPage();
	await expect.element(page.getByText('No titles are on these shelves yet.')).toBeVisible();
});

test('a denied session withholds the poster page', async () => {
	fixture({ sessionStatus: 403 });
	await renderPage();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
});

test('a 200 session with a 403 titles answer denies once and fetches nothing else', async () => {
	fixture({
		titles: () => Response.json({ code: 'forbidden' }, { status: 403 })
	});
	await renderPage();
	await expect.element(page.getByText('This account cannot read the library.')).toBeVisible();
	const titles = http.fixture.requests.filter((url) => url.pathname === '/api/v1/library/titles');
	expect(titles).toHaveLength(1);
});
