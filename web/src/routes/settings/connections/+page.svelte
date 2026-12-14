<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { ApiError, session } from '../../../lib/api';
	import Connections from '../../../lib/connections/connections.svelte';
	import ConnectionsHealth from '../../../lib/connections/health.svelte';
	import PushNotifications from '../../../lib/connections/push.svelte';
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
	const canRead = $derived(rights.includes('connections:read'));
	const canManage = $derived(rights.includes('connections:write'));
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.connections_denied();
	});
</script>

<svelte:head><title>{m.connections_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.connections_title()}</h1>
	{#if current.isPending}
		<Status>{m.connections_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.connections_denied()}</Status>
	{:else}
		<Connections editable={canManage} />
		<ConnectionsHealth />
		<PushNotifications vapidPublicKey={null} />
	{/if}
</main>
