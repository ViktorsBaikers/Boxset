<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Status from '../ui/Status.svelte';
	import type { HouseholdModuleState } from '../api';

	let { state }: { state: HouseholdModuleState['state'] } = $props();

	const text = $derived(
		state === 'stopping'
			? m.household_module_stopping()
			: state === 'disabled'
				? m.household_module_disabled()
				: undefined
	);
</script>

{#if text}
	<Status tone="fault">{text}</Status>
{/if}
