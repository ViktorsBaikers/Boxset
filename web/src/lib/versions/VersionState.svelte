<script lang="ts">
	import type { VersionState } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		state = undefined,
		loading = false,
		denied = false,
		failed = false,
		onretry = undefined
	}: {
		state?: VersionState;
		loading?: boolean;
		denied?: boolean;
		failed?: boolean;
		onretry?: () => void;
	} = $props();

	const statusText = $derived.by(() => {
		if (denied) return m.version_state_denied();
		if (failed) return m.version_state_error();
		if (!state) return m.version_state_status_unknown();
		switch (state.status) {
			case 'satisfied':
				return m.version_state_status_satisfied();
			case 'wanted':
				return m.version_state_status_wanted();
			case 'partial':
				return m.version_state_status_partial();
			case 'unmonitored':
				return m.version_state_status_unmonitored();
			case 'restricted':
				return m.version_state_status_restricted();
			case 'empty':
				return m.version_state_status_empty();
			case 'grabbing':
				return m.version_state_status_grabbing();
			case 'upgrade':
				return m.version_state_status_upgrade();
			case 'unaired':
				return m.version_state_status_unaired();
			default:
				return m.version_state_status_unknown();
		}
	});
	const fault = $derived(
		denied || failed || (state !== undefined && state.status === 'restricted')
	);
	const allowed = $derived(state?.restrictions?.allowed ?? []);
</script>

<section aria-labelledby="version-state-heading" class="flex flex-col gap-2">
	<h3 id="version-state-heading" class="text-label text-ink">
		{m.version_state_title()}
	</h3>
	{#if loading}
		<Status>{m.version_state_loading()}</Status>
	{:else}
		<Status tone={fault ? 'fault' : undefined}>{statusText}</Status>
		{#if state}
			<p class="text-control text-ink">
				{m.version_state_counts({
					onDisk: state.onDisk,
					missing: state.missing,
					files: state.files
				})}
			</p>
			{#if allowed.length > 0}
				<p class="text-control text-ink-muted">
					{m.version_state_restrictions({ indexers: allowed.join(', ') })}
				</p>
			{/if}
		{/if}
		{#if failed && onretry}
			<Button variant="ghost" onclick={onretry}>{m.search_retry()}</Button>
		{/if}
	{/if}
</section>
