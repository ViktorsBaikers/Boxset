<script lang="ts">
	import type { MappingPreview } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Decision = 'pending' | 'accept' | 'retain' | 'reject';

	type Props = {
		preview: MappingPreview | null;
		busy: boolean;
		error: string | null;
		canManage: boolean;
		onReview: (decisions: { entryId: number; decision: Decision }[]) => void;
		onApply: () => void;
	};
	let { preview, busy, error, canManage, onReview, onApply }: Props = $props();

	let choices = $state<Record<number, string>>({});
	// Choices belong to one exact preview revision: a new or revised preview
	// starts undecided instead of leaking stale picks into another review.
	let choicesKey = $state('');
	$effect(() => {
		const key = preview ? `${preview.id}:${preview.revision}` : '';
		if (key !== choicesKey) {
			choicesKey = key;
			choices = {};
		}
	});
	const decisionWord = (decision: string): string => {
		switch (decision) {
			case 'accept':
				return m.series_mapping_accept();
			case 'retain':
				return m.series_mapping_retain();
			case 'reject':
				return m.series_mapping_reject();
			default:
				return m.series_mapping_pending_decision();
		}
	};
	const dispositionWord = (disposition: string): string => {
		switch (disposition) {
			case 'matched':
				return m.series_disposition_matched();
			case 'new':
				return m.series_disposition_new();
			case 'ambiguous':
				return m.series_disposition_ambiguous();
			case 'removed':
				return m.series_disposition_removed();
			default:
				return disposition;
		}
	};
	const visibleDecisions = (): { entryId: number; decision: Decision }[] => {
		if (!preview) return [];
		const visible = new Set(preview.items.map((entry) => entry.id));
		return Object.entries(choices)
			.filter(([id, decision]) => decision !== '' && visible.has(Number(id)))
			.map(([id, decision]) => ({
				entryId: Number(id),
				decision: decision as Decision
			}));
	};
</script>

<section aria-labelledby="series-mapping-heading" class="flex flex-col gap-3">
	<h2 id="series-mapping-heading" class="text-title text-ink">{m.series_mapping_heading()}</h2>
	{#if preview}
		<p class="text-data text-ink-muted">
			{m.series_mapping_matched()}: {preview.matched} · {m.series_mapping_new()}: {preview.new}
			· {m.series_mapping_ambiguous()}: {preview.ambiguous} · {m.series_mapping_removed()}: {preview.removed}
		</p>
		<ul class="flex flex-col gap-2">
			{#each preview.items as entry (entry.id)}
				{@const identity = m.series_episode_identity({
					season: entry.season,
					number: entry.number
				})}
				<li class="rounded-cover border border-rule bg-board px-3 py-2">
					<p class="text-body text-ink" dir="auto">
						{identity} · {dispositionWord(entry.disposition)} · {decisionWord(
							choices[entry.id] ?? entry.decision
						)}
					</p>
					{#if canManage}
						<label class="text-data text-ink-muted">
							<span>{identity}:</span>
							<select
								aria-label={`${m.series_mapping_heading()}: ${identity}`}
								bind:value={choices[entry.id]}
								disabled={busy}
								class="ms-2 rounded-control border border-rule bg-board px-2 py-1 text-body text-ink"
							>
								<option value="">{m.series_mapping_pending_decision()}</option>
								<option value="accept">{m.series_mapping_accept()}</option>
								<option value="retain">{m.series_mapping_retain()}</option>
								<option value="reject">{m.series_mapping_reject()}</option>
							</select>
						</label>
					{/if}
				</li>
			{/each}
		</ul>
		{#if canManage}
			<div class="flex flex-wrap gap-2">
				<Button disabled={busy} onclick={() => onReview(visibleDecisions())}>
					{m.series_mapping_review()}
				</Button>
				<Button variant="primary" disabled={busy} onclick={onApply}>
					{m.series_mapping_apply()}
				</Button>
			</div>
		{/if}
	{:else}
		<Status>{m.series_mapping_pending()}</Status>
	{/if}
	{#if error}
		<Status tone="fault">{error}</Status>
	{/if}
</section>
