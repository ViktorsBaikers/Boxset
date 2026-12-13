<script module lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import type { LibraryRow } from './query';

	// The row words every view shares: the eligible name or its fixed reason,
	// and the state word. Status is never colour alone.
	export function libraryRowName(row: LibraryRow): string {
		if (row.name) return row.name;
		return row.nameUnavailableReason === 'rights_unavailable'
			? m.movie_reason_rights_unavailable()
			: row.nameUnavailableReason === 'identity_conflict'
				? m.movie_reason_identity_conflict()
				: m.library_posters_unavailable();
	}

	export function libraryMediaLabel(state: string): string {
		if (state === 'on_disk') return m.library_on_disk();
		if (state === 'upgrade') return m.library_upgrade();
		if (state === 'live') return m.series_state_available();
		if (state === 'unaired') return m.series_state_unaired();
		return m.library_missing();
	}

	export function librarySpineLabel(row: LibraryRow): string | undefined {
		return row.spine.marks.length > 0
			? m.library_posters_spine({
					shown: String(row.spine.marks.length),
					full: String(row.spine.fullCount)
				})
			: undefined;
	}
</script>

<script lang="ts">
	import { resolve } from '$app/paths';
	import type { QueryClient } from '@tanstack/svelte-query';
	import Artwork from '../media/Artwork.svelte';
	import type { ViewOptions } from './display.svelte';
	import type { LibraryRow as LibRow } from './query';

	let {
		row,
		resolvedLanguage,
		options,
		queryClient = undefined
	}: {
		row: LibRow;
		resolvedLanguage: string;
		options: ViewOptions;
		queryClient?: QueryClient;
	} = $props();

	type Colour = [number, number, number];
	// Rows carry no published evidence today; absent fields fall back to the
	// descriptor evidence inside Artwork, never a caller derivation.
	const evidence = $derived.by(() => {
		const r = row as unknown as { thumbhash?: string; fill?: Colour; ink?: Colour };
		return {
			thumbhash: r.thumbhash,
			palette: r.fill && r.ink ? { fill: r.fill, ink: r.ink } : undefined
		};
	});
	const name = $derived(libraryRowName(row));
	const spine = $derived(librarySpineLabel(row));
	const compact = $derived(options.density === 'compact');
</script>

<div class={compact ? 'flex flex-col gap-1 p-2' : 'flex flex-col gap-2 p-3'}>
	<Artwork
		titleId={row.id}
		{name}
		thumbhash={evidence.thumbhash}
		palette={evidence.palette}
		{queryClient}
	/>
	{#if options.showTitle}
		<a
			class="text-control text-ink underline decoration-rule hover:decoration-ink"
			href={resolve('/movies/[id]', { id: String(row.id) })}
			lang={resolvedLanguage}
			dir="auto"
		>
			{name}
		</a>
	{/if}
	<p class="text-data text-ink-muted">{libraryMediaLabel(row.mediaState)}</p>
	{#if options.showMonitored}
		<p class="text-data text-ink-muted">
			{row.monitored ? m.library_monitored() : m.library_unmonitored()}
		</p>
	{/if}
	{#if options.showProfile}
		<p class="text-data text-ink-muted" dir="auto">{row.profile}</p>
	{/if}
	{#if spine}
		<p class="text-data text-ink-muted">{spine}</p>
	{/if}
</div>
