<script lang="ts">
	import type { Outcome } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = { outcomes: Outcome[]; selectedIdentity?: string };

	let { outcomes, selectedIdentity = '' }: Props = $props();

	const stateText = (state: Outcome['state']): string =>
		state === 'delivered'
			? m.outcomes_delivered()
			: state === 'unknown'
				? m.outcomes_unknown()
				: m.outcomes_failed();
	const tone = (state: Outcome['state']): 'done' | 'fault' | 'neutral' =>
		state === 'delivered' ? 'done' : state === 'unknown' ? 'neutral' : 'fault';
</script>

{#if outcomes.length === 0}
	<Status>{m.outcomes_empty()}</Status>
{:else}
	<ul class="flex flex-col gap-4">
		{#each outcomes as outcome (outcome.identity + outcome.at)}
			<li
				class="rounded-board border border-rule bg-board p-4"
				class:outline-2={outcome.identity === selectedIdentity}
				class:outline-ink={outcome.identity === selectedIdentity}
			>
				<div class="flex flex-wrap items-start gap-3">
					<Status tone={tone(outcome.state)}>{stateText(outcome.state)}</Status>
					{#if outcome.destinationName}
						<p class="text-data text-ink">{outcome.destinationName}</p>
					{/if}
					<time class="ms-auto text-data text-ink-muted" datetime={outcome.at}>{outcome.at}</time>
				</div>
				<p class="mt-2 text-data text-ink-muted">
					{m.outcomes_counts({
						selected: outcome.selected,
						completed: outcome.completed,
						skipped: outcome.skipped,
						remaining: outcome.remaining
					})}
				</p>
				{#if outcome.correlationKnown}
					<p class="mt-1 flex flex-wrap gap-x-3 text-data text-ink-muted">
						{#if outcome.problemRef}
							<span>{m.outcomes_problem({ ref: outcome.problemRef })}</span>
						{/if}
						{#if outcome.reportRef}
							<span>{m.outcomes_report({ ref: outcome.reportRef })}</span>
						{/if}
						{#if outcome.artifactRef}
							<span>{m.outcomes_artifact({ ref: outcome.artifactRef })}</span>
						{/if}
					</p>
				{:else}
					<p class="mt-1 text-data text-ink-muted">{m.outcomes_correlation_unknown()}</p>
				{/if}
				{#if outcome.replacementAdded && !outcome.symptomClosed}
					<p class="mt-2 text-control text-ink">{m.outcomes_replacement_open()}</p>
				{/if}
				{#if outcome.duplicate}
					<p class="mt-1 text-data text-ink-muted">{m.outcomes_duplicate()}</p>
				{/if}
				<p class="mt-3">
					<a
						class="text-control text-ink underline"
						href={outcome.deepLink}
						aria-current={outcome.identity === selectedIdentity ? 'true' : undefined}
					>
						{m.outcomes_open_link()}
					</a>
					<span class="ms-2 text-data text-ink-muted">{m.outcomes_no_action()}</span>
				</p>
			</li>
		{/each}
	</ul>
{/if}
