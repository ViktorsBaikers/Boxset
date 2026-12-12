import { version } from '$app/env';
import { assets, immutable } from '$app/manifest';

// Public-shell worker: it caches public build assets only. API and every other
// request go straight to the network, never through a cache, so no protected
// byte can be restored before current authorization confirms. A navigation
// that cannot reach the network falls back to the cached public shell, which
// holds no protected data and confirms authorization through api.ts itself.
// The worker never skips waiting and never claims clients: an update waits
// until the page applies it, and a superseded generation is deleted only
// once no window client remains that could still load its lazy assets.

const PREFIX = 'boxset-assets-';
const CACHE = `${PREFIX}${version}`;

// Kit lists build assets and static files as app-relative paths; the
// production build is written under a placeholder base the server rewrites,
// so an entry may already carry the served base.
function assetUrl(entry: string): string {
	const clean = entry.startsWith('/') ? entry : `/${entry}`;
	const base = self.registration.scope;
	const scopePath = new URL(base).pathname;
	if (clean === scopePath || clean.startsWith(scopePath)) return clean;
	return `${scopePath.replace(/\/$/, '')}${clean}`;
}

const SHELL = assetUrl('/');

function isPublicAsset(url: URL): boolean {
	const scopePath = new URL(self.registration.scope).pathname;
	return url.origin === self.location.origin && url.pathname.startsWith(`${scopePath}_app/`);
}

self.addEventListener('install', (event) => {
	event.waitUntil(
		(async () => {
			const cache = await caches.open(CACHE);
			// A generation is complete or it is nothing: precache every public
			// asset plus the shell, and let any failure fail the install.
			await cache.addAll([...immutable, ...assets].map((entry) => assetUrl(entry.path)));
			const shell = await fetch(SHELL, { cache: 'no-cache' });
			if (!shell.ok) throw new Error(`public shell precache failed: ${shell.status}`);
			await cache.put(SHELL, shell);
		})()
	);
});

self.addEventListener('activate', (event) => {
	event.waitUntil(
		(async () => {
			// While any window client is open it may still navigate to a lazy
			// chunk of the superseded generation, so retain that generation.
			// Caches this worker does not own are never deleted.
			const clients = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
			if (clients.length > 0) return;
			const names = await caches.keys();
			await Promise.all(
				names
					.filter((name) => name.startsWith(PREFIX) && name !== CACHE)
					.map((name) => caches.delete(name))
			);
		})()
	);
});

self.addEventListener('message', (event) => {
	const data = (event as ExtendableMessageEvent).data as { type?: unknown } | undefined;
	if (data?.type === 'SKIP_WAITING') {
		void self.skipWaiting();
	}
});

self.addEventListener('fetch', (event) => {
	const { request } = event;
	if (request.method !== 'GET') return;
	const url = new URL(request.url);
	if (url.origin !== self.location.origin) return;
	if (url.pathname.endsWith('/service-worker.js')) return;

	if (isPublicAsset(url)) {
		event.respondWith(
			(async () => {
				const cache = await caches.open(CACHE);
				const hit = await cache.match(request);
				if (hit) return hit;
				const response = await fetch(request);
				if (response.ok) await cache.put(request, response.clone());
				return response;
			})()
		);
		return;
	}

	if (request.mode === 'navigate') {
		event.respondWith(
			(async () => {
				const cache = await caches.open(CACHE);
				try {
					const response = await fetch(request);
					// The shell is public and identical for every route.
					if (response.ok) await cache.put(SHELL, response.clone());
					return response;
				} catch {
					const shell = await cache.match(SHELL);
					if (shell) return shell;
					throw new Error('public shell unavailable offline');
				}
			})()
		);
	}
	// Everything else (API included) is left to the network uncached.
});
