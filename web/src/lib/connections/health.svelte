<script lang="ts">
	import { ApiError, connectionsHealth, type ConnectionHealth } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let health = $state<ConnectionHealth | null>(null);
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let loadStatus = $state('');

	const overallText = (overall: ConnectionHealth['overall']): string =>
		overall === 'operational'
			? m.health_operational()
			: overall === 'degraded'
				? m.health_degraded()
				: m.health_unconfigured();
	const overallTone = (overall: ConnectionHealth['overall']): 'done' | 'fault' | 'neutral' =>
		overall === 'operational' ? 'done' : overall === 'degraded' ? 'fault' : 'neutral';

	const stateText = (state: string): string =>
		state === 'available'
			? m.health_available()
			: state === 'failed'
				? m.health_failed()
				: state === 'unknown'
					? m.health_unknown()
					: state === 'disabled'
						? m.health_disabled()
						: m.health_untested();
	const stateTone = (state: string): 'done' | 'fault' | 'neutral' =>
		state === 'available' ? 'done' : state === 'failed' ? 'fault' : 'neutral';

	$effect(() => {
		void load();
	});

	async function load(): Promise<void> {
		phase = 'loading';
		try {
			health = await connectionsHealth();
			phase = 'ready';
		} catch (error) {
			phase = 'error';
			loadStatus =
				error instanceof ApiError && error.status === 403
					? m.connections_denied()
					: m.health_error();
		}
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.connhealth_title()}</h2>
	{#if phase === 'loading'}
		<Status>{m.health_loading()}</Status>
	{:else if phase === 'error'}
		<Status tone="fault">{loadStatus}</Status>
	{:else if health}
		<div class="flex flex-wrap items-center gap-3">
			<Status tone={overallTone(health.overall)}>{overallText(health.overall)}</Status>
			{#if health.failedDestinations > 0}
				<p class="text-data text-ink-muted">
					{m.health_failed_count({ count: health.failedDestinations })}
				</p>
			{/if}
		</div>
		<p class="text-data text-ink-muted">
			{health.localInventoryUsable ? m.health_inventory_usable() : m.health_inventory_unusable()}
			·
			{health.independentWorkAdvances
				? m.health_independent_advances()
				: m.health_independent_stalled()}
		</p>
		<ul class="flex flex-col gap-4">
			{#each health.dependencies as dep (dep.key)}
				<li class="rounded-board border border-rule bg-board p-4">
					<div class="flex flex-wrap items-start gap-3">
						<Status tone={stateTone(dep.state)}>{stateText(dep.state)}</Status>
						{#if dep.name}
							<p class="text-data text-ink">{dep.name}</p>
						{:else}
							<p class="text-data text-ink">{m.health_inventory()}</p>
						{/if}
						{#if dep.reason}
							<p class="ms-auto text-data text-ink-muted">{dep.reason}</p>
						{/if}
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</section>
