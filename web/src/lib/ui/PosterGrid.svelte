<script lang="ts" generics="T">
	import { VList } from 'virtua/svelte';
	import type { Snippet } from 'svelte';

	type Props = {
		data: readonly T[];
		children: Snippet<[item: T, index: number]>;
		label: string;
		columns: number;
		rowSize?: number;
		getKey?: (item: T, index: number) => string | number;
		class?: string;
	};

	let {
		data,
		children: renderCell,
		label,
		columns,
		rowSize,
		getKey,
		class: className
	}: Props = $props();

	type Row = { start: number; items: readonly T[] };

	const rows = $derived.by(() => {
		if (!Number.isInteger(columns) || columns < 1) {
			throw new Error('PosterGrid columns must be a positive integer');
		}
		const out: Row[] = [];
		for (let start = 0; start < data.length; start += columns) {
			out.push({ start, items: data.slice(start, start + columns) });
		}
		return out;
	});

	const rowKey = $derived(getKey ? (row: Row) => getKey(data[row.start], row.start) : undefined);
</script>

<!-- A virtualized poster grid: rows of cells, one listitem per poster with the server
     total and its position. Rows are presentation only; the list owns the semantics. -->
<VList
	data={rows}
	getKey={rowKey}
	itemSize={rowSize}
	role="list"
	aria-label={label}
	tabindex={0}
	class={className}
	itemProps={() => ({
		role: 'presentation',
		class: 'grid gap-2',
		style: { 'grid-template-columns': `repeat(${columns}, minmax(0, 1fr))` }
	})}
>
	{#snippet children(row)}
		{#each row.items as item, col (row.start + col)}
			<div role="listitem" aria-setsize={data.length} aria-posinset={row.start + col + 1}>
				{@render renderCell(item, row.start + col)}
			</div>
		{/each}
	{/snippet}
</VList>
