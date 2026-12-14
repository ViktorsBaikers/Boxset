<script lang="ts">
	import { onMount } from 'svelte';
	import { getEverydayHome, type EverydayHomePage } from '../api';
	import Attention from './attention.svelte';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Five public Home sections over their original owners. A section
	// whose producer is unavailable says so in words; it never renders
	// as empty inventory. The management Health component below mounts
	// only under its own library:manage gate and never feeds this DTO.
	let { canManage = false, language = 'en' }: { canManage?: boolean; language?: string } = $props();
	const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	let loadState = $state<'loading' | 'ready' | 'error'>('loading');
	let page = $state<EverydayHomePage | null>(null);

	async function load() {
		loadState = 'loading';
		try {
			page = await getEverydayHome(language, zone);
			loadState = 'ready';
		} catch {
			loadState = 'error';
		}
	}
	onMount(() => void load());

	function stateText(state: string): string {
		switch (state) {
			case 'ready':
				return m.home_state_ready();
			case 'empty':
				return m.home_state_empty();
			case 'recovering':
				return m.home_state_recovering();
			default:
				return m.home_state_unavailable();
		}
	}
	function tone(state: string): 'neutral' | 'fault' | 'done' {
		if (state === 'ready') return 'done';
		if (state === 'unavailable') return 'fault';
		return 'neutral';
	}
	function lifecycleText(state: string): string {
		switch (state) {
			case 'starting':
				return m.home_lifecycle_starting();
			case 'recovering':
				return m.home_lifecycle_recovering();
			case 'draining':
				return m.home_lifecycle_draining();
			default:
				return m.home_lifecycle_ready();
		}
	}
</script>

<section aria-labelledby="home-title">
	<h2 id="home-title">{m.home_title()}</h2>
	{#if loadState === 'loading'}
		<p role="status">{m.home_loading()}</p>
	{:else if loadState === 'error' || !page}
		<Status tone="fault">{m.home_error()}</Status>
		<Button variant="ghost" onclick={() => void load()}>{m.home_retry()}</Button>
	{:else}
		<div class="flex flex-col gap-4">
			{#each page.sections ?? [] as section (section.kind)}
				{#if section.attention}
					<section aria-labelledby="home-attention-title">
						<h3 id="home-attention-title">{m.home_attention_title()}</h3>
						<Status tone={tone(section.attention.state)}
							>{stateText(section.attention.state)}</Status
						>
						{#if section.attention.items?.length}
							<p>{lifecycleText(section.attention.items[0].state)}</p>
						{/if}
						<p class="text-data text-ink-muted">{m.home_attention_shared()}</p>
					</section>
				{:else if section.active}
					<section aria-labelledby="home-active-title">
						<h3 id="home-active-title">{m.home_active_title()}</h3>
						<Status tone={tone(section.active.state)}>{stateText(section.active.state)}</Status>
					</section>
				{:else if section.next}
					<section aria-labelledby="home-next-title">
						<h3 id="home-next-title">{m.home_next_title()}</h3>
						<Status tone={tone(section.next.state)}>{stateText(section.next.state)}</Status>
						{#if section.next.state === 'empty'}
							<p>{m.home_next_empty()}</p>
						{:else if section.next.items?.length}
							<ul class="flex flex-col gap-1">
								{#each section.next.items as item (item.titleId + ':' + item.kind + ':' + (item.slotId ?? 0))}
									<li class="text-control">
										{item.titleName}
										{#if item.civilDate || item.sourceDate}
											<span class="text-ink-muted">· {item.civilDate ?? item.sourceDate}</span>
										{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</section>
				{:else if section.recent}
					<section aria-labelledby="home-recent-title">
						<h3 id="home-recent-title">{m.home_recent_title()}</h3>
						<Status tone={tone(section.recent.state)}>{stateText(section.recent.state)}</Status>
					</section>
				{:else if section.health}
					<section aria-labelledby="home-health-title">
						<h3 id="home-health-title">{m.home_health_title()}</h3>
						<Status tone={tone(section.health.state)}>{stateText(section.health.state)}</Status>
						{#if section.health.items?.length}
							<p>{lifecycleText(section.health.items[0].state)}</p>
						{/if}
					</section>
				{/if}
			{/each}
		</div>
	{/if}
	{#if canManage}
		<h3>{m.home_management_title()}</h3>
		<Attention />
	{/if}
</section>
