<script lang="ts">
	import { createInfiniteQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, libraries, movies, type Library, type Movie } from '../api';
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

	void libraries()
		.then((list) => (libraryList = list))
		.catch(() => (libraryList = []));

	const filters = $derived({ monitored, missing, onDisk, downloading });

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

	function stateLabel(movie: Movie): string {
		if (movie.metadataState === 'unavailable') return m.library_unavailable();
		if (movie.mediaState === 'on_disk') return m.library_on_disk();
		if (movie.mediaState === 'upgrade') return m.library_upgrade();
		return m.library_missing();
	}

	async function added() {
		adding = false;
		await client.invalidateQueries({ queryKey: ['library'] });
	}
</script>

<section class="flex flex-col gap-5">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<h1 class="text-headline">{m.library_title()}</h1>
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

	{#if adding && editable}
		<AddMovie onadded={added} onclose={() => (adding = false)} />
	{/if}

	{#if list.isPending}
		<Status>{m.library_loading()}</Status>
	{:else if list.isError}
		<Status tone="fault">{failure(list.error)}</Status>
	{:else if items.length === 0}
		<Status>{m.library_empty()}</Status>
	{:else if view === 'grid'}
		<ul class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4">
			{#each items as movie (movie.id)}
				<li class="rounded-cover border border-rule bg-board p-3">
					<a
						class="text-control text-ink underline decoration-rule hover:decoration-ink"
						href={resolve('/movies/[id]', { id: String(movie.id) })}
					>
						{name(movie)}{#if movie.year}
							({movie.year}){/if}
					</a>
					<p class="text-data text-ink-muted">{stateLabel(movie)}</p>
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
