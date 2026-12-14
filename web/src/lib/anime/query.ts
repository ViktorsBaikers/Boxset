// The anime read keys: one m03-owned provider over the built Browse scope.
// The key mirrors libraryQueryKey's scope order (built web/src/lib/library/
// query.ts is library/titles-typed and is not called with anime queries);
// the namespace and the exact generated request fingerprint discriminate
// the view from the sources inventory. Nothing here persists: anime reads
// are never persistence-eligible.
import { animeSources, animeView, type AnimeSourcesRequest, type AnimeViewRequest } from '../api';
import type { LibraryQueryScope } from '../library/query';

export type { AnimeSourcesRequest, AnimeViewRequest };

function scopeKey(
	scope: LibraryQueryScope,
	namespace: string,
	fingerprint: string
): readonly unknown[] {
	return [
		namespace,
		scope.installId,
		scope.base,
		scope.credential,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		fingerprint
	] as const;
}

/** The key of one anime view read: title and slot are part of the request,
 * so two titles or two slots never share a key. */
export function animeViewKey(
	scope: LibraryQueryScope,
	request: AnimeViewRequest
): readonly unknown[] {
	return scopeKey(
		scope,
		'anime-view',
		JSON.stringify([request.path.id, request.query?.slotId ?? ''])
	);
}

/** The key of one anime sources page: limit defaults to the server's 50 so
 * an omitted and an explicit default stay one key. */
export function animeSourcesKey(
	scope: LibraryQueryScope,
	request: AnimeSourcesRequest
): readonly unknown[] {
	return scopeKey(
		scope,
		'anime-sources',
		JSON.stringify([request.query?.limit ?? 50, request.query?.cursor ?? ''])
	);
}

/** The fingerprint of one display write: title, chosen order and the
 * revision it builds on. Two titles, orders or revisions never share a key,
 * so a stale write can never be mistaken for the current choice. */
export function animeDisplayKey(
	scope: LibraryQueryScope,
	request: { id: string; preferredOrder: string; expectedRevision: number }
): readonly unknown[] {
	return scopeKey(
		scope,
		'anime-display',
		JSON.stringify([request.id, request.preferredOrder, request.expectedRevision])
	);
}

export function animeViewOptions(scope: LibraryQueryScope, request: AnimeViewRequest) {
	return {
		queryKey: animeViewKey(scope, request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => animeView(request, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}

export function animeSourcesOptions(scope: LibraryQueryScope, request: AnimeSourcesRequest) {
	return {
		queryKey: animeSourcesKey(scope, request),
		queryFn: ({ signal }: { signal?: AbortSignal }) => animeSources(request, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}
