<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { ApiError, session } from '../../../lib/api';
	import Catalogue from '../../../lib/files/Catalogue.svelte';
	import Path from '../../../lib/files/Path.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const rights = $derived(current.data?.rights ?? []);
	const canRead = $derived(rights.includes('library:read'));
	const canManage = $derived(rights.includes('library:manage'));
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.files_catalogue_denied();
		return m.files_catalogue_error();
	});
</script>

<svelte:head><title>{m.files_catalogue_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.files_catalogue_title()}</h1>
	{#if current.isPending}
		<Status>{m.files_catalogue_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.files_catalogue_denied()}</Status>
	{:else}
		<Catalogue editable={canManage} />
		<Path editable={canRead} />
	{/if}
</main>
