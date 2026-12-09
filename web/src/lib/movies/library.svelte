<script lang="ts">
	import { createInfiniteQuery, useQueryClient } from '@tanstack/svelte-query';
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		libraries,
		movies,
		poster,
		refreshMovie,
		type Library,
		type Movie
	} from '../api';
	import AddMovie from './add-movie.svelte';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { editable = false }: { editable?: boolean } = $props();
	const client = useQueryClient();
	let adding = $state(false);
	let view = $state<'table' | 'grid'>('table');
	let libraryId = $state(0);
	let libraryList = $state<Library[]>([]);
	let monitored = $state(false);
	let missing = $state(false);
	let onDisk = $state(false);
	let downloading = $state(false);
	let posterFailures = $state<Record<number, string>>({});
	let transientPosterFailures = $state<Record<number, string>>({});
	let refreshing = $state<Record<number, boolean>>({});
	let refreshStatuses = $state<Record<number, string>>({});
	let staleRetries = $state<Record<number, boolean>>({});
	let latestRefreshId = $state(0);
	const mediaBase = resolve('/').replace(/\/$/, '');

	function posterURL(movie: Movie): string {
		return `${mediaBase}/img/${movie.id}?size=342&rev=${movie.revision}`;
	}

	type PosterFailure = { message: string; sticky: boolean };

	function posterReason(error: unknown): PosterFailure {
		const code = error instanceof ApiError ? error.code : '';
		const status = error instanceof ApiError ? error.status : 0;
		const reason = error instanceof ApiError ? error.params?.reason : undefined;
		if (code === 'poster_corrupt') return { message: m.poster_corrupt_reason(), sticky: true };
		if (code === 'poster_oversize') return { message: m.poster_oversize_reason(), sticky: true };
		if (code === 'rights_unavailable' || reason === 'rights_unavailable')
			return { message: m.poster_rights_reason(), sticky: false };
		if (status === 0 || status === 429 || status === 502 || status === 503)
			return { message: m.poster_outage_reason(), sticky: false };
		return { message: m.poster_unavailable_reason(), sticky: false };
	}

	async function posterFailed(movie: Movie) {
		if (posterFailures[movie.id] || transientPosterFailures[movie.id]) return;
		try {
			await poster(movie.id, 342);
		} catch (error) {
			const failure = posterReason(error);
			if (failure.sticky) posterFailures = { ...posterFailures, [movie.id]: failure.message };
			else transientPosterFailures = { ...transientPosterFailures, [movie.id]: failure.message };
		}
	}

	function posterHidden(movie: Movie): boolean {
		return Boolean(posterFailures[movie.id] || transientPosterFailures[movie.id]);
	}

	function clearPosterFailure(id: number) {
		if (!(id in posterFailures) && !(id in transientPosterFailures)) return;
		const sticky = { ...posterFailures };
		const transient = { ...transientPosterFailures };
		delete sticky[id];
		delete transient[id];
		posterFailures = sticky;
		transientPosterFailures = transient;
	}

	function setRefreshStatus(id: number, message: string) {
		if (message) latestRefreshId = id;
		const next = { ...refreshStatuses };
		if (message) next[id] = message;
		else delete next[id];
		refreshStatuses = next;
	}

	function setStaleRetry(id: number, enabled: boolean) {
		const next = { ...staleRetries };
		if (enabled) next[id] = true;
		else delete next[id];
		staleRetries = next;
	}

	async function refresh(movie: Movie, retry = false) {
		if (refreshing[movie.id]) return;
		refreshing = { ...refreshing, [movie.id]: true };
		setRefreshStatus(movie.id, '');
		setStaleRetry(movie.id, false);
		try {
			await refreshMovie(movie.id, retry ? undefined : movie.revision);
			clearPosterFailure(movie.id);
		} catch (error) {
			const status = error instanceof ApiError ? error.status : 0;
			const code = error instanceof ApiError ? error.code : '';
			if (status === 401) setRefreshStatus(movie.id, m.session_required());
			else if (status === 403) setRefreshStatus(movie.id, m.library_refresh_denied());
			else if (status === 503) setRefreshStatus(movie.id, m.session_recovering());
			else if (code === 'rights_unavailable')
				setRefreshStatus(movie.id, m.library_refresh_rights());
			else if (code === 'refresh_stale') {
				setRefreshStatus(movie.id, m.library_refresh_stale());
				setStaleRetry(movie.id, true);
			} else if (code === 'metadata_key_missing')
				setRefreshStatus(movie.id, m.library_refresh_key_missing());
			else if (code === 'metadata_key_invalid')
				setRefreshStatus(movie.id, m.library_refresh_invalid_key());
			else if (code === 'metadata_key_unreadable')
				setRefreshStatus(movie.id, m.metadata_unreadable());
			else if (code === 'movie_not_found')
				setRefreshStatus(movie.id, m.library_refresh_not_found());
			else if (code === 'upstream_unavailable' || status === 502)
				setRefreshStatus(movie.id, m.library_refresh_outage());
			else setRefreshStatus(movie.id, m.library_refresh_failed());
		} finally {
			const next = { ...refreshing };
			delete next[movie.id];
			refreshing = next;
			await client.invalidateQueries({ queryKey: ['library'] });
			if (retry) {
				await tick();
				const target =
					document.getElementById(`refresh-${movie.id}`) ??
					document.getElementById('library-title');
				target?.focus();
			}
		}
	}

	void libraries()
		.then((list) => (libraryList = list))
		.catch(() => (libraryList = []));

	const filters = $derived({ monitored, missing, onDisk, downloading });
	const filtered = $derived(libraryId !== 0 || monitored || missing || onDisk || downloading);

	const list = createInfiniteQuery(() => ({
		queryKey: ['library', 'page', libraryId, monitored, missing, onDisk, downloading],
		queryFn: ({ pageParam, signal }) => movies(pageParam, 50, libraryId, filters, signal),
		initialPageParam: 0,
		getNextPageParam: (last) => last.next ?? undefined,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));

	const items = $derived(list.data?.pages.flatMap((page) => page.items) ?? []);
	const total = $derived(list.data?.pages[0]?.total ?? 0);

	// A non-sticky poster failure is a transport or outage state, not a property
	// of the bytes. It clears when the list data changes so the next render
	// retries the same stored representation. Assigning the failures here keeps
	// them out of this effect's dependencies.
	$effect(() => {
		void list.dataUpdatedAt;
		transientPosterFailures = {};
	});

	const posterFailureSummary = $derived.by(() => {
		const failures = { ...posterFailures, ...transientPosterFailures };
		const names = Object.keys(failures)
			.map((id) => items.find((item) => item.id === Number(id)))
			.filter((movie): movie is Movie => movie !== undefined)
			.map((movie) => name(movie));
		return names.length > 0 ? m.poster_failure_summary({ names: names.join(', ') }) : '';
	});

	const latestRefreshStatus = $derived.by(() => {
		const id = latestRefreshId;
		const status = id ? refreshStatuses[id] : '';
		if (!id || !status) return '';
		const movie = items.find((item) => item.id === id);
		return movie ? m.library_refresh_status_for({ name: name(movie), status }) : status;
	});

	const listDenied = $derived(
		list.isError &&
			list.error instanceof ApiError &&
			(list.error.status === 401 || list.error.status === 403)
	);

	async function clearFilters() {
		libraryId = 0;
		monitored = false;
		missing = false;
		onDisk = false;
		downloading = false;
		await tick();
		document.getElementById('library-title')?.focus();
	}

	function failure(error: unknown): string {
		if (error instanceof ApiError) {
			if (error.status === 401) return m.session_required();
			if (error.status === 403) return m.library_denied();
		}
		return m.library_error();
	}

	function name(movie: Movie): string {
		if (movie.name) return movie.name;
		return movie.nameUnavailableReason
			? reasonLabel(movie.nameUnavailableReason)
			: m.movie_name_unavailable();
	}

	function reasonLabel(reason: string): string {
		switch (reason) {
			case 'rights_unavailable':
				return m.movie_reason_rights_unavailable();
			case 'identity_conflict':
				return m.movie_reason_identity_conflict();
			default:
				return m.movie_reason_source_unavailable();
		}
	}

	function mediaLabel(movie: Movie): string {
		if (movie.mediaState === 'on_disk') return m.library_on_disk();
		if (movie.mediaState === 'upgrade') return m.library_upgrade();
		return m.library_missing();
	}

	// The provider state and the independent media state are different facts: a
	// stale or unavailable source still has an on-disk file.
	function stateLabel(movie: Movie): string {
		const media = mediaLabel(movie);
		if (movie.metadataState === 'unavailable') return `${m.library_unavailable()} · ${media}`;
		if (movie.metadataState === 'stale') return `${m.library_stale()} · ${media}`;
		return media;
	}

	async function added() {
		adding = false;
		await client.invalidateQueries({ queryKey: ['library'] });
	}
</script>

<section class="flex flex-col gap-5">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<h1 id="library-title" tabindex="-1" class="text-headline">{m.library_title()}</h1>
			{#if list.data}<p class="text-data text-ink-muted">
					{m.library_total({ total: String(total) })}
				</p>{/if}
		</div>
		<div class="flex flex-wrap items-end gap-2">
			{#if libraryList.length > 1}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.library_filter()}
					<select
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={libraryId}
					>
						<option value={0}>{m.library_filter_all()}</option>
						{#each libraryList as library (library.id)}
							<option value={library.id}>{library.name}</option>
						{/each}
					</select>
				</label>
			{/if}
			<fieldset class="flex flex-wrap items-center gap-3 text-label text-ink-muted">
				<legend class="sr-only">{m.library_filter()}</legend>
				<label class="flex items-center gap-1">
					<input type="checkbox" bind:checked={monitored} />
					{m.library_filter_monitored()}
				</label>
				<label class="flex items-center gap-1">
					<input type="checkbox" bind:checked={missing} />
					{m.library_filter_missing()}
				</label>
				<label class="flex items-center gap-1">
					<input type="checkbox" bind:checked={onDisk} />
					{m.library_filter_on_disk()}
				</label>
				<label class="flex items-center gap-1">
					<input type="checkbox" bind:checked={downloading} />
					{m.library_filter_downloading()}
				</label>
			</fieldset>
			<Button
				variant="ghost"
				onclick={() => (view = view === 'table' ? 'grid' : 'table')}
				aria-pressed={view === 'grid'}
			>
				{view === 'table' ? m.library_view_grid() : m.library_view_table()}
			</Button>
			{#if editable}
				<Button variant="primary" onclick={() => (adding = !adding)}>{m.library_add()}</Button>
			{/if}
		</div>
	</div>

	<div role="status" class="sr-only">{posterFailureSummary}</div>
	<div role="status" class="sr-only">{latestRefreshStatus}</div>

	{#if adding && editable}
		<AddMovie onadded={added} onclose={() => (adding = false)} />
	{/if}

	{#if list.isPending}
		<Status>{m.library_loading()}</Status>
	{:else if list.isError}
		<div class="flex flex-wrap items-center gap-2">
			<Status tone="fault">{failure(list.error)}</Status>
			{#if !listDenied}
				<Button variant="ghost" onclick={() => void list.refetch()}>{m.search_retry()}</Button>
			{/if}
		</div>
	{:else if items.length === 0}
		{#if filtered}
			<div class="flex flex-wrap items-center gap-2">
				<Status>{m.library_empty_filtered()}</Status>
				<Button variant="ghost" onclick={clearFilters}>{m.library_clear_filters()}</Button>
			</div>
		{:else}
			<Status>{m.library_empty()}</Status>
		{/if}
	{:else if view === 'grid'}
		<ul class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
			{#each items as movie (movie.id)}
				<li class="rounded-cover border border-rule bg-board p-3">
					{#if movie.posterPath && !posterHidden(movie)}
						<img
							class="mb-2 aspect-2/3 w-full rounded-cover border border-rule object-cover"
							src={posterURL(movie)}
							alt=""
							loading="lazy"
							onerror={() => void posterFailed(movie)}
						/>
					{/if}
					<a
						class="text-control text-ink underline decoration-rule hover:decoration-ink"
						href={resolve('/movies/[id]', { id: String(movie.id) })}
					>
						{name(movie)}{#if movie.year}
							({movie.year}){/if}
					</a>
					<p class="text-data text-ink-muted">{stateLabel(movie)}</p>
					{#if posterFailures[movie.id] || transientPosterFailures[movie.id]}
						<p class="text-data text-ink-muted">
							{posterFailures[movie.id] || transientPosterFailures[movie.id]}
						</p>
					{/if}
					{#if refreshStatuses[movie.id]}
						<p class="text-data text-fault">{refreshStatuses[movie.id]}</p>
						{#if staleRetries[movie.id]}
							<Button
								variant="ghost"
								aria-label={m.library_refresh_retry_for({ name: name(movie) })}
								onclick={() => void refresh(movie, true)}
							>
								{m.search_retry()}
							</Button>
						{/if}
					{/if}
					{#if editable}
						<Button
							variant="ghost"
							id={`refresh-${movie.id}`}
							aria-disabled={refreshing[movie.id]}
							aria-busy={refreshing[movie.id]}
							aria-label={`${refreshing[movie.id] ? m.library_refreshing() : m.library_refresh()} ${name(movie)}`}
							onclick={() => {
								if (!refreshing[movie.id]) void refresh(movie);
							}}
						>
							{refreshing[movie.id] ? m.library_refreshing() : m.library_refresh()}
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<table class="w-full border-collapse text-left">
			<thead>
				<tr class="border-b border-rule text-label text-ink-muted">
					<th class="py-2 pe-3">{m.library_title()}</th>
					<th class="py-2 pe-3">{m.movie_detail_state()}</th>
					<th class="py-2">{m.movie_detail_profile()}</th>
				</tr>
			</thead>
			<tbody>
				{#each items as movie (movie.id)}
					<tr class="border-b border-rule/60">
						<td class="py-2 pe-3 text-control">
							{#if movie.posterPath && !posterHidden(movie)}
								<img
									class="me-2 inline-block h-10 w-7 rounded-cover border border-rule object-cover align-middle"
									src={posterURL(movie)}
									alt=""
									loading="lazy"
									onerror={() => void posterFailed(movie)}
								/>
							{/if}
							<a
								class="text-ink underline decoration-rule hover:decoration-ink"
								href={resolve('/movies/[id]', { id: String(movie.id) })}
							>
								{name(movie)}{#if movie.year}
									({movie.year}){/if}
							</a>
							{#if !movie.monitored}
								<span class="ms-2 text-label text-ink-muted">{m.library_unmonitored()}</span>
							{/if}
							{#if posterFailures[movie.id] || transientPosterFailures[movie.id]}
								<p class="text-data text-ink-muted">
									{posterFailures[movie.id] || transientPosterFailures[movie.id]}
								</p>
							{/if}
							{#if refreshStatuses[movie.id]}
								<p class="text-data text-fault">{refreshStatuses[movie.id]}</p>
								{#if staleRetries[movie.id]}
									<Button
										variant="ghost"
										aria-label={m.library_refresh_retry_for({ name: name(movie) })}
										onclick={() => void refresh(movie, true)}
									>
										{m.search_retry()}
									</Button>
								{/if}
							{/if}
							{#if editable}
								<Button
									variant="ghost"
									id={`refresh-${movie.id}`}
									aria-disabled={refreshing[movie.id]}
									aria-busy={refreshing[movie.id]}
									aria-label={`${refreshing[movie.id] ? m.library_refreshing() : m.library_refresh()} ${name(movie)}`}
									onclick={() => {
										if (!refreshing[movie.id]) void refresh(movie);
									}}
								>
									{refreshing[movie.id] ? m.library_refreshing() : m.library_refresh()}
								</Button>
							{/if}
						</td>
						<td class="py-2 pe-3 text-data text-ink-muted">{stateLabel(movie)}</td>
						<td class="py-2 text-data text-ink-muted">{movie.profile}</td>
					</tr>
				{/each}
			</tbody>
		</table>
	{/if}

	{#if list.hasNextPage}
		<div>
			<Button onclick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
				{list.isFetchingNextPage ? m.library_loading() : m.library_load_more()}
			</Button>
		</div>
	{/if}
</section>
