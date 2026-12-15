<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, chooseRecoveryScope, type Horizon } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let {
		horizon,
		onRefresh
	}: {
		horizon: Horizon;
		onRefresh?: () => void;
	} = $props();

	type Phase =
		| 'idle'
		| 'submitting'
		| 'accepted'
		| 'stale'
		| 'changed'
		| 'unchecked'
		| 'denied'
		| 'offline'
		| 'error';
	let phase = $state<Phase>('idle');

	let checkedIds = $derived(horizon.checked.map((item) => item.id));

	function refresh() {
		phase = 'idle';
		onRefresh?.();
	}

	function checkedAtLabel(): string {
		return new Date(horizon.checkedAt * 1000).toLocaleString();
	}

	async function activate() {
		if (phase === 'submitting' || checkedIds.length === 0) return;
		phase = 'submitting';
		try {
			await chooseRecoveryScope({
				requestId: crypto.randomUUID().replace(/-/g, ''),
				restoreEpoch: String(horizon.restoreEpoch),
				checkedAt: horizon.checkedAt,
				checkedIds: [...checkedIds]
			});
			phase = 'accepted';
		} catch (error) {
			if (error instanceof ApiError) {
				switch (error.code) {
					case 'horizon_stale':
						phase = 'stale';
						break;
					case 'scope_changed':
						phase = 'changed';
						break;
					case 'scope_unchecked':
						phase = 'unchecked';
						break;
					case 'forbidden':
						phase = 'denied';
						break;
					case 'offline':
						phase = 'offline';
						break;
					default:
						phase = 'error';
				}
			} else {
				phase = 'error';
			}
		}
	}
</script>

<div class="flex flex-col gap-1">
	<h5 class="text-body text-ink">{m.scope_title()}</h5>
	{#if checkedIds.length === 0}
		<p class="text-body text-ink-muted">{m.scope_none()}</p>
	{:else}
		<p class="text-body text-ink-muted">
			{m.scope_intro({ count: checkedIds.length, checkedAt: checkedAtLabel() })}
		</p>
		<div>
			<Button
				disabled={phase === 'submitting' || phase === 'accepted'}
				onclick={() => void activate()}
			>
				{phase === 'submitting' ? m.scope_submitting() : m.scope_activate()}
			</Button>
		</div>
	{/if}
	{#if phase === 'accepted'}
		<Status tone="done">{m.scope_accepted()}</Status>
	{:else if phase === 'stale'}
		<Status tone="fault">{m.scope_stale()}</Status>
	{:else if phase === 'changed'}
		<Status tone="fault">{m.scope_changed()}</Status>
	{:else if phase === 'unchecked'}
		<Status tone="fault">{m.scope_unchecked()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.scope_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.scope_offline()}</Status>
	{:else if phase === 'error'}
		<Status tone="fault">{m.scope_error()}</Status>
	{/if}
	{#if (phase === 'stale' || phase === 'changed' || phase === 'unchecked') && onRefresh}
		<div><Button onclick={refresh}>{m.scope_refresh()}</Button></div>
	{/if}
</div>
