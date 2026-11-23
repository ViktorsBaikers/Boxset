<script lang="ts">
	import { Tabs } from 'bits-ui';
	import type { Snippet } from 'svelte';

	type Tab = { value: string; label: string; content: Snippet };

	type Props = {
		tabs: Tab[];
		label: string;
		value?: string;
		onValueChange?: (value: string) => void;
	};

	let { tabs, label, value = $bindable(tabs[0]?.value), onValueChange }: Props = $props();
</script>

<!-- APG tabs: roving focus and arrow-key selection come from Bits UI; the selected
     state is carried by the data-state variant, never by colour alone. -->
<Tabs.Root bind:value {onValueChange} class="flex flex-col gap-3">
	<Tabs.List aria-label={label} class="flex gap-1 border-b border-rule">
		{#each tabs as tab (tab.value)}
			<Tabs.Trigger
				value={tab.value}
				class={[
					'rounded-t-control border-b-2 border-transparent px-3 py-2 text-control text-ink-muted',
					'transition-colors motion-reduce:transition-none',
					'hover:text-ink',
					'data-[state=active]:border-ink data-[state=active]:text-ink',
					'disabled:cursor-not-allowed disabled:opacity-60'
				]}
			>
				{tab.label}
			</Tabs.Trigger>
		{/each}
	</Tabs.List>
	{#each tabs as tab (tab.value)}
		<Tabs.Content value={tab.value} class="text-body text-ink">
			{@render tab.content()}
		</Tabs.Content>
	{/each}
</Tabs.Root>
