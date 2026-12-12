import { afterEach, expect, test, vi } from 'vitest';
import type { InfiniteData } from '@tanstack/svelte-query';
import type { Session } from './api';
import type {
	LibraryPage,
	LibraryPageParam,
	LibraryQuery,
	LibraryQueryScope
} from './library/query';
import {
	beginProtectedConfirmation,
	canCommitProtected,
	captureProtectedCommit,
	clearRestorationNamespace,
	closeProtectedGate,
	persistLibraryPage,
	restoreLibraryPage
} from './restoration.svelte';

const query: LibraryQuery = { language: 'en', sort: 'title', direction: 'asc', limit: 50 };

function scopeFor(
	installId: string,
	overrides: Partial<LibraryQueryScope> = {}
): LibraryQueryScope {
	return {
		installId,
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
		rights: ['library:read'],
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

function page(name: string): LibraryPage {
	return {
		items: [
			{
				id: 1,
				name,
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
		resolvedLanguage: 'en'
	};
}

function dataOf(...pages: LibraryPage[]): InfiniteData<LibraryPage, LibraryPageParam> {
	return {
		pages,
		pageParams: pages.map((_, index) =>
			index === 0 ? { kind: 'first' } : { kind: 'cursor', cursor: `cursor-${index}` }
		)
	};
}

afterEach(() => {
	vi.unstubAllGlobals();
	closeProtectedGate();
});

test('only a fresh session proving the exact scope opens the gate', () => {
	const scope = scopeFor('111111aaaaaa');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	expect(commit).toBeDefined();
	expect(canCommitProtected(commit, session, scope)).toBe(true);

	const denied: Array<[Partial<Session>, Partial<LibraryQueryScope>]> = [
		[{ expiresAt: '2000-01-01T00:00:00.000Z' }, {}],
		[{ rights: ['library:manage'] }, {}],
		[{ permissionKey: 'c'.repeat(64) }, {}],
		[{ restoreEpoch: 3 }, {}],
		[{ installId: '222222bbbbbb' }, {}],
		[{ credential: 'key' }, {}],
		[{}, { userId: 9 }]
	];
	for (const [sessionOver, scopeOver] of denied) {
		beginProtectedConfirmation();
		const badScope = scopeFor(scope.installId, scopeOver);
		expect(captureProtectedCommit(sessionFor(scope, sessionOver), badScope)).toBeUndefined();
		expect(canCommitProtected(undefined, session, scope)).toBe(false);
	}
	// A different runtime base is a different scope at commit time.
	beginProtectedConfirmation();
	const based = captureProtectedCommit(session, scope);
	expect(canCommitProtected(based, session, scopeFor(scope.installId, { base: '/media' }))).toBe(
		false
	);
});

test('closing the gate invalidates a held commit and its late result', () => {
	const scope = scopeFor('333333cccccc');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const held = captureProtectedCommit(session, scope);
	closeProtectedGate();
	expect(canCommitProtected(held, session, scope)).toBe(false);
	const renewed = captureProtectedCommit(session, scope);
	expect(renewed?.generation).toBeGreaterThan(held?.generation ?? 0);
	expect(canCommitProtected(held, session, scope)).toBe(false);
	expect(canCommitProtected(renewed, session, scope)).toBe(true);
});

test('one copied page persists with its matching pageParam and active data is untouched', async () => {
	const scope = scopeFor('444444dddddd');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	if (!commit) throw new Error('gate must open');
	const active = dataOf(page('Alpha'), page('Beta'));
	const snapshot = structuredClone(active);
	expect(await persistLibraryPage({ commit, session, scope, query, data: active, index: 1 })).toBe(
		true
	);
	expect(active).toEqual(snapshot);
	const restored = await restoreLibraryPage({ commit, session, scope, query });
	expect(restored?.pages).toHaveLength(1);
	expect(restored?.pages[0]?.items[0]?.name).toBe('Beta');
	expect(restored?.pageParams).toEqual([{ kind: 'cursor', cursor: 'cursor-1' }]);
	expect(restored?.pages[0]).not.toBe(active.pages[1]);

	// Another account's namespace sees nothing of this page.
	const otherScope = scopeFor('444444dddddd', { userId: 8 });
	const otherSession = sessionFor(otherScope);
	const otherCommit = captureProtectedCommit(otherSession, otherScope);
	expect(otherCommit).toBeDefined();
	expect(
		await restoreLibraryPage({
			commit: otherCommit!,
			session: otherSession,
			scope: otherScope,
			query
		})
	).toBeUndefined();
});

test('search queries never persist and a page older than 24h never restores', async () => {
	const scope = scopeFor('555555eeeeee');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	if (!commit) throw new Error('gate must open');
	const now = 1_000_000;
	expect(
		await persistLibraryPage({
			commit,
			session,
			scope,
			query: { ...query, q: 'up' },
			data: dataOf(page('A')),
			now
		})
	).toBe(false);
	expect(
		await persistLibraryPage({ commit, session, scope, query, data: dataOf(page('A')), now })
	).toBe(true);
	expect(
		await restoreLibraryPage({ commit, session, scope, query, now: now + 1000 })
	).toBeDefined();
	expect(
		await restoreLibraryPage({ commit, session, scope, query, now: now + 24 * 60 * 60 * 1000 + 1 })
	).toBeUndefined();
});

test('the namespace keeps at most eight keys, evicting the least recent', async () => {
	const scope = scopeFor('666666ffffff');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	if (!commit) throw new Error('gate must open');
	const now = 5_000_000;
	for (let index = 0; index < 9; index++) {
		const variant: LibraryQuery = { ...query, limit: index + 1 };
		expect(
			await persistLibraryPage({
				commit,
				session,
				scope,
				query: variant,
				data: dataOf(page(`P${index}`)),
				now: now + index
			})
		).toBe(true);
	}
	expect(
		await restoreLibraryPage({
			commit,
			session,
			scope,
			query: { ...query, limit: 1 },
			now: now + 100
		})
	).toBeUndefined();
	const newest = await restoreLibraryPage({
		commit,
		session,
		scope,
		query: { ...query, limit: 9 },
		now: now + 100
	});
	expect(newest?.pages[0]?.items[0]?.name).toBe('P8');
});

test('denied storage degrades to no restore and no persist', async () => {
	vi.stubGlobal('indexedDB', {
		open() {
			throw new Error('denied');
		}
	});
	const scope = scopeFor('777777aaaaab');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	if (!commit) throw new Error('gate must open');
	expect(await persistLibraryPage({ commit, session, scope, query, data: dataOf(page('A')) })).toBe(
		false
	);
	expect(await restoreLibraryPage({ commit, session, scope, query })).toBeUndefined();
});

test('clearing a namespace removes its pages', async () => {
	const scope = scopeFor('888888bbbbbc');
	const session = sessionFor(scope);
	beginProtectedConfirmation();
	const commit = captureProtectedCommit(session, scope);
	if (!commit) throw new Error('gate must open');
	expect(await persistLibraryPage({ commit, session, scope, query, data: dataOf(page('A')) })).toBe(
		true
	);
	await clearRestorationNamespace(scope);
	expect(await restoreLibraryPage({ commit, session, scope, query })).toBeUndefined();
});
