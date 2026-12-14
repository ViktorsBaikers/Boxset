<script lang="ts">
	import type { QueryClient } from '@tanstack/svelte-query';
	import PosterGrid from '../ui/PosterGrid.svelte';
	import { posterColumns, type ViewOptions } from './display.svelte';
	import Poster from './Poster.svelte';
	import Shelf from './Shelf.svelte';
	import Table from './Table.svelte';
	import type { LibraryRow } from './query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { resolveFocusTarget } from './focus';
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

	let narrow = $state(false);
	$effect(() => {
		const query = window.matchMedia('(max-width: 639px)');
		const sync = () => (narrow = query.matches);
		sync();
		query.addEventListener('change', sync);
		return () => query.removeEventListener('change', sync);
	});
	const width = $derived(narrow ? 390 : 1024);
	const columns = $derived(posterColumns(options.posterSize, width));
	const rowHeight = $derived(
		(columns >= 6 ? 400 : columns === 4 ? 520 : columns === 3 ? 600 : 480) +
			(options.density === 'compact' ? -24 : 0)
	);
	// Slack over the estimated content height keeps the virtual grid free of
	// its own scrollbar, so measured rows cannot oscillate with width.
	const gridHeight = $derived(
		`${Math.ceil(Math.max(1, Math.ceil(items.length / Math.max(1, columns))) * rowHeight * 1.25)}px`
	);

	// Focus lives on a title link. A refetch that removes or recreates the
	// focused row drops focus to the body; restore it to the surviving row,
	// its next or previous neighbour, once the new window has mounted.
	let container: HTMLDivElement | undefined = $state();
	let focusedId: number | undefined;
	let previousIds: number[] = [];
	const titleIdOf = (target: EventTarget | null): number | undefined => {
		const link = target instanceof Element ? target.closest('a') : null;
		const match = link ? /\/movies\/(\d+)$/.exec(new URL(link.href).pathname) : null;
		return match ? Number(match[1]) : undefined;
	};
	const captureFocus = (event: FocusEvent) => {
		focusedId = titleIdOf(event.target);
	};
	const clearMovedFocus = (event: FocusEvent) => {
		const next = event.relatedTarget;
		if (focusedId !== undefined && !(next instanceof Node && container?.contains(next)))
			focusedId = undefined;
	};
	$effect(() => {
		const ids = items.map((row) => row.id);
		const focused = focusedId;
		const lost =
			container !== undefined &&
			focused !== undefined &&
			(document.activeElement === document.body || document.activeElement === null);
		if (lost) {
			const target = resolveFocusTarget(previousIds, focused, ids);
			if (target.kind !== 'control')
				container?.querySelector<HTMLAnchorElement>(`a[href$="/movies/${target.id}"]`)?.focus();
		}
		previousIds = ids;
	});
</script>

<!-- One loaded page set, three renderers. The wrappers own list semantics,
     keyboard scrolling and per-item position over the loaded rows; the
     server total stays in the Library header. -->
<div
	bind:this={container}
	onfocusin={captureFocus}
	onfocusout={clearMovedFocus}
	style={options.view === 'posters' ? `height: ${gridHeight}` : undefined}
>
	{#if options.view === 'posters'}
		<PosterGrid
			data={items}
			label={m.library_display_posters()}
			{columns}
			rowSize={rowHeight}
			getKey={(row) => row.id}
			class="w-full"
		>
			{#snippet children(row: LibraryRow)}
				<div
					class="overflow-hidden rounded-cover border border-rule bg-board"
					style={`height: ${rowHeight}px`}
				>
					<Poster {row} {resolvedLanguage} {options} {queryClient} />
				</div>
			{/snippet}
		</PosterGrid>
	{:else if options.view === 'shelf'}
		<Shelf {items} {resolvedLanguage} {options} {queryClient} />
	{:else}
		<Table {items} {resolvedLanguage} {options} />
	{/if}
</div>
