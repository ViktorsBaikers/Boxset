<script lang="ts">
	import { onMount } from 'svelte';
	import {
		ApiError,
		correctEverydayMatching,
		correctEverydayTransfer,
		correctEverydayWork,
		healthObservations,
		type EverydayHealthObservation
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Attributable Health: one card per latest exact check result,
	// grouped by its verified cause. A supported fix re-invokes only
	// that operation's original correction under its exact evidence
	// and environment revisions; siblings stay listed untouched.
	// Quiet health never claims wanted work is fulfilled.
	type LoadState = 'loading' | 'ready' | 'denied' | 'error';
	let loadState = $state<LoadState>('loading');
	let rows = $state<EverydayHealthObservation[]>([]);
	let nextCursor = $state<string | null>(null);
	let savingKey = $state<string | null>(null);
	let savedKey = $state<string | null>(null);
	let failedKey = $state<string | null>(null);

	function requestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	function keyOf(row: EverydayHealthObservation): string {
		return `${row.resourceId}:${row.checkId}:${row.evidenceRevision}`;
	}

	async function load(cursor?: string) {
		loadState = 'loading';
		try {
			const page = await healthObservations(50, cursor);
			rows = cursor ? [...rows, ...(page.items ?? [])] : (page.items ?? []);
			nextCursor = page.nextCursor ?? null;
			loadState = 'ready';
		} catch (error) {
			loadState = error instanceof ApiError && error.status === 403 ? 'denied' : 'error';
		}
	}

	onMount(() => void load());

	function stateLabel(row: EverydayHealthObservation): string {
		switch (row.state) {
			case 'current':
				return m.attention_state_current();
			case 'pending':
				return m.attention_state_pending();
			case 'failed':
				return m.attention_state_failed();
			case 'unknown':
				return m.attention_state_unknown();
			default:
				return m.attention_state_other({ state: row.state });
		}
	}

	function tone(row: EverydayHealthObservation): 'neutral' | 'fault' | 'done' {
		if (row.state === 'failed' || row.state === 'unknown') return 'fault';
		if (row.state === 'current') return 'done';
		return 'neutral';
	}

	function supportedRemedy(row: EverydayHealthObservation) {
		const remedy = row.remedies?.[0];
		return remedy && remedy.state === 'supported' && row.state !== 'current' ? remedy : null;
	}

	async function fix(row: EverydayHealthObservation) {
		const remedy = supportedRemedy(row);
		if (!remedy || !row.operation) return;
		const key = keyOf(row);
		savingKey = key;
		failedKey = null;
		const body = {
			requestId: requestId(),
			remedyId: remedy.kind,
			operationNamespace: row.operation.operationNamespace,
			operationId: row.operation.operationId,
			expectedEvidenceRevision: row.evidenceRevision,
			expectedEnvironmentRevision: row.resourceRevision
		};
		try {
			if (remedy.kind === 'recheck_root') await correctEverydayWork(body);
			else if (remedy.kind === 'reconcile_client') await correctEverydayTransfer(body);
			else await correctEverydayMatching(body);
			savedKey = key;
			await load();
		} catch (error) {
			failedKey = key;
			if (error instanceof ApiError && error.status === 403) loadState = 'denied';
		} finally {
			savingKey = null;
		}
	}
</script>

<section aria-labelledby="attention-title">
	<h2 id="attention-title">{m.attention_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.attention_loading()}</p>
	{:else if loadState === 'denied'}
		<Status tone="fault">{m.attention_denied()}</Status>
	{:else if loadState === 'error'}
		<Status tone="fault">{m.attention_error()}</Status>
		<Button variant="ghost" onclick={() => void load()}>{m.attention_retry()}</Button>
	{:else if rows.length === 0}
		<Status>{m.attention_none()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (keyOf(row))}
				<li class="rounded-control border border-rule bg-board p-3">
					<p class="text-control">{row.producer} · {row.checkId}</p>
					<p class="text-data text-ink-muted">{row.resourceId}</p>
					<Status tone={tone(row)}>{stateLabel(row)}</Status>
					{#if row.cause}
						<p class="text-data text-ink-muted">
							{m.attention_cause({ count: row.cause.affectedCount })}
						</p>
					{:else if row.settingsTarget}
						<p>{m.attention_config()}</p>
					{/if}
					{#if supportedRemedy(row)}
						<p>
							<Button disabled={savingKey === keyOf(row)} onclick={() => void fix(row)}
								>{m.attention_fix()}</Button
							>
						</p>
						{#if rows.length > 1}
							<p class="text-data text-ink-muted">{m.attention_sibling_remains()}</p>
						{/if}
					{:else if row.state !== 'current'}
						<p>{m.attention_unsupported()}</p>
					{/if}
					{#if savedKey === keyOf(row)}
						<p role="status">{m.attention_saved()}</p>
					{/if}
					{#if failedKey === keyOf(row)}
						<p role="alert">{m.attention_error()}</p>
					{/if}
				</li>
			{/each}
		</ul>
		{#if nextCursor}
			<Button variant="ghost" onclick={() => void load(nextCursor ?? undefined)}
				>{m.attention_more()}</Button
			>
		{/if}
	{/if}
</section>
