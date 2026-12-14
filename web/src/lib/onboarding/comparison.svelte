<script lang="ts">
	import Status from '../ui/Status.svelte';
	import Button from '../ui/Button.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Current-versus-proposed recipe comparison over one captured sample.
	// This step only renders a capture the producer already made: both
	// sides were decided from the identical candidates, order, time and
	// scope, so nothing here fetches, samples, clocks or saves. A failed
	// comparison is whole — no row is shown, so no half result can be
	// used — and discarding only drops this local copy. Until the
	// producer supplies a capture the comparison reads unavailable,
	// never as a pass with no changes.
	export type ComparisonSide = {
		selected: boolean;
		reason: string;
		state?: 'known' | 'unknown' | 'untested';
	};
	export type ComparisonRow = {
		ref: string;
		current: ComparisonSide;
		proposed: ComparisonSide;
	};
	export type CapturedComparison = {
		capturedAt: string;
		scope: string;
		rows: ComparisonRow[];
		failed?: boolean;
	};

	type Props = {
		result?: CapturedComparison | null;
	};

	let { result }: Props = $props();
	let discarded = $state(false);
	const shown = $derived(discarded ? null : (result ?? null));

	function sideText(side: ComparisonSide): string {
		if (side.state === 'unknown') return m.onboarding_comparison_unknown();
		if (side.state === 'untested') return m.onboarding_comparison_untested();
		return side.selected
			? m.onboarding_comparison_selected()
			: m.onboarding_comparison_not_selected();
	}

	function changed(row: ComparisonRow): boolean {
		return (
			row.current.selected !== row.proposed.selected ||
			row.current.state !== row.proposed.state ||
			row.current.reason !== row.proposed.reason
		);
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-comparison-title">
	<h2 id="onboarding-comparison-title" class="text-control">
		{m.onboarding_comparison_title()}
	</h2>
	{#if shown?.failed}
		<Status tone="fault">{m.onboarding_comparison_failed()}</Status>
	{:else if shown}
		<p class="text-ink-muted">
			{m.onboarding_comparison_captured({ at: shown.capturedAt, scope: shown.scope })}
		</p>
		<ul class="flex flex-col gap-2">
			{#each shown.rows as row (row.ref)}
				<li class="rounded-board border border-rule bg-board p-3">
					<div class="flex flex-wrap items-end gap-3">
						<span class="text-control">{row.ref}</span>
						<span class="text-data text-ink-muted">
							{changed(row)
								? m.onboarding_comparison_changed()
								: m.onboarding_comparison_unchanged()}
						</span>
					</div>
					<p class="mt-1 text-body">
						<span class="text-ink-muted">{m.onboarding_comparison_current()}:</span>
						{sideText(row.current)} — {row.current.reason}
					</p>
					<p class="text-body">
						<span class="text-ink-muted">{m.onboarding_comparison_proposed()}:</span>
						{sideText(row.proposed)} — {row.proposed.reason}
					</p>
				</li>
			{/each}
		</ul>
		<div>
			<Button variant="ghost" onclick={() => (discarded = true)}>
				{m.onboarding_comparison_discard()}
			</Button>
		</div>
	{:else if discarded}
		<Status>{m.onboarding_comparison_discarded()}</Status>
	{:else}
		<Status>{m.onboarding_comparison_unavailable()}</Status>
	{/if}
</section>
