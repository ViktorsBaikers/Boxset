<script lang="ts">
	import PushNotifications from '../connections/push.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		/** VAPID public key from the server, or null when push is not set up. */
		vapidPublicKey?: string | null;
		/** Persists one browser subscription server-side; absent means push is not wired. */
		saveSubscription?: (subscription: PushSubscriptionJSON) => Promise<void>;
		/** Page scheme override for tests; defaults to the live page protocol. */
		protocol?: string;
	};

	let { vapidPublicKey = null, saveSubscription, protocol }: Props = $props();

	// Installation and push affordances exist only on a real HTTPS origin.
	// A trustworthy loopback HTTP origin is still HTTP, so the protocol —
	// not the secure-context flag alone — decides, and the push component
	// is never mounted (so it can never prompt) on HTTP.
	const scheme = $derived(
		protocol ?? (typeof window !== 'undefined' ? window.location.protocol : '')
	);
</script>

{#if scheme !== 'https:'}
	<section class="flex flex-col gap-4" data-delivery-reason="https_required">
		<h2 class="text-title text-ink">{m.push_title()}</h2>
		<Status tone="fault">{m.delivery_https_required()}</Status>
		<p class="text-control text-ink-muted">{m.delivery_https_guide()}</p>
	</section>
{:else}
	<PushNotifications {vapidPublicKey} {saveSubscription} />
{/if}
