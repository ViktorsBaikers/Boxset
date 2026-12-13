<script lang="ts">
	import { resolve } from '$app/paths';
	import type { QueryClient } from '@tanstack/svelte-query';
	import Artwork from '../media/Artwork.svelte';
	import VirtualList from '../ui/VirtualList.svelte';
	import type { ViewOptions } from './display.svelte';
	import { libraryMediaLabel, libraryRowName, librarySpineLabel } from './Poster.svelte';
	import type { LibraryRow } from './query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		items,
		resolvedLanguage,
		options,
		queryClient = undefined
	}: {
		items: LibraryRow[];
		resolvedLanguage: string;
		options: ViewOptions;
		queryClient?: QueryClient;
	} = $props();

	const compact = $derived(options.density === 'compact');
</script>

<div
	class="w-full rounded-cover border border-rule bg-board"
	style="height: calc(var(--spacing-1, 0.25rem) * 96)"
>
	<VirtualList
		data={items}
		label={m.library_display_shelf()}
		itemSize={compact ? 64 : 80}
		class="w-full"
	>
		{#snippet children(row: LibraryRow)}
			<div
				class={compact ? 'flex items-start gap-2 px-2 py-1' : 'flex items-start gap-3 px-3 py-2'}
				style={`height: ${compact ? 64 : 80}px`}
			>
				<Artwork titleId={row.id} name={libraryRowName(row)} variant="thumb" {queryClient} />
				<div class="flex min-w-0 flex-col gap-1">
					{#if options.showTitle}
						<a
							class="text-control text-ink underline decoration-rule hover:decoration-ink"
							href={resolve('/movies/[id]', { id: String(row.id) })}
							lang={resolvedLanguage}
							dir="auto"
						>
							{libraryRowName(row)}
						</a>
					{/if}
					<p class="text-data text-ink-muted">
						{libraryMediaLabel(row.mediaState)}{options.showMonitored
							? ` · ${row.monitored ? m.library_monitored() : m.library_unmonitored()}`
							: ''}{options.showProfile ? ` · ${row.profile}` : ''}
					</p>
					{#if librarySpineLabel(row)}
						<p class="text-data text-ink-muted">{librarySpineLabel(row)}</p>
					{/if}
				</div>
			</div>
		{/snippet}
	</VirtualList>
</div>
