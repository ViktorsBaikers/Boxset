<script lang="ts">
	import TonightVisibility from '../../../lib/series/TonightVisibility.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';
</script>

<svelte:head><title>{m.series_tonight_settings_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.series_tonight_settings_title()}</h1>
	<p class="text-body text-ink-muted">{m.series_tonight_settings_intro()}</p>
	<TonightVisibility standalone />
</main>
