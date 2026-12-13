<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { ApiError, session } from '../../../lib/api';
	import Source from '../../../lib/interop/source.svelte';
	import Manager from '../../../lib/interop/manager.svelte';
	import Membership from '../../../lib/interop/sync_membership.svelte';
	import Tags from '../../../lib/interop/sync_tags.svelte';
	import Profiles from '../../../lib/interop/sync_profiles.svelte';
	import Delay from '../../../lib/interop/sync_delay.svelte';
	import Roots from '../../../lib/interop/sync_roots.svelte';
	import Indexers from '../../../lib/interop/sync_indexers.svelte';
	import Clients from '../../../lib/interop/sync_clients.svelte';
	import Formats from '../../../lib/interop/sync_formats.svelte';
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
	const canRead = $derived(rights.includes('providers:manage'));
	const canPreview = $derived(rights.includes('library:manage'));
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.interop_denied();
	});
</script>

<svelte:head><title>{m.interop_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.interop_title()}</h1>
	{#if current.isPending}
		<Status>{m.interop_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<Source editable={canRead} {canPreview} />
		<Manager editable={canRead} />
		<Membership editable={canRead} />
		<Tags editable={canRead} />
		<Profiles editable={canRead} />
		<Delay editable={canRead} />
		<Roots editable={canRead} />
		<Indexers editable={canRead} />
		<Clients editable={canRead} />
		<Formats editable={canRead} />
	{/if}
</main>
