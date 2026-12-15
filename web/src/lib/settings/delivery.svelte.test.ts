// The Settings HTTPS gate: even a trustworthy loopback HTTP origin is
// HTTP, so no installation or push affordance may appear there and the
// push component must never mount. On HTTPS the same component delegates
// to the real registration flow, and without server push setup it names
// the structured unavailable reason instead of offering anything.
import { afterEach, expect, test, vi, type Mock } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Delivery from './delivery.svelte';

const KEY =
	'BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';
const SUBSCRIPTION: PushSubscriptionJSON = {
	endpoint: 'https://push.example.com/send/abc123',
	expirationTime: null,
	keys: { p256dh: 'AA', auth: 'BB' }
};

function shadow(target: object, key: string, value: unknown): void {
	Object.defineProperty(target, key, { value, configurable: true, writable: true });
}

function fakeServiceWorker(): {
	subscribe: Mock<(options: PushSubscriptionOptionsInit) => Promise<PushSubscription>>;
} {
	const subscribe = vi.fn(async (options: PushSubscriptionOptionsInit) => {
		if (options.applicationServerKey == null) throw new Error('missing applicationServerKey');
		return {
			toJSON: () => SUBSCRIPTION
		} as unknown as PushSubscription;
	});
	const registration = {
		pushManager: { subscribe, getSubscription: vi.fn(async () => null) }
	};
	shadow(navigator, 'serviceWorker', {
		getRegistration: vi.fn(async () => registration),
		register: vi.fn(async () => registration)
	});
	return { subscribe };
}

const originalServiceWorker = navigator.serviceWorker;
const originalPermission = Notification.permission;

afterEach(async () => {
	await cleanup();
	vi.restoreAllMocks();
	shadow(navigator, 'serviceWorker', originalServiceWorker);
	shadow(Notification, 'permission', originalPermission);
	shadow(window, 'isSecureContext', true);
});

test('HTTP loopback shows the HTTPS reason and guide, and never prompts', async () => {
	// Loopback HTTP is a secure context, which is exactly the trap: the
	// scheme alone must gate the affordance off.
	shadow(window, 'isSecureContext', true);
	shadow(Notification, 'permission', 'default');
	const requestPermission = vi.spyOn(Notification, 'requestPermission');
	const { subscribe } = fakeServiceWorker();
	const saveSubscription = vi.fn(async () => undefined);
	await render(Delivery, {
		props: { protocol: 'http:', vapidPublicKey: KEY, saveSubscription }
	});
	await expect
		.element(
			page.getByText(
				/Browser notifications and installation need HTTPS\. This page was opened over HTTP/
			)
		)
		.toBeVisible();
	await expect.element(page.getByText(/reverse proxy that terminates HTTPS/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
	expect(requestPermission).not.toHaveBeenCalled();
	expect(subscribe).not.toHaveBeenCalled();
	expect(saveSubscription).not.toHaveBeenCalled();
});

test('HTTPS without push setup names the unavailable reason and offers nothing', async () => {
	shadow(window, 'isSecureContext', true);
	shadow(Notification, 'permission', 'default');
	await render(Delivery, { props: { protocol: 'https:', vapidPublicKey: null } });
	await expect
		.element(page.getByText('Browser notifications are not set up on this Boxset yet.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
});

test('HTTPS with setup registers through the real push flow', async () => {
	shadow(window, 'isSecureContext', true);
	shadow(Notification, 'permission', 'default');
	vi.spyOn(Notification, 'requestPermission').mockResolvedValue('granted');
	const { subscribe } = fakeServiceWorker();
	const saveSubscription = vi.fn(async () => undefined);
	await render(Delivery, {
		props: { protocol: 'https:', vapidPublicKey: KEY, saveSubscription }
	});
	await userEvent.click(page.getByRole('button', { name: 'Enable browser notifications' }));
	await expect
		.element(page.getByText('Browser notifications are on for this browser.'))
		.toBeVisible();
	expect(subscribe).toHaveBeenCalledWith(
		expect.objectContaining({ userVisibleOnly: true, applicationServerKey: expect.any(Uint8Array) })
	);
	expect(saveSubscription).toHaveBeenCalledWith(SUBSCRIPTION);
});
