<script lang="ts">
	import Calendar from '../../lib/everyday/calendar.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
</script>

<svelte:head><title>{m.calendar_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	<header>
		<h1 class="text-title text-ink">{m.calendar_title()}</h1>
	</header>
	<Calendar />
</main>
