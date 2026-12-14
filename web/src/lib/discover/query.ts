import { discover } from '../api';
import type { DiscoverQuery } from '../api';
import { pageKey } from '../library/query';
import type { LibraryQueryScope } from '../library/query';

export type DiscoverMode =
	'trending' | 'upcoming' | 'popular' | 'network-studio' | 'seasonal-anime' | 'recommendation';

export const discoverModes: DiscoverMode[] = [
	'trending',
	'upcoming',
	'popular',
	'network-studio',
	'seasonal-anime',
	'recommendation'
];

export type DiscoverInput = {
	mode: DiscoverMode;
	scope?: string;
	seed?: string;
	hideOwned?: boolean;
	hideRequested?: boolean;
	cursor?: string;
};

/** The one request builder: only documented parameters ever leave the
 * client, so no identity-shaped filter can be constructed here. */
export function buildDiscoverQuery(input: DiscoverInput): DiscoverQuery {
	const query: DiscoverQuery = { mode: input.mode };
	if (input.mode === 'network-studio' && input.scope) query.scope = input.scope;
	if (input.mode === 'recommendation' && input.seed) query.seed = input.seed;
	if (input.hideOwned) query.hide_owned = true;
	if (input.hideRequested) query.hide_requested = true;
	if (input.cursor) query.cursor = input.cursor;
	return query;
}

/** Scope- and filter-bound key: a page for one member or filter set
 * can never paint over another's. */
export function discoverQueryKey(scope: LibraryQueryScope, query: DiscoverQuery): unknown[] {
	return pageKey(`${scope.installId}:${scope.userId}:${scope.restoreEpoch}`, { ...query });
}

/** The sole query options for one Discover page. */
export function discoverOptions(scope: LibraryQueryScope, input: DiscoverInput) {
	const query = buildDiscoverQuery(input);
	return {
		queryKey: discoverQueryKey(scope, query),
		queryFn: ({ signal }: { signal?: AbortSignal }) => discover(query, signal),
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	};
}
