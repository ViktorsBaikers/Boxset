import { resolve } from '$app/paths';

// Update lifecycle for the public-shell worker. Registration happens only in
// a secure context with service-worker support: a plain-HTTP remote origin
// simply runs without a worker and never claims worker warmth. A waiting
// worker prompts instead of taking over; applying it is the page's explicit
// choice, is refused while a mutation is pending, and the reload that
// follows waits until no mutation is pending.

export interface UpdateHooks {
	/** True while any mutation is pending; updates must not interrupt one. */
	hasPendingMutations: () => boolean;
	/** Test seam; defaults to reloading the document. */
	reload?: () => void;
}

export const updateWaiting = $state({ waiting: false });

let waitingWorker: ServiceWorker | null = null;
let hooks: UpdateHooks | null = null;
let applying = false;
let reloaded = false;

function secureWorkerAvailable(): boolean {
	return (
		typeof navigator !== 'undefined' &&
		'serviceWorker' in navigator &&
		typeof window !== 'undefined' &&
		window.isSecureContext
	);
}

/** A prompt exists only for a waiting worker beside a live controller. */
export function shouldPromptUpdate(waiting: boolean, hasController: boolean): boolean {
	return waiting && hasController;
}

export async function watchForUpdates(updateHooks: UpdateHooks): Promise<void> {
	hooks = updateHooks;
	applying = false;
	reloaded = false;
	waitingWorker = null;
	updateWaiting.waiting = false;
	if (!secureWorkerAvailable()) return;
	const base = resolve('/').replace(/\/$/, '');
	const scope = `${base}/`;
	let registration: ServiceWorkerRegistration;
	try {
		registration = await navigator.serviceWorker.register(`${scope}service-worker.js`, {
			scope
		});
	} catch {
		return;
	}
	const note = () => {
		waitingWorker = registration.waiting;
		updateWaiting.waiting = shouldPromptUpdate(
			registration.waiting !== null,
			navigator.serviceWorker.controller !== null
		);
	};
	note();
	registration.addEventListener('updatefound', () => {
		const installing = registration.installing;
		if (!installing) return;
		installing.addEventListener('statechange', () => {
			if (installing.state === 'installed') note();
		});
	});
	navigator.serviceWorker.addEventListener('controllerchange', () => {
		if (!applying || reloaded) return;
		reloadWhenIdle();
	});
}

function reloadWhenIdle() {
	if (hooks?.hasPendingMutations()) {
		setTimeout(reloadWhenIdle, 250);
		return;
	}
	if (reloaded) return;
	reloaded = true;
	applying = false;
	(hooks?.reload ?? (() => location.reload()))();
}

/** Ask the waiting worker to take over. False when refused (nothing waiting
 * or a mutation is pending); the prompt then stays for a later moment. */
export function applyUpdate(): boolean {
	if (!waitingWorker || hooks?.hasPendingMutations()) return false;
	applying = true;
	waitingWorker.postMessage({ type: 'SKIP_WAITING' });
	return true;
}
