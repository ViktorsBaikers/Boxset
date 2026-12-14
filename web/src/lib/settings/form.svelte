<script lang="ts">
	import type { Snippet } from 'svelte';

	type Props = {
		label: string;
		children: Snippet;
	};

	let { label, children }: Props = $props();

	// Temporary disclosure only: the open state lives in this component and
	// is never persisted. A persisted per-user advanced switch is a separate
	// owner and does not belong here.
	let open = $state(false);
</script>

<button
	type="button"
	class="text-control text-ink-muted underline-offset-4 hover:text-ink hover:underline"
	aria-expanded={open}
	onclick={() => (open = !open)}
>
	{label}
</button>
{#if open}
	{@render children()}
{/if}
