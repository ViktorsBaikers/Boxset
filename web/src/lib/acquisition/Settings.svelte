<script lang="ts">
	import Indexers from '../settings/indexers.svelte';

	// The acquisition settings surface is the existing configured-source form.
	// This composition adds no second schema, query or save path.
	let { editable, refresh = 0 }: { editable: boolean; refresh?: unknown } = $props();
</script>

<section class="flex flex-col gap-4">
	<Indexers {editable} {refresh} />
</section>
