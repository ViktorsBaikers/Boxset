<script lang="ts" generics="T">
	import { VList } from 'virtua/svelte';
	import type { Snippet } from 'svelte';

	type Props = {
		data: readonly T[];
		children: Snippet<[item: T, index: number]>;
		label: string;
		itemSize?: number;
		getKey?: (item: T, index: number) => string | number;
		class?: string;
	};

	let { data, children, label, itemSize, getKey, class: className }: Props = $props();
</script>

<!-- A virtualized list. The scroll region is focusable so keyboard users can scroll it;
     each row carries the server total and its position for assistive technology. -->
<VList
	{data}
	{getKey}
	{itemSize}
	{children}
	role="list"
	aria-label={label}
	tabindex={0}
	class={className}
	itemProps={({ index }) => ({
		role: 'listitem',
		'aria-setsize': data.length,
		'aria-posinset': index + 1
	})}
/>
