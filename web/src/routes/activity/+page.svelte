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
	import Observed from '../../lib/everyday/observed.svelte';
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
		getNextPageParam: (last) => (last.queue?.reviewMore ? last.queue.reviewNext : undefined),
		enabled: canManage,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const queueRows = $derived(
		(queue.data?.pages[0]?.queue?.items ?? []).map((row) => ({
			id: row.id,
			clientId: row.clientId,
			selectedWorkId: row.selectedWorkId,
			itemId: row.itemId,
			protocol: row.protocol ?? '',
			name: row.name ?? row.itemId,
			sizeBytes: row.sizeBytes,
			state: row.state,
			reason: row.reason,
			completedAt: row.completedAt,
			importStartedAt: row.importStartedAt,
			updatedAt: row.updatedAt ?? 0
		}))
	);
	const queueTotal = $derived(queue.data?.pages[0]?.queue?.total ?? 0);
	const queueReview = $derived(
		queue.data?.pages.flatMap((page) =>
			(page.queue?.review ?? []).map((row) => ({
				clientId: row.clientId,
				itemId: row.itemId,
				state: row.state,
				code: row.code ?? '',
				reason: row.reason,
				review: row.review,
				reconcile: row.reconcile
			}))
		) ?? []
	);
	const queueHandoffs = $derived(
		queue.data?.pages.flatMap((page) => page.queue?.handoffs ?? []) ?? []
	);
	const queueCleanups = $derived(
		queue.data?.pages.flatMap((page) => page.queue?.cleanups ?? []) ?? []
	);
	const reviewMore = $derived(queue.data?.pages.at(-1)?.queue?.reviewMore ?? false);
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
	const historyRows = $derived(
		(history.data?.history?.items ?? []).map((row) => ({
			id: row.id,
			kind: row.kind,
			titleId: row.titleId,
			slotId: row.slotId,
			episodeId: row.episodeId,
			requiredPartId: row.requiredPartId,
			workId: row.workId,
			eventTime: row.eventTime,
			outcome: row.outcome,
			reason: row.reason,
			indexerName: row.indexerName,
			detail: row.detail,
			profile: row.profile
		}))
	);
	const historyTotal = $derived(history.data?.history?.total ?? 0);
	const blocklistRows = $derived(blocklist.data?.blocklist?.items ?? []);
	const blocklistTotal = $derived(blocklist.data?.blocklist?.total ?? 0);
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
		<History rows={historyRows} total={historyTotal} loading={history.isPending} onretry={retry} />
		<Blocklist
			rows={blocklistRows}
			total={blocklistTotal}
			loading={blocklist.isPending}
			onretry={retry}
		/>
		<Observed />
	{/if}
</main>
