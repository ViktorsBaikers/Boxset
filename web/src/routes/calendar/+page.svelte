<script lang="ts">
	import { createInfiniteQuery, createQuery } from '@tanstack/svelte-query';
	import { onDestroy, onMount } from 'svelte';
	import { untrack } from 'svelte';
	import { ApiError, seriesCalendar, session } from '../../lib/api';
	import Calendar from '../../lib/everyday/calendar.svelte';
	import { libraryScope } from '../../lib/session';
	import { seriesCalendarOptions, seriesCalendarQueryKey } from '../../lib/library/query';
	import SeriesCalendar from '../../lib/series/SeriesCalendar.svelte';
	import { createCalendarClock } from '../../lib/series/calendar-clock.svelte';
	import Button from '../../lib/ui/Button.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	const clock = createCalendarClock({ zone: browserZone });
	onMount(() => {
		clock.start();
		return () => clock.dispose();
	});
	onDestroy(() => clock.dispose());

	let view = $state<'week' | 'agenda'>('week');
	let stateFilter = $state<'all' | 'desired' | 'remaining'>('all');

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

	const calendarRequest = $derived({
		query: {
			view,
			startDate: clock.today,
			days: view === 'week' ? 7 : 31,
			zone: clock.zone,
			state: stateFilter,
			precision: 'scheduled' as const,
			limit: 50
		}
	});
	const calendar = createInfiniteQuery(() => ({
		...(scope && canRead
			? seriesCalendarOptions(scope, calendarRequest)
			: {
					queryKey: ['series-calendar', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					initialPageParam: '',
					getNextPageParam: () => undefined,
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && scope !== undefined && clock.today !== ''
	}));
	const unknownRequest = $derived({
		query: { ...calendarRequest.query, precision: 'unknown' as const }
	});
	const unknown = createQuery(() => ({
		...(scope && canRead
			? {
					queryKey: seriesCalendarQueryKey(scope, unknownRequest),
					queryFn: ({ signal }: { signal?: AbortSignal }) => seriesCalendar(unknownRequest, signal),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}
			: {
					queryKey: ['series-calendar-unknown', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed')),
					networkMode: 'always' as const,
					retry: false,
					gcTime: 0,
					staleTime: 0
				}),
		enabled: canRead && scope !== undefined && clock.today !== ''
	}));

	const denied = $derived(
		!canRead ||
			(calendar.error instanceof ApiError &&
				(calendar.error.status === 401 || calendar.error.status === 403))
	);
	// A late result for an older civil scope never paints as current.
	const staleScope = $derived(
		calendar.data?.pages[0] !== undefined &&
			calendar.data.pages[0].interval.startDate !== clock.today
	);
	const status = $derived<'loading' | 'error' | 'denied' | 'ready'>(
		calendar.isPending || unknown.isPending || staleScope
			? 'loading'
			: denied
				? 'denied'
				: calendar.isError
					? 'error'
					: 'ready'
	);
	const retry = () =>
		untrack(() => {
			void calendar.refetch();
			void unknown.refetch();
		});
</script>

<svelte:head><title>{m.calendar_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	<header>
		<h1 class="text-title text-ink">{m.calendar_title()}</h1>
	</header>
	<div
		class="flex flex-wrap items-center gap-2"
		role="group"
		aria-label={m.series_calendar_heading()}
	>
		<Button variant={view === 'week' ? 'primary' : 'ghost'} onclick={() => (view = 'week')}>
			{m.series_calendar_view_week()}
		</Button>
		<Button variant={view === 'agenda' ? 'primary' : 'ghost'} onclick={() => (view = 'agenda')}>
			{m.series_calendar_view_agenda()}
		</Button>
		<Button
			variant={stateFilter === 'all' ? 'primary' : 'ghost'}
			onclick={() => (stateFilter = 'all')}
		>
			{m.series_calendar_state_all()}
		</Button>
		<Button
			variant={stateFilter === 'desired' ? 'primary' : 'ghost'}
			onclick={() => (stateFilter = 'desired')}
		>
			{m.series_calendar_state_desired()}
		</Button>
		<Button
			variant={stateFilter === 'remaining' ? 'primary' : 'ghost'}
			onclick={() => (stateFilter = 'remaining')}
		>
			{m.series_calendar_state_remaining()}
		</Button>
	</div>
	<SeriesCalendar
		{status}
		pages={calendar.data?.pages ?? []}
		unknownItems={unknown.data?.items ?? []}
		today={clock.today}
		{view}
		onRetry={retry}
		onLoadMore={() => void calendar.fetchNextPage()}
	/>
	<Calendar />
</main>
