<script lang="ts">
	import { createQuery, QueryClient, QueryClientProvider } from '@tanstack/svelte-query';
	import { onMount, type Snippet } from 'svelte';
	import '../app.css';
	import { ApiError, type EventsIdentity, type Session } from '../lib/api';
	import { leaveEvents, startEvents, stopEvents } from '../lib/events/client';
	import { access, type Access } from '../lib/session';
	import Shell from '../lib/shell/Shell.svelte';

	let { children }: { children: Snippet } = $props();

	// Server state lives only here. Mutations are never retried; a read retries once on a
	// network error.
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: 1, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } }
	});

	// The confirming reader lives in the layout, not on one route: a direct load on any
	// route creates it, and the home route's own reader dedupes onto the same key. It
	// mirrors the home reader's connectivity gates and counter bumps, and adopts the
	// home counter when its reader moves first, so the shared key never splits.
	let online = $state(navigator.onLine);
	let visible = $state(document.visibilityState === 'visible');
	let confirmation = $state(0);
	createQuery(
		() => ({
			queryKey: ['access', confirmation],
			queryFn: ({ signal }) => access(signal),
			enabled: online && visible,
			networkMode: 'always',
			retry: false,
			gcTime: 0,
			staleTime: 0,
			refetchOnWindowFocus: 'always'
		}),
		() => queryClient
	);
	function retry() {
		online = navigator.onLine;
		confirmation++;
	}
	function visibility() {
		visible = document.visibilityState === 'visible';
		retry();
	}

	let readySession = $state<Session | undefined>(undefined);

	// The stream belongs to the app, not to a route. This tab confirms only with the
	// values its own session response carries, and the client invalidates through this
	// one QueryClient, never a second instance.
	onMount(() => {
		const projection = () => {
			const queries = queryClient.getQueryCache().findAll({ queryKey: ['access'] });
			// The home reader can move the shared counter without a DOM event (its
			// Retry button); adopt its next suffix so both readers stay on the one key.
			for (const query of queries) {
				const suffix = query.queryKey[1];
				if (typeof suffix === 'number' && suffix === confirmation + 1) confirmation = suffix;
			}
			let confirmed: Session | undefined;
			for (const query of queries) {
				const data = query.state.data as Access | undefined;
				const session = data?.state === 'ready' ? data.session : undefined;
				if (!session?.installId) continue;
				confirmed = session;
				const identity: EventsIdentity = {
					installId: session.installId,
					userId: session.user?.id ?? 0,
					restoreEpoch: session.restoreEpoch
				};
				startEvents(identity, queryClient);
				break;
			}
			readySession = confirmed;
			if (confirmed) return;
			// A confirmation in flight is not a lost identity: the stream waits for the
			// authoritative answer instead of being ended by every refetch it starts.
			if (queries.some((query) => query.state.fetchStatus === 'fetching')) return;
			// A settled authorization refusal is the only loss that ends the shared
			// stream for every tab. No access query left means this tab only left its
			// route, and a public lifecycle state or a network error is not a loss.
			if (
				queries.some((query) => {
					const error = query.state.error;
					return error instanceof ApiError && (error.status === 401 || error.status === 403);
				})
			)
				stopEvents();
			else leaveEvents();
		};
		const unsubscribe = queryClient.getQueryCache().subscribe(projection);
		// A closing document is this tab leaving: without the signal its port would stay
		// confirmed in the worker, so the installation's stream could outlive every tab.
		const unload = () => leaveEvents();
		window.addEventListener('pagehide', unload);
		return () => {
			window.removeEventListener('pagehide', unload);
			unsubscribe();
		};
	});
</script>

<svelte:window ononline={retry} onoffline={retry} />
<svelte:document onvisibilitychange={visibility} />

<QueryClientProvider client={queryClient}>
	<Shell open={readySession !== undefined}>{@render children()}</Shell>
</QueryClientProvider>
