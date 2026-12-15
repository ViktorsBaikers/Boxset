<script lang="ts">
	import {
		ApiError,
		type EverydayCorrectionRequest,
		type EverydayHealthObservation,
		type OnboardingHealthPage
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Step seven: current original health. The page owns the read
	// (the m14-health query under its scope) and the correction
	// dispatch; this surface paints only rows carrying their exact
	// operation/cause/evidence refs — never a completion boolean.
	// A supported fix charges only that row's original correction
	// under its copied revisions; siblings stay listed, a
	// configuration-only row navigates honestly instead of
	// inventing an operation, and an unsupported row stays visible
	// with no fix offered. With no page at all the step reads
	// unchecked, never as a pass.
	type Props = {
		page?: OnboardingHealthPage | null;
		denied?: boolean;
		unavailable?: boolean;
		onRetry?: () => void;
		onCorrect?: (body: EverydayCorrectionRequest) => Promise<void>;
	};

	let { page, denied, unavailable, onRetry, onCorrect }: Props = $props();

	let savingKey = $state<string | null>(null);
	let savedKey = $state<string | null>(null);
	let failedKey = $state<string | null>(null);
	let failedConflict = $state(false);

	const rows = $derived(page?.items ?? []);

	function keyOf(row: EverydayHealthObservation): string {
		return `${row.producer}|${row.resourceId}|${row.checkId}:${row.evidenceRevision}:${row.resourceRevision}`;
	}

	function stateLabel(row: EverydayHealthObservation): string {
		switch (row.state) {
			case 'current':
				return m.onboarding_health_state_current();
			case 'pending':
				return m.onboarding_health_state_pending();
			case 'failed':
				return m.onboarding_health_state_failed();
			case 'unknown':
				return m.onboarding_health_state_unknown();
			default:
				return m.onboarding_health_state_other({ state: row.state });
		}
	}

	function tone(row: EverydayHealthObservation): 'neutral' | 'fault' | 'done' {
		if (row.state === 'failed' || row.state === 'unknown') return 'fault';
		if (row.state === 'current') return 'done';
		return 'neutral';
	}

	function supportedRemedy(row: EverydayHealthObservation) {
		if (!row.operation || row.state === 'current') return null;
		return (
			row.remedies?.find(
				(remedy) =>
					remedy.state === 'supported' &&
					['recheck_root', 'retry_matching', 'reprobe', 'reconcile_client'].includes(remedy.kind)
			) ?? null
		);
	}

	function requestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function fix(row: EverydayHealthObservation) {
		const remedy = supportedRemedy(row);
		if (!remedy || !row.operation || !onCorrect) return;
		const key = keyOf(row);
		savingKey = key;
		failedKey = null;
		failedConflict = false;
		try {
			await onCorrect({
				requestId: requestId(),
				remedyId: remedy.kind,
				operationNamespace: row.operation.operationNamespace,
				operationId: row.operation.operationId,
				expectedEvidenceRevision: row.evidenceRevision,
				expectedEnvironmentRevision: row.resourceRevision
			});
			savedKey = key;
		} catch (error) {
			failedKey = key;
			failedConflict = error instanceof ApiError && error.status === 409;
		} finally {
			savingKey = null;
		}
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-health-title">
	<h2 id="onboarding-health-title" class="text-title">{m.onboarding_health_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_health_intro()}</p>
	{#if denied}
		<Status tone="fault">{m.onboarding_health_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_health_denied_next()}</p>
	{:else if unavailable}
		<Status tone="fault">{m.onboarding_health_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_health_unavailable_next()}</p>
		{#if onRetry}
			<Button variant="ghost" onclick={onRetry}>{m.onboarding_retry()}</Button>
		{/if}
	{:else if !page}
		<Status>{m.onboarding_health_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_health_unchecked_next()}</p>
	{:else if rows.length === 0}
		<Status>{m.onboarding_health_none()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each rows as row (keyOf(row))}
				<li class="rounded-control border border-rule bg-board p-3">
					<p class="text-control">{row.producer} · {row.checkId}</p>
					<p class="text-data text-ink-muted">{row.resourceId}</p>
					<p class="text-data text-ink-muted">
						{m.onboarding_health_refs({
							evidence: row.evidenceRevision,
							resource: row.resourceRevision,
							attempts: row.attempts
						})}
					</p>
					<Status tone={tone(row)}>{stateLabel(row)}</Status>
					{#if row.cause}
						<p class="text-data text-ink-muted">
							{m.onboarding_health_cause({ count: row.cause.affectedCount })}
						</p>
					{/if}
					{#if !row.operation}
						<p>{m.onboarding_health_config()}</p>
					{:else if supportedRemedy(row)}
						<Button
							variant="ghost"
							disabled={savingKey === keyOf(row)}
							onclick={() => void fix(row)}>{m.onboarding_health_fix()}</Button
						>
						{#if rows.length > 1}
							<p class="text-data text-ink-muted">{m.onboarding_health_sibling()}</p>
						{/if}
					{:else if row.state !== 'current'}
						<p>{m.onboarding_health_unsupported()}</p>
					{/if}
					{#if savedKey === keyOf(row)}
						<p role="status">{m.onboarding_health_saved()}</p>
					{/if}
					{#if failedKey === keyOf(row)}
						<p role="alert">
							{failedConflict
								? m.onboarding_health_conflict()
								: m.onboarding_health_unavailable_next()}
						</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
