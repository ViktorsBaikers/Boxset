<script lang="ts">
	import { onMount } from 'svelte';
	import Matching from './matching.svelte';
	import Transfer from './transfer.svelte';
	import {
		ApiError,
		correctEverydayWork,
		getCorrection,
		type EverydayCorrectionResult
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// One blocked operation's supported root recovery. Inspection is
	// read first: the last committed attempt (or its absence) is shown
	// before any command, and the command charges only this
	// operation's ledger key — siblings are never touched.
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
	let failed = $state(false);

	function requestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function load() {
		loadState = 'loading';
		failed = false;
		try {
			const inspection = await getCorrection(operationId, operationNamespace);
			latest = inspection.latestAcceptedCorrection ?? null;
			loadState = 'ready';
		} catch (error) {
			loadState = error instanceof ApiError && error.status === 403 ? 'denied' : 'error';
		}
	}

	async function recheckRoot() {
		saving = true;
		failed = false;
		try {
			latest = await correctEverydayWork({
				requestId: requestId(),
				remedyId: 'recheck_root',
				operationNamespace,
				operationId,
				expectedEvidenceRevision: evidenceRevision,
				expectedEnvironmentRevision: environmentRevision
			});
		} catch (error) {
			failed = true;
			if (error instanceof ApiError && error.status === 403) loadState = 'denied';
		} finally {
			saving = false;
		}
	}

	onMount(() => void load());

	const stateLabel = $derived.by(() => {
		if (latest?.exhausted) return m.recovery_state_exhausted();
		switch (latest?.state) {
			case 'reserved':
				return m.recovery_state_reserved();
			case 'running':
				return m.recovery_state_running();
			case 'unknown':
				return m.recovery_state_unknown();
			case 'failed':
				return m.recovery_state_failed();
			case 'succeeded':
				return m.recovery_state_succeeded();
			default:
				return latest ? m.recovery_state_other({ state: latest.state }) : null;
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

<section aria-labelledby="recovery-title">
	<h2 id="recovery-title">{m.recovery_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.recovery_loading()}</p>
	{:else if loadState === 'denied'}
		<p>{m.recovery_denied()}</p>
	{:else if loadState === 'error'}
		<p>{m.recovery_error()}</p>
		<Button onclick={() => void load()}>{m.recovery_retry()}</Button>
	{:else if latest}
		<p><Status {tone}>{stateLabel}</Status></p>
		{#if latest.nextAction === 'retry_affected'}
			<p>{m.recovery_next_retry_affected()}</p>
		{:else if latest.nextAction === 'none'}
			<p>{m.recovery_next_none()}</p>
		{/if}
	{:else}
		<p>{m.recovery_none()}</p>
	{/if}

	{#if loadState === 'ready'}
		<Button disabled={saving} onclick={() => void recheckRoot()}>
			{m.recovery_recheck_root()}
		</Button>
	{/if}
	{#if failed}
		<p role="alert">{m.recovery_error()}</p>
	{/if}
</section>

<Matching {operationNamespace} {operationId} {evidenceRevision} {environmentRevision} />

<Transfer {operationNamespace} {operationId} {evidenceRevision} {environmentRevision} />
