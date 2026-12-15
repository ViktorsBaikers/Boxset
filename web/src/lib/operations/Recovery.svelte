<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		historicalHorizon,
		scopedRecovery,
		type Horizon,
		type ScopedRecovery,
		type RecoveryGroup,
		type RecoveryPendingItem
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import RecoveryScope from './RecoveryScope.svelte';

	let recovery = $state<ScopedRecovery | null>(null);
	let phase = $state<'loading' | 'ready' | 'denied' | 'error' | 'offline'>('loading');
	let horizon = $state<Horizon | null>(null);
	let horizonPhase = $state<'loading' | 'ready' | 'hidden' | 'error'>('loading');

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			recovery = await scopedRecovery();
			phase = 'ready';
			void loadHorizon();
		} catch (error) {
			recovery = null;
			if (error instanceof ApiError && error.code === 'forbidden') {
				phase = 'denied';
			} else if (error instanceof ApiError && error.code === 'offline') {
				phase = 'offline';
			} else {
				phase = 'error';
			}
		}
	}

	// The horizon is administrator detail: a member's forbidden answer
	// hides it entirely, and any other failure leaves the readiness
	// panel above untouched.
	async function loadHorizon() {
		horizonPhase = 'loading';
		try {
			horizon = await historicalHorizon();
			horizonPhase = 'ready';
		} catch (error) {
			horizon = null;
			horizonPhase = error instanceof ApiError && error.code === 'forbidden' ? 'hidden' : 'error';
		}
	}

	function checkedAtLabel(): string {
		if (!horizon) return '';
		return new Date(horizon.checkedAt * 1000).toLocaleString();
	}

	function blockerLabel(kind: RecoveryGroup['blockerKind']): string {
		switch (kind) {
			case 'identity':
				return m.scoped_recovery_blocker_identity();
			case 'selection':
				return m.scoped_recovery_blocker_selection();
			case 'probe':
				return m.scoped_recovery_blocker_probe();
			case 'root':
				return m.scoped_recovery_blocker_root();
			case 'permission':
				return m.scoped_recovery_blocker_permission();
			case 'space':
				return m.scoped_recovery_blocker_space();
			case 'corrupt':
				return m.scoped_recovery_blocker_corrupt();
			case 'incomplete':
				return m.scoped_recovery_blocker_incomplete();
			case 'encrypted':
				return m.scoped_recovery_blocker_encrypted();
			case 'unsupported':
				return m.scoped_recovery_blocker_unsupported();
			case 'non_media':
				return m.scoped_recovery_blocker_non_media();
		}
	}

	function stateLabel(state: RecoveryGroup['state']): string {
		switch (state) {
			case 'reserved':
				return m.scoped_recovery_state_reserved();
			case 'running':
				return m.scoped_recovery_state_running();
			case 'unknown':
				return m.scoped_recovery_state_unknown();
			case 'failed':
				return m.scoped_recovery_state_failed();
			case 'review':
				return m.scoped_recovery_state_review();
		}
	}

	function actionLabel(action: RecoveryGroup['nextAction']): string {
		switch (action) {
			case 'retry_affected':
				return m.scoped_recovery_action_retry_affected();
			case 'reconciling':
				return m.scoped_recovery_action_reconciling();
			case 'review':
				return m.scoped_recovery_action_review();
		}
	}

	function pendingStateLabel(item: RecoveryPendingItem): string {
		switch (item.state) {
			case 'queued':
				return m.scoped_recovery_pending_state_queued();
			case 'reconciling':
				return m.scoped_recovery_pending_state_reconciling();
			case 'reserved':
				return m.scoped_recovery_state_reserved();
			case 'running':
				return m.scoped_recovery_state_running();
			case 'unknown':
				return m.scoped_recovery_state_unknown();
			case 'failed':
				return m.scoped_recovery_state_failed();
			case 'review':
				return m.scoped_recovery_state_review();
		}
	}

	function pendingLabel(item: RecoveryPendingItem): string {
		const base =
			item.family === 'job'
				? m.scoped_recovery_pending_job({
						name: item.name,
						state: pendingStateLabel(item),
						attempts: item.attempts,
						maxAttempts: item.maxAttempts
					})
				: m.scoped_recovery_pending_attempt({
						namespace: item.operationNamespace ?? '',
						id: item.id,
						blocker: blockerLabel(item.name as RecoveryGroup['blockerKind']),
						state: pendingStateLabel(item),
						attempts: item.attempts,
						maxAttempts: item.maxAttempts
					});
		return item.review ? `${base} — ${m.scoped_recovery_pending_review()}` : base;
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="scoped-recovery-title">
	<h3 id="scoped-recovery-title" class="text-title text-ink">{m.scoped_recovery_title()}</h3>
	<p class="text-body text-ink-muted">{m.scoped_recovery_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.scoped_recovery_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.scoped_recovery_offline()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if phase === 'error'}
		<Status tone="fault">{m.scoped_recovery_error()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if recovery && !recovery.readReady}
		<Status tone="fault">{m.scoped_recovery_not_ready()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if recovery?.overallReady}
		<Status tone="done">{m.scoped_recovery_ready()}</Status>
	{:else if recovery}
		<Status tone="fault">{m.scoped_recovery_partial()}</Status>
		{#if recovery.reviewRequired}
			<p class="text-body text-ink">{m.scoped_recovery_review()}</p>
		{/if}
		{#if recovery.groups}
			<ul class="flex flex-col gap-1">
				{#each recovery.groups as group (group.blockerKind + group.state)}
					<li class="wrap-anywhere text-body text-ink">
						{m.scoped_recovery_group({
							blocker: blockerLabel(group.blockerKind),
							state: stateLabel(group.state),
							count: group.count,
							action: actionLabel(group.nextAction)
						})}
					</li>
				{/each}
			</ul>
		{/if}
		{#if recovery.pending}
			<ul class="flex flex-col gap-1">
				{#each recovery.pending as item (item.family + ':' + (item.operationNamespace ?? '') + ':' + item.name + ':' + item.id)}
					<li class="wrap-anywhere text-body text-ink">{pendingLabel(item)}</li>
				{/each}
			</ul>
			{#if recovery.pending && recovery.pendingTotal && recovery.pendingTotal > recovery.pending.length}
				<p class="text-body text-ink-muted">
					{m.scoped_recovery_pending_more({
						shown: recovery.pending.length,
						total: recovery.pendingTotal
					})}
				</p>
			{/if}
		{/if}
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{/if}
	{#if recovery?.bin}
		<div class="flex flex-col gap-1">
			<h4 class="text-title text-ink">{m.scoped_recovery_bin_title()}</h4>
			<p class="text-body text-ink">
				{m.scoped_recovery_bin_summary({
					adopted: recovery.bin.adopted,
					protected: recovery.bin.protected,
					eligible: recovery.bin.eligible,
					pressure: recovery.bin.pressureEligible
				})}
			</p>
			{#if recovery.bin.unknownOrigin > 0}
				<p class="text-body text-ink">
					{m.scoped_recovery_bin_unknown({ count: recovery.bin.unknownOrigin })}
				</p>
			{/if}
			{#if recovery.bin.unavailableRoots > 0}
				<p class="text-body text-ink">
					{m.scoped_recovery_bin_unavailable({ count: recovery.bin.unavailableRoots })}
				</p>
			{/if}
		</div>
	{/if}
	{#if horizonPhase === 'ready' && horizon}
		<div class="flex flex-col gap-1">
			<h4 class="text-title text-ink">{m.horizon_title()}</h4>
			<p class="text-body text-ink-muted">
				{m.horizon_intro({ checkedAt: checkedAtLabel() })}
			</p>
			<ul class="flex flex-col gap-1">
				<li class="wrap-anywhere text-body text-ink">
					{m.horizon_checked({ count: horizon.checked.length })}
				</li>
				<li class="wrap-anywhere text-body text-ink">
					{m.horizon_excluded({ count: horizon.excluded.length })}
				</li>
				<li class="wrap-anywhere text-body text-ink">
					{m.horizon_unknown({ count: horizon.unknown.length })}
				</li>
			</ul>
			<RecoveryScope {horizon} onRefresh={() => void loadHorizon()} />
		</div>
	{:else if horizonPhase === 'error'}
		<Status tone="fault">{m.horizon_error()}</Status>
	{/if}
</section>
