import type { Snippet } from 'svelte';
import axe from 'axe-core';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import {
	wantedNextCursor,
	type MappingPreview,
	type ScopePreview,
	type SeriesAuthority,
	type SeriesWantedRow
} from '../api';
import SeriesAuthorityView from './SeriesAuthority.svelte';
import SeriesMapping from './SeriesMapping.svelte';
import SeriesScope from './SeriesScope.svelte';
import TvdbAccess from './TvdbAccess.svelte';

import Layout from '../../routes/+layout.svelte';
import SeriesPage from '../../routes/series/+page.svelte';
const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch } = {};
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (
			fixture.handle &&
			(path.endsWith('/api/v1/session') ||
				path.endsWith('/api/v1/libraries') ||
				path.includes('/api/v1/series/'))
		)
			return fixture.handle(...args);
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
afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
});

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: WCAG_TAGS }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

const authority: SeriesAuthority = {
	titleId: 7,
	provider: 'tmdb',
	providerId: '101',
	health: { state: 'current' },
	slots: [
		{
			slotId: 10,
			label: 'HD',
			profile: 'hd',
			primary: true,
			scope: {
				id: 3,
				revision: 1,
				titleId: 7,
				slotId: 10,
				preset: 'all',
				desiredSetRevision: 1,
				futureRule: { kind: 'none' },
				follow: 'off'
			}
		},
		{ slotId: 11, label: '4K', profile: 'uhd', primary: false }
	]
};

test('SeriesAuthority renders slots, scopes and source health, and passes axe', async () => {
	await render(SeriesAuthorityView, { props: { authority } });
	await expect.element(page.getByText(/current/)).toBeInTheDocument();
	await expect.element(page.getByText(/all/)).toBeInTheDocument();
	await expect.element(page.getByText(/Series facts come from TMDB/)).toBeInTheDocument();
	await expect.element(page.getByRole('link', { name: 'View on TMDB' })).toBeInTheDocument();
	await expectNoAxeViolation();
});

test('SeriesScope previews the chosen preset and applies only after a preview', async () => {
	const onPreview = vi.fn();
	const onApply = vi.fn();
	const onFollow = vi.fn();
	const { rerender } = await render(SeriesScope, {
		props: {
			preview: null,
			busy: false,
			error: null,
			canManage: true,
			canFollow: false,
			onPreview,
			onApply,
			onFollow
		}
	});
	// No apply control exists before a server preview freezes the selection.
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	expect(onPreview).toHaveBeenCalledWith('all');

	const preview: ScopePreview = {
		id: 9,
		revision: 1,
		titleId: 7,
		slotId: 10,
		target: { kind: 'series', mappingRevision: 1 },
		preset: 'all',
		futureRule: { kind: 'none' },
		evaluatedAt: 1800000000,
		evaluationZone: 'UTC',
		baseMappingRevision: 1,
		baseCoverageRevision: 1,
		selectedCount: 2,
		selectedDigest: 'b'.repeat(64),
		expiresAt: 1800000900,
		items: [201, 202]
	};
	await rerender({
		preview,
		busy: false,
		error: null,
		canManage: true,
		canFollow: false,
		onPreview,
		onApply,
		onFollow
	});
	await userEvent.click(page.getByRole('button', { name: 'Apply scope' }));
	expect(onApply).toHaveBeenCalledTimes(1);
	await expectNoAxeViolation();
});

test('SeriesMapping reviews entries against the preview identity', async () => {
	const onReview = vi.fn();
	const onApply = vi.fn();
	const preview: MappingPreview = {
		id: 9001,
		revision: 2,
		titleId: 7,
		baseAuthorityRevision: 1,
		baseMappingRevision: 1,
		sourceDigest: 'c'.repeat(64),
		active: false,
		expiresAt: 1800000900,
		matched: 1,
		new: 1,
		ambiguous: 0,
		removed: 0,
		items: [
			{
				id: 501,
				ordinal: 0,
				disposition: 'new',
				provider: 'tmdb',
				providerId: '201',
				season: 1,
				number: 1,
				equivalence: 'unknown',
				decision: 'pending'
			}
		]
	};
	await render(SeriesMapping, {
		props: { preview, busy: false, error: null, canManage: true, onReview, onApply }
	});
	const select = page.getByLabelText(/Season 1 episode 1/);
	await userEvent.selectOptions(select, 'accept');
	await userEvent.click(page.getByRole('button', { name: 'Save review' }));
	expect(onReview).toHaveBeenCalledWith([{ entryId: 501, decision: 'accept' }]);
	await expectNoAxeViolation();
});

test('SeriesScope follow stands alone after apply and an expired preview cannot apply', async () => {
	const onPreview = vi.fn();
	const onApply = vi.fn();
	const onFollow = vi.fn();
	const { rerender } = await render(SeriesScope, {
		props: {
			preview: null,
			busy: false,
			error: null,
			canManage: true,
			canFollow: true,
			onPreview,
			onApply,
			onFollow
		}
	});
	// Follow is reachable with no preview standing, guarded by the applied
	// scope operation the page owns.
	await userEvent.click(page.getByRole('button', { name: 'Follow selection' }));
	expect(onFollow).toHaveBeenCalledTimes(1);

	const expired: ScopePreview = {
		id: 10,
		revision: 1,
		titleId: 7,
		slotId: 10,
		target: { kind: 'series', mappingRevision: 1 },
		preset: 'all',
		futureRule: { kind: 'none' },
		evaluatedAt: 1000,
		evaluationZone: 'UTC',
		baseMappingRevision: 1,
		baseCoverageRevision: 1,
		selectedCount: 2,
		selectedDigest: 'b'.repeat(64),
		expiresAt: 2000,
		items: [201, 202]
	};
	await rerender({
		preview: expired,
		busy: false,
		error: null,
		canManage: true,
		canFollow: false,
		onPreview,
		onApply,
		onFollow
	});
	await expect.element(page.getByText(/expired/)).toBeVisible();
	const apply = page.getByRole('button', { name: 'Apply scope' });
	expect(apply.element()).toBeDisabled();
});

