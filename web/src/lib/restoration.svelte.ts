// The one fenced restoration boundary. A protected Library page may paint
// only after a fresh no-store session confirmation (through api.ts, via the
// layout's access read) has been captured against the exact current scope,
// and the same check runs again immediately before any restored page is
// committed. Closing the gate bumps a local generation: every async result
// captured under an older generation is stale, whatever arrived meanwhile.
// Cached identity, a worker/tab message, a 304, or a stored page can never
// open the gate; only captureProtectedCommit on a fresh session response can.
import type { InfiniteData } from '@tanstack/svelte-query';
import type { Session } from './api';
import {
	copyPersistableLibraryPage,
	isPersistableLibraryQuery,
	libraryQueryKey,
	validateLibraryPage,
	type LibraryPage,
	type LibraryPageParam,
	type LibraryQuery,
	type LibraryQueryScope
} from './library/query';

export type ProtectedCommit = {
	generation: number;
	permissionKey: string;
	scope: LibraryQueryScope;
};

export const protectedGate = $state<{
	open: boolean;
	generation: number;
	commit: ProtectedCommit | undefined;
}>({ open: false, generation: 0, commit: undefined });

// Synchronously closes the protected render gate. Callers invoke this before
// any async confirmation, storage, or network work starts (BFCache restore,
// hidden page, offline return, identity change).
export function closeProtectedGate(): void {
	protectedGate.generation++;
	protectedGate.open = false;
	protectedGate.commit = undefined;
}

export function beginProtectedConfirmation(): number {
	closeProtectedGate();
	return protectedGate.generation;
}

// The scope a session response proves: every identity field must match the
// scope the page is about to read under, the read right must be present, and
// a session expiry in the past never opens the gate.
function sessionMatchesScope(session: Session, scope: LibraryQueryScope, now: number): boolean {
	if (!session.installId || !session.permissionKey) return false;
	if (!session.rights.includes('library:read')) return false;
	if (session.expiresAt && Date.parse(session.expiresAt) <= now) return false;
	return (
		scope.installId === session.installId &&
		scope.userId === (session.user?.id ?? 0) &&
		scope.restoreEpoch === session.restoreEpoch &&
		scope.credential === session.credential &&
		scope.permissionKey === session.permissionKey
	);
}

function sameScope(a: LibraryQueryScope, b: LibraryQueryScope): boolean {
	return (
		a.installId === b.installId &&
		a.base === b.base &&
		a.userId === b.userId &&
		a.restoreEpoch === b.restoreEpoch &&
		a.credential === b.credential &&
		a.permissionKey === b.permissionKey &&
		a.cacheSchema === b.cacheSchema &&
		a.buildCompatibility === b.buildCompatibility
	);
}

// Opens the gate for the current generation only, from a session response
// the caller just received from api.ts. Returns undefined when the session
// does not prove this exact scope.
export function captureProtectedCommit(
	session: Session,
	scope: LibraryQueryScope,
	now = Date.now()
): ProtectedCommit | undefined {
	if (!sessionMatchesScope(session, scope, now)) return undefined;
	protectedGate.generation++;
	const commit: ProtectedCommit = {
		generation: protectedGate.generation,
		permissionKey: session.permissionKey ?? '',
		scope: { ...scope }
	};
	protectedGate.commit = commit;
	protectedGate.open = true;
	return commit;
}

// The final check immediately before a protected commit (hydration, paint,
// persist): the commit must still be the live generation, and the session
// handed in must still prove the same scope and permission key.
export function canCommitProtected(
	commit: ProtectedCommit | undefined,
	session: Session,
	scope: LibraryQueryScope,
	now = Date.now()
): boolean {
	if (!commit || !protectedGate.open) return false;
	if (commit.generation !== protectedGate.generation) return false;
	if (commit.permissionKey !== session.permissionKey) return false;
	if (!sameScope(commit.scope, scope)) return false;
	return sessionMatchesScope(session, scope, now);
}

export function currentProtectedCommit(): ProtectedCommit | undefined {
	return protectedGate.open ? protectedGate.commit : undefined;
}

// --- Bounded persistence ---------------------------------------------------
// One copied page per query key, in an installation/base/user/cache-schema
// namespace. Aggregate caps: 8 keys and 8 MiB per namespace, 24 h age. Every
// storage wait is bounded at 200 ms; a late or denied store degrades to the
// authorized network read and never blocks or paints anything.

