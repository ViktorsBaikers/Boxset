<script lang="ts">
	import { resolve } from '$app/paths';
	import VirtualList from '../ui/VirtualList.svelte';
	import type { ColumnKey, ViewOptions } from './display.svelte';
	import { libraryMediaLabel, libraryRowName, librarySpineLabel } from './Poster.svelte';
	import type { LibraryRow } from './query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		items,
		resolvedLanguage,
		options
	}: {
		items: LibraryRow[];
		resolvedLanguage: string;
		options: ViewOptions;
	} = $props();

	const columnLabels: Record<ColumnKey, string> = {
		title: m.library_display_column_title(),
		status: m.library_display_column_status(),
		monitored: m.library_display_column_monitored(),
		profile: m.library_display_column_profile(),
		kind: m.library_display_column_kind(),
		size: m.library_display_column_size(),
		spine: m.library_display_column_spine()
	};

	const visible = $derived(options.columns.filter((column) => column.visible));
	const compact = $derived(options.density === 'compact');

	function cell(key: ColumnKey, row: LibraryRow): string {
		switch (key) {
			case 'title':
				return libraryRowName(row);
			case 'status':
				return libraryMediaLabel(row.mediaState);
			case 'monitored':
				return row.monitored ? m.library_monitored() : m.library_unmonitored();
			case 'profile':
				return row.profile;
			case 'kind':
				return row.kind === 'series'
					? m.library_display_kind_series()
					: m.library_display_kind_movie();
			case 'size':
				return m.library_display_size({
					size: new Intl.NumberFormat(resolvedLanguage).format(row.sizeBytes)
				});
			case 'spine':
				return librarySpineLabel(row) ?? '';
		}
	}
</script>

<div class="overflow-x-auto rounded-cover border border-rule bg-board">
	<div class="flex min-w-full border-b border-rule" aria-hidden="true">
		{#each visible as column (column.key)}
			<span class="min-w-40 flex-1 px-3 py-2 text-data text-ink-muted">
				{columnLabels[column.key]}
			</span>
		{/each}
	</div>
	<div class="w-full" style="height: calc(var(--spacing-1, 0.25rem) * 96)">
		<VirtualList
			data={items}
			label={m.library_display_table()}
			itemSize={compact ? 44 : 56}
			getKey={(row) => row.id}
			class="w-full"
		>
			{#snippet children(row: LibraryRow)}
				<div class="flex min-w-full" style={`height: ${compact ? 44 : 56}px`}>
					{#each visible as column (column.key)}
						{#if column.key === 'title' && options.showTitle}
							<a
								class="min-w-40 flex-1 px-3 py-2 text-control text-ink underline decoration-rule hover:decoration-ink"
								href={resolve('/movies/[id]', { id: String(row.id) })}
								lang={resolvedLanguage}
								dir="auto"
							>
								{cell(column.key, row)}
							</a>
						{:else}
							<span
								class="min-w-40 flex-1 px-3 py-2 text-data text-ink"
								dir="auto"
								lang={column.key === 'title' ? resolvedLanguage : undefined}
							>
								{cell(column.key, row)}
							</span>
						{/if}
					{/each}
				</div>
			{/snippet}
		</VirtualList>
	</div>
</div>
