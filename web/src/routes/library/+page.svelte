<script lang="ts">
	import { createInfiniteQuery, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { onDestroy, onMount, untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import {
		ApiError,
		createLibrary,
		indexers as listIndexers,
		libraryConfigurations,
		membershipComparison,
		removeMembership,
		session,
		seriesCalendar,
		versionDestination,
		versionState
	} from '../../lib/api';
	import { libraryScope } from '../../lib/session';
	import {
		canCommitProtected,
		currentProtectedCommit,
		persistLibraryPage,
		restoreLibraryPage,
		type ProtectedCommit
	} from '../../lib/restoration.svelte';
	import {
		libraryQueryKey,
		seriesCalendarOptions,
		seriesCalendarQueryKey,
		type LibraryQuery
	} from '../../lib/library/query';
	import { createCalendarClock } from '../../lib/series/calendar-clock.svelte';
	import Tonight from '../../lib/series/Tonight.svelte';
	import TonightVisibility from '../../lib/series/TonightVisibility.svelte';
	import Destination from '../../lib/versions/Destination.svelte';
	import VersionState from '../../lib/versions/VersionState.svelte';
	import Libraries from '../../lib/versions/Libraries.svelte';
	import MovieLibrary from '../../lib/movies/library.svelte';
	import PosterLibrary from '../../lib/library/Library.svelte';
	import SearchModal from '../../lib/movies/search-modal.svelte';
	import Button from '../../lib/ui/Button.svelte';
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
	// The poster page binds the installation and current representation before
	// it reads; no cached page paints without a confirmed session.
	const browseScope = $derived.by(() => (current.data ? libraryScope(current.data) : undefined));
	// The exact query the poster page runs for an empty search box.
	const browseQuery: LibraryQuery = { language: 'en', sort: 'title', direction: 'asc', limit: 50 };
	const queryClient = useQueryClient();
	let restoredFor = $state('');
	$effect(() => {
		const sessionNow = current.data;
		const scope = browseScope;
		const commit = currentProtectedCommit();
		if (!sessionNow || !scope || !commit || !canRead) return;
		const stamp = `${commit.generation}:${scope.installId}:${scope.userId}:${scope.restoreEpoch}:${scope.permissionKey}`;
		if (restoredFor === stamp) return;
		restoredFor = stamp;
		let cancelled = false;
		void (async () => {
			const data = await restoreLibraryPage({
				commit,
				session: sessionNow,
				scope,
				query: browseQuery
			});
			if (cancelled || !data) return;
			if (!canCommitProtected(commit, sessionNow, scope)) return;
			const key = libraryQueryKey(scope, browseQuery);
			if (queryClient.getQueryData(key) === undefined) queryClient.setQueryData(key, data);
		})();
		return () => {
			cancelled = true;
		};
	});
	$effect(() => {
		const sessionNow = current.data;
		const scope = browseScope;
		const commit = currentProtectedCommit() as ProtectedCommit | undefined;
		if (!sessionNow || !scope || !commit || !canRead) return;
		const key = libraryQueryKey(scope, browseQuery);
		let lastWritten = '';
		const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
			if (event.type !== 'updated' || JSON.stringify(event.query.queryKey) !== JSON.stringify(key))
				return;
			const data = event.query.state.data as
				Parameters<typeof persistLibraryPage>[0]['data'] | undefined;
			if (!data || event.query.state.status !== 'success') return;
			const fingerprint = JSON.stringify(data.pages[0] ?? null);
			if (fingerprint === lastWritten) return;
			lastWritten = fingerprint;
			void persistLibraryPage({ commit, session: sessionNow, scope, query: browseQuery, data });
		});
		return unsubscribe;
	});
	// Search needs the release API and its indexer sources: one right alone
	// leaves no working entry point, so no entry is shown.
	const canSearch = $derived(canManage && rights.includes('providers:manage'));
	const sources = createQuery(() => ({
		queryKey: ['release-search', 'indexers'],
		queryFn: ({ signal }) => listIndexers(signal),
		enabled: canSearch,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const sourceList = $derived(sources.data ?? []);
	const sourcesReady = $derived(sources.isSuccess && sourceList.length > 0);
	let query = $state('');
	let submitted = $state('');
	let destinationSlotInput = $state('');
	let destinationSlot = $state(0);
	const destination = createQuery(() => ({
		queryKey: ['version-destination', destinationSlot],
		queryFn: ({ signal }) => versionDestination(destinationSlot, signal),
		enabled: canRead && destinationSlot > 0,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const destinationDenied = $derived.by(() => {
		const status = destination.error instanceof ApiError ? destination.error.status : 0;
		return status === 401 || status === 403;
	});
	const destinationFailed = $derived(destination.isError && !destinationDenied);
	const versionSt = createQuery(() => ({
		queryKey: ['version-state', destinationSlot],
		queryFn: ({ signal }) => versionState(destinationSlot, signal),
		enabled: canRead && destinationSlot > 0,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const versionStateDenied = $derived.by(() => {
		const status = versionSt.error instanceof ApiError ? versionSt.error.status : 0;
		return status === 401 || status === 403;
	});
	const versionStateFailed = $derived(versionSt.isError && !versionStateDenied);
	const libraries = createQuery(() => ({
		queryKey: ['library-configurations'],
		queryFn: ({ signal }) => libraryConfigurations(signal),
		enabled: canRead,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	let comparison = $state<Awaited<ReturnType<typeof membershipComparison>>>([]);

	// Tonight is the current civil day from the one calendar clock, read
	// through the same series-calendar factory as the calendar page.
	const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	const tonightClock = createCalendarClock({ zone: browserZone });
	onMount(() => {
		tonightClock.start();
		return () => tonightClock.dispose();
	});
	onDestroy(() => tonightClock.dispose());
	const tonightNow = $derived.by(() => {
		void tonightClock.generation;
		return new Date();
	});
	const tonightRequest = $derived({
		query: {
			view: 'agenda' as const,
			startDate: tonightClock.today,
			days: 1,
			zone: tonightClock.zone,
			state: 'all' as const,
			precision: 'scheduled' as const,
			limit: 50
		}
	});
	const tonightQuery = createInfiniteQuery(() => ({
		...(browseScope && canRead
			? seriesCalendarOptions(browseScope, tonightRequest)
			: {
					queryKey: ['series-tonight', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					initialPageParam: '',
					getNextPageParam: () => undefined,
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && browseScope !== undefined && tonightClock.today !== ''
	}));
	const tonightUnknown = createQuery(() => ({
		...(browseScope && canRead
			? {
					queryKey: seriesCalendarQueryKey(browseScope, {
						query: { ...tonightRequest.query, precision: 'unknown' as const }
					}),
					queryFn: ({ signal }: { signal?: AbortSignal }) =>
						seriesCalendar(
							{ query: { ...tonightRequest.query, precision: 'unknown' as const } },
							signal
						),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}
			: {
					queryKey: ['series-tonight-unknown', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && browseScope !== undefined && tonightClock.today !== ''
	}));
	const tonightStale = $derived(
		tonightQuery.data?.pages[0] !== undefined &&
			tonightQuery.data.pages[0].interval.startDate !== tonightClock.today
	);
	const tonightStatus = $derived<'loading' | 'error' | 'denied' | 'ready'>(
		tonightQuery.isPending || tonightUnknown.isPending || tonightStale
			? 'loading'
			: !canRead ||
				  (tonightQuery.error instanceof ApiError &&
						(tonightQuery.error.status === 401 || tonightQuery.error.status === 403))
				? 'denied'
				: tonightQuery.isError
					? 'error'
					: 'ready'
	);
	const tonightRetry = () =>
		untrack(() => {
			void tonightQuery.refetch();
			void tonightUnknown.refetch();
		});

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.library_denied();
		return m.library_error();
	});
	const sessionDenied = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		return status === 401 || status === 403;
	});
</script>

<svelte:head><title>{m.library_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	{#if current.isPending}
		<Status>{m.library_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
		{#if sessionDenied}
			<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a
			>
		{:else}
			<Button variant="ghost" onclick={() => void current.refetch()}>{m.search_retry()}</Button>
		{/if}
	{:else if !canRead}
		<Status tone="fault">{m.library_denied()}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
	{:else}
		{#if canSearch}
			<form
				class="flex flex-wrap items-end gap-2"
				onsubmit={(event) => {
					event.preventDefault();
					submitted = query.trim();
				}}
			>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.search_query()}
					<input
						type="text"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={query}
					/>
				</label>
				<Button type="submit" variant="primary" disabled={!query.trim() || !sourcesReady}>
					{m.search_submit()}
				</Button>
			</form>
			{#if sources.isPending}
				<Status>{m.search_sources_loading()}</Status>
			{:else if sources.isError}
				<Status tone="fault">{m.search_sources_error()}</Status>
				<Button
					variant="ghost"
					aria-label={m.search_sources_retry_list()}
					onclick={() => void sources.refetch()}>{m.search_retry()}</Button
				>
			{:else if sourceList.length === 0}
				<Status>{m.search_sources_empty()}</Status>
			{/if}
			{#if submitted}
				{#key submitted}
					<SearchModal query={submitted} indexers={sourceList} onclose={() => (submitted = '')} />
				{/key}
			{/if}
		{/if}
		<TonightVisibility>
			<Tonight
				status={tonightStatus}
				pages={tonightQuery.data?.pages ?? []}
				unknownItems={tonightUnknown.data?.items ?? []}
				today={tonightClock.today}
				now={tonightNow}
				onRetry={tonightRetry}
			/>
		</TonightVisibility>
		<PosterLibrary scope={browseScope} language="en" enabled={canRead} />
		<MovieLibrary editable={canManage} />
		<Libraries
			configurations={libraries.data ?? []}
			{comparison}
			loading={libraries.isPending}
			error={libraries.isError ? m.libraries_config_error() : undefined}
			{canManage}
			onCreate={async (name, profileName, templateKey) => {
				await createLibrary({
					name,
					templates: [{ key: templateKey, primary: true }],
					defaults: { monitored: true, profileName, namingLanguage: 'en', searchLanguage: 'en' },
					restrictions: []
				});
				await libraries.refetch();
			}}
			onCompare={async (libraryId, titleId) => {
				comparison = await membershipComparison(libraryId, titleId);
			}}
			onRemoveMembership={async (libraryId, titleId) => {
				const cfg = (libraries.data ?? []).find((c) => c.id === libraryId);
				await removeMembership(libraryId, titleId, cfg?.revision ?? 1);
				comparison = [];
				await libraries.refetch();
			}}
		/>
		{#if canRead}
			<form
				class="flex flex-wrap items-end gap-2"
				onsubmit={(event) => {
					event.preventDefault();
					const parsed = Number.parseInt(destinationSlotInput.trim(), 10);
					destinationSlot = Number.isInteger(parsed) && parsed > 0 ? parsed : 0;
					if (
						destinationSlot > 0 &&
						destinationSlot === Number.parseInt(destinationSlotInput.trim(), 10)
					)
						void destination.refetch();
				}}
			>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.version_destination_title()}
					<input
						type="number"
						min="1"
						inputmode="numeric"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={destinationSlotInput}
					/>
				</label>
				<Button type="submit" variant="ghost" disabled={!destinationSlotInput.trim()}>
					{m.version_destination_title()}
				</Button>
			</form>
			{#if destinationSlot > 0}
				<Destination
					binding={destination.data}
					loading={destination.isPending}
					denied={destinationDenied}
					failed={destinationFailed}
					onretry={() => void destination.refetch()}
				/>
				<VersionState
					state={versionSt.data}
					loading={versionSt.isPending}
					denied={versionStateDenied}
					failed={versionStateFailed}
					onretry={() => void versionSt.refetch()}
				/>
			{/if}
		{/if}
	{/if}
</main>
