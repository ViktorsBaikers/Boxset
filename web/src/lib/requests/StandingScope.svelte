<script lang="ts">
	import type { Request } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let { request }: { request: Request } = $props();

	// The demand a stored scope honestly names: one exact episode, a
	// whole selected season, or the whole title. Mirrors the backend
	// standing projection in internal/requests/standing.go.
	const demandLine = $derived.by(() => {
		if (request.episode !== undefined)
			return m.request_standing_episode({
				season: request.season ?? 0,
				episode: request.episode
			});
		if (request.season !== undefined) return m.request_standing_season({ season: request.season });
		return m.request_standing_title();
	});
	const awaiting = $derived(request.reason === 'awaiting_admin_review');
</script>

<span class="flex flex-col gap-1">
	<span class="text-body text-ink">{demandLine}</span>
	{#if awaiting}
		<span class="text-data text-ink-muted">{m.request_standing_no_action()}</span>
	{:else}
		<span class="text-data text-ink-muted">{m.request_standing_unknown()}</span>
	{/if}
</span>
