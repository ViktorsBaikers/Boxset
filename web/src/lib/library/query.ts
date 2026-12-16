// One keyset page shape and its cursor helpers, shared by the Library and
// Activity surfaces so every page binds the same scope in its query key.
import type { InfiniteData } from '@tanstack/svelte-query';
import * as v from 'valibot';
import type { components, paths } from '../api.gen';
import {
	libraryTitles,
	getLibrarySelectionPreview,
	getLibrarySelectionReceipt,
	onboardingRoute,
	onboardingHealth,
	seriesDetail,
	seriesEpisodes,
	seriesCalendar,
	type SeriesDetailRequest,
	type SeriesEpisodesRequest,
	type SeriesCalendarRequest,
	type SeriesCalendarPage
} from './../api';

export type KeysetPage<T> = {
	items: T[];
	total: number;
	more: boolean;
};

/** The next `after` cursor of an ascending id page, or the last one seen. */
export function nextAfter<T extends { id: number }>(page: KeysetPage<T>, after: number): number {
	const last = page.items.at(-1);
	return last ? last.id : after;
}

/** A stable query key: the scope prefix plus every filter that binds the page. */
export function pageKey(
	scope: string,
	filters: Record<string, string | number | boolean>
): unknown[] {
	return [scope, ...Object.entries(filters).map(([name, value]) => `${name}:${value}`)];
}

/** The client mirror of the server search transform: trim outer space,
 * NFC, lowercase, NFC. The server re-normalizes and owns the rule. */
export function normalizeSearchTerm(raw: string): string {
	return raw.trim().normalize('NFC').toLowerCase().normalize('NFC');
}

/** The canonical global-search key. Every dimension that changes the
 * result set is part of the tuple, so a response for another term,
 * language or cursor can never paint over the current one. */
export function everydaySearchQueryKey(
	scope: LibraryQueryScope | string,
	term: string,
	language: string,
	cursor?: string
): readonly unknown[] {
	const scopeKey =
		typeof scope === 'string'
			? scope
			: [scope.installId, scope.restoreEpoch, scope.credential, scope.permissionKey];
	return ['everyday-search', scopeKey, normalizeSearchTerm(term), language, cursor ?? ''];
}

// The generated query of the one Library Poster page. No handwritten request
// or page DTO: both shapes come from the committed OpenAPI document.
export type LibraryQuery = paths['/api/v1/library/titles']['get']['parameters']['query'];
export type LibraryPage = components['schemas']['LibraryPage'];
export type LibraryRow = components['schemas']['LibraryTitle'];

// Scope is the installation identity and representation a page belongs to.
// The key never persists a token: the cookie, API key or bypass credential
// class is the only credential fact it keeps.
export type LibraryQueryScope = {
	installId: string;
	base: string;
	userId: number;
	restoreEpoch: number;
	credential: 'cookie' | 'key' | 'local_bypass';
	permissionKey: string;
	cacheSchema: number;
	buildCompatibility: string;
};

// A page parameter is the first page or the server's opaque continuation.
export type LibraryPageParam =
	| { kind: 'first' }
	| { kind: 'cursor'; cursor: string }
	| {
			kind: 'window';
			mode: 'id' | 'rank' | 'letter';
			target: string;
			expectedCollectionRevision: number;
	  };

// A detail-return anchor binds the stable row and its place in one query.
export type LibraryAnchor = {
	titleId: string;
	queryFingerprint: string;
	collectionRevision: number;
	pageParam: LibraryPageParam;
	offsetPx: number;
	nextId?: string;
	previousId?: string;
};

type QueryRequest = LibraryQuery & { cursor?: string };

/** The canonical browse key. Every field that changes the order or scope is
 * part of the tuple; the request defaults are applied by the server, so an
 * omitted and an explicit documented default stay one key. */
export function libraryQueryKey(scope: LibraryQueryScope, query: LibraryQuery): readonly unknown[] {
	return [
		'library',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		libraryQueryFingerprint(query)
	] as const;
}

