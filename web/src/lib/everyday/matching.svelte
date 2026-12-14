<script lang="ts">
	import { onMount } from 'svelte';
	import {
		ApiError,
		correctEverydayMatching,
		getCorrection,
		type EverydayCorrectionResult
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Evidence-corrected matching/probe for one operation. Inspection
	// comes first and is filtered to identity/probe attempts; a charge
	// names only this operation under its current evidence revision.
	// A reserved row is scheduled, never a probe result: this surface
	// runs no probe and claims no resumed matching.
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
			latest =
				(inspection.attempts ?? []).find(
					(a) => a.blockerKind === 'identity' || a.blockerKind === 'probe'
				) ?? null;
			loadState = 'ready';
		} catch (error) {
			loadState = error instanceof ApiError && error.status === 403 ? 'denied' : 'error';
		}
	}

	async function charge(remedyId: 'retry_matching' | 'reprobe') {
		saving = true;
		failed = null;
		try {
			latest = await correctEverydayMatching({
				requestId: requestId(),
				remedyId,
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
		if (latest?.exhausted) return m.matching_state_exhausted();
		switch (latest?.state) {
			case 'reserved':
				return m.matching_state_reserved();
			case 'running':
				return m.matching_state_running();
			case 'unknown':
				return m.matching_state_unknown();
			case 'failed':
				return m.matching_state_failed();
			case 'succeeded':
				return m.matching_state_succeeded();
			default:
				return latest ? m.matching_state_other({ state: latest.state }) : null;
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

<section aria-labelledby="matching-title">
	<h2 id="matching-title">{m.matching_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.matching_loading()}</p>
	{:else if loadState === 'denied'}
		<p>{m.matching_denied()}</p>
	{:else if loadState === 'error'}
		<p>{m.matching_error()}</p>
		<Button onclick={() => void load()}>{m.recovery_retry()}</Button>
	{:else if latest}
		<p><Status {tone}>{stateLabel}</Status></p>
		{#if stale}
			<p>{m.matching_stale_evidence({ evidenceRevision: latest.evidenceRevision })}</p>
		{/if}
	{:else}
		<p>{m.matching_none()}</p>
	{/if}

	{#if loadState === 'ready' && !stale}
		<Button disabled={saving} onclick={() => void charge('retry_matching')}>
			{m.matching_retry()}
		</Button>
		<Button disabled={saving} onclick={() => void charge('reprobe')}>
			{m.matching_reprobe()}
		</Button>
	{/if}
	{#if failed === 'conflict'}
		<p role="alert">{m.matching_conflict()}</p>
	{:else if failed === 'unsupported'}
		<p role="alert">{m.matching_unsupported()}</p>
	{:else if failed === 'error'}
		<p role="alert">{m.matching_error()}</p>
	{/if}
</section>
