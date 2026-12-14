<script lang="ts">
	import { createInfiniteQuery, createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { ApiError, searchMovies, session, type SearchResult } from '../api';
	import { libraryScope } from '../session';
	import { libraryQueryOptions, type LibraryRow } from '../library/query';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Setup-independent early read: the shared catalogue and read-only
	// metadata lookup work before onboarding completes, through the same
	// generated page and current session the Library page uses. Nothing
	// here writes: no request, grab, import or progress mutation.
	const language = 'en';

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRead = $derived((current.data?.rights ?? []).includes('library:read'));
	const scope = $derived.by(() => (current.data ? libraryScope(current.data) : undefined));
	const sessionDenied = $derived(
		current.isError &&
			current.error instanceof ApiError &&
			(current.error.status === 401 || current.error.status === 403)
	);

	const list = createInfiniteQuery(() => ({
		...(scope
			? libraryQueryOptions(scope, { language, sort: 'title', direction: 'asc', limit: 50 })
			: {
					queryKey: ['library', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					initialPageParam: { kind: 'first' as const },
					getNextPageParam: () => undefined
				}),
		enabled: canRead && scope !== undefined
	}));
	const items = $derived(list.data?.pages.flatMap((page) => page.items) ?? []);
	const resolvedLanguage = $derived(list.data?.pages[0]?.resolvedLanguage ?? language);
	const listDenied = $derived(
		list.isError &&
			list.error instanceof ApiError &&
			(list.error.status === 401 || list.error.status === 403)
	);

	function stateText(row: LibraryRow): string {
		switch (row.mediaState) {
			case 'on_disk':
				return m.library_on_disk();
			case 'missing':
				return m.onboarding_browse_state_missing();
			case 'live':
				return m.onboarding_browse_state_live();
			case 'unaired':
				return m.onboarding_browse_state_unaired();
			default:
				return m.onboarding_browse_state_upgrade();
		}
	}

	let term = $state('');
	let phase = $state<'idle' | 'searching' | 'ready' | 'empty' | 'error'>('idle');
	let found = $state<SearchResult[]>([]);
	let lookupSerial = 0;
	async function discover() {
		const serial = ++lookupSerial;
		phase = 'searching';
		found = [];
		try {
			const results = await searchMovies(term);
			if (serial !== lookupSerial) return;
			found = results;
			phase = results.length === 0 ? 'empty' : 'ready';
		} catch {
			if (serial !== lookupSerial) return;
			phase = 'error';
		}
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="onboarding-browse-title">
	<div class="flex flex-col gap-1">
		<h2 id="onboarding-browse-title" class="text-title">{m.onboarding_browse_title()}</h2>
		<p class="text-ink-muted">{m.onboarding_browse_intro()}</p>
	</div>

	{#if current.isPending || (canRead && list.isPending)}
		<Status>{m.library_loading()}</Status>
	{:else if sessionDenied || listDenied || (current.data && !canRead)}
		<Status tone="fault">{m.library_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_browse_denied_next()}</p>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
	{:else if current.isError || list.isError}
		<Status tone="fault">{m.onboarding_browse_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_browse_unavailable_next()}</p>
		<div>
			<Button
				variant="ghost"
				onclick={() => {
					if (current.isError) void current.refetch();
					else void list.refetch();
				}}>{m.search_retry()}</Button
			>
		</div>
	{:else if canRead}
		{#if items.length === 0}
			<Status>{m.onboarding_browse_empty()}</Status>
			<p class="text-ink-muted">{m.onboarding_browse_empty_next()}</p>
		{:else}
			<ul class="flex flex-col gap-2">
				{#each items as row (row.id)}
					<li class="flex flex-wrap items-center gap-3 rounded-control border border-rule p-3">
						<span class="min-w-0 flex-1 text-control text-ink">
							{row.name ?? m.movie_name_unavailable()}
						</span>
						<span class="text-control text-ink-muted">{stateText(row)}</span>
						<span class="text-control text-ink-muted">
							{row.monitored ? m.library_monitored() : m.library_unmonitored()}
						</span>
						<span class="text-control text-ink-muted">{row.profile}</span>
						{#if row.metadataUnavailable || row.nameUnavailable}
							<span class="text-control text-ink-muted">
								{m.onboarding_browse_details_unavailable()}
							</span>
						{/if}
					</li>
				{/each}
			</ul>
			{#if list.hasNextPage}
				<div>
					<Button
						variant="ghost"
						onclick={() => void list.fetchNextPage()}
						disabled={list.isFetching}
					>
						{m.library_load_more()}
					</Button>
				</div>
			{/if}
		{/if}

		<div class="flex flex-col gap-2">
			<h3 class="text-headline">{m.onboarding_browse_explain_title()}</h3>
			<ul class="list-disc ps-5 text-ink-muted">
				<li>{m.onboarding_browse_explain_wanted()}</li>
				<li>{m.onboarding_browse_explain_available()}</li>
				<li>{m.onboarding_browse_explain_profile()}</li>
				<li>{m.onboarding_browse_explain_language({ language: resolvedLanguage })}</li>
				<li>{m.onboarding_browse_explain_stopping()}</li>
			</ul>
		</div>

		<div class="flex flex-col gap-2">
			<h3 class="text-headline">{m.onboarding_browse_discover_title()}</h3>
			<p class="text-ink-muted">{m.onboarding_browse_discover_hint()}</p>
			<form
				class="flex flex-wrap items-end gap-3"
				onsubmit={(event) => {
					event.preventDefault();
					void discover();
				}}
			>
				<label class="flex min-w-48 flex-1 flex-col gap-1 text-label text-ink-muted">
					{m.onboarding_browse_discover_label()}
					<input
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={term}
						required
						maxlength="200"
					/>
				</label>
				<Button type="submit" disabled={phase === 'searching' || term.trim() === ''}>
					{phase === 'searching'
						? m.onboarding_browse_discover_searching()
						: m.onboarding_browse_discover_search()}
				</Button>
			</form>
			{#if phase === 'empty'}
				<Status>{m.onboarding_browse_discover_empty()}</Status>
			{:else if phase === 'error'}
				<Status tone="fault">{m.onboarding_browse_discover_unavailable()}</Status>
				<p class="text-ink-muted">{m.onboarding_browse_discover_retry_next()}</p>
			{:else if phase === 'ready'}
				<ul class="flex flex-col gap-2">
					{#each found as result (result.tmdbId)}
						<li class="rounded-control border border-rule p-3">
							<span class="text-control text-ink">
								{result.title}{#if result.year}
									({result.year}){/if}
							</span>
							{#if result.overview}<p class="text-ink-muted">{result.overview}</p>{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	{/if}
</section>