const librarySorts = [
	'monitored',
	'title',
	'studio',
	'quality-profile',
	'added',
	'year',
	'cinemas',
	'digital',
	'physical',
	'release-date',
	'tmdb-rating',
	'imdb-rating',
	'rotten-tomatoes-rating',
	'trakt-rating',
	'popularity',
	'path',
	'size',
	'certification',
	'original-title',
	'original-language',
	'tags',
	'collection',
	'runtime',
	'minimum-availability',
	'status-bar',
	'release-groups'
] as const;

function libraryQueryFingerprint(query: LibraryQuery): string {
	return JSON.stringify([
		query.limit ?? 50,
		query.libraryId ?? 0,
		query.kind ?? '',
		query.language,
		query.sort ?? 'title',
		query.direction ?? 'asc',
		query.q ?? '',
		query.filter ?? ''
	]);
}

/** The sole infinite-query options of the Library Poster page. */
export function libraryQueryOptions(scope: LibraryQueryScope, query: LibraryQuery) {
	return {
		queryKey: libraryQueryKey(scope, query),
		queryFn: ({ pageParam, signal }: { pageParam: LibraryPageParam; signal?: AbortSignal }) =>
			libraryTitles(requestFor(query, pageParam), signal),
		initialPageParam: { kind: 'first' } satisfies LibraryPageParam,
		getNextPageParam: (last: LibraryPage): LibraryPageParam | undefined =>
			last.nextCursor ? { kind: 'cursor', cursor: last.nextCursor } : undefined,
		maxPages: 5,
		networkMode: 'always' as const,
		retry: false,
		gcTime: 24 * 60 * 60 * 1000,
		staleTime: 0
	};
}

/** The current m14-route namespace key: scope-bound, one exact root id.
 * A different subject, base, restore epoch or permission revision is a
 * different key, so a held route result can never paint for another
 * identity. The key never carries a credential. */
export function onboardingRouteQueryKey(
	scope: LibraryQueryScope,
	rootId: string
): readonly unknown[] {
	return [
		'm14-route',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		rootId
	] as const;
}

/** The series-detail namespace key: scope-bound, title/slot-bound. A held
 * detail for another slot or identity can never paint for this one. */
export function seriesDetailQueryKey(
	scope: LibraryQueryScope,
	request: SeriesDetailRequest
): readonly unknown[] {
	return [
		'series-detail',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		request.path.id,
		request.query?.slotId ?? 0,
		request.query?.evaluationZone ?? ''
	] as const;
}

