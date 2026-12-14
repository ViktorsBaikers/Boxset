<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { ApiError, listOutcomes, session } from '../../lib/api';
	import OutcomeHistory from '../../lib/connections/outcome.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	const current = createQuery(() => ({
		queryKey: ['notifications-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRead = $derived((current.data?.rights ?? []).includes('connections:read'));
	const history = createQuery(() => ({
		queryKey: ['notification-outcomes'],
		queryFn: ({ signal }) => listOutcomes(signal),
		enabled: canRead,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	// Opening a deep link only selects its row: the GET performs no action.
	const selectedIdentity = $derived(page.url.searchParams.get('outcome') ?? '');
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.outcomes_denied();
	});
</script>

<svelte:head><title>{m.outcomes_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.outcomes_title()}</h1>
	{#if current.isPending || (canRead && history.isPending)}
		<Status>{m.outcomes_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.outcomes_denied()}</Status>
	{:else if history.isError}
		<Status tone="fault">{m.outcomes_error()}</Status>
	{:else}
		<OutcomeHistory outcomes={history.data ?? []} {selectedIdentity} />
	{/if}
</main>
