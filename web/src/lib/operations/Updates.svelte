<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		checkUpdate,
		updateStatus,
		type UpdateChannel,
		type UpdateStatus
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { canCheck }: { canCheck: boolean } = $props();
	let channel = $state<UpdateChannel>('stable');
	let current = $state<UpdateStatus | undefined>(undefined);
	let phase = $state<'loading' | 'ready' | 'checking' | 'denied' | 'error' | 'offline'>('loading');
	let notice = $state('');

	const tone = $derived.by(() => {
		if (phase === 'denied' || phase === 'error' || phase === 'offline') return 'fault' as const;
		if (current?.state === 'current') return 'done' as const;
		if (current?.state === 'error' || current?.state === 'unavailable') return 'fault' as const;
		return 'neutral' as const;
	});
	const stateMessage = $derived.by(() => {
		if (!current) return '';
		const channelName =
			current.channel === 'edge' ? m.updates_channel_edge() : m.updates_channel_stable();
		switch (current.state) {
			case 'unchecked':
				return m.updates_state_unchecked();
			case 'checking':
				return m.updates_state_checking();
			case 'current':
				return m.updates_state_current({ channel: channelName });
			case 'available':
				return m.updates_state_available({ version: current.availableVersion ?? '' });
			case 'stale':
				return m.updates_state_stale();
			case 'unavailable':
				return m.updates_state_unavailable();
			case 'error':
				return m.updates_state_error();
		}
	});
	const checkedLabel = $derived.by(() => {
		if (!current?.checkedAt) return '';
		const when = new Date(current.checkedAt).toLocaleString(undefined, {
			dateStyle: 'medium',
			timeStyle: 'short'
		});
		return m.updates_checked_at({ when });
	});

	$effect(() => {
		const selected = channel;
		void load(selected);
	});

	async function load(selected: UpdateChannel) {
		phase = 'loading';
		notice = '';
		try {
			const next = await updateStatus(selected);
			if (selected !== channel) return;
			current = next;
			phase = 'ready';
		} catch (error) {
			if (selected !== channel) return;
			phase = failurePhase(error);
		}
	}

	function failurePhase(error: unknown): 'denied' | 'offline' | 'error' {
		if (error instanceof ApiError) {
			if (error.code === 'forbidden') return 'denied';
			if (error.code === 'offline') return 'offline';
		}
		return 'error';
	}

	function newRequestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function check() {
		if (!current || phase === 'checking') return;
		phase = 'checking';
		notice = '';
		try {
			current = await checkUpdate({
				channel: current.channel,
				requestId: newRequestId(),
				restoreEpoch: current.restoreEpoch,
				expectedRevision: current.revision
			});
			phase = 'ready';
		} catch (error) {
			phase = failurePhase(error);
			if (error instanceof ApiError && error.code === 'revision_conflict') {
				notice = m.updates_conflict();
				void load(channel);
			}
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="updates-title">
	<h2 id="updates-title" class="text-title text-ink">{m.updates_title()}</h2>
	<p class="text-body text-ink-muted">{m.updates_intro()}</p>
	<div class="flex gap-2" role="group" aria-label={m.updates_title()}>
		<Button
			variant={channel === 'stable' ? 'primary' : 'default'}
			aria-pressed={channel === 'stable'}
			onclick={() => (channel = 'stable')}
		>
			{m.updates_channel_stable()}
		</Button>
		<Button
			variant={channel === 'edge' ? 'primary' : 'default'}
			aria-pressed={channel === 'edge'}
			onclick={() => (channel = 'edge')}
		>
			{m.updates_channel_edge()}
		</Button>
	</div>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.updates_denied()}</Status>
	{:else if phase === 'offline'}
		{#if current}
			<p class="wrap-anywhere text-body text-ink-muted">
				{m.updates_current_version({ version: current.currentVersion })}
			</p>
		{/if}
		<Status tone="fault">{m.updates_offline()}</Status>
		<Button onclick={() => void load(channel)}>{m.updates_retry()}</Button>
	{:else if phase === 'error'}
		{#if current}
			<p class="wrap-anywhere text-body text-ink-muted">
				{m.updates_current_version({ version: current.currentVersion })}
			</p>
		{/if}
		<Status tone="fault">{m.updates_error()}</Status>
		<Button onclick={() => void load(channel)}>{m.updates_retry()}</Button>
	{:else if current}
		<Status {tone}>{stateMessage}</Status>
		<p class="wrap-anywhere text-body text-ink-muted">
			{m.updates_current_version({ version: current.currentVersion })}
		</p>
		<p class="wrap-anywhere text-body text-ink-muted">
			{m.updates_source({ source: current.source })}
		</p>
		{#if checkedLabel}
			<p class="text-body text-ink-muted">{checkedLabel}</p>
		{/if}
		{#if notice}
			<Status>{notice}</Status>
		{/if}
		<div>
			<Button variant="primary" disabled={!canCheck || phase === 'checking'} onclick={check}>
				{phase === 'checking' ? m.updates_checking() : m.updates_check()}
			</Button>
		</div>
	{/if}
</section>
