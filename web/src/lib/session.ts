import { lifecycle, session, status, type Session, type Status } from './api';
import type { LibraryQueryScope } from './library/query';

export type Access = { state: Status['state']; session?: Session; status?: Status };

// The browse scope one fresh session response proves. Built only from that
// response's own fields, so a cached or predicted scope cannot substitute.
export function libraryScope(session: Session, base = ''): LibraryQueryScope | undefined {
	if (!session.installId || !session.permissionKey) return undefined;
	return {
		installId: session.installId,
		base,
		userId: session.user?.id ?? 0,
		restoreEpoch: session.restoreEpoch,
		credential: session.credential,
		permissionKey: session.permissionKey,
		cacheSchema: 1,
		buildCompatibility: 'boxset-web.1'
	};
}

// Liveness is public; identity and readiness are confirmed afresh before private paint.
export async function access(signal?: AbortSignal): Promise<Access> {
	const state = await lifecycle(signal);
	if (state !== 'ready') return { state };
	const current = await session(signal);
	const snapshot = await status(signal);
	return { state: snapshot.state, session: current, status: snapshot };
}
