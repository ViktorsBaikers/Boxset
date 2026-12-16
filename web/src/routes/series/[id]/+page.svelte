<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { ApiError, session } from '../../../lib/api';
	import { libraryScope } from '../../../lib/session';
	import { seriesDetailOptions, seriesEpisodesOptions } from '../../../lib/library/query';
	import SeriesDetail from '../../../lib/series/SeriesDetail.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const id = $derived(Number(page.params.id ?? 0));
	const validId = $derived(Number.isInteger(id) && id > 0);
	const slotId = $derived(Number(page.url.searchParams.get('slotId') ?? 0) || 0);
	const seasonParam = page.url.searchParams.get('season');
	const season = $derived(
		seasonParam !== null && /^\d+$/.test(seasonParam) ? Number(seasonParam) : undefined
	);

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
	const scope = $derived.by(() => (current.data ? libraryScope(current.data) : undefined));

	const detail = createQuery(() => ({
		...(scope
			? seriesDetailOptions(scope, {
					path: { id },
					...(slotId > 0 ? { query: { slotId } } : {})
				})
			: {
					queryKey: ['series-detail', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && validId && scope !== undefined
	}));
	const episodes = createQuery(() => ({
		...(scope
			? seriesEpisodesOptions(scope, {
					path: { id },
					query: {
						...(slotId > 0 ? { slotId } : {}),
						...(season !== undefined ? { season: String(season) } : {}),
						limit: 50
					}
				})
			: {
					queryKey: ['series-episodes', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && validId && scope !== undefined
	}));

	const denied = $derived(
		!canRead ||
			(detail.error instanceof ApiError &&
				(detail.error.status === 401 || detail.error.status === 403)) ||
			(episodes.error instanceof ApiError &&
				(episodes.error.status === 401 || episodes.error.status === 403))
	);
	const status = $derived<'loading' | 'error' | 'denied' | 'ready'>(
		!validId || detail.isPending || episodes.isPending
			? 'loading'
			: denied
				? 'denied'
				: detail.isError || episodes.isError
					? 'error'
					: 'ready'
	);
</script>

<svelte:head><title>{m.series_detail_episodes()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-4xl flex-col gap-6 px-4 py-8">
	<a class="text-control text-ink underline decoration-rule" href={resolve('/library')}
		>{m.series_detail_back()}</a
	>
	{#if !validId}
		<Status tone="fault">{m.series_detail_not_found()}</Status>
	{:else}
		<SeriesDetail
			{status}
			detail={detail.data}
			episodes={episodes.data}
			canManageMonitoring={rights.includes('library:manage')}
			onRetry={() => {
				void detail.refetch();
				void episodes.refetch();
			}}
		/>
	{/if}
</main>
