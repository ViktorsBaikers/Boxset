<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { languageOf } from '../title-language';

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

	export type QueueReview = {
		clientId: string;
		itemId: string;
		state: string;
		code: string;
		reason?: string;
		review: boolean;
		reconcile: boolean;
	};

	export type HandoffRow = {
		id: number;
		clientId: string;
		kind: string;
		state: string;
		downstreamState: string;
		reason?: string;
		objectCount: number;
		ageSeconds: number;
	};

	export type CleanupRow = {
		selectedWorkId: number;
		variant: string;
		state?: string;
		cleanupIntentId?: number;
		removalOperationId?: number;
		producerDigest?: string;
	};

	type Props = {
		rows: QueueRow[];
		review?: QueueReview[];
		handoffs?: HandoffRow[];
		cleanups?: CleanupRow[];
		total?: number;
		reviewMore?: boolean;
		reviewLoading?: boolean;
		loading?: boolean;
		error?: string;
		denied?: boolean;
		onretry?: () => void;
		onreviewmore?: () => void;
	};

	let {
		rows,
		review = [],
		handoffs = [],
		cleanups = [],
		total = rows.length,
		reviewMore = false,
		reviewLoading = false,
		loading = false,
		error = '',
		denied = false,
		onretry,
		onreviewmore
	}: Props = $props();

	const labels: Record<string, string> = {
		downloading: m.activity_queue_state_downloading(),
		failed: m.activity_queue_state_failed(),
		import_pending: m.activity_queue_state_import_pending(),
		import_blocked: m.activity_queue_state_import_blocked(),
		importing: m.activity_queue_state_importing(),
		imported: m.activity_queue_state_imported(),
		ignored: m.activity_queue_state_ignored(),
		handed_off: m.activity_queue_state_handed_off()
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
	{:else if review.length > 0}
		<section class="flex flex-col gap-2" aria-labelledby="activity-review-title">
			<h3 id="activity-review-title" class="text-control">{m.activity_review()}</h3>
			<ul class="flex flex-col gap-2">
				{#each review as item (`${item.clientId}/${item.itemId}`)}
					<li class="rounded-control border border-rule bg-board p-3">
						<div class="flex flex-wrap items-baseline justify-between gap-2">
							<p class="text-control text-ink">{item.itemId}</p>
							<p class="text-data text-ink-muted">{m.activity_review_unknown()}</p>
						</div>
						<p class="text-data text-ink-muted">
							{m.activity_client()}: {item.clientId} · {item.state}
						</p>
						{#if item.reason}
							<p class="text-data text-ink-muted">{m.activity_reason()}: {item.reason}</p>
						{/if}
						<p class="text-data text-ink-muted">{m.activity_review_reconcile()}</p>
					</li>
				{/each}
			</ul>
			{#if reviewMore && onreviewmore}
				<div>
					<Button onclick={onreviewmore} disabled={reviewLoading}>
						{reviewLoading ? m.activity_loading() : m.library_load_more()}
					</Button>
				</div>
			{/if}
		</section>
	{/if}
	{#if !loading && !error && !denied && rows.length === 0 && review.length === 0 && handoffs.length === 0 && cleanups.length === 0}
		<Status>{m.activity_empty_queue()}</Status>
	{:else if !loading && !error && !denied}
		<ul class="flex flex-col gap-2">
			{#each rows as row (row.id)}
				<li class="rounded-control border border-rule bg-board p-3">
					<div class="flex flex-wrap items-baseline justify-between gap-2">
						<p class="text-control text-ink" lang={languageOf(row.name || row.itemId)}>
							{row.name || row.itemId}
						</p>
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
	{#if !loading && !error && !denied && handoffs.length > 0}
		<ul class="flex flex-col gap-2" aria-label={m.activity_queue_state_handed_off()}>
			{#each handoffs as item (item.id)}
				<li class="rounded-control border border-rule bg-board p-3">
					<div class="flex flex-wrap items-baseline justify-between gap-2">
						<p class="text-control text-ink">{labels[item.state] ?? item.state}</p>
						<p class="text-data text-ink-muted">{m.activity_handoff_downstream_unknown()}</p>
					</div>
					<p class="text-data text-ink-muted">
						{m.activity_client()}: {item.clientId} · {item.kind}
					</p>
					<p class="text-data text-ink-muted">
						{m.activity_handoff_age({ seconds: String(item.ageSeconds) })}
					</p>
				</li>
			{/each}
		</ul>
	{/if}
	{#if !loading && !error && !denied && cleanups.length > 0}
		<section class="flex flex-col gap-2" aria-labelledby="activity-cleanup-title">
			<h3 id="activity-cleanup-title" class="text-control">{m.activity_cleanup_title()}</h3>
			<ul class="flex flex-col gap-2">
				{#each cleanups as item (item.selectedWorkId)}
					<li class="rounded-control border border-rule bg-board p-3">
						<div class="flex flex-wrap items-baseline justify-between gap-2">
							<p class="text-control text-ink">{m.activity_queue_state_imported()}</p>
							<p class="text-data text-ink-muted">
								{item.variant === 'no_client_cleanup'
									? m.activity_cleanup_no_client()
									: m.activity_cleanup_waiting()}
							</p>
						</div>
						{#if item.variant === 'waiting' && item.state}
							<p class="text-data text-ink-muted">{item.state}</p>
						{/if}
					</li>
				{/each}
			</ul>
		</section>
	{/if}
</section>
