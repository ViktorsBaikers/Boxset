<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import {
		ApiError,
		indexers as listIndexers,
		libraries as listLibraries,
		searchReleases,
		session,
		wantedMovies,
		type Movie,
		type MovieWantedKind
	} from '../../lib/api';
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
	const canSearch = $derived(
		rights.includes('library:manage') && rights.includes('providers:manage')
	);

	const libraries = createQuery(() => ({
		queryKey: ['libraries'],
		queryFn: ({ signal }) => listLibraries(signal),
		enabled: canRead,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const libraryList = $derived(libraries.data ?? []);
	let libraryId = $state<number | undefined>(undefined);
	const activeLibrary = $derived(libraryId ?? libraryList[0]?.id);

	let kind = $state<MovieWantedKind>('missing');
	let cursor = $state('');
	const page = createQuery(() => ({
		queryKey: ['wanted', activeLibrary, kind, cursor],
		queryFn: ({ signal }) =>
			wantedMovies(activeLibrary ?? 0, kind, 50, cursor || undefined, signal),
		enabled: canRead && activeLibrary !== undefined,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const items = $derived(page.data?.items ?? []);
	const next = $derived(page.data?.nextCursor ?? '');

	const sources = createQuery(() => ({
		queryKey: ['wanted-indexers'],
		queryFn: ({ signal }) => listIndexers(signal),
		enabled: canSearch,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const sourceList = $derived((sources.data ?? []).filter((source) => source.enabled));

	let searching = $state<number | null>(null);
	let searchState = $state<'idle' | 'done' | 'partial' | 'error'>('idle');
	let searchTitle = $state('');

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.wanted_denied();
		return m.wanted_error();
	});

	function selectKind(nextKind: MovieWantedKind) {
		kind = nextKind;
		cursor = '';
	}

	async function search(movie: Movie) {
		if (searching !== null || sourceList.length === 0) return;
		searching = movie.id;
		searchTitle = movie.name;
		searchState = 'idle';
		let partial = false;
		try {
			for (const source of sourceList) {
				const result = await searchReleases(source.id, movie.name);
				if (result.state !== 'complete') partial = true;
			}
			searchState = partial ? 'partial' : 'done';
		} catch {
			searchState = 'error';
		} finally {
			searching = null;
		}
	}
</script>

<svelte:head><title>{m.wanted_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	<header class="flex flex-wrap items-end justify-between gap-4">
		<h1 class="font-display text-title text-ink">{m.wanted_title()}</h1>
		<div class="flex flex-wrap items-center gap-3">
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.library_filter()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					value={activeLibrary ?? ''}
					onchange={(event) => {
						libraryId = Number(event.currentTarget.value);
						cursor = '';
					}}
					disabled={libraryList.length < 2}
				>
					{#each libraryList as library (library.id)}
						<option value={library.id}>{library.name}</option>
					{/each}
				</select>
			</label>
			<fieldset class="flex flex-col gap-1 text-label text-ink-muted">
				<legend>{m.wanted_kind_label()}</legend>
				<div class="flex gap-2">
					<Button
						variant={kind === 'missing' ? 'primary' : 'default'}
						aria-pressed={kind === 'missing'}
						onclick={() => selectKind('missing')}>{m.wanted_kind_missing()}</Button
					>
					<Button
						variant={kind === 'cutoff_unmet' ? 'primary' : 'default'}
						aria-pressed={kind === 'cutoff_unmet'}
						onclick={() => selectKind('cutoff_unmet')}>{m.wanted_kind_cutoff()}</Button
					>
				</div>
			</fieldset>
		</div>
	</header>

	{#if current.isPending}
		<Status>{m.wanted_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRead}
		<Status tone="fault">{m.wanted_denied()}</Status>
	{:else if libraries.isPending}
		<Status>{m.wanted_loading()}</Status>
	{:else if libraries.isError}
		<Status tone="fault">{m.wanted_error()}</Status>
		<Button variant="ghost" onclick={() => void libraries.refetch()}>{m.wanted_retry()}</Button>
	{:else if activeLibrary === undefined}
		<Status>{m.wanted_empty()}</Status>
	{:else if page.isPending}
		<Status>{m.wanted_loading()}</Status>
	{:else if page.isError}
		<Status tone="fault">{m.wanted_error()}</Status>
		<Button variant="ghost" onclick={() => void page.refetch()}>{m.wanted_retry()}</Button>
	{:else}
		<div class="flex flex-wrap items-center justify-between gap-3 text-label text-ink-muted">
			<p aria-live="polite">{m.wanted_total({ total: page.data?.total ?? 0 })}</p>
			{#if page.data?.changed}
				<p>{m.wanted_changed()}</p>
			{/if}
		</div>

		{#if items.length === 0}
			<Status>{m.wanted_empty()}</Status>
		{:else}
			<ul
				class="flex flex-col divide-y divide-rule border-y border-rule"
				aria-label={m.wanted_title()}
			>
				{#each items as movie (movie.slotId)}
					<li class="flex flex-wrap items-center justify-between gap-3 py-3">
						<div class="flex min-w-0 flex-col">
							<a class="truncate text-body text-ink hover:underline" href="/movies/{movie.id}">
								{movie.name || m.library_unavailable()}
							</a>
							<p class="text-label text-ink-muted">
								{movie.profile} · {movie.year ?? m.library_unknown()} · {movie.mediaState ===
								'upgrade'
									? m.library_upgrade()
									: m.library_missing()}
							</p>
						</div>
						<div class="flex flex-wrap items-center gap-2">
							<a
								class="rounded-control border border-rule px-3 py-2 text-control text-ink hover:border-rule-strong"
								href="/movies/{movie.id}">{m.wanted_open()}</a
							>
							{#if canSearch}
								<Button
									variant="default"
									disabled={searching !== null || sourceList.length === 0}
									onclick={() => void search(movie)}
								>
									{searching === movie.id ? m.wanted_searching() : m.wanted_search()}
								</Button>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
			{#if canSearch && sourceList.length === 0}
				<p class="text-label text-ink-muted">{m.wanted_search_unavailable()}</p>
			{/if}
			{#if searchState !== 'idle'}
				<Status tone={searchState === 'error' || searchState === 'partial' ? 'fault' : 'done'}>
					{searchState === 'done'
						? m.wanted_search_done({ title: searchTitle })
						: searchState === 'partial'
							? m.wanted_search_partial({ title: searchTitle })
							: m.wanted_search_error()}
				</Status>
			{/if}
			<nav class="flex justify-between gap-3" aria-label={m.wanted_kind_label()}>
				{#if cursor}
					<Button variant="ghost" onclick={() => (cursor = '')}>{m.wanted_previous()}</Button>
				{/if}
				{#if next}
					<Button variant="default" onclick={() => (cursor = next)}>{m.wanted_next()}</Button>
				{/if}
			</nav>
		{/if}
	{/if}
</main>
