<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { libraryScope } from '../../lib/session';
	import { discoverModes, discoverOptions } from '../../lib/discover/query';
	import type { DiscoverMode } from '../../lib/discover/query';
	import Discover from '../../lib/discover/discover.svelte';
	import { ApiError, session } from '../../lib/api';
	import Button from '../../lib/ui/Button.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Discover over the shared catalogue. The mode and this member's
	// own hide options are the only inputs; identity never enters the
	// request, so another member's requests cannot shape the page,
	// its count or its cursor.
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const scope = $derived(current.data ? libraryScope(current.data) : undefined);

	let mode: DiscoverMode = $state('trending');
	let scopeText: string = $state('');
	let seed: string = $state('');
	let hideOwned: boolean = $state(false);
	let hideRequested: boolean = $state(false);

	const page = createQuery(() => ({
		...(scope
			? discoverOptions(scope, {
					mode,
					scope: scopeText,
					seed,
					hideOwned,
					hideRequested
				})
			: {
					queryKey: ['discover', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed'))
				}),
		enabled: scope !== undefined
	}));

	const pageState = $derived(
		page.isPending
			? 'loading'
			: page.isError &&
				  page.error instanceof ApiError &&
				  (page.error.status === 401 || page.error.status === 403)
				? 'denied'
				: page.isError
					? 'error'
					: 'ready'
	);

	function modeLabel(value: DiscoverMode): string {
		switch (value) {
			case 'trending':
				return m.discover_mode_trending();
			case 'upcoming':
				return m.discover_mode_upcoming();
			case 'popular':
				return m.discover_mode_popular();
			case 'network-studio':
				return m.discover_mode_network_studio();
			case 'seasonal-anime':
				return m.discover_mode_seasonal_anime();
			case 'recommendation':
				return m.discover_mode_recommendation();
		}
	}
</script>

<div class="flex flex-col gap-4">
	<div class="flex flex-wrap gap-2" role="group" aria-label={m.discover_title()}>
		{#each discoverModes as value (value)}
			<Button
				aria-pressed={mode === value}
				onclick={() => {
					mode = value;
				}}>{modeLabel(value)}</Button
			>
		{/each}
	</div>

	{#if mode === 'network-studio'}
		<label class="flex flex-col gap-1">
			<span>{m.discover_mode_network_studio()}</span>
			<input
				type="text"
				placeholder="HBO"
				value={scopeText}
				oninput={(e) => (scopeText = e.currentTarget.value)}
			/>
		</label>
	{:else if mode === 'recommendation'}
		<label class="flex flex-col gap-1">
			<span>{m.discover_mode_recommendation()}</span>
			<input type="text" value={seed} oninput={(e) => (seed = e.currentTarget.value)} />
		</label>
	{/if}

	<label class="flex items-center gap-2">
		<input
			type="checkbox"
			checked={hideOwned}
			onchange={(e) => (hideOwned = e.currentTarget.checked)}
		/>
		<span>{m.discover_hide_owned()}</span>
	</label>
	<label class="flex items-center gap-2">
		<input
			type="checkbox"
			checked={hideRequested}
			onchange={(e) => (hideRequested = e.currentTarget.checked)}
		/>
		<span>{m.discover_hide_requested()}</span>
	</label>

	<Discover state={pageState} page={page.data} onRetry={() => void page.refetch()} />
</div>
