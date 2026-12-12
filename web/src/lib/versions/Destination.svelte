<script lang="ts">
	import type { DestinationBinding } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		binding = undefined,
		loading = false,
		denied = false,
		failed = false,
		onretry = undefined
	}: {
		binding?: DestinationBinding;
		loading?: boolean;
		denied?: boolean;
		failed?: boolean;
		onretry?: () => void;
	} = $props();

	const stateText = $derived.by(() => {
		if (denied) return m.version_destination_denied();
		if (failed) return m.version_destination_error();
		if (!binding) return m.version_destination_unknown();
		if (binding.state === 'resolved') return m.version_destination_resolved();
		if (binding.state === 'unavailable') return m.version_destination_unavailable();
		if (binding.state === 'changed') return m.version_destination_changed();
		if (binding.reason === 'destination_collision') return m.version_destination_collision();
		return m.version_destination_unknown();
	});
	const fault = $derived(
		denied || failed || (binding !== undefined && binding.state !== 'resolved')
	);
</script>

<section aria-labelledby="version-destination-heading" class="flex flex-col gap-2">
	<h3 id="version-destination-heading" class="text-label text-ink">
		{m.version_destination_title()}
	</h3>
	{#if loading}
		<Status>{m.version_destination_loading()}</Status>
	{:else}
		<Status tone={fault ? 'fault' : undefined}>{stateText}</Status>
		{#if binding?.rootId}
			<p class="text-control text-ink">
				{binding.rootId} · {binding.titleRelativeFolder}
			</p>
		{/if}
		{#if failed && onretry}
			<Button variant="ghost" onclick={onretry}>{m.search_retry()}</Button>
		{/if}
	{/if}
</section>
