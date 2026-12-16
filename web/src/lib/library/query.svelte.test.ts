import { expect, test } from 'vitest';
import type { InfiniteData } from '@tanstack/svelte-query';
import {
	copyPersistableLibraryPage,
	isPersistableLibraryQuery,
	libraryQueryKey,
	libraryQueryOptions,
	nextAfter,
	pageKey,
	validateLibraryPage,
	type LibraryPage,
	type LibraryPageParam,
	type LibraryQuery,
	type LibraryQueryScope,
	librarySelectionPreviewOptions,
	librarySelectionReceiptOptions,
	everydaySearchQueryKey,
	normalizeSearchTerm,
	onboardingRouteQueryKey,
	onboardingRouteOptions,
	onboardingHealthQueryKey,
	onboardingHealthCorrectionKey,
	seriesDetailQueryKey,
	seriesDetailOptions,
	seriesEpisodesQueryKey,
	seriesEpisodesOptions,
	seriesCalendarQueryKey,
	seriesCalendarOptions
} from './query';

test('series detail keys bind scope, title and slot; episodes also bind cursor', () => {
	const scopeOf = {
		installId: 'abcdef123456',
		base: '',
		userId: 7,
		restoreEpoch: 2,
		credential: 'cookie' as const,
		permissionKey: 'a'.repeat(64),
		cacheSchema: 1,
		buildCompatibility: 'boxset-web.1'
	};
	const a = seriesDetailQueryKey(scopeOf, { path: { id: 7 }, query: { slotId: 10 } });
	const b = seriesDetailQueryKey(scopeOf, { path: { id: 7 }, query: { slotId: 11 } });
	expect(a).not.toEqual(b);
	expect(seriesDetailOptions(scopeOf, { path: { id: 7 }, query: { slotId: 10 } }).queryKey).toEqual(
		a
	);
	const e1 = seriesEpisodesQueryKey(scopeOf, {
		path: { id: 7 },
		query: { slotId: 10, season: '1', limit: 50, cursor: 'x' }
	});
	const e2 = seriesEpisodesQueryKey(scopeOf, {
		path: { id: 7 },
		query: { slotId: 10, season: '1', limit: 50, cursor: 'y' }
	});
	expect(e1).not.toEqual(e2);
	expect(seriesEpisodesOptions(scopeOf, { path: { id: 7 }, query: {} }).queryKey).toEqual(
		seriesEpisodesQueryKey(scopeOf, { path: { id: 7 }, query: {} })
	);
});

test('series calendar keys bind window, zone, state and title/slot scope', () => {
	const scopeOf = {
		installId: 'abcdef123456',
		base: '',
		userId: 7,
		restoreEpoch: 2,
		credential: 'cookie' as const,
		permissionKey: 'a'.repeat(64),
		cacheSchema: 1,
		buildCompatibility: 'boxset-web.1'
	};
	const base = {
		query: {
			view: 'agenda' as const,
			startDate: '2024-03-10',
			days: 1,
			zone: 'America/New_York',
			state: 'remaining' as const,
			slotKey: 'hd',
			limit: 50
		}
	};
	const a = seriesCalendarQueryKey(scopeOf, base);
	expect(seriesCalendarOptions(scopeOf, base).queryKey).toEqual(a);
	expect(
		seriesCalendarQueryKey(scopeOf, { query: { ...base.query, state: 'desired' as const } })
	).not.toEqual(a);
	expect(seriesCalendarQueryKey(scopeOf, { query: { ...base.query, titleId: 7 } })).not.toEqual(a);
	expect(seriesCalendarQueryKey(scopeOf, { query: { ...base.query, slotKey: 'uhd' } })).not.toEqual(
		a
	);
	expect(seriesCalendarQueryKey(scopeOf, { query: { ...base.query, zone: 'UTC' } })).not.toEqual(a);
	expect(
		seriesCalendarQueryKey(scopeOf, { query: { ...base.query, startDate: '2024-03-11' } })
	).not.toEqual(a);
	// A current-day Tonight window (one day, scheduled precision) is its own
	// key: a held week result can never paint as tonight.
	const tonight = seriesCalendarQueryKey(scopeOf, {
		query: { ...base.query, days: 1, state: 'all' as const }
	});
	expect(
		seriesCalendarOptions(scopeOf, { query: { ...base.query, days: 1, state: 'all' as const } })
			.queryKey
	).toEqual(tonight);
	expect(
		seriesCalendarQueryKey(scopeOf, { query: { ...base.query, days: 7, state: 'all' as const } })
	).not.toEqual(tonight);
	expect(
		seriesCalendarQueryKey(scopeOf, {
			query: { ...base.query, days: 1, state: 'all' as const, precision: 'unknown' as const }
		})
	).not.toEqual(tonight);
	// Next page follows the server cursor, terminal page stops.
	const opts = seriesCalendarOptions(scopeOf, base);
	expect(
		opts.getNextPageParam({ items: [], total: 0, unknownTotal: 0, nextCursor: 'xyz' } as never)
	).toBe('xyz');
	expect(opts.getNextPageParam({ items: [], total: 0, unknownTotal: 0 } as never)).toBeUndefined();
});

