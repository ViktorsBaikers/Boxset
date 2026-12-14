<script lang="ts">
	import type { DiscoverPage } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// One Discover page as text: the shared catalogue rows, this
	// member's own owned/requested badges as words (never colour
	// alone), and a count that already excludes anything this member
	// hid. Empty, loading, denied and unavailable stay distinct.
	type Props = {
		state: 'loading' | 'denied' | 'error' | 'ready';
		page?: DiscoverPage;
		onRetry?: () => void;
	};

	let { state, page, onRetry }: Props = $props();
</script>

<section class="flex flex-col gap-2" aria-labelledby="discover-title">
	<h2 id="discover-title" class="text-control">{m.discover_title()}</h2>
	{#if state === 'loading'}
		<Status>{m.discover_loading()}</Status>
	{:else if state === 'denied'}
		<Status tone="fault">{m.discover_denied()}</Status>
		<p class="text-ink-muted">{m.discover_denied_next()}</p>
	{:else if state === 'error' || !page}
		<Status tone="fault">{m.discover_unavailable()}</Status>
		<p class="text-ink-muted">{m.discover_unavailable_next()}</p>
		{#if onRetry}
			<Button onclick={() => onRetry?.()}>{m.discover_retry()}</Button>
		{/if}
	{:else if page.items.length === 0}
		<p class="text-ink-muted">{m.discover_empty()}</p>
	{:else}
		<p class="text-ink-muted">{m.discover_count()}: {page.total}</p>
		<ul class="flex flex-col gap-1">
			{#each page.items as item (item.key)}
				<li class="flex flex-wrap gap-2">
					<span>{item.title}</span>
					{#if item.owned}
						<Status tone="done">{m.discover_owned_badge()}</Status>
					{/if}
					{#if item.requested}
						<Status>{m.discover_requested_badge()}</Status>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