const maxKeys = 8;
const maxBytes = 8 * 1024 * 1024;
const maxAgeMs = 24 * 60 * 60 * 1000;
const storageWaitMs = 200;
const dbName = 'boxset-restoration-v1';
const storeName = 'pages';

type StoredPage = {
	id: string;
	namespace: string;
	queryKey: unknown[];
	data: InfiniteData<LibraryPage, LibraryPageParam>;
	savedAt: number;
	lastUsed: number;
	bytes: number;
};

export function restorationNamespace(scope: LibraryQueryScope): string {
	return JSON.stringify([
		scope.installId,
		scope.base,
		scope.userId,
		scope.restoreEpoch,
		scope.permissionKey,
		scope.cacheSchema,
		scope.buildCompatibility
	]);
}

function recordId(namespace: string, queryKey: readonly unknown[]): string {
	return `${namespace}\n${JSON.stringify(queryKey)}`;
}

const encoder = new TextEncoder();

function byteSize(value: unknown): number {
	return encoder.encode(JSON.stringify(value)).length;
}

function openDb(): Promise<IDBDatabase> {
	return new Promise((resolvePromise, reject) => {
		const request = indexedDB.open(dbName, 1);
		request.onupgradeneeded = () => {
			const db = request.result;
			if (!db.objectStoreNames.contains(storeName))
				db.createObjectStore(storeName, { keyPath: 'id' });
		};
		request.onsuccess = () => {
			const db = request.result;
			db.onversionchange = () => db.close();
			resolvePromise(db);
		};
		request.onerror = () => reject(request.error ?? new Error('indexedDB open failed'));
		request.onblocked = () => reject(new Error('indexedDB open blocked'));
	});
}

async function withStorageWait<T>(
	work: () => Promise<T>,
	abort?: () => void
): Promise<T | undefined> {
	let timer: ReturnType<typeof setTimeout> | undefined;
	try {
		return await Promise.race([
			work(),
			new Promise<undefined>((resolvePromise) => {
				timer = setTimeout(() => {
					abort?.();
					resolvePromise(undefined);
				}, storageWaitMs);
			})
		]);
	} catch {
		return undefined;
	} finally {
		clearTimeout(timer);
	}
}

function txDone(tx: IDBTransaction): Promise<void> {
	return new Promise((resolvePromise, reject) => {
		tx.oncomplete = () => resolvePromise();
		tx.onerror = () => reject(tx.error ?? new Error('indexedDB transaction failed'));
		tx.onabort = () => reject(tx.error ?? new Error('indexedDB transaction aborted'));
	});
}

function requestResult<T>(request: IDBRequest<T>): Promise<T> {
	return new Promise((resolvePromise, reject) => {
		request.onsuccess = () => resolvePromise(request.result);
		request.onerror = () => reject(request.error ?? new Error('indexedDB request failed'));
	});
}

export type PersistInput = {
	commit: ProtectedCommit;
	session: Session;
	scope: LibraryQueryScope;
	query: LibraryQuery;
	data: InfiniteData<LibraryPage, LibraryPageParam>;
	index?: number;
	now?: number;
};

// Copies exactly one page (with its matching pageParam) from active query
// data and stores it atomically under the scope's namespace. Active data is
// never mutated; ineligible queries and invalid pages store nothing.
export async function persistLibraryPage(input: PersistInput): Promise<boolean> {
	const { commit, session, scope, query, data } = input;
	const now = input.now ?? Date.now();
	if (!canCommitProtected(commit, session, scope, now)) return false;
	const queryKey = libraryQueryKey(scope, query);
	if (!isPersistableLibraryQuery(queryKey, query)) return false;
	const copied = copyPersistableLibraryPage(data, input.index ?? 0, query);
	if (!copied) return false;
	const bytes = byteSize(copied);
	if (bytes > maxBytes) return false;
	const namespace = restorationNamespace(scope);
	const record: StoredPage = {
		id: recordId(namespace, queryKey),
		namespace,
		queryKey: [...queryKey],
		data: copied,
		savedAt: now,
		lastUsed: now,
		bytes
	};
	const stored = await withStorageWait(async () => {
		const db = await openDb();
		try {
			const tx = db.transaction(storeName, 'readwrite');
			const store = tx.objectStore(storeName);
			const all = (await requestResult(store.getAll())) as StoredPage[];
			const expired = all.filter((row) => now - row.savedAt > maxAgeMs);
			for (const row of expired) store.delete(row.id);
			const mine = all
				.filter((row) => row.namespace === namespace && now - row.savedAt <= maxAgeMs)
				.sort((a, b) => a.lastUsed - b.lastUsed);
			let count = mine.length;
			let total = mine.reduce((sum, row) => sum + row.bytes, 0);
			for (const row of mine) {
				if (row.id === record.id) {
					count--;
					total -= row.bytes;
					continue;
				}
				if (count < maxKeys && total + bytes <= maxBytes) break;
				store.delete(row.id);
				count--;
				total -= row.bytes;
			}
			store.put(record);
			await txDone(tx);
			return true;
		} finally {
			db.close();
		}
	});
	return stored === true && canCommitProtected(commit, session, scope, now);
}