test('SeriesMapping choices reset when the preview revision moves', async () => {
	const onReview = vi.fn();
	const onApply = vi.fn();
	const base: MappingPreview = {
		id: 9001,
		revision: 2,
		titleId: 7,
		baseAuthorityRevision: 1,
		baseMappingRevision: 1,
		sourceDigest: 'c'.repeat(64),
		active: false,
		expiresAt: 1800000900,
		matched: 1,
		new: 0,
		ambiguous: 0,
		removed: 0,
		items: [
			{
				id: 501,
				ordinal: 0,
				disposition: 'matched',
				provider: 'tmdb',
				providerId: '201',
				season: 1,
				number: 1,
				equivalence: 'descriptive_only',
				decision: 'pending'
			}
		]
	};
	const { rerender } = await render(SeriesMapping, {
		props: { preview: base, busy: false, error: null, canManage: true, onReview, onApply }
	});
	const select = page.getByLabelText(/Season 1 episode 1/);
	await userEvent.selectOptions(select, 'accept');
	await rerender({
		preview: { ...base, revision: 3 },
		busy: false,
		error: null,
		canManage: true,
		onReview,
		onApply
	});
	await userEvent.click(page.getByRole('button', { name: 'Save review' }));
	expect(onReview).toHaveBeenCalledWith([]);
});

test('TvdbAccess requires a PIN for subscriber mode and saves through its callback', async () => {
	const onSave = vi.fn();
	const onClear = vi.fn();
	await render(TvdbAccess, {
		props: {
			access: {
				revision: 1,
				mode: 'project',
				projectKeyConfigured: true,
				pinConfigured: false,
				channel: 'development',
				accessState: 'ready'
			},
			busy: false,
			error: null,
			canManage: true,
			onSave,
			onClear
		}
	});
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Mode' }), 'subscriber');
	await userEvent.click(page.getByRole('button', { name: 'Save PIN' }));
	expect(onSave).not.toHaveBeenCalled();
	await expect.element(page.getByText('This field is required.')).toBeVisible();
	await userEvent.type(page.getByLabelText('Subscriber PIN'), 'pin-value');
	await userEvent.click(page.getByRole('button', { name: 'Save PIN' }));
	expect(onSave).toHaveBeenCalledWith('subscriber', 'pin-value');
	await expectNoAxeViolation();
});

test('wantedNextCursor never resurrects the first-page cursor after exhaustion', () => {
	expect(wantedNextCursor('first-token', null)).toBe('first-token');
	expect(wantedNextCursor('first-token', { cursor: 'second-token' })).toBe('second-token');
	expect(wantedNextCursor('first-token', { cursor: '' })).toBeUndefined();
	expect(wantedNextCursor(undefined, null)).toBeUndefined();
	expect(wantedNextCursor(undefined, { cursor: '' })).toBeUndefined();
});

test('series page Load more fetches and appends once on a double click', async () => {
	let cursorFetches = 0;
	const gate = Promise.withResolvers<void>();
	const row = (episodeId: number, number: number): SeriesWantedRow => ({
		titleId: 7,
		slotId: 10,
		episodeId,
		rowRevision: 1,
		season: 1,
		number,
		air: { precision: 'unknown', evidencePresent: false },
		desired: true,
		available: false,
		remaining: true,
		cutoffMet: { known: false, value: false },
		released: { known: false, value: false },
		state: 'unknown_air',
		headerDenied: false
	});
	const wantedPage = (items: SeriesWantedRow[], nextCursor?: string) => ({
		items,
		total: 2,
		counts: { desired: 2, available: 0, remaining: 2 },
		collectionRevision: 5,
		scopeRevision: 1,
		mappingRevision: 1,
		coverageRevision: 1,
		authorityRevision: 1,
		projectionVersion: 1,
		queryFingerprint: 'synthetic',
		changed: false,
		...(nextCursor ? { nextCursor } : {})
	});
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const url = new URL(request.url);
		if (url.pathname.endsWith('/api/v1/session'))
			return Response.json({ rights: ['library:read', 'library:manage'] });
		if (url.pathname.endsWith('/api/v1/libraries'))
			return Response.json([{ id: 1, name: 'Series' }]);
		if (url.pathname.endsWith('/authority')) return Response.json(authority);
		if (url.pathname.endsWith('/wanted')) {
			if (url.searchParams.get('cursor')) {
				cursorFetches++;
				await gate.promise;
				return Response.json(wantedPage([row(2, 2)]));
			}
			return Response.json(wantedPage([row(1, 1)], 'tok1'));
		}
		return Response.json({}, { status: 404 });
	};
	await render(Layout, { props: { children: SeriesPage as unknown as Snippet } });
	await userEvent.fill(page.getByLabelText('Title ID'), '7');
	await userEvent.click(page.getByRole('button', { name: 'Open' }));
	const loadMore = page.getByRole('button', { name: 'Load more' });
	await expect.element(loadMore).toBeInTheDocument();
	const button = loadMore.element() as HTMLButtonElement;
	button.click();
	button.click();
	gate.resolve();
	await expect.element(page.getByText(/Showing 2 of 2/)).toBeInTheDocument();
	expect(cursorFetches).toBe(1);
});
