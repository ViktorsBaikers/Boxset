// SPIKE-002 feasibility over the real house providers: the generated
// Artwork descriptor geometry, and VirtualList/PosterGrid stable identity
// and positions. The matching consumer cases live in views.svelte.test.ts.
import { QueryClient } from '@tanstack/svelte-query';
import { createRawSnippet } from 'svelte';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Artwork from '../media/Artwork.svelte';
import PosterGrid from '../ui/PosterGrid.svelte';
import VirtualList from '../ui/VirtualList.svelte';
import { DEFAULT_VIEW_OPTIONS } from './display.svelte';
import Views from './Views.svelte';
import '../../app.css';
import type { LibraryRow } from './query';
import type { Snippet } from 'svelte';
import Layout from '../../routes/+layout.svelte';
import LibraryPage from '../../routes/library/+page.svelte';
import type { Session } from '../api';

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
	return { fixture, restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());
afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
});

const IMAGE = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';

function client(): QueryClient {
	return new QueryClient({
		defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
	});
}

test('ArtworkDescriptorGeometry', async () => {
	http.fixture.handle = async () =>
		Response.json({
			titleId: '7',
			kind: 'poster',
			revision: '1',
			clearEpoch: '1',
			state: 'final',
			variants: [200, 400].map((width) => ({
				width,
				height: width * 1.5,
				codec: 'avif',
				recipeVersion: 1,
				contentSha256: 'a'.repeat(64),
				url: IMAGE
			})),
			source: {
				provider: 'tmdb',
				providerId: 'tmdb:7',
				sourceRevision: 'rev-1',
				attributionText: 'The Movie Database (TMDB)',
				attributionLinkId: 'tmdb'
			}
		});
	await render(Artwork, { props: { titleId: 7, name: 'Feasibility', queryClient: client() } });
	await expect.poll(() => document.querySelector('img')?.getAttribute('width')).toBe('400');
	const image = document.querySelector('img');
	expect(image?.getAttribute('height')).toBe('600');
	const source = document.querySelector('source[type="image/avif"]');
	expect(source?.getAttribute('srcset')).toContain(' 400w');
	await expect.element(page.getByText('Artwork: The Movie Database (TMDB)')).toBeVisible();
});

type Row = { id: number; title: string };
const rows: Row[] = Array.from({ length: 1000 }, (_, i) => ({ id: i, title: `Row ${i}` }));

test('VirtualListStableIdentity', async () => {
	const snippet = createRawSnippet<[unknown, number]>((getItem) => ({
		render: () => `<span>${(getItem() as Row).title}</span>`
	}));
	const view = await render(VirtualList, {
		props: {
			data: rows,
			label: 'Feasibility rows',
			itemSize: 32,
			getKey: (item: unknown) => (item as Row).id,
			children: snippet
		}
	});
	view.container.style.height = '320px';
	await expect.poll(() => page.getByRole('listitem').elements().length).toBeGreaterThan(0);
	const first = page.getByRole('listitem').first();
	await expect.element(first).toHaveAttribute('aria-setsize', '1000');
	await expect.element(first).toHaveAttribute('aria-posinset', '1');
	await expect.poll(() => first.element().textContent).toContain('Row 0');
	// Reordering the data keeps identity by row id: position 1 now names row 999.
	const reversed = [...rows].reverse();
	await view.rerender({
		data: reversed,
		label: 'Feasibility rows',
		itemSize: 32,
		getKey: (item: unknown) => (item as Row).id,
		children: snippet
	});
	await expect
		.poll(() => page.getByRole('listitem').first().element().textContent)
		.toContain('Row 999');
	await expect.element(first).toHaveAttribute('aria-posinset', '1');
});

test('PosterGridStableIdentity', async () => {
	const posters = rows.slice(0, 40);
	const snippet = createRawSnippet<[unknown, number]>((getItem) => ({
		render: () => `<span>${(getItem() as Row).title}</span>`
	}));
	const view = await render(PosterGrid, {
		props: {
			data: posters,
			label: 'Feasibility posters',
			columns: 4,
			getKey: (item: unknown) => (item as Row).id,
			children: snippet
		}
	});
	view.container.style.height = '320px';
	await expect.poll(() => page.getByRole('listitem').elements().length).toBeGreaterThan(0);
	const first = page.getByRole('listitem').first();
	await expect.element(first).toHaveAttribute('aria-setsize', '40');
	await expect.element(first).toHaveAttribute('aria-posinset', '1');
	await expect.poll(() => first.element().textContent).toContain('Row 0');
	await view.rerender({
		data: [...posters].reverse(),
		label: 'Feasibility posters',
		columns: 4,
		getKey: (item: unknown) => (item as Row).id,
		children: snippet
	});
	await expect
		.poll(() => page.getByRole('listitem').first().element().textContent)
		.toContain('Row 39');
});

