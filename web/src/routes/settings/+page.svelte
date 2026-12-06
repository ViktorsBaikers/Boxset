<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { ApiError, session } from '../../lib/api';
	import Metadata from '../../lib/settings/metadata.svelte';
	import Profiles from '../../lib/settings/profiles.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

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
	const canProviders = $derived(rights.includes('providers:manage'));
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.settings_profiles_denied();
		return m.settings_profiles_error();
	});
</script>

<svelte:head><title>{m.settings_profiles_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.settings_profiles_title()}</h1>
	{#if current.isPending}
		<Status>{m.settings_profiles_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.settings_profiles_denied()}</Status>
	{:else}
		<Profiles editable={canManage} />
		<Metadata editable={canProviders} />
	{/if}
</main>
