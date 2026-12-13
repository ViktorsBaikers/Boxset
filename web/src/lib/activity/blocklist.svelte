<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { languageOf } from '../title-language';

	export type BlocklistRow = {
		id: number;
		titleId?: number;
		releaseKey: string;
		title: string;
		protocol: string;
		indexer?: string;
		infohash?: string;
		reason: string;
		origin: string;
		state: string;
		createdAt: number;
	};

	type Props = {
		rows: BlocklistRow[];
		total?: number;
		loading?: boolean;
		error?: string;
		denied?: boolean;
		onretry?: () => void;
	};

	let {
		rows,
		total = rows.length,
		loading = false,
		error = '',
		denied = false,
		onretry
	}: Props = $props();

	const origins: Record<string, string> = {
		native: m.activity_blocklist_origin_native(),
		imported: m.activity_blocklist_origin_imported()
	};
	const states: Record<string, string> = {
		active: m.activity_blocklist_state_active(),
		removed: m.activity_blocklist_state_removed()
	};
</script>

<section class="flex flex-col gap-4" aria-labelledby="activity-blocklist-title">
	<div class="flex flex-wrap items-baseline justify-between gap-2">
		<h2 id="activity-blocklist-title" class="text-headline">{m.activity_blocklist()}</h2>
		<p class="text-data text-ink-muted">{m.activity_total({ total: String(total) })}</p>
	</div>
	{#if loading}
		<Status>{m.activity_loading()}</Status>
	{:else if error}
		<Status tone="fault">{error}</Status>
		{#if onretry}<Button variant="ghost" onclick={onretry}>{m.activity_retry()}</Button>{/if}
	{:else if denied}
		<Status tone="fault">{m.activity_denied()}</Status>
	{:else if rows.length === 0}
		<Status>{m.activity_empty_blocklist()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (row.id)}
				<li class="rounded-control border border-rule bg-board p-3">
					<div class="flex flex-wrap items-baseline justify-between gap-2">
						<p class="text-control text-ink" lang={languageOf(row.title)}>{row.title}</p>
						<p class="text-data text-ink-muted">
							{origins[row.origin] ?? row.origin} · {states[row.state] ?? row.state}
						</p>
						{#if row.state === 'active'}
							<p class="text-data text-ink-muted">{m.activity_blocklist_current()}</p>
						{/if}
					</div>
					<p class="text-data text-ink-muted">{row.releaseKey} · {row.protocol}</p>
					{#if row.indexer}
						<p class="text-data text-ink-muted">{m.activity_indexer()}: {row.indexer}</p>
					{/if}
					<p class="text-data text-ink-muted">{m.activity_blocklist_reason()}: {row.reason}</p>
					{#if row.infohash}
						<p class="text-data text-ink-muted">{row.infohash}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
