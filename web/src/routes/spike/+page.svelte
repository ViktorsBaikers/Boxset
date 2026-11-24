<script lang="ts">
	import { QueryClient, createQuery, setQueryClientContext } from '@tanstack/svelte-query';
	import { onDestroy, onMount } from 'svelte';
	import PosterGrid from '../../lib/ui/PosterGrid.svelte';
	import VirtualList from '../../lib/ui/VirtualList.svelte';
	import {
		ACTIVE_KEYS,
		SPIKE_POSTERS,
		SPIKE_ROWS,
		avifPosterUrl,
		createRefetchScheduler,
		eventKey,
		realClock,
		spikePosters,
		spikeRows
	} from '../../lib/spike/fixture';

	// The laboratory owns its QueryClient: the layout's server-state client and the
	// shared event stream never see the synthetic burst, and no media query runs.
	const labClient = new QueryClient({
		defaultOptions: { queries: { retry: 1, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } }
	});
	setQueryClientContext(labClient);

	const rows = spikeRows();
	const posters = spikePosters();
	let posterSrc = $state('');
	let refetches = $state(0);

	// The fixed active-key population. Each query resolves the deterministic
	// fixture, never a network read; the burst refetches them through the
	// coalescing scheduler below.
	for (const key of ACTIVE_KEYS) {
		createQuery(() => ({
			queryKey: ['spike', key],
			queryFn: () => Promise.resolve({ key, rows: SPIKE_ROWS, posters: SPIKE_POSTERS })
		}));
	}

	const scheduler = createRefetchScheduler(realClock, (key, at) => {
		refetches += 1;
		// Laboratory instrumentation: the sampler records the coalesced refetch
		// times from the scheduler's single clock read, never one per event.
		window.dispatchEvent(
			new CustomEvent('boxset-spike-refetch', { detail: { key, at } })
		);
		void labClient.invalidateQueries({ queryKey: ['spike', key] });
	});

	onMount(() => {
		void avifPosterUrl().then((url) => {
			posterSrc = url;
		});
		// The sampler drives the burst with one event per fixture index; the route
		// only ever sees the synthetic population, never a server stream.
		const burst = (event: Event) => {
			const detail = (event as CustomEvent<{ index: number }>).detail;
			scheduler.emit(eventKey(detail.index));
		};
		window.addEventListener('boxset-spike-event', burst);
		return () => {
			window.removeEventListener('boxset-spike-event', burst);
			scheduler.dispose();
		};
	});

	onDestroy(() => labClient.clear());
</script>

<section
	class="flex h-dvh flex-col gap-4 bg-ground p-4 text-ink"
	data-testid="spike-lab"
	data-refetches={refetches}
>
	<h1 class="text-lg font-semibold">Lists spike</h1>
	<p class="text-sm text-ink-muted">
		Laboratory surface: {SPIKE_ROWS} rows, {SPIKE_POSTERS} posters, synthetic fixture only.
	</p>
	<div class="grid min-h-0 flex-1 grid-cols-2 gap-4">
		<VirtualList
			data={rows}
			label="Spike rows"
			itemSize={32}
			getKey={(row) => row.id}
			class="h-full rounded border border-rule bg-board"
		>
			{#snippet children(row)}
				<span class="block truncate px-2 text-sm leading-8">{row.title}</span>
			{/snippet}
		</VirtualList>
		<PosterGrid
			data={posters}
			label="Spike posters"
			columns={5}
			rowSize={120}
			getKey={(poster) => poster.id}
			class="h-full rounded border border-rule bg-board"
		>
			{#snippet children(poster)}
				{#if posterSrc}
					<img
						src={posterSrc}
						alt={poster.title}
						width={64}
						height={96}
						decoding="async"
						class="h-24 w-16 object-cover"
					/>
				{/if}
			{/snippet}
		</PosterGrid>
	</div>
</section>
