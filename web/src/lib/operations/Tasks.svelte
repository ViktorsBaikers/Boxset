<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, listTasks, runTask } from '../api';
	import type { TaskKind } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { canRun }: { canRun: boolean } = $props();
	let items = $state<TaskKind[]>([]);
	let phase = $state<'loading' | 'ready' | 'denied' | 'error' | 'offline'>('loading');
	let starting = $state('');
	let notice = $state('');

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		notice = '';
		try {
			const next = await listTasks();
			items = next.items;
			phase = 'ready';
		} catch (error) {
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

	function when(iso: string): string {
		return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
	}

	function stateLabel(state: string): string {
		switch (state) {
			case 'queued':
				return m.tasks_state_queued();
			case 'running':
				return m.tasks_state_running();
			case 'reconciling':
				return m.tasks_state_reconciling();
			case 'succeeded':
				return m.tasks_state_succeeded();
			case 'failed':
				return m.tasks_state_failed();
			case 'review':
				return m.tasks_state_review();
			case 'expired':
				return m.tasks_state_expired();
			default:
				return state;
		}
	}

	async function start(kind: string) {
		if (starting) return;
		starting = kind;
		notice = '';
		try {
			await runTask(kind);
			await load();
		} catch (error) {
			if (error instanceof ApiError && error.code === 'task_not_runnable') {
				notice = m.tasks_not_runnable();
				await load();
			} else {
				phase = failurePhase(error);
			}
		} finally {
			starting = '';
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="tasks-title">
	<h2 id="tasks-title" class="text-title text-ink">{m.tasks_title()}</h2>
	<p class="text-body text-ink-muted">{m.tasks_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.tasks_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.tasks_offline()}</Status>
		<Button onclick={() => void load()}>{m.tasks_retry()}</Button>
	{:else if phase === 'error'}
		<Status tone="fault">{m.tasks_error()}</Status>
		<Button onclick={() => void load()}>{m.tasks_retry()}</Button>
	{:else if items.length === 0}
		<Status>{m.tasks_empty()}</Status>
	{:else}
		{#if notice}
			<Status>{notice}</Status>
		{/if}
		<ul class="flex flex-col gap-3">
			{#each items as item (item.kind)}
				<li class="flex flex-col gap-1">
					<p class="wrap-anywhere text-body text-ink">{item.kind}</p>
					{#if item.schedule}
						<p class="wrap-anywhere text-body text-ink-muted">
							{m.tasks_next_due({ when: when(item.schedule.nextDueAt) })}
						</p>
					{:else}
						<p class="text-body text-ink-muted">{m.tasks_no_schedule()}</p>
					{/if}
					{#if item.lastJob}
						<p class="wrap-anywhere text-body text-ink-muted">
							{stateLabel(item.lastJob.state)} · {m.tasks_admitted({
								when: when(item.lastJob.createdAt)
							})}
						</p>
					{:else}
						<p class="text-body text-ink-muted">{m.tasks_never_run()}</p>
					{/if}
					{#if canRun && item.runNow}
						<div>
							<Button
								variant="primary"
								disabled={starting === item.kind}
								onclick={() => void start(item.kind)}
							>
								{starting === item.kind ? m.tasks_starting() : m.tasks_run()}
							</Button>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
