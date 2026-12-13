// The household requests consumer gate. A requests page paints only while
// the live protected commit still proves this exact session and scope, so a
// held or late result from another identity, base, or generation never
// reaches the DOM. Requests stay network-only here: durable restore needs
// the original Browse/Restoration owner amendment (a requests namespace in
// the query factory and its envelope), not a second cache in this module.
import type { Session } from '../api';
import type { LibraryQueryScope } from '../library/query';
import { canCommitProtected, currentProtectedCommit } from '../restoration.svelte';

/** The requests namespace: every scope field that binds a page, plus the
 * request id for a detail page. The first segment stays `requests` so the
 * app event client's invalidation and identity reset keep matching. */
export function requestsQueryKey(scope: LibraryQueryScope, requestId?: number): readonly unknown[] {
	return [
		'requests',
		scope.installId,
		scope.base,
		scope.userId,
		scope.restoreEpoch,
		scope.credential,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility,
		...(requestId === undefined ? [] : [requestId])
	];
}

/** The final check before a protected requests page is committed to the
 * DOM: the current session must still carry the own-requests read right
 * and still prove the exact scope under the live protected generation. */
export function canPaintRequests(
	session: Session | undefined,
	scope: LibraryQueryScope | undefined
): boolean {
	if (!session || !scope) return false;
	if (!session.rights.includes('requests:read_own')) return false;
	return canCommitProtected(currentProtectedCommit(), session, scope);
}
