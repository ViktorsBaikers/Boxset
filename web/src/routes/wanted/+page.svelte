<script lang="ts">
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import { createQuery } from '@tanstack/svelte-query';
	import {
		ApiError,
		getMovieSearch,
		indexers as listIndexers,
		libraries as listLibraries,
		searchMovieReleases,
		searchReleases,
		session,
		wantedMovies,
		type Movie,
		type MovieWantedKind,
		type SearchCheckpoint,
		type SearchResultPage
	} from '../../lib/api';
	import Button from '../../lib/ui/Button.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// languageOf names the script's own language so a browser picks per-script
	// fallbacks instead of synthesizing Latin glyphs for another script.
	function languageOf(text: string): string | undefined {
		if (!text || /^[\p{Script=Latin}\p{N}\p{P}\p{Zs}]*$/u.test(text)) return 'en';
		if (/[\p{Script=Hiragana}\p{Script=Katakana}]/u.test(text)) return 'ja';
		if (/\p{Script=Hangul}/u.test(text)) return 'ko';
		if (/\p{Script=Han}/u.test(text)) return 'zh';
		return undefined;
	}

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
	const canAutoSearch = $derived(rights.includes('library:manage'));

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
	let cursorStack = $state<string[]>([]);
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
	const sessionDenied = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		return status === 401 || status === 403;
	});
	let paginationNav = $state<HTMLElement | null>(null);

	function focusPagination() {
		void tick().then(() => paginationNav?.focus());
	}

	function selectKind(nextKind: MovieWantedKind) {
		kind = nextKind;
		cursor = '';
		cursorStack = [];
	}

	function nextPage() {
		cursorStack = [...cursorStack, cursor];
		cursor = next;
		focusPagination();
	}

	function previousPage() {
		cursor = cursorStack[cursorStack.length - 1] ?? '';
		cursorStack = cursorStack.slice(0, -1);
		focusPagination();
	}

	function nameUnavailableLabel(movie: Movie): string {
		switch (movie.nameUnavailableReason) {
			case 'rights_unavailable':
				return m.movie_reason_rights_unavailable();
			case 'identity_conflict':
				return m.movie_reason_identity_conflict();
			case 'source_unavailable':
				return m.movie_reason_source_unavailable();
			default:
				return m.wanted_search_for({ title: movie.name });
		}
	}

	async function search(movie: Movie) {
		if (searching !== null || sourceList.length === 0 || !movie.name) return;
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
	let autoSearching = $state<number | null>(null);
	let autoCheckpoint = $state<SearchCheckpoint | null>(null);
	let autoPage = $state<SearchResultPage | null>(null);
	let autoTitle = $state('');
	let autoPostError = $state<'denied' | 'failed' | null>(null);
	let autoPageError = $state(false);
	let autoMoreError = $state(false);
	let autoMovie = $state<Movie | null>(null);
	let autoLoadingMore = $state(false);

	function queryWord(query: SearchCheckpoint['queries'][number]): string {
		switch (query.state) {
			case 'pending':
				return m.wanted_auto_pending();
			case 'in_flight':
				return m.wanted_auto_running();
			case 'complete':
				return query.resultCount === 0 ? m.wanted_auto_no_result() : m.wanted_auto_complete();
			case 'unavailable':
				return m.wanted_auto_unavailable();
			case 'exhausted':
				return m.wanted_auto_exhausted();
			case 'decision_failed':
				return m.wanted_auto_decision_failed_query();
			default:
				return m.wanted_auto_cancelled();
		}
	}

	function sourceName(sourceId: number): string {
		return sourceList.find((source) => source.id === sourceId)?.name ?? `#${sourceId}`;
	}

	async function autoSearch(movie: Movie) {
		if (autoSearching !== null) return;
		autoSearching = movie.id;
		autoTitle = movie.name;
		autoMovie = movie;
		autoCheckpoint = null;
		autoPage = null;
		autoPostError = null;
		autoPageError = false;
		autoMoreError = false;
		try {
			const requestId = crypto.randomUUID().replaceAll('-', '');
			autoCheckpoint = await searchMovieReleases(movie.id, {
				slotId: movie.slotId,
				mode: 'automatic',
				requestId
			});
		} catch (error) {
			autoPostError = error instanceof ApiError && error.status === 403 ? 'denied' : 'failed';
			return;
		} finally {
			autoSearching = null;
		}
		await retryAutoPage();
	}

	// A page (GET) failure never discards the accepted checkpoint: retry
	// re-reads the retained page for that checkpoint instead of re-running.
	async function retryAutoPage() {
		if (!autoCheckpoint || !autoMovie || autoSearching !== null) return;
		autoSearching = autoMovie.id;
		try {
			autoPage = await getMovieSearch(autoMovie.id, autoCheckpoint.id);
			autoCheckpoint = autoPage.checkpoint;
			autoPageError = false;
		} catch {
			autoPageError = true;
		} finally {
			autoSearching = null;
		}
	}

	type AutoHeadline = { tone: 'neutral' | 'fault' | 'done'; text: string };

	function autoHeadline(checkpoint: SearchCheckpoint): AutoHeadline {
		switch (checkpoint.state) {
			case 'complete':
				return checkpoint.outcome === 'no_result'
					? { tone: 'done', text: m.wanted_auto_no_result_headline({ title: autoTitle }) }
					: { tone: 'done', text: m.wanted_auto_done({ title: autoTitle }) };
			case 'accepted':
				return { tone: 'neutral', text: m.wanted_auto_accepted({ title: autoTitle }) };
			case 'running':
				return { tone: 'neutral', text: m.wanted_auto_running_headline({ title: autoTitle }) };
			case 'reconciling':
				return { tone: 'neutral', text: m.wanted_auto_reconciling({ title: autoTitle }) };
			case 'partial':
				return { tone: 'fault', text: m.wanted_auto_partial({ title: autoTitle }) };
			case 'unavailable':
				return { tone: 'fault', text: m.wanted_auto_unavailable_headline({ title: autoTitle }) };
			case 'exhausted':
				return { tone: 'fault', text: m.wanted_auto_exhausted_headline({ title: autoTitle }) };
			case 'cancelled':
				return { tone: 'fault', text: m.wanted_auto_cancelled_headline({ title: autoTitle }) };
			case 'decision_failed':
				return { tone: 'fault', text: m.wanted_auto_decision_failed({ title: autoTitle }) };
			default:
				return { tone: 'fault', text: m.wanted_auto_unavailable_headline({ title: autoTitle }) };
		}
	}

	async function loadMoreAuto() {
		if (autoLoadingMore || !autoPage?.nextCursor || !autoCheckpoint || !autoMovie) return;
		autoLoadingMore = true;
		try {
			const page = await getMovieSearch(autoMovie.id, autoCheckpoint.id, 50, autoPage.nextCursor);
			autoPage = { ...page, items: [...(autoPage.items ?? []), ...page.items] };
			autoCheckpoint = page.checkpoint;
			autoMoreError = false;
		} catch {
			autoMoreError = true;
		} finally {
			autoLoadingMore = false;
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
						cursorStack = [];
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
						disabled={activeLibrary === undefined}
						onclick={() => selectKind('missing')}>{m.wanted_kind_missing()}</Button
					>
					<Button
						variant={kind === 'cutoff_unmet' ? 'primary' : 'default'}
						aria-pressed={kind === 'cutoff_unmet'}
						disabled={activeLibrary === undefined}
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
		{#if sessionDenied}
			<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a
			>
		{:else}
			<Button variant="ghost" onclick={() => void current.refetch()}>{m.wanted_retry()}</Button>
		{/if}
	{:else if !canRead}
		<Status tone="fault">{m.wanted_denied()}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.wanted_retry()}</Button>
	{:else if libraries.isPending}
		<Status>{m.wanted_loading()}</Status>
	{:else if libraries.isError}
		<Status tone="fault">{m.wanted_error()}</Status>
		<Button variant="ghost" onclick={() => void libraries.refetch()}>{m.wanted_retry()}</Button>
	{:else if activeLibrary === undefined}
		<Status>{m.wanted_no_libraries()}</Status>
		<a class="text-control text-ink underline decoration-rule" href={resolve('/library')}
			>{m.wanted_no_libraries_action()}</a
		>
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
					<li class="flex min-w-0 flex-wrap items-center justify-between gap-3 py-3">
						<div class="flex min-w-0 flex-col">
							<a
								class="truncate text-body text-ink hover:underline"
								href={resolve('/movies/[id]', { id: String(movie.id) })}
								lang={languageOf(movie.name)}
							>
								{movie.name || m.library_unavailable()}
							</a>
							<p class="text-label text-ink-muted">
								{movie.profile} · {movie.year ?? m.library_unknown()} · {movie.mediaState ===
								'upgrade'
									? m.library_upgrade()
									: m.library_missing()}
							</p>
							{#if !movie.name}
								<p class="text-label text-ink-muted">{nameUnavailableLabel(movie)}</p>
							{/if}
						</div>
						<div class="flex flex-wrap items-center gap-2">
							<a
								class="rounded-control border border-rule px-3 py-2 text-control text-ink hover:border-rule-strong"
								href={resolve('/movies/[id]', { id: String(movie.id) })}
								aria-label={m.wanted_open_for({ title: movie.name })}>{m.wanted_open()}</a
							>
							{#if canSearch}
								<Button
									variant="default"
									aria-label={!movie.name
										? nameUnavailableLabel(movie)
										: m.wanted_search_for({ title: movie.name })}
									aria-describedby={sourceList.length === 0
										? 'wanted-search-unavailable'
										: undefined}
									disabled={searching !== null || sourceList.length === 0 || !movie.name}
									onclick={() => void search(movie)}
								>
									{searching === movie.id ? m.wanted_searching() : m.wanted_search()}
								</Button>
							{/if}
							{#if canAutoSearch}
								<Button
									variant="ghost"
									aria-label={autoSearching === movie.id
										? m.wanted_auto_searching_for_label({ title: movie.name })
										: m.wanted_auto_search_for({ title: movie.name })}
									disabled={autoSearching !== null}
									onclick={() => void autoSearch(movie)}
								>
									{autoSearching === movie.id ? m.wanted_auto_searching() : m.wanted_auto_search()}
								</Button>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
			{#if canSearch && sourceList.length === 0}
				<p id="wanted-search-unavailable" class="text-label text-ink-muted">
					{m.wanted_search_unavailable()}
				</p>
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
			{#if autoSearching !== null}
				<Status>{m.wanted_auto_searching_for({ title: autoTitle })}</Status>
			{/if}
			{#if autoCheckpoint}
				{@const head = autoHeadline(autoCheckpoint)}
				<section
					class="flex flex-col gap-2"
					aria-label={m.wanted_auto_results({ title: autoTitle })}
				>
					<Status tone={head.tone}>
						{head.text}
					</Status>
					<ul class="flex flex-col gap-1">
						{#each autoCheckpoint.queries as query (query.queryId)}
							<li class="min-w-0 break-all text-label text-ink-muted">
								{sourceName(query.sourceId)}: {queryWord(query)} · {m.wanted_auto_results_count({
									count: query.resultCount
								})}
							</li>
						{/each}
					</ul>
					{#if autoPageError}
						<Status tone="fault">{m.wanted_auto_page_error()}</Status>
						<Button
							variant="ghost"
							aria-label={m.wanted_auto_retry_results_for({ title: autoTitle })}
							disabled={autoSearching !== null}
							onclick={() => void retryAutoPage()}>{m.wanted_auto_retry_results()}</Button
						>
					{/if}
					{#if autoPage}
						<p class="text-label text-ink" aria-live="polite">
							{m.wanted_auto_results({ title: autoTitle })} · {m.wanted_auto_results_shown({
								count: autoPage.items.length,
								total: autoPage.total
							})}
						</p>
						{#if autoPage.items.length > 0}
							<ul class="flex flex-col gap-1">
								{#each autoPage.items as item (item.id)}
									<li class="min-w-0 break-all text-body text-ink">{item.name}</li>
								{/each}
							</ul>
						{/if}
						{#if autoPage.nextCursor}
							<Button
								variant="ghost"
								disabled={autoLoadingMore}
								aria-busy={autoLoadingMore}
								aria-label={autoLoadingMore
									? m.wanted_auto_searching_for_label({ title: autoTitle })
									: m.wanted_auto_load_more_for({ title: autoTitle })}
								onclick={() => void loadMoreAuto()}
								>{autoLoadingMore ? m.wanted_auto_searching() : m.wanted_auto_load_more()}</Button
							>
						{/if}
						{#if autoMoreError}
							<Status tone="fault">{m.wanted_auto_more_error()}</Status>
							<Button
								variant="ghost"
								aria-label={m.wanted_auto_retry_results_for({ title: autoTitle })}
								disabled={autoLoadingMore}
								onclick={() => void loadMoreAuto()}>{m.wanted_auto_retry_results()}</Button
							>
						{/if}
					{/if}
				</section>
			{:else if autoPostError === 'denied'}
				<Status tone="fault">{m.wanted_auto_denied()}</Status>
			{:else if autoPostError === 'failed'}
				<Status tone="fault">{m.wanted_search_error()}</Status>
				{#if autoMovie}
					<Button
						variant="ghost"
						aria-label={m.wanted_auto_retry_for({ title: autoTitle })}
						disabled={autoSearching !== null}
						onclick={() => autoMovie && void autoSearch(autoMovie)}>{m.wanted_auto_retry()}</Button
					>
				{/if}
			{/if}
			<nav
				bind:this={paginationNav}
				tabindex="-1"
				class="flex justify-between gap-3"
				aria-label={m.wanted_pagination_label()}
			>
				{#if cursor}
					<Button variant="ghost" onclick={previousPage}>{m.wanted_previous()}</Button>
				{/if}
				{#if next}
					<Button variant="default" onclick={nextPage}>{m.wanted_next()}</Button>
				{/if}
			</nav>
		{/if}
	{/if}
</main>
