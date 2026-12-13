import { afterEach, expect, test, vi } from 'vitest';
import type { Session } from '../api';
import type { LibraryQueryScope } from '../library/query';
import {
	beginProtectedConfirmation,
	captureProtectedCommit,
	closeProtectedGate
} from '../restoration.svelte';
import { canPaintRequests, requestsQueryKey } from './cache';

function scopeFor(overrides: Partial<LibraryQueryScope> = {}): LibraryQueryScope {
	return {
		installId: '111111aaaaaa',
		base: '',
		userId: 7,
		restoreEpoch: 2,
		credential: 'cookie',
		permissionKey: 'a'.repeat(64),
		cacheSchema: 1,
		buildCompatibility: 'boxset-web.1',
		...overrides
	};
}

function sessionFor(scope: LibraryQueryScope, overrides: Partial<Session> = {}): Session {
	return {
		canLogout: true,
		credential: scope.credential,
		expiresAt: '2099-01-01T00:00:00.000Z',
		installId: scope.installId,
		localBypassEnabled: false,
		permissionKey: scope.permissionKey,
		restoreEpoch: scope.restoreEpoch,
		rights: ['library:read', 'requests:read_own', 'requests:write_own'],
		user: {
			createdAt: '2026-01-01T00:00:00.000Z',
			disabled: false,
			id: scope.userId,
			revision: 1,
			role: 'member',
			username: 'member'
		},
		...overrides
	};
}

afterEach(() => {
	vi.unstubAllGlobals();
	closeProtectedGate();
});

test('restoration shows a protected page only after current no-store authority', () => {
	const scope = scopeFor();
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	expect(canPaintRequests(session, scope)).toBe(false);
	// A session proving another identity cannot open this scope's gate.
	const otherSession = sessionFor(scopeFor({ userId: 8, permissionKey: 'b'.repeat(64) }));
	expect(captureProtectedCommit(otherSession, scope)).toBeUndefined();
	expect(canPaintRequests(session, scope)).toBe(false);
	expect(captureProtectedCommit(session, scope)).toBeDefined();
	expect(canPaintRequests(session, scope)).toBe(true);
	// A reversed confirmation fences the held success: it can never repaint.
	beginProtectedConfirmation();
	expect(canPaintRequests(session, scope)).toBe(false);
	expect(captureProtectedCommit(session, scope)).toBeDefined();
	// Revoked representation or lost request right closes the paint again.
	expect(canPaintRequests(sessionFor(scope, { permissionKey: 'c'.repeat(64) }), scope)).toBe(false);
	expect(canPaintRequests(sessionFor(scope, { rights: ['library:read'] }), scope)).toBe(false);
	expect(canPaintRequests(session, scope)).toBe(true);
});

test('restoration namespaces and bounded storage faults never cross identity', () => {
	const scope = scopeFor();
	const list = requestsQueryKey(scope);
	expect(requestsQueryKey(scopeFor())).toEqual(list);
	expect(list[0]).toBe('requests');
	for (const variant of [
		scopeFor({ userId: 8 }),
		scopeFor({ base: '/media' }),
		scopeFor({ installId: '222222bbbbbb' }),
		scopeFor({ restoreEpoch: 3 }),
		scopeFor({ credential: 'key' }),
		scopeFor({ permissionKey: 'b'.repeat(64) }),
		scopeFor({ cacheSchema: 2 }),
		scopeFor({ buildCompatibility: 'boxset-web.2' })
	]) {
		expect(requestsQueryKey(variant)).not.toEqual(list);
	}
	expect(requestsQueryKey(scope, 9)).not.toEqual(list);
	expect(requestsQueryKey(scope, 9)[0]).toBe('requests');
	// A held commit for one identity never paints under another, even after
	// the gate reverses and reopens for the new identity.
	const otherScope = scopeFor({ userId: 8, permissionKey: 'b'.repeat(64) });
	const otherSession = sessionFor(otherScope);
	beginProtectedConfirmation();
	expect(captureProtectedCommit(sessionFor(scope), scope)).toBeDefined();
	beginProtectedConfirmation();
	expect(captureProtectedCommit(otherSession, otherScope)).toBeDefined();
	expect(canPaintRequests(sessionFor(scope), scope)).toBe(false);
	expect(canPaintRequests(otherSession, otherScope)).toBe(true);
});