/** The sole query options for the selected-slot series detail read. */
export function seriesDetailOptions(scope: LibraryQueryScope, request: SeriesDetailRequest) {
	return {
		queryKey: seriesDetailQueryKey(scope, request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => seriesDetail(request, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

/** The series-episodes namespace key: detail identity plus season, limit
 * and cursor, so a page can never resolve under another page's cursor. */
export function seriesEpisodesQueryKey(
	scope: LibraryQueryScope,
	request: SeriesEpisodesRequest
): readonly unknown[] {
	return [
		'series-episodes',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		request.path.id,
		request.query?.slotId ?? 0,
		request.query?.season ?? '',
		request.query?.limit ?? 50,
		request.query?.cursor ?? '',
		request.query?.evaluationZone ?? ''
	] as const;
}

/** The sole query options for one selected-slot episode page. */
export function seriesEpisodesOptions(scope: LibraryQueryScope, request: SeriesEpisodesRequest) {
	return {
		queryKey: seriesEpisodesQueryKey(scope, request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => seriesEpisodes(request, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

/** The series-calendar namespace key: every dimension that changes
 * membership (window, zone, state, precision, library/title/slot scope)
 * is bound, so a held result for another scope can never paint. */
export function seriesCalendarQueryKey(
	scope: LibraryQueryScope,
	request: SeriesCalendarRequest
): readonly unknown[] {
	const q = request.query ?? {};
	return [
		'series-calendar',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		q.view ?? 'agenda',
		q.startDate ?? '',
		q.days ?? 0,
		q.zone ?? '',
		q.libraryId ?? 0,
		q.slotKey ?? '',
		q.titleId ?? 0,
		q.state ?? 'all',
		q.precision ?? 'scheduled',
		q.limit ?? 50
	] as const;
}

/** The sole infinite-query options for the series calendar read. The
 * cursor is a page parameter, never part of the first-page key. */
export function seriesCalendarOptions(scope: LibraryQueryScope, request: SeriesCalendarRequest) {
	return {
		queryKey: seriesCalendarQueryKey(scope, request),
		queryFn: ({ pageParam, signal }: { pageParam: string; signal?: AbortSignal }) =>
			seriesCalendar(
				{
					query: {
						...request.query,
						...(pageParam ? { cursor: pageParam } : {})
					}
				},
				signal
			),
		initialPageParam: '',
		getNextPageParam: (last: SeriesCalendarPage): string | undefined =>
			last.nextCursor ?? undefined,
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

/** The sole query options for one onboarding route read. */
export function onboardingRouteOptions(scope: LibraryQueryScope, rootId: string) {
	return {
		queryKey: onboardingRouteQueryKey(scope, rootId),
		queryFn: ({ signal }: { signal?: AbortSignal }) => onboardingRoute(rootId, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

/** The current m14-health namespace key: scope-bound and cursor-bound.
 * A different subject, base, restore epoch or permission revision is a
 * different key, so a held health page can never paint for another
 * identity, and a later page never resolves under an earlier cursor.
 * The key never carries a credential. */
export function onboardingHealthQueryKey(
	scope: LibraryQueryScope,
	cursor = ''
): readonly unknown[] {
	return [
		'm14-health',
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		cursor
	] as const;
}

/** The sole query options for one onboarding health page read. */
export function onboardingHealthOptions(scope: LibraryQueryScope, cursor = '', limit = 50) {
	return {
		queryKey: onboardingHealthQueryKey(scope, cursor),
		queryFn: ({ signal }: { signal?: AbortSignal }) =>
			onboardingHealth(limit, cursor || undefined, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

/** The sole correction key for one exact operation under this scope:
 * namespace and id are part of the identity, so a result for one
 * operation can never settle another operation's row. */
export function onboardingHealthCorrectionKey(
	scope: LibraryQueryScope,
	operationNamespace: string,
	operationId: number
): readonly unknown[] {
	return [
		'm14-health-correction',
		scope.installId,
		scope.base,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		operationNamespace,
		operationId
	] as const;
}

export type LibrarySelectionPreviewRequest =
	paths['/api/v1/library/selections/{id}/preview']['get']['parameters'];
export type LibrarySelectionReceiptRequest =
	paths['/api/v1/library/selections/{id}/receipt']['get']['parameters'];

function selectionScopeKey(
	scope: LibraryQueryScope,
	phase: string,
	request: unknown
): readonly unknown[] {
	return [
		phase,
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		JSON.stringify(request)
	] as const;
}

/** The stored-preview continuation read. It never resolves new membership. */
export function librarySelectionPreviewOptions(
	scope: LibraryQueryScope,
	request: LibrarySelectionPreviewRequest
) {
	return {
		queryKey: selectionScopeKey(scope, 'library-selection-preview', request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => getLibrarySelectionPreview(request, signal),
		networkMode: 'always' as const,
		retry: false,
		staleTime: 0
	};
}

/** The stored-receipt read. A 409 here reloads this same receipt. */
export function librarySelectionReceiptOptions(
	scope: LibraryQueryScope,
	request: LibrarySelectionReceiptRequest
) {
	return {
		queryKey: selectionScopeKey(scope, 'library-selection-receipt', request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => getLibrarySelectionReceipt(request, signal),
		networkMode: 'always' as const,
		retry: false,
		staleTime: 0
	};
}

function requestFor(query: LibraryQuery, pageParam: LibraryPageParam): QueryRequest {
	if (pageParam.kind === 'cursor') return { ...query, cursor: pageParam.cursor };
	return { ...query };
}

const count = v.pipe(v.number(), v.integer(), v.minValue(0));
const countPositive = v.pipe(count, v.minValue(1));
const spineMark = v.object({
	id: v.pipe(v.string(), v.minLength(1)),
	state: v.picklist(['missing', 'unaired', 'live', 'upgrade', 'on_disk', 'unmonitored'])
});
const spine = v.object({
	marks: v.pipe(v.array(spineMark), v.maxLength(24)),
	fullCount: count,
	omittedCount: count
});
const libraryRow = v.object({
	id: countPositive,
	kind: v.picklist(['movie', 'series']),
	mediaState: v.picklist(['missing', 'on_disk', 'upgrade', 'live', 'unaired']),
	metadataId: v.optional(v.pipe(v.string(), v.minLength(1))),
	metadataUnavailable: v.optional(v.boolean()),
	monitored: v.boolean(),
	name: v.optional(v.pipe(v.string(), v.minLength(1))),
	nameUnavailable: v.optional(v.boolean()),
	nameUnavailableReason: v.optional(v.string()),
	profile: v.string(),
	revision: countPositive,
	sizeBytes: v.number(),
	slotId: countPositive,
	spine
});
const libraryPage = v.object({
	changed: v.boolean(),
	collectionRevision: count,
	items: v.pipe(v.array(libraryRow), v.maxLength(500)),
	nextCursor: v.optional(v.pipe(v.string(), v.minLength(1))),
	projectionVersion: countPositive,
	queryFingerprint: v.pipe(v.string(), v.regex(/^[0-9a-f]{64}$/)),
	resolvedLanguage: v.pipe(v.string(), v.minLength(1)),
	total: count
});

/** Checks the generated page shape and the page bounds. A structurally valid
 * page never establishes current source or permission eligibility; the owning
 * server guard does that. */
export function validateLibraryPage(value: unknown, query: LibraryQuery): value is LibraryPage {
	const result = v.safeParse(libraryPage, value);
	if (!result.success) return false;
	const page = result.output;
	const limit = query.limit ?? 50;
	if (page.items.length > limit) return false;
	return page.items.every((row) => {
		const hasName = row.name !== undefined;
		const nameUnavailable = row.nameUnavailable === true;
		if (hasName === nameUnavailable) return false;
		if (!hasName && (row.nameUnavailableReason ?? '') === '') return false;
		return true;
	});
}

/** Copies exactly one retained page and its matching pageParam into a new
 * InfiniteData. Active data is never mutated; invalid input returns undefined. */
export function copyPersistableLibraryPage(
	data: InfiniteData<LibraryPage, LibraryPageParam>,
	index: number,
	query: LibraryQuery
): InfiniteData<LibraryPage, LibraryPageParam> | undefined {
	const page = data.pages[index];
	const pageParam = data.pageParams[index];
	if (!page || !pageParam || !validateLibraryPage(page, query)) return undefined;
	return {
		pages: [structuredClone(page)],
		pageParams: [structuredClone(pageParam)]
	};
}

/** A successful non-search browse page is persistence-eligible; every other
 * namespace (search, management, Series/Anime reads) is not. */
export function isPersistableLibraryQuery(key: readonly unknown[], query: LibraryQuery): boolean {
	if (key[0] !== 'library') return false;
	return validateLibraryQuery(query);
}

function validateLibraryQuery(query: LibraryQuery): boolean {
	return (
		(query.q ?? '') === '' &&
		typeof query.language === 'string' &&
		query.language.length > 0 &&
		(query.sort === undefined || (librarySorts as readonly string[]).includes(query.sort)) &&
		(query.direction === undefined || query.direction === 'asc' || query.direction === 'desc') &&
		(query.filter === undefined || query.filter.length <= 16384)
	);
}
