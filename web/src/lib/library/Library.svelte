<script lang="ts">
	import { createInfiniteQuery } from '@tanstack/svelte-query';
	import { ApiError } from '../api';
	import { resolve } from '$app/paths';
	import Display, { DEFAULT_VIEW_OPTIONS, type ViewOptions } from './display.svelte';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Search from './search.svelte';
	import Filters from './filters.svelte';
	import Sort, { type LibrarySort } from './sort.svelte';
	import Views from './Views.svelte';
	import { libraryQueryOptions, type LibraryQueryScope } from './query';

	let {
		scope,
		language = 'en',
		enabled = true
	}: {
		scope?: LibraryQueryScope;
		language?: string;
		enabled?: boolean;
	} = $props();

	let viewOptions = $state<ViewOptions>({
		...DEFAULT_VIEW_OPTIONS,
		columns: DEFAULT_VIEW_OPTIONS.columns.map((column) => ({ ...column }))
	});
	let q = $state('');
	let sort = $state<LibrarySort>('title');
	let desc = $state(false);
	let filter = $state('');

	const list = createInfiniteQuery(() => ({
		...(scope
			? libraryQueryOptions(scope, {
					language,
					sort,
					direction: desc ? 'desc' : 'asc',
					limit: 50,
					...(q === '' ? {} : { q }),
					...(filter === '' ? {} : { filter })
				})
			: {
					queryKey: ['library', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					initialPageParam: { kind: 'first' as const },
					getNextPageParam: () => undefined
				}),
		enabled: enabled && scope !== undefined
	}));

	const items = $derived(list.data?.pages.flatMap((page) => page.items) ?? []);
	const total = $derived(list.data?.pages[0]?.total ?? 0);
	const resolvedLanguage = $derived(list.data?.pages[0]?.resolvedLanguage ?? language);
	const denied = $derived(
		list.isError &&
			list.error instanceof ApiError &&
			(list.error.status === 401 || list.error.status === 403)
	);

	const heading = $derived(
		viewOptions.view === 'shelf'
			? m.library_display_shelf()
			: viewOptions.view === 'table'
				? m.library_display_table()
				: m.library_posters()
	);
</script>

<section class="flex flex-col gap-4" aria-labelledby="library-posters-heading">
	<div class="flex flex-wrap items-baseline justify-between gap-2">
		<h2 id="library-posters-heading" tabindex="-1" class="text-headline">{heading}</h2>
		{#if list.data}
			<p class="text-data text-ink-muted">{m.library_posters_total({ total: String(total) })}</p>
		{/if}
	</div>

	{#if scope}
		<Search
			onsearch={(value) => (q = value)}
			searching={q !== '' && (list.isPending || list.isFetching)}
		/>
	{/if}
	{#if scope}
		<Sort
			{sort}
			{desc}
			onchange={(nextSort, nextDesc) => {
				sort = nextSort;
				desc = nextDesc;
			}}
		/>
		<Filters onfilter={(value) => (filter = value)} />
	{/if}
	{#if scope}
		<Display options={viewOptions} onoptionschange={(next) => (viewOptions = next)} />
	{/if}

	{#if !scope}
		<Status>{m.library_loading()}</Status>
	{:else if list.isPending}
		<Status>{m.library_posters_loading()}</Status>
	{:else if list.isError}
		<div class="flex flex-wrap items-center gap-2">
			<Status tone="fault">
				{denied ? m.library_posters_denied() : m.library_posters_error()}
			</Status>
			{#if !denied}
				<Button
					variant="ghost"
					aria-label={m.library_posters_retry_list()}
					onclick={() => void list.refetch()}>{m.search_retry()}</Button
				>
			{/if}
			{#if denied}
				<a class="text-control text-ink underline" href={resolve('/sign-in')}
					>{m.session_sign_in()}</a
				>
			{/if}
		</div>
	{:else if items.length === 0}
		<Status>
			{q !== ''
				? m.library_search_empty()
				: filter !== ''
					? m.library_controls_empty()
					: m.library_posters_empty()}
		</Status>
	{:else}
		<Views {items} {resolvedLanguage} options={viewOptions} />
		{#if list.hasNextPage}
			<Button variant="ghost" onclick={() => void list.fetchNextPage()}>
				{m.library_posters_load_more()}
			</Button>
		{/if}
	{/if}
</section>
