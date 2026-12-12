// The update contract: a waiting worker prompts without taking over, applying
// it is refused while a mutation is pending, the reload that follows happens
// once, and a plain-HTTP origin registers nothing at all.
import { afterEach, expect, test, vi, type Mock } from 'vitest';
import { applyUpdate, shouldPromptUpdate, updateWaiting, watchForUpdates } from './updates.svelte';

interface FakeWorker {
	state: string;
	postMessage: Mock<(message: { type: string }) => void>;
	addEventListener: (type: string, listener: () => void) => void;
	fireStateChange: () => void;
}

function fakeWorker(): FakeWorker {
	const listeners = new Map<string, Array<() => void>>();
	return {
		state: 'installed',
		postMessage: vi.fn(),
		addEventListener: (type, listener) => {
			listeners.set(type, [...(listeners.get(type) ?? []), listener]);
		},
		fireStateChange: () => {
			for (const listener of listeners.get('statechange') ?? []) listener();
		}
	};
}

interface FakeRegistration {
	waiting: FakeWorker | null;
	installing: FakeWorker | null;
	addEventListener: (type: string, listener: () => void) => void;
	fireUpdateFound: () => void;
}

function fakeRegistration(waiting: FakeWorker | null): FakeRegistration {
	const listeners = new Map<string, Array<() => void>>();
	return {
		waiting,
		installing: null,
		addEventListener: (type, listener) => {
			listeners.set(type, [...(listeners.get(type) ?? []), listener]);
		},
		fireUpdateFound: () => {
			for (const listener of listeners.get('updatefound') ?? []) listener();
		}
	};
}

interface FakeServiceWorkers {
	register: Mock<(scriptURL: string, options?: { scope: string }) => Promise<FakeRegistration>>;
	controller: FakeWorker | null;
	fireControllerChange: () => void;
}

function installFakeServiceWorkers(
	registration: FakeRegistration,
	hasController: boolean
): FakeServiceWorkers {
	const listeners = new Map<string, Array<() => void>>();
	const fake: FakeServiceWorkers = {
		register: vi.fn(async () => registration),
		controller: hasController ? fakeWorker() : null,
		fireControllerChange: () => {
			for (const listener of listeners.get('controllerchange') ?? []) listener();
		}
	};
	Object.defineProperty(navigator, 'serviceWorker', {
		configurable: true,
		value: {
			register: fake.register,
			get controller() {
				return fake.controller;
			},
			addEventListener: (type: string, listener: () => void) => {
				listeners.set(type, [...(listeners.get(type) ?? []), listener]);
			}
		}
	});
	Object.defineProperty(window, 'isSecureContext', { configurable: true, value: true });
	return fake;
}

afterEach(() => {
	vi.restoreAllMocks();
});

test('only a waiting worker beside a controller prompts', () => {
	expect(shouldPromptUpdate(true, true)).toBe(true);
	expect(shouldPromptUpdate(true, false)).toBe(false);
	expect(shouldPromptUpdate(false, true)).toBe(false);
});

test('a waiting update prompts and apply is refused while a mutation is pending', async () => {
	const waiting = fakeWorker();
	const registration = fakeRegistration(waiting);
	const fake = installFakeServiceWorkers(registration, true);
	const reload = vi.fn();

	await watchForUpdates({ hasPendingMutations: () => true, reload });
	expect(fake.register).toHaveBeenCalledOnce();
	expect(updateWaiting.waiting).toBe(true);
	expect(waiting.postMessage).not.toHaveBeenCalled();

	expect(applyUpdate()).toBe(false);
	expect(waiting.postMessage).not.toHaveBeenCalled();
	expect(reload).not.toHaveBeenCalled();
});

test('apply posts SKIP_WAITING and the takeover reloads exactly once', async () => {
	const waiting = fakeWorker();
	const registration = fakeRegistration(waiting);
	const fake = installFakeServiceWorkers(registration, true);
	const reload = vi.fn();

	await watchForUpdates({ hasPendingMutations: () => false, reload });
	expect(applyUpdate()).toBe(true);
	expect(waiting.postMessage).toHaveBeenCalledWith({ type: 'SKIP_WAITING' });

	fake.fireControllerChange();
	fake.fireControllerChange();
	expect(reload).toHaveBeenCalledOnce();
});

test('a first install with no controller never prompts', async () => {
	const registration = fakeRegistration(null);
	installFakeServiceWorkers(registration, false);

	await watchForUpdates({ hasPendingMutations: () => false, reload: vi.fn() });
	expect(updateWaiting.waiting).toBe(false);
	expect(applyUpdate()).toBe(false);
});

test('an installing worker prompts only once installed beside a controller', async () => {
	const registration = fakeRegistration(null);
	const installing = fakeWorker();
	registration.installing = installing;
	installFakeServiceWorkers(registration, true);

	await watchForUpdates({ hasPendingMutations: () => false, reload: vi.fn() });
	expect(updateWaiting.waiting).toBe(false);

	registration.waiting = fakeWorker();
	registration.fireUpdateFound();
	installing.fireStateChange();
	expect(updateWaiting.waiting).toBe(true);
});

test('a plain-HTTP origin registers nothing', async () => {
	installFakeServiceWorkers(fakeRegistration(fakeWorker()), true);
	Object.defineProperty(window, 'isSecureContext', { configurable: true, value: false });

	await watchForUpdates({ hasPendingMutations: () => false, reload: vi.fn() });
	expect(updateWaiting.waiting).toBe(false);
});
