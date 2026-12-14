<script lang="ts">
	import { resolve } from '$app/paths';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		/** VAPID public key from the server, or null when push is not set up. */
		vapidPublicKey: string | null;
		/** Persists one browser subscription server-side; absent means push is not wired. */
		saveSubscription?: (subscription: PushSubscriptionJSON) => Promise<void>;
	};

	let { vapidPublicKey, saveSubscription }: Props = $props();

	// Push exists only in a secure context. These are read once: the page
	// origin does not change under a live view, and permission is the one
	// fact a click can change (tracked in `permission` below).
	const secure = typeof window !== 'undefined' && window.isSecureContext === true;
	const supported =
		secure &&
		typeof navigator !== 'undefined' &&
		'serviceWorker' in navigator &&
		typeof window !== 'undefined' &&
		window.PushManager != null &&
		typeof Notification !== 'undefined';

	let permission = $state<NotificationPermission>(supported ? Notification.permission : 'default');
	let subscribed = $state(false);
	let busy = $state(false);
	let outcome = $state('');

	const ready = $derived(supported && vapidPublicKey !== null && saveSubscription !== undefined);

	$effect(() => {
		if (!supported) return;
		void (async () => {
			try {
				const registration = await navigator.serviceWorker.getRegistration();
				subscribed = (await registration?.pushManager.getSubscription()) != null;
			} catch {
				// An existing subscription is a fact to read, never to invent.
				subscribed = false;
			}
		})();
	});

	function applicationServerKey(encoded: string): Uint8Array<ArrayBuffer> {
		const raw = window.atob(encoded.replace(/-/g, '+').replace(/_/g, '/'));
		const bytes = new Uint8Array(new ArrayBuffer(raw.length));
		for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
		return bytes;
	}

	async function enable() {
		if (!ready || vapidPublicKey === null || saveSubscription === undefined) return;
		busy = true;
		outcome = '';
		try {
			permission = await Notification.requestPermission();
			if (permission !== 'granted') {
				outcome = m.push_permission_unavailable();
				return;
			}
			const base = resolve('/').replace(/\/$/, '');
			const scope = `${base}/`;
			const registration =
				(await navigator.serviceWorker.getRegistration()) ??
				(await navigator.serviceWorker.register(`${scope}service-worker.js`, { scope }));
			const subscription = await registration.pushManager.subscribe({
				userVisibleOnly: true,
				applicationServerKey: applicationServerKey(vapidPublicKey)
			});
			await saveSubscription(subscription.toJSON());
			subscribed = true;
		} catch {
			outcome = m.push_failed();
		} finally {
			busy = false;
		}
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.push_title()}</h2>
	{#if !secure}
		<Status tone="fault">{m.push_https_required()}</Status>
		<p class="text-control text-ink-muted">{m.push_https_guide()}</p>
	{:else if !supported}
		<Status tone="fault">{m.push_unsupported()}</Status>
	{:else if subscribed}
		<Status tone="done">{m.push_subscribed()}</Status>
	{:else if permission === 'denied'}
		<Status tone="fault">{m.push_denied()}</Status>
	{:else if !ready}
		<Status tone="fault">{m.push_unavailable()}</Status>
	{:else}
		<div>
			<Button variant="primary" disabled={busy} onclick={enable}>{m.push_enable()}</Button>
		</div>
	{/if}
	{#if outcome}
		<Status tone="fault">{outcome}</Status>
	{/if}
</section>