test('nextAfter follows the last id and keeps the cursor on an empty page', () => {
	expect(nextAfter({ items: [{ id: 4 }, { id: 9 }], total: 2, more: false }, 0)).toBe(9);
	expect(nextAfter({ items: [], total: 0, more: false }, 9)).toBe(9);
});

test('pageKey binds every filter in a stable order', () => {
	expect(pageKey('activity/queue', { state: 'imported', after: 0 })).toEqual([
		'activity/queue',
		'state:imported',
		'after:0'
	]);
});

const scope: LibraryQueryScope = {
	installId: 'abcdef123456',
	base: '',
	userId: 7,
	restoreEpoch: 2,
	credential: 'cookie',
	permissionKey: 'a'.repeat(64),
	cacheSchema: 1,
	buildCompatibility: 'boxset-web.1'
};

function page(overrides: Partial<LibraryPage> = {}): LibraryPage {
	return {
		items: [
			{
				id: 1,
				name: 'Alpha',
				kind: 'movie',
				mediaState: 'on_disk',
				monitored: true,
				profile: 'HD-1080p',
				revision: 1,
				sizeBytes: 100,
				slotId: 1,
				spine: { fullCount: 1, omittedCount: 0, marks: [{ id: 'slot:1:0', state: 'on_disk' }] }
			}
		],
		total: 1,
		collectionRevision: 4,
		changed: false,
		projectionVersion: 1,
		queryFingerprint: 'b'.repeat(64),
		resolvedLanguage: 'en',
		...overrides
	};
}

test('the library key binds the resolved query and never the cursor', () => {
	const base: LibraryQuery = { language: 'en' };
	const explicit: LibraryQuery = {
		language: 'en',
		limit: 50,
		libraryId: 0,
		sort: 'title',
		direction: 'asc'
	};
	expect(libraryQueryKey(scope, base)).toEqual(libraryQueryKey(scope, explicit));
	expect(libraryQueryKey(scope, { language: 'ja' })).not.toEqual(libraryQueryKey(scope, base));
	expect(libraryQueryKey(scope, { language: 'en', libraryId: 2 })).not.toEqual(
		libraryQueryKey(scope, base)
	);
	expect(libraryQueryKey(scope, { language: 'en', q: 'up' })).not.toEqual(
		libraryQueryKey(scope, base)
	);
	for (const variant of [
		{ language: 'en', limit: 10 },
		{ language: 'en', kind: 'movie' as const },
		{ language: 'en', sort: 'title' as const, direction: 'desc' as const }
	]) {
		expect(libraryQueryKey(scope, variant)).not.toEqual(libraryQueryKey(scope, base));
	}
});

test('the library options return the same server cursor and stop when absent', () => {
	const options = libraryQueryOptions(scope, { language: 'en' });
	expect(options.initialPageParam).toEqual({ kind: 'first' });
	expect(options.getNextPageParam(page({ nextCursor: 'next' }))).toEqual({
		kind: 'cursor',
		cursor: 'next'
	});
	expect(options.getNextPageParam(page())).toBeUndefined();
});

test('the m14-route key binds scope and exact root, never a credential', () => {
	const base = onboardingRouteQueryKey(scope, 'media');
	expect(base[0]).toBe('m14-route');
	expect(onboardingRouteQueryKey(scope, 'media')).toEqual(base);
	expect(onboardingRouteQueryKey(scope, 'media2')).not.toEqual(base);
	expect(onboardingRouteQueryKey({ ...scope, userId: 8 }, 'media')).not.toEqual(base);
	expect(onboardingRouteQueryKey({ ...scope, restoreEpoch: 3 }, 'media')).not.toEqual(base);
	expect(onboardingRouteQueryKey({ ...scope, permissionKey: 'b'.repeat(64) }, 'media')).not.toEqual(
		base
	);
	expect(onboardingRouteQueryKey({ ...scope, base: '/nested' }, 'media')).not.toEqual(base);
	const options = onboardingRouteOptions(scope, 'media');
	expect(options.queryKey).toEqual(base);
	expect(options.gcTime).toBe(0);
});

test('page validation refuses a repaired name and an invalid shape', () => {
	const query: LibraryQuery = { language: 'en' };
	expect(validateLibraryPage(page(), query)).toBe(true);
	expect(
		validateLibraryPage(
			page({
				items: [
					{
						...page().items[0],
						nameUnavailable: true,
						nameUnavailableReason: 'source_unavailable'
					}
				]
			}),
			query
		)
	).toBe(false);
	expect(
		validateLibraryPage(
			page({
				items: [{ ...page().items[0], name: undefined, nameUnavailable: true }]
			}),
			query
		)
	).toBe(false);
	expect(validateLibraryPage(page({ queryFingerprint: 'short' }), query)).toBe(false);
	expect(validateLibraryPage(page({ total: -1 }), query)).toBe(false);
	expect(
		validateLibraryPage(
			page({
				items: [
					{
						...page().items[0],
						name: undefined,
						nameUnavailable: true,
						nameUnavailableReason: 'rights_unavailable'
					}
				]
			}),
			query
		)
	).toBe(true);
	const many = Array.from({ length: 51 }, () => page().items[0]);
	expect(validateLibraryPage(page({ items: many }), { language: 'en', limit: 50 })).toBe(false);
	const longSpine = Array.from({ length: 25 }, (_, index) => ({
		id: `slot:1:${index}`,
		state: 'on_disk' as const
	}));
	expect(
		validateLibraryPage(
			page({
				items: [{ ...page().items[0], spine: { fullCount: 25, omittedCount: 0, marks: longSpine } }]
			}),
			query
		)
	).toBe(false);
});