export type RestoreInput = {
	commit: ProtectedCommit;
	session: Session;
	scope: LibraryQueryScope;
	query: LibraryQuery;
	now?: number;
};

// Reads the one copied page for this exact namespace and query key. The
// caller must re-run canCommitProtected with a fresh session immediately
// before committing the returned data; this read alone proves nothing.
export async function restoreLibraryPage(
	input: RestoreInput
): Promise<InfiniteData<LibraryPage, LibraryPageParam> | undefined> {
	const { commit, session, scope, query } = input;
	const now = input.now ?? Date.now();
	if (!canCommitProtected(commit, session, scope, now)) return undefined;
	const namespace = restorationNamespace(scope);
	const id = recordId(namespace, libraryQueryKey(scope, query));
	const record = await withStorageWait(async () => {
		const db = await openDb();
		try {
			const tx = db.transaction(storeName, 'readonly');
			const found = (await requestResult(tx.objectStore(storeName).get(id))) as
				StoredPage | undefined;
			await txDone(tx);
			return found;
		} finally {
			db.close();
		}
	});
	if (!record) return undefined;
	if (record.namespace !== namespace) return undefined;
	if (now - record.savedAt > maxAgeMs) {
		void clearRestorationRecord(record.id);
		return undefined;
	}
	if (JSON.stringify(record.queryKey) !== JSON.stringify(libraryQueryKey(scope, query))) {
		return undefined;
	}
	const data = record.data;
	if (!data || data.pages.length !== 1 || data.pageParams.length !== 1) return undefined;
	if (!validateLibraryPage(data.pages[0], query)) return undefined;
	return structuredClone(data);
}

// Clears one namespace (account/base/install change). Accepted mutations are
// never stored, so nothing durable is lost; the network read rebuilds state.
export async function clearRestorationNamespace(scope: LibraryQueryScope): Promise<void> {
	const namespace = restorationNamespace(scope);
	await withStorageWait(async () => {
		const db = await openDb();
		try {
			const tx = db.transaction(storeName, 'readwrite');
			const store = tx.objectStore(storeName);
			const all = (await requestResult(store.getAll())) as StoredPage[];
			for (const row of all) if (row.namespace === namespace) store.delete(row.id);
			await txDone(tx);
			return true;
		} finally {
			db.close();
		}
	});
}

async function clearRestorationRecord(id: string): Promise<void> {
	const db = await openDb().catch(() => undefined);
	if (!db) return;
	try {
		const tx = db.transaction(storeName, 'readwrite');
		tx.objectStore(storeName).delete(id);
		await txDone(tx);
	} catch {
		// An expired record that cannot be deleted is refused on read anyway.
	} finally {
		db.close();
	}
}

// --- Cross-tab invalidation ------------------------------------------------
// A message only ever closes the gate in the receiving tab; it can never
// open one. Each tab confirms its own session independently.

const channelName = 'boxset-restoration-invalidate';

export function announceProtectedInvalidation(): void {
	closeProtectedGate();
	try {
		const channel = new BroadcastChannel(channelName);
		channel.postMessage({ type: 'invalidate' });
		channel.close();
	} catch {
		// No BroadcastChannel: the storage/network paths still fence this tab.
	}
}

export function listenForProtectedInvalidation(): () => void {
	try {
		const channel = new BroadcastChannel(channelName);
		channel.onmessage = () => closeProtectedGate();
		return () => channel.close();
	} catch {
		return () => undefined;
	}
}
