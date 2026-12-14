<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import type { SettingsOperation } from '../api';

	type Props = {
		operations: SettingsOperation[];
		loading?: boolean;
	};

	let { operations, loading = false }: Props = $props();

	const stateKeys: Record<string, () => string> = {
		committed: m.settings_resource_state_committed,
		refused: m.settings_resource_state_refused,
		pending: m.settings_resource_state_pending,
		reconciling: m.settings_resource_state_reconciling,
		failed: m.settings_resource_state_failed
	};

	function stateLabel(state: string): string {
		return stateKeys[state]?.() ?? state;
	}

	function decisionLine(op: SettingsOperation): string {
		const last = op.decisions[op.decisions.length - 1];
		if (!last) return '';
		return `${last.phase} · ${last.reasonCode}`;
	}
</script>

<section aria-label={m.settings_resource_history_title()} class="flex flex-col gap-2">
	<h2 class="text-title text-ink">{m.settings_resource_history_title()}</h2>
	{#if loading}
		<p role="status" class="text-body text-ink-muted">
			{m.settings_resource_history_loading()}
		</p>
	{:else if operations.length === 0}
		<p role="status" class="text-body text-ink-muted">
			{m.settings_resource_history_empty()}
		</p>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each operations as op (op.id)}
				<li class="flex flex-col gap-1 rounded-panel border border-rule bg-board p-3">
					<span class="text-control text-ink">
						{stateLabel(op.state)}
						{#if op.replayed}
							· {m.settings_resource_replayed()}
						{/if}
					</span>
					<span class="text-data text-ink-muted">
						{op.effect} · {op.origin} · {decisionLine(op)}
					</span>
				</li>
			{/each}
		</ul>
	{/if}
</section>
