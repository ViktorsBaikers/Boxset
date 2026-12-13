<script lang="ts">
	import type { Request } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let { request }: { request: Request } = $props();

	// Truthful private state: "available" appears only when the
	// backend verified a compatible publication for this member's
	// own need. The marker differs per state so meaning never rides
	// on colour alone.
	const state = $derived(request.fulfillment ?? request.status);
	const line = $derived.by(() => {
		switch (state) {
			case 'available':
				return { mark: '✓', text: m.request_fulfillment_available() };
			case 'approved':
				return { mark: '●', text: m.request_fulfillment_approved() };
			case 'denied':
				return { mark: '✕', text: m.request_status_denied() };
			case 'awaiting_approval':
				return { mark: '◐', text: m.request_status_awaiting() };
			default:
				return { mark: '○', text: m.request_status_requested() };
		}
	});
</script>

<span class="flex items-center gap-2" role="status">
	<span aria-hidden="true" class="text-data text-ink-muted">{line.mark}</span>
	<span class="text-body text-ink">{line.text}</span>
</span>
