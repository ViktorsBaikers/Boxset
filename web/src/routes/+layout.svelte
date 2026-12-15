<script lang="ts">
	import { createQuery, QueryClient, QueryClientProvider } from '@tanstack/svelte-query';
	import { onMount, type Snippet } from 'svelte';
	import '../app.css';
	import { m } from '../../.svelte-kit/paraglide/messages.js';
	import { ApiError, getHouseholdModule, type EventsIdentity, type Session } from '../lib/api';
	import { leaveEvents, startEvents, stopEvents } from '../lib/events/client';
	import {
		announceProtectedInvalidation,
		captureProtectedCommit,
		clearRestorationNamespace,
		closeProtectedGate,
		listenForProtectedInvalidation
	} from '../lib/restoration.svelte';
	import { access, libraryScope, type Access } from '../lib/session';
	import { applyUpdate, updateWaiting, watchForUpdates } from '../lib/updates.svelte';
	import Shell from '../lib/shell/Shell.svelte';
	import ModuleState from '../lib/requests/ModuleState.svelte';
	import Navigation from '../lib/everyday/navigation.svelte';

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
		closeProtectedGate();
		online = navigator.onLine;
		confirmation++;
	}
	function visibility() {
		visible = document.visibilityState === 'visible';
		retry();
	}

	let readySession = $state<Session | undefined>(undefined);

	// The household stop is app-wide state: read it only once a
	// session is confirmed, and show its banner above every route.
	// When enabled the banner renders nothing.
	const householdModule = createQuery(
		() => ({
			queryKey: ['household-module'],
			queryFn: ({ signal }) => getHouseholdModule(signal),
			networkMode: 'always',
			retry: false,
			gcTime: 0,
			staleTime: 0,
			enabled: readySession !== undefined
		}),
		() => queryClient
	);

	const householdState = $derived(householdModule.data?.state);

	// The stream belongs to the app, not to a route. This tab confirms only with the
	// values its own session response carries, and the client invalidates through this
	// one QueryClient, never a second instance.
	onMount(() => {
		void watchForUpdates({
			hasPendingMutations: () =>
				queryClient
					.getMutationCache()
					.getAll()
					.some((mutation) => mutation.state.status === 'pending')
		});
		const seenSuffixes: number[] = [confirmation];
		let projecting = false;
		let projectAgain = false;
		const runProjection = () => {
			const queries = queryClient.getQueryCache().findAll({ queryKey: ['access'] });
			// The home reader can move the shared counter without a DOM event (its
			// Retry button). Adopt the largest suffix it is actively fetching, even
			// after several bumps since our last pass; a settled suffix adopts only
			// at exactly confirmation + 1, so far-future settled keys seeded in the
			// shared cache (e.g. 901/902) never move this reader.
			const suffixes = queries
				.map((query) => query.queryKey[1])
				.filter((suffix): suffix is number => typeof suffix === 'number');
			const fetchingMax = Math.max(
				confirmation,
				...queries
					.filter(
						(query) =>
							typeof query.queryKey[1] === 'number' &&
							!seenSuffixes.includes(query.queryKey[1] as number) &&
							query.state.fetchStatus === 'fetching'
					)
					.map((query) => query.queryKey[1] as number)
			);
			for (const suffix of suffixes) seenSuffixes.push(suffix);
			if (fetchingMax > confirmation) confirmation = fetchingMax;
			else if (suffixes.includes(confirmation + 1)) confirmation = confirmation + 1;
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
				const scope = libraryScope(session);
				if (scope) captureProtectedCommit(session, scope);
				break;
			}
			if (confirmed) {
				readySession = confirmed;
				return;
			}
			// A confirmation in flight is not a lost identity: retain the last
			// confirmed session so an in-flight bump never closes the Shell; the
			// stream likewise waits for the authoritative answer.
			const fetching = queries.some((query) => query.state.fetchStatus === 'fetching');
			if (fetching) return;
			// A settled authorization refusal is the only loss that clears the
			// session and ends the shared stream for every tab. A public lifecycle
			// state or a network error retains the last confirmed session.
			const refused = queries.some((query) => {
				const error = query.state.error;
				return error instanceof ApiError && (error.status === 401 || error.status === 403);
			});
			if (refused) {
				const previousScope = readySession ? libraryScope(readySession) : undefined;
				if (previousScope) void clearRestorationNamespace(previousScope);
				readySession = undefined;
				announceProtectedInvalidation();
				stopEvents();
			} else leaveEvents();
		};
		// Cache events fire synchronously inside the writes above (confirmation
		// bumps re-key the access query), so a reentrant run would cascade into
		// nested flushes; coalesce reentrant events into one follow-up pass.
		const projection = () => {
			if (projecting) {
				projectAgain = true;
				return;
			}
			projecting = true;
			try {
				runProjection();
			} finally {
				projecting = false;
			}
			if (projectAgain) {
				projectAgain = false;
				queueMicrotask(projection);
			}
		};
		const unsubscribe = queryClient.getQueryCache().subscribe(projection);
		// A closing document is this tab leaving: without the signal its port would stay
		// confirmed in the worker, so the installation's stream could outlive every tab.
		const unload = () => leaveEvents();
		const unlisten = listenForProtectedInvalidation();
		// A BFCache restore reuses this document: its hidden-to-visible turn
		// runs retry(), which closes the gate before reconfirming.
		window.addEventListener('pagehide', unload);
		return () => {
			window.removeEventListener('pagehide', unload);
			unlisten();
			unsubscribe();
		};
	});
</script>

<svelte:window ononline={retry} onoffline={retry} />
<svelte:document onvisibilitychange={visibility} />

{#if updateWaiting.waiting}
	<div class="flex items-center gap-3 bg-ground px-4 py-2 text-ink" role="status">
		<p class="text-control">{m.update_ready()}</p>
		<button type="button" class="text-control underline" onclick={() => applyUpdate()}>
			{m.update_apply()}
		</button>
	</div>
{/if}
{#if householdState && householdState !== 'enabled'}
	<div class="flex items-center gap-3 bg-ground px-4 py-2">
		<ModuleState state={householdState} />
	</div>
{/if}
<QueryClientProvider client={queryClient}>
	<Navigation enabled={readySession !== undefined} />
	<Shell open={readySession !== undefined}>{@render children()}</Shell>
</QueryClientProvider>
