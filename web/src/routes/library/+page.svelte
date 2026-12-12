<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { ApiError, indexers as listIndexers, session } from '../../lib/api';
	import MovieLibrary from '../../lib/movies/library.svelte';
	import PosterLibrary from '../../lib/library/Library.svelte';
	import type { LibraryQueryScope } from '../../lib/library/query';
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
	const browseScope = $derived.by((): LibraryQueryScope | undefined => {
		const s = current.data;
		if (!s) return undefined;
		return {
			installId: s.installId ?? '',
			base: '',
			userId: s.user?.id ?? 0,
			restoreEpoch: s.restoreEpoch,
			credential: s.credential,
			permissionKey: s.permissionKey ?? '',
			cacheSchema: 1,
			buildCompatibility: 'boxset-web.1'
		};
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
		<PosterLibrary scope={browseScope} language="en" enabled={canRead} />
		<MovieLibrary editable={canManage} />
	{/if}
</main>
