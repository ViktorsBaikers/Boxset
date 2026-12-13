<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { ApiError, getRequest, session } from '../../../lib/api';
	import RequestReview from '../../../lib/requests/RequestReview.svelte';
	import StandingScope from '../../../lib/requests/StandingScope.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const id = $derived(Number(page.params.id ?? 0));
	const validId = $derived(Number.isInteger(id) && id > 0);
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRead = $derived(
		(current.data?.rights.includes('requests:read_own') ?? false) &&
			(current.data?.rights.includes('requests:write_own') ?? false)
	);
	const detail = createQuery(() => ({
		queryKey: ['request', id],
		queryFn: ({ signal }) => getRequest(id, signal),
		enabled: canRead && validId,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const notFound = $derived(detail.error instanceof ApiError && detail.error.status === 404);
</script>

<svelte:head><title>{m.requests_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.requests_title()}</h1>
	{#if current.isPending || detail.isPending}
		<Status>{m.requests_loading()}</Status>
	{:else if current.isError || !canRead}
		<Status tone="fault">{m.requests_denied()}</Status>
	{:else if !validId || notFound}
		<Status tone="fault">{m.requests_not_found()}</Status>
	{:else if detail.isError}
		<Status tone="fault">{m.requests_error()}</Status>
	{:else if detail.data}
		<span class="flex flex-col gap-6">
			<RequestReview request={detail.data} />
			<StandingScope request={detail.data} />
		</span>
	{/if}
	<a class="text-control text-ink underline" href={resolve('/requests')}>{m.requests_back()}</a>
</main>