test('ViewsWithFinalArtworkStaysMounted', async () => {
	http.fixture.handle = async (input) => {
		const url = new URL(input instanceof Request ? input.url : String(input), location.href);
		const titleId = url.pathname.split('/').at(-2) ?? '7';
		return Response.json({
			titleId,
			kind: 'poster',
			revision: '1',
			clearEpoch: '1',
			state: 'final',
			variants: [
				{
					width: 400,
					height: 600,
					codec: 'jpeg',
					recipeVersion: 1,
					contentSha256: 'b'.repeat(64),
					url: IMAGE
				}
			],
			source: {
				provider: 'tmdb',
				providerId: 'tmdb:7',
				sourceRevision: 'rev-1',
				attributionText: 'The Movie Database (TMDB)',
				attributionLinkId: 'tmdb'
			}
		});
	};
	const items: LibraryRow[] = Array.from({ length: 3 }, (_, i) => ({
		id: 7 + i,
		name: `Title ${i}`,
		kind: 'movie',
		slotId: 7 + i,
		revision: 1,
		monitored: true,
		profile: 'HD-1080p',
		mediaState: 'on_disk',
		sizeBytes: 100,
		spine: { fullCount: 1, omittedCount: 0, marks: [{ id: `s:${i}`, state: 'on_disk' }] }
	}));
	await render(Views, {
		props: {
			items,
			resolvedLanguage: 'en',
			options: {
				...DEFAULT_VIEW_OPTIONS,
				columns: DEFAULT_VIEW_OPTIONS.columns.map((c) => ({ ...c }))
			},
			queryClient: client()
		}
	});
	await expect.poll(() => document.querySelectorAll('img').length).toBeGreaterThanOrEqual(3);
	await expect.element(page.getByRole('link', { name: 'Title 0' })).toBeVisible();
	await expect.element(page.getByRole('listitem').first()).toHaveAttribute('aria-posinset', '1');
});

test('FullLibraryPageWithFinalArtworkStaysMounted', async () => {
	const session: Session = {
		user: {
			id: 1,
			username: 'owner',
			role: 'admin',
			revision: 1,
			disabled: false,
			createdAt: '2026-10-24T00:00:00Z'
		},
		rights: ['status:read', 'library:read'],
		credential: 'cookie',
		installId: 'abcdef123456',
		permissionKey: 'a'.repeat(64),
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
	const poster = (id: number, name: string) => ({
		id,
		name,
		kind: 'movie',
		slotId: id,
		revision: 1,
		monitored: true,
		profile: 'HD-1080p',
		mediaState: 'on_disk',
		sizeBytes: 100,
		spine: { fullCount: 1, omittedCount: 0, marks: [{ id: `slot:${id}:0`, state: 'on_disk' }] }
	});
	http.fixture.handle = async (input) => {
		const url = new URL(input instanceof Request ? input.url : String(input), location.href);
		if (url.pathname === '/api/v1/session') return Response.json(session);
		if (url.pathname === '/api/v1/library/titles') {
			return Response.json({
				items: [poster(1, 'America'), poster(2, 'Yalta'), poster(3, 'Beta')],
				total: 3,
				collectionRevision: 4,
				changed: false,
				projectionVersion: 1,
				queryFingerprint: 'b'.repeat(64),
				resolvedLanguage: 'en'
			});
		}
		if (url.pathname.includes('/api/v1/artwork/')) {
			return Response.json({
				titleId: url.pathname.split('/').at(-2) ?? '1',
				kind: 'poster',
				revision: '1',
				clearEpoch: '1',
				state: 'final',
				variants: [
					{
						width: 400,
						height: 600,
						codec: 'jpeg',
						recipeVersion: 1,
						contentSha256: 'b'.repeat(64),
						url: IMAGE
					}
				],
				source: {
					provider: 'tmdb',
					providerId: 'tmdb:1',
					sourceRevision: 'rev-1',
					attributionText: 'The Movie Database (TMDB)',
					attributionLinkId: 'tmdb'
				}
			});
		}
		return Response.json({ code: 'not_found' }, { status: 404 });
	};
	await render(Layout, { props: { children: LibraryPage as unknown as Snippet } });
	await expect.element(page.getByRole('link', { name: 'America' })).toBeVisible();
	await expect.poll(() => document.querySelectorAll('img').length).toBeGreaterThanOrEqual(3);
	await expect.element(page.getByRole('link', { name: 'Beta' })).toBeVisible();
});
