<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { ApiError, namingSettings, session } from '../../lib/api';
	import Indexers from '../../lib/settings/indexers.svelte';
	import Clients from '../../lib/settings/clients.svelte';
	import Metadata from '../../lib/settings/metadata.svelte';
	import Naming from '../../lib/settings/naming.svelte';
	import Profiles from '../../lib/settings/profiles.svelte';
	import MappingPreview from '../../lib/settings/MappingPreview.svelte';
	import HandlingSettings from '../../lib/settings/HandlingSettings.svelte';
	import IdentityProviders from '../../lib/settings/IdentityProviders.svelte';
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
	// The indexer frame invalidates this key; its data is only a refresh tick the
	// mounted form watches, so the settings surface refetches through the same
	// QueryClient every other projection uses.
	const indexerRefresh = createQuery(() => ({
		queryKey: ['settings-indexers'],
		queryFn: () => Date.now(),
		staleTime: Infinity,
		initialData: 0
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
	// The preview needs a root; the URL's root names the one the operator chose.
	const namingRoot = $derived(page.url.searchParams.get('root') ?? '');
	const naming = createQuery(() => ({
		queryKey: ['settings-naming', namingRoot],
		queryFn: ({ signal }) => namingSettings(namingRoot || undefined, signal),
		enabled: canManage,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const namingDenied = $derived(
		!canManage || (naming.error instanceof ApiError && naming.error.status === 403)
	);
	const namingError = $derived.by(() => {
		if (!naming.isError || namingDenied) return '';
		const status = naming.error instanceof ApiError ? naming.error.status : 0;
		if (status === 401) return m.session_required();
		return m.naming_error();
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
		<Indexers editable={canProviders} refresh={indexerRefresh.data} />
		<Clients />
		<Naming
			view={naming.data}
			pending={canManage && naming.isPending}
			denied={namingDenied}
			error={namingError}
		/>
		<MappingPreview editable={canManage} />
		<HandlingSettings editable={canManage} />
		<IdentityProviders editable={rights.includes('identity:manage')} />
	{/if}
</main>
