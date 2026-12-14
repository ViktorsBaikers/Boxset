<script lang="ts">
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// First selected publication and targeted recovery. A claim of
	// verified completion is honoured only with the producer's own
	// retained receipt for the exact destination: a ready download, a
	// selected scope or a published-looking state without that receipt
	// reads not-finished, never complete. Partial work names the
	// selected scope, what has published, and the remaining blocker;
	// the one offered action resumes only the unfinished part of that
	// exact scope — it never clears, deletes or re-adds anything, and
	// an unknown outcome reconciles first instead of resending. With
	// no evidence the step reads unchecked, never as a pass.
	export type PublicationEvidence = {
		state: string;
		destinationPath?: string;
		receiptId?: number;
		selectedCount?: number;
		publishedCount?: number;
		blocker?: string;
	};

	type Props = {
		evidence?: PublicationEvidence | null;
		busy?: boolean;
		onRecover?: () => void;
	};

	let { evidence, busy, onRecover }: Props = $props();

	const verified = $derived(
		evidence?.state === 'verified' &&
			(evidence.receiptId ?? 0) > 0 &&
			(evidence.destinationPath ?? '').length > 0
	);
	const claimedVerified = $derived(evidence?.state === 'verified' && !verified);
	const capacityWait = $derived(evidence?.state === 'capacity_wait');
	const reconciling = $derived(evidence?.state === 'reconciling');
	const partial = $derived(evidence?.state === 'partial');
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-recovery-title">
	<h2 id="onboarding-recovery-title" class="text-control">{m.onboarding_recovery_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_recovery_intro()}</p>

	{#if !evidence}
		<Status>{m.onboarding_recovery_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_recovery_unchecked_next()}</p>
	{:else if verified}
		<Status>{m.onboarding_recovery_verified()}</Status>
		<p class="text-data text-ink-muted">
			{evidence.destinationPath} · {m.onboarding_recovery_receipt()}
			{evidence.receiptId}
		</p>
	{:else if claimedVerified}
		<Status tone="fault">{m.onboarding_recovery_unverified()}</Status>
		<p class="text-ink-muted">{m.onboarding_recovery_unverified_next()}</p>
	{:else if capacityWait}
		<Status tone="fault">{m.onboarding_recovery_capacity()}</Status>
	{:else if reconciling}
		<Status>{m.onboarding_recovery_reconciling()}</Status>
	{:else if partial}
		<Status tone="fault">{m.onboarding_recovery_partial()}</Status>
	{:else}
		<Status>{m.onboarding_recovery_waiting()}</Status>
	{/if}

	{#if evidence && !verified && evidence.selectedCount}
		<p class="text-data text-ink-muted">
			{m.onboarding_recovery_selected()}
			{evidence.publishedCount ?? 0} / {evidence.selectedCount}
		</p>
	{/if}

	{#if evidence?.blocker && !verified}
		<p class="text-ink-muted">{m.onboarding_recovery_blocker()} {evidence.blocker}</p>
	{/if}

	{#if evidence && !verified && onRecover}
		<div>
			<Button disabled={busy} onclick={() => onRecover?.()}>
				{m.onboarding_recovery_action()}
			</Button>
		</div>
	{/if}

	<p class="text-ink-muted">{m.onboarding_recovery_preserved()}</p>
</section>
