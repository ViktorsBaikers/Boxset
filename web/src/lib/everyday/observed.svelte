<script lang="ts">
	import { onMount } from 'svelte';
	import { ApiError, activityObserved, type EverydayObservedRow } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Newly observed client items and their tracked counterparts,
	// labelled by the producer's own state only. An unresolved row
	// stays here for review: this surface runs no matcher, admission
	// or import, and observing an item grants no title or assignment.
	type LoadState = 'loading' | 'ready' | 'denied' | 'error';
	let loadState = $state<LoadState>('loading');
	let rows = $state<EverydayObservedRow[]>([]);

	async function load() {
		loadState = 'loading';
		try {
			const page = await activityObserved(0, 50, 0, 50);
			rows = [...(page.items ?? []), ...(page.review ?? [])];
			loadState = 'ready';
		} catch (error) {
			loadState = error instanceof ApiError && error.status === 403 ? 'denied' : 'error';
		}
	}

	onMount(() => void load());

	function stateLabel(row: EverydayObservedRow): string {
		switch (row.observedState) {
			case 'newly_observed':
				return m.observed_state_newly_observed();
			case 'matching':
				return m.observed_state_matching();
			case 'importing':
				return m.observed_state_importing();
			case 'unresolved_review':
				return m.observed_state_unresolved_review();
			case 'inaccessible':
				return m.observed_state_inaccessible();
			case 'historical_unknown':
				return m.observed_state_historical_unknown();
			case 'complete':
				return m.observed_state_complete();
			case 'ignored':
				return m.observed_state_ignored();
			default:
				return m.observed_state_other({ state: row.observedState });
		}
	}

	function tone(row: EverydayObservedRow): 'neutral' | 'fault' | 'done' {
		if (row.review || row.observedState === 'unresolved_review') return 'fault';
		if (row.observedState === 'complete') return 'done';
		return 'neutral';
	}

	function needsReview(row: EverydayObservedRow): boolean {
		return (
			row.review ||
			row.observedState === 'unresolved_review' ||
			row.observedState === 'historical_unknown'
		);
	}
</script>

<section aria-labelledby="observed-title">
	<h2 id="observed-title">{m.observed_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.observed_loading()}</p>
	{:else if loadState === 'denied'}
		<Status tone="fault">{m.observed_denied()}</Status>
	{:else if loadState === 'error'}
		<Status tone="fault">{m.observed_error()}</Status>
		<Button variant="ghost" onclick={() => void load()}>{m.recovery_retry()}</Button>
	{:else if rows.length === 0}
		<Status>{m.observed_none()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (`${row.kind}:${row.clientId}:${row.itemId}:${row.id ?? ''}`)}
				<li class="rounded-control border border-rule bg-board p-3">
					<p class="text-control">{row.name ?? row.itemId}</p>
					<p class="text-data text-ink-muted">{row.clientId} · {row.itemId}</p>
					<Status tone={tone(row)}>{stateLabel(row)}</Status>
					{#if row.reason}
						<p class="text-data text-ink-muted">{row.reason}</p>
					{/if}
					{#if needsReview(row)}
						<p>{m.observed_needs_review()}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