test('one retained page copies with its matching pageParam and active data stays whole', () => {
	const param: LibraryPageParam = { kind: 'cursor', cursor: 'next' };
	const data: InfiniteData<LibraryPage, LibraryPageParam> = {
		pages: [page(), page({ nextCursor: 'next' })],
		pageParams: [{ kind: 'first' }, param]
	};
	const copied = copyPersistableLibraryPage(data, 1, { language: 'en' });
	expect(copied?.pages).toHaveLength(1);
	expect(copied?.pageParams).toEqual([param]);
	expect(copied?.pages[0]).not.toBe(data.pages[1]);
	expect(data.pages).toHaveLength(2);
	expect(copyPersistableLibraryPage(data, 9, { language: 'en' })).toBeUndefined();
});

test('persistence is limited to successful non-search browse keys', () => {
	expect(isPersistableLibraryQuery(['library'], { language: 'en' })).toBe(true);
	expect(isPersistableLibraryQuery(['library'], { language: 'en', q: 'up' })).toBe(false);
	expect(isPersistableLibraryQuery(['library-search'], { language: 'en' })).toBe(false);
	expect(isPersistableLibraryQuery(['series-detail'], { language: 'en' })).toBe(false);
});

test('selection continuation identity binds scope, phase, selection and cursor', () => {
	const previewRequest = {
		path: { id: 41 },
		query: { expectedRevision: 1, cursor: 'preview-cursor' }
	};
	const receiptRequest = {
		path: { id: 41 },
		query: { expectedRevision: 1, cursor: 'receipt-cursor' }
	};
	const preview = librarySelectionPreviewOptions(scope, previewRequest);
	const receipt = librarySelectionReceiptOptions(scope, receiptRequest);
	expect(preview.queryKey).not.toEqual(receipt.queryKey);
	expect(librarySelectionPreviewOptions(scope, previewRequest).queryKey).toEqual(preview.queryKey);
	expect(
		librarySelectionPreviewOptions(scope, {
			path: { id: 42 },
			query: { expectedRevision: 1, cursor: 'preview-cursor' }
		}).queryKey
	).not.toEqual(preview.queryKey);
	expect(
		librarySelectionPreviewOptions({ ...scope, permissionKey: 'b'.repeat(64) }, previewRequest)
			.queryKey
	).not.toEqual(preview.queryKey);
	expect(typeof preview.queryFn).toBe('function');
	expect(typeof receipt.queryFn).toBe('function');
});

test('everyday search key binds term, language, cursor and scope', () => {
	expect(normalizeSearchTerm('  UP ')).toBe('up');
	const base = everydaySearchQueryKey(scope, 'UP', 'en');
	expect(everydaySearchQueryKey(scope, ' up ', 'en')).toEqual(base);
	expect(everydaySearchQueryKey(scope, 'ups', 'en')).not.toEqual(base);
	expect(everydaySearchQueryKey(scope, 'up', 'de')).not.toEqual(base);
	expect(everydaySearchQueryKey(scope, 'up', 'en', 'cursor-2')).not.toEqual(base);
	expect(
		everydaySearchQueryKey({ ...scope, permissionKey: 'b'.repeat(64) }, 'up', 'en')
	).not.toEqual(base);
});

test('m14-health key binds scope and cursor; correction key binds exact operation', () => {
	const first = onboardingHealthQueryKey(scope);
	expect(onboardingHealthQueryKey(scope).at(0)).toBe('m14-health');
	expect(onboardingHealthQueryKey(scope, 'cursor-2')).not.toEqual(first);
	expect(onboardingHealthQueryKey({ ...scope, permissionKey: 'b'.repeat(64) })).not.toEqual(first);
	expect(onboardingHealthQueryKey({ ...scope, restoreEpoch: scope.restoreEpoch + 1 })).not.toEqual(
		first
	);
	const correction = onboardingHealthCorrectionKey(scope, 'fileplace.file_operation', 42);
	expect(correction.at(0)).toBe('m14-health-correction');
	expect(onboardingHealthCorrectionKey(scope, 'fileplace.file_operation', 43)).not.toEqual(
		correction
	);
	expect(onboardingHealthCorrectionKey(scope, 'grab.grabbing', 42)).not.toEqual(correction);
});
