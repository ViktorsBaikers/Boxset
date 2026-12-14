<script lang="ts">
	import type { AssignmentOutcome } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		outcomes = [],
		loading = false,
		denied = false,
		failed = false,
		onretry = undefined
	}: {
		outcomes?: AssignmentOutcome[];
		loading?: boolean;
		denied?: boolean;
		failed?: boolean;
		onretry?: () => void;
	} = $props();

	// Review never implies assigned: only the assigned state, and a receipt
	// minted by the recorded file row, may be shown as assigned.
	const headline = $derived.by(() => {
		if (denied) return m.version_assignment_denied();
		if (failed) return m.version_assignment_error();
		return m.version_assignment_title();
	});
	const fault = $derived(denied || failed);
</script>

<section aria-labelledby="version-assignment-heading" class="flex flex-col gap-2">
	<h3 id="version-assignment-heading" class="text-label text-ink">
		{m.version_assignment_title()}
	</h3>
	{#if loading}
		<Status>{m.version_assignment_loading()}</Status>
	{:else if fault}
		<Status tone="fault">{headline}</Status>
		{#if failed && onretry}
			<Button variant="ghost" onclick={onretry}>{m.search_retry()}</Button>
		{/if}
	{:else}
		<ul class="flex flex-col gap-1">
			{#each outcomes as outcome (outcome.slotId + ':' + (outcome.relativePath ?? ''))}
				<li class="flex flex-col gap-1">
					<Status tone={outcome.state === 'assigned' ? undefined : 'fault'}>
						{outcome.state === 'assigned'
							? m.version_assignment_assigned()
							: outcome.state === 'ambiguous'
								? m.version_assignment_ambiguous()
								: outcome.state === 'unsupported'
									? m.version_assignment_unsupported()
									: m.version_assignment_blocked()}
					</Status>
					{#if outcome.relativePath}
						<p class="text-control text-ink">{outcome.relativePath}</p>
					{/if}
					{#if outcome.state === 'assigned' && outcome.receipt}
						<p class="text-caption text-ink-muted">
							{m.version_assignment_receipt({ receipt: outcome.receipt })}
						</p>
					{:else if outcome.reason}
						<p class="text-caption text-ink-muted">{outcome.reason}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
