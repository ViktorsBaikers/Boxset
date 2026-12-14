// The secure-context contract in the browser: HTTP shows the HTTPS reason
// and reverse-proxy guidance and never a prompt; a denied or unsupported
// browser is named; a subscription is claimed only after the browser
// grants permission, subscribes, and the save resolves.
import { afterEach, expect, test, vi, type Mock } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import PushNotifications from './push.svelte';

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

function fakeServiceWorker(getSubscription: () => Promise<unknown>): {
	subscribe: Mock<(options: PushSubscriptionOptionsInit) => Promise<PushSubscription>>;
} {
	const subscribe = vi.fn(async (options: PushSubscriptionOptionsInit) => {
		if (options.applicationServerKey == null) throw new Error('missing applicationServerKey');
		return {
			toJSON: () => SUBSCRIPTION
		} as unknown as PushSubscription;
	});
	const registration = {
		pushManager: { subscribe, getSubscription }
	};
	shadow(navigator, 'serviceWorker', {
		getRegistration: vi.fn(async () => registration),
		register: vi.fn(async () => registration)
	});
	return { subscribe };
}

const originalServiceWorker = navigator.serviceWorker;
const originalPushManager = window.PushManager;
const originalPermission = Notification.permission;

afterEach(async () => {
	await cleanup();
	vi.restoreAllMocks();
	shadow(navigator, 'serviceWorker', originalServiceWorker);
	shadow(window, 'PushManager', originalPushManager);
	shadow(Notification, 'permission', originalPermission);
	shadow(window, 'isSecureContext', true);
});

test('plain HTTP names the HTTPS requirement and shows no prompt', async () => {
	shadow(window, 'isSecureContext', false);
	const requestPermission = vi.spyOn(Notification, 'requestPermission');
	await render(PushNotifications, { props: { vapidPublicKey: KEY, saveSubscription: vi.fn() } });
	await expect.element(page.getByText(/Browser notifications need HTTPS/)).toBeVisible();
	await expect.element(page.getByText(/reverse proxy that terminates HTTPS/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
	expect(requestPermission).not.toHaveBeenCalled();
});

test('a secure context without push setup says so and offers nothing', async () => {
	shadow(Notification, 'permission', 'default');
	await render(PushNotifications, { props: { vapidPublicKey: null } });
	await expect
		.element(page.getByText('Browser notifications are not set up on this Boxset yet.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
});

test('denied permission is explicit and offers no subscribe', async () => {
	shadow(Notification, 'permission', 'denied');
	await render(PushNotifications, {
		props: { vapidPublicKey: KEY, saveSubscription: vi.fn() }
	});
	await expect.element(page.getByText(/Notification permission is denied/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
});

test('unsupported push manager is named, never prompted', async () => {
	shadow(window, 'PushManager', undefined);
	await render(PushNotifications, {
		props: { vapidPublicKey: KEY, saveSubscription: vi.fn() }
	});
	await expect
		.element(page.getByText(/does not offer the service worker or push support/))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Enable browser notifications' }).query()).toBeNull();
});

test('granted permission subscribes and only the resolved save claims success', async () => {
	shadow(Notification, 'permission', 'default');
	vi.spyOn(Notification, 'requestPermission').mockResolvedValue('granted');
	const { subscribe } = fakeServiceWorker(async () => null);
	const saveSubscription = vi.fn(async () => undefined);
	await render(PushNotifications, { props: { vapidPublicKey: KEY, saveSubscription } });
	await userEvent.click(page.getByRole('button', { name: 'Enable browser notifications' }));
	await expect
		.element(page.getByText('Browser notifications are on for this browser.'))
		.toBeVisible();
	expect(subscribe).toHaveBeenCalledWith(
		expect.objectContaining({ userVisibleOnly: true, applicationServerKey: expect.any(Uint8Array) })
	);
	expect(saveSubscription).toHaveBeenCalledWith(SUBSCRIPTION);
});

test('a save that fails leaves no success claim', async () => {
	shadow(Notification, 'permission', 'default');
	vi.spyOn(Notification, 'requestPermission').mockResolvedValue('granted');
	fakeServiceWorker(async () => null);
	const saveSubscription = vi.fn(async () => {
		throw new Error('unavailable');
	});
	await render(PushNotifications, { props: { vapidPublicKey: KEY, saveSubscription } });
	await userEvent.click(page.getByRole('button', { name: 'Enable browser notifications' }));
	await expect.element(page.getByText(/could not enable browser notifications/)).toBeVisible();
	expect(page.getByText('Browser notifications are on for this browser.').query()).toBeNull();
});

test('permission refused at prompt subscribes nothing', async () => {
	shadow(Notification, 'permission', 'default');
	vi.spyOn(Notification, 'requestPermission').mockResolvedValue('denied');
	const { subscribe } = fakeServiceWorker(async () => null);
	const saveSubscription = vi.fn(async () => undefined);
	await render(PushNotifications, { props: { vapidPublicKey: KEY, saveSubscription } });
	await userEvent.click(page.getByRole('button', { name: 'Enable browser notifications' }));
	await expect.element(page.getByText(/did not grant notification permission/)).toBeVisible();
	expect(subscribe).not.toHaveBeenCalled();
	expect(saveSubscription).not.toHaveBeenCalled();
});
