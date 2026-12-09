<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	export type QueueRow = {
		id: number;
		clientId: string;
		selectedWorkId?: number;
		itemId: string;
		protocol: string;
		name: string;
		sizeBytes: number;
		state: string;
		reason?: string;
		completedAt?: number;
		importStartedAt?: number;
		updatedAt: number;
	};

	type Props = {
		rows: QueueRow[];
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

	const labels: Record<string, string> = {
		downloading: m.activity_queue_state_downloading(),
		failed: m.activity_queue_state_failed(),
		import_pending: m.activity_queue_state_import_pending(),
		import_blocked: m.activity_queue_state_import_blocked(),
		importing: m.activity_queue_state_importing(),
		imported: m.activity_queue_state_imported(),
		ignored: m.activity_queue_state_ignored()
	};

	function delay(row: QueueRow): string {
		if (!row.completedAt || !row.importStartedAt) return '';
		return m.activity_delay({
			seconds: String(Math.max(0, row.importStartedAt - row.completedAt))
		});
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="activity-queue-title">
	<div class="flex flex-wrap items-baseline justify-between gap-2">
		<h2 id="activity-queue-title" class="text-headline">{m.activity_queue()}</h2>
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
		<Status>{m.activity_empty_queue()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (row.id)}
				<li class="rounded-control border border-rule bg-board p-3">
					<div class="flex flex-wrap items-baseline justify-between gap-2">
						<p class="text-control text-ink">{row.name || row.itemId}</p>
						<p class="text-data text-ink-muted">{labels[row.state] ?? row.state}</p>
					</div>
					<p class="text-data text-ink-muted">
						{m.activity_client()}: {row.clientId} · {row.protocol}
					</p>
					{#if row.reason}
						<p class="text-data text-ink-muted">{m.activity_reason()}: {row.reason}</p>
					{/if}
					{#if delay(row)}
						<p class="text-data text-ink-muted">{delay(row)}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
