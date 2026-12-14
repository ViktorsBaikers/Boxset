<script lang="ts">
	import { onMount } from 'svelte';
	import {
		ApiError,
		correctEverydayTransfer,
		getCorrection,
		type EverydayCorrectionResult
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Transfer/cleanup reconciliation for one operation. Inspection
	// comes first and is filtered to incomplete (uncertain outcome)
	// attempts; a charge reserves observation only and sends nothing
	// new. A held, seeding or already-complete cleanup stays visibly
	// blocked through the conflict the server returns.
	let {
		operationNamespace,
		operationId,
		evidenceRevision,
		environmentRevision
	}: {
		operationNamespace: string;
		operationId: number;
		evidenceRevision: number;
		environmentRevision: number;
	} = $props();

	type LoadState = 'loading' | 'ready' | 'denied' | 'error';
	let loadState = $state<LoadState>('loading');
	let saving = $state(false);
	let latest = $state<EverydayCorrectionResult | null>(null);
	let failed = $state<null | 'conflict' | 'unsupported' | 'error'>(null);

	function requestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function load() {
		loadState = 'loading';
		failed = null;
		try {
			const inspection = await getCorrection(operationId, operationNamespace);
			latest = inspection.attempts?.find((a) => a.blockerKind === 'incomplete') ?? null;
			loadState = 'ready';
		} catch (error) {
			loadState = error instanceof ApiError && error.status === 403 ? 'denied' : 'error';
		}
	}

	async function charge() {
		saving = true;
		failed = null;
		try {
			latest = await correctEverydayTransfer({
				requestId: requestId(),
				remedyId: 'reconcile_client',
				operationNamespace,
				operationId,
				expectedEvidenceRevision: evidenceRevision,
				expectedEnvironmentRevision: environmentRevision
			});
		} catch (error) {
			if (error instanceof ApiError && error.status === 403) loadState = 'denied';
			else if (error instanceof ApiError && error.status === 409) failed = 'conflict';
			else if (error instanceof ApiError && error.status === 422) failed = 'unsupported';
			else failed = 'error';
		} finally {
			saving = false;
		}
	}

	onMount(() => void load());

	const stale = $derived(latest !== null && latest.evidenceRevision > evidenceRevision);
	const stateLabel = $derived.by(() => {
		if (latest?.exhausted) return m.transfer_state_exhausted();
		switch (latest?.state) {
			case 'reserved':
				return m.transfer_state_reserved();
			case 'running':
				return m.transfer_state_running();
			case 'unknown':
				return m.transfer_state_unknown();
			case 'failed':
				return m.transfer_state_failed();
			case 'succeeded':
				return m.transfer_state_succeeded();
			default:
				return latest ? m.transfer_state_other({ state: latest.state }) : null;
		}
	});
	const tone = $derived(
		latest?.exhausted || latest?.state === 'failed' || latest?.state === 'unknown'
			? 'fault'
			: latest?.state === 'succeeded'
				? 'done'
				: 'neutral'
	);
</script>

<section aria-labelledby="transfer-title">
	<h2 id="transfer-title">{m.transfer_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.transfer_loading()}</p>
	{:else if loadState === 'denied'}
		<p>{m.transfer_denied()}</p>
	{:else if loadState === 'error'}
		<p>{m.transfer_error()}</p>
		<Button onclick={() => void load()}>{m.recovery_retry()}</Button>
	{:else if latest}
		<p><Status {tone}>{stateLabel}</Status></p>
		{#if stale}
			<p>{m.transfer_stale_evidence({ evidenceRevision: latest.evidenceRevision })}</p>
		{/if}
	{:else}
		<p>{m.transfer_none()}</p>
	{/if}

	{#if loadState === 'ready' && !stale}
		<Button disabled={saving} onclick={() => void charge()}>
			{m.transfer_reconcile()}
		</Button>
	{/if}
	{#if failed === 'conflict'}
		<p role="alert">{m.transfer_conflict()}</p>
	{:else if failed === 'unsupported'}
		<p role="alert">{m.transfer_unsupported()}</p>
	{:else if failed === 'error'}
		<p role="alert">{m.transfer_error()}</p>
	{/if}
</section>
