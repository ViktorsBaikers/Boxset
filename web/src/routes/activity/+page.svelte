<script lang="ts">
	import { createInfiniteQuery, createQuery } from '@tanstack/svelte-query';
	import {
		ApiError,
		activityBlocklist,
		activityHistory,
		activityQueue,
		session
	} from '../../lib/api';
	import { pageKey } from '../../lib/library/query';
	import Blocklist from '../../lib/activity/blocklist.svelte';
	import History from '../../lib/activity/history.svelte';
	import Queue from '../../lib/activity/queue.svelte';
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
	// Activity is an operator surface: the same manage right the three reads
	// declare. A Member or Viewer sees the denial instead of private rows.
	const canManage = $derived(rights.includes('library:manage'));
	const queue = createInfiniteQuery(() => ({
		queryKey: pageKey('activity/queue', { after: 0, limit: 50 }),
		queryFn: ({ pageParam, signal }) => activityQueue(0, 50, pageParam, 50, signal),
		initialPageParam: 0,
		getNextPageParam: (last) => (last.reviewMore ? last.reviewNext : undefined),
		enabled: canManage,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const queueRows = $derived(queue.data?.pages[0]?.items ?? []);
	const queueTotal = $derived(queue.data?.pages[0]?.total ?? 0);
	const queueReview = $derived(queue.data?.pages.flatMap((page) => page.review ?? []) ?? []);
	const queueHandoffs = $derived(queue.data?.pages.flatMap((page) => page.handoffs ?? []) ?? []);
	const queueCleanups = $derived(queue.data?.pages.flatMap((page) => page.cleanups ?? []) ?? []);
	const reviewMore = $derived(queue.data?.pages.at(-1)?.reviewMore ?? false);
	const history = createQuery(() => ({
		queryKey: pageKey('activity/history', { titleId: 0, after: 0, limit: 50 }),
		queryFn: ({ signal }) => activityHistory({ limit: 50 }, signal),
		enabled: canManage,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const blocklist = createQuery(() => ({
		queryKey: pageKey('activity/blocklist', { after: 0, limit: 50 }),
		queryFn: ({ signal }) => activityBlocklist(0, 50, signal),
		enabled: canManage,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const failure = $derived.by(() => {
		const error = current.error ?? queue.error ?? history.error ?? blocklist.error;
		const status = error instanceof ApiError ? error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.activity_denied();
		return m.activity_error();
	});
	const retry = () => {
		void queue.refetch();
		void history.refetch();
		void blocklist.refetch();
	};
</script>

<svelte:head><title>{m.activity_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.activity_title()}</h1>
	{#if current.isPending}
		<Status>{m.activity_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canManage}
		<Status tone="fault">{m.activity_denied()}</Status>
	{:else if queue.isError || history.isError || blocklist.isError}
		<Status tone="fault">{failure}</Status>
	{:else}
		<Queue
			rows={queueRows}
			review={queueReview}
			handoffs={queueHandoffs}
			cleanups={queueCleanups}
			total={queueTotal}
			{reviewMore}
			reviewLoading={queue.isFetchingNextPage}
			loading={queue.isPending}
			onretry={retry}
			onreviewmore={() => void queue.fetchNextPage()}
		/>
		<History
			rows={history.data?.items ?? []}
			total={history.data?.total ?? 0}
			loading={history.isPending}
			onretry={retry}
		/>
		<Blocklist
			rows={blocklist.data?.items ?? []}
			total={blocklist.data?.total ?? 0}
			loading={blocklist.isPending}
			onretry={retry}
		/>
	{/if}
</main>
