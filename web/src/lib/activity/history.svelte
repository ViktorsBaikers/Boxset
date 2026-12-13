<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { languageOf } from '../title-language';

	export type HistoryMapping = {
		episodeId?: number;
		requiredPartId?: number;
		filePath?: string;
		evidence?: string;
	};

	export type HistoryRow = {
		id: number;
		kind: string;
		titleId: number;
		slotId?: number;
		episodeId?: number;
		requiredPartId?: number;
		workId?: number;
		eventTime: number;
		outcome: string;
		reason?: string;
		indexerName?: string;
		detail?: {
			origin?: { source?: string; sourceId?: string };
			release?: {
				title?: string;
				language?: string;
				year?: number;
				quality?: string;
				protocol?: string;
				indexerName?: string;
			};
			mappings?: HistoryMapping[] | null;
			profile?: { id?: string; revision?: number };
		};
		profile?: { id?: string; revision?: number };
	};

	type Props = {
		rows: HistoryRow[];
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

	const outcomes: Record<string, string> = {
		imported: m.activity_outcome_imported(),
		ignored: m.activity_outcome_ignored(),
		failed: m.activity_outcome_failed()
	};
	const kinds: Record<string, string> = {
		native_operation: m.activity_history_kind_native_operation(),
		imported_source: m.activity_history_kind_imported_source()
	};

	function mappings(row: HistoryRow): number {
		return row.detail?.mappings?.length ?? 0;
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="activity-history-title">
	<div class="flex flex-wrap items-baseline justify-between gap-2">
		<h2 id="activity-history-title" class="text-headline">{m.activity_history()}</h2>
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
		<Status>{m.activity_empty_history()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (row.id)}
				<li class="rounded-control border border-rule bg-board p-3">
					<div class="flex flex-wrap items-baseline justify-between gap-2">
						<p
							class="text-control text-ink"
							lang={languageOf(
								row.detail?.release?.title || row.detail?.origin?.sourceId || '',
								row.detail?.release?.language
							)}
						>
							{row.detail?.release?.title ||
								row.detail?.origin?.sourceId ||
								`${row.kind} #${row.id}`}
						</p>
						<p class="text-data text-ink-muted">{outcomes[row.outcome] ?? row.outcome}</p>
					</div>
					<p class="text-data text-ink-muted">
						{kinds[row.kind] ?? row.kind} · {new Date(row.eventTime * 1000).toLocaleString()}
					</p>
					{#if row.detail?.release?.quality || row.detail?.release?.protocol}
						<p class="text-data text-ink-muted">
							{m.activity_release()}: {[row.detail?.release?.quality, row.detail?.release?.protocol]
								.filter(Boolean)
								.join(' · ')}
						</p>
					{/if}
					{#if row.indexerName ?? row.detail?.release?.indexerName}
						<p class="text-data text-ink-muted">
							{m.activity_indexer()}: {row.indexerName ?? row.detail?.release?.indexerName}
						</p>
					{/if}
					{#if row.profile?.id || row.detail?.profile?.id}
						<p class="text-data text-ink-muted">
							{m.activity_profile()}: {(row.profile ?? row.detail?.profile)?.id}
						</p>
					{/if}
					{#if mappings(row) > 0}
						<p class="text-data text-ink-muted">
							{m.activity_mappings({ count: String(mappings(row)) })}
						</p>
					{/if}
					{#if row.reason}
						<p class="text-data text-ink-muted">{m.activity_reason()}: {row.reason}</p>
					{/if}
					{#if row.outcome === 'failed' && row.kind === 'native_operation'}
						<p class="text-data text-ink-muted">{m.activity_history_failed_next_action()}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
