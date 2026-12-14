<script lang="ts">
	import Search from '../../lib/everyday/search.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
</script>

<svelte:head><title>{m.global_search_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.global_search_title()}</h1>
	<Search />
</main>
