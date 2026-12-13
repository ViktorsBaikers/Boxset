<script lang="ts">
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Scoped cancellation review: the member confirms cancelling only
	// their own place in the request. No success is shown here; the
	// owner refetches the request and renders the durable state.
	let {
		pending = false,
		failed = false,
		oncancel
	}: { pending?: boolean; failed?: boolean; oncancel: () => void } = $props();
</script>

<section class="flex flex-col gap-3" aria-label={m.request_cancel_title()}>
	<span class="text-title">{m.request_cancel_title()}</span>
	<p class="text-body text-ink-muted">{m.request_cancel_help()}</p>
	{#if failed}
		<Status tone="fault">{m.request_cancel_failed()}</Status>
	{/if}
	<span class="flex gap-2">
		<Button onclick={() => oncancel()} disabled={pending}>
			{pending ? m.request_cancel_pending() : m.request_cancel_action()}
		</Button>
	</span>
</section>
