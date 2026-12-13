<script lang="ts">
	import { SvelteDate, SvelteMap } from 'svelte/reactivity';
	import { onMount, untrack } from 'svelte';
	import { createQuery, useQueryClient, type QueryClient } from '@tanstack/svelte-query';
	import {
		ApiError,
		getCalendarZone,
		listCalendar,
		patchCalendarZone,
		session,
		type CalendarEvent,
		type CalendarZone
	} from '../api';
	import Artwork from '../media/Artwork.svelte';
	import MonthView, {
		calendarEventBadges,
		calendarEventLabel,
		groupDayEvents,
		type CalendarDisplayOptions
	} from './month.svelte';
	import WeekView from './week.svelte';
	import FeedSubscription from './feed.svelte';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { createCalendarClock, type CalendarClockTimers } from '../series/calendar-clock.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	let {
		queryClient,
		clockNow,
		clockTimers
	}: { queryClient?: QueryClient; clockNow?: () => Date; clockTimers?: CalendarClockTimers } =
		$props();
	const contextClient = (() => {
		try {
			return useQueryClient();
		} catch {
			return undefined;
		}
	})();
	const clientOf = () => queryClient ?? (contextClient as QueryClient);

	const current = createQuery(
		() => ({
			queryKey: ['settings-session'],
			queryFn: ({ signal }) => session(signal),
			networkMode: 'always',
			retry: false,
			gcTime: 0,
			staleTime: 0
		}),
		clientOf
	);
	const canRead = $derived((current.data?.rights ?? []).includes('library:read'));

	const zoneQuery = createQuery(
		() => ({
			queryKey: ['calendar-zone'],
			queryFn: () => getCalendarZone(),
			enabled: canRead,
			networkMode: 'always',
			retry: false
		}),
		clientOf
	);
	const savedZone = $derived(
		zoneQuery.data?.state === 'configured' ? zoneQuery.data.calendarZone : undefined
	);
	const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
	let zoneInput = $state('');
	const zone = $derived(zoneInput || savedZone || browserZone);

	// One active clock for this mount: it owns the civil today for the
	// selected zone and bumps one generation at midnight, on zone
	// change, or on resume. Display options and anchors below are never
	// reset by a tick; only the range derived from `from` moves.
	const clock = untrack(() =>
		createCalendarClock({
			zone: () => zone,
			now: clockNow,
			timers: clockTimers
		})
	);
	onMount(() => {
		clock.start();
		return () => clock.dispose();
	});
	$effect(() => {
		void zone;
		untrack(() => clock.refresh());
	});
	function plusDays(date: string, days: number): string {
		const d = new SvelteDate(`${date}T00:00:00Z`);
		d.setUTCDate(d.getUTCDate() + days);
		return d.toISOString().slice(0, 10);
	}
	const from = $derived(clock.today);
	const agendaTo = $derived(plusDays(from, 30));

	// Shared layout/presentation state is owned here; Month consumes the
	// same options object and never keeps a second display-state copy.
	let layout = $state<'agenda' | 'month' | 'week'>('agenda');
	let options = $state<CalendarDisplayOptions>({
		collapseMultipleEpisodes: false,
		showCoverArt: true,
		showEpisodeInformation: true,
		showMovieInformation: true,
		showFinaleIcons: true,
		showSpecialIcons: true,
		showCutoffIcons: true,
		fullColorEvents: false
	});
	let monthAnchor = $state('');
	function monthRange(anchor: string): { from: string; to: string } {
		const base = anchor || from;
		const start = new SvelteDate(`${base.slice(0, 7)}-01T12:00:00Z`);
		const end = new SvelteDate(start);
		end.setUTCDate(1);
		end.setUTCMonth(end.getUTCMonth() + 1, 0);
		return { from: start.toISOString().slice(0, 10), to: end.toISOString().slice(0, 10) };
	}
	const month = $derived(monthRange(monthAnchor));
	let weekAnchor = $state('');
	// Sunday-start week of civil dates containing the anchor. Stepping is
	// civil (date strings), so a 23h/25h DST day or a skipped date-line
	// day still counts as exactly one calendar day, never 7x24h.
	function weekRange(anchor: string): { from: string; to: string } {
		const base = anchor || from;
		const d = new SvelteDate(`${base}T12:00:00Z`);
		d.setUTCDate(d.getUTCDate() - d.getUTCDay());
		const start = d.toISOString().slice(0, 10);
		return { from: start, to: plusDays(start, 6) };
	}
	const week = $derived(weekRange(weekAnchor));
	function shiftWeek(delta: number) {
		weekAnchor = plusDays(week.from, delta * 7);
		cursor = '';
	}
	const rangeFrom = $derived(
		layout === 'month' ? month.from : layout === 'week' ? weekRange(weekAnchor).from : from
	);
	const rangeTo = $derived(
		layout === 'month' ? month.to : layout === 'week' ? weekRange(weekAnchor).to : agendaTo
	);
	function shiftMonth(delta: number) {
		const d = new SvelteDate(`${month.from}T12:00:00Z`);
		d.setUTCMonth(d.getUTCMonth() + delta, 1);
		monthAnchor = d.toISOString().slice(0, 10);
		cursor = '';
	}

	let cursor = $state('');
	const calendarQuery = createQuery(
		() => ({
			queryKey: ['calendar', rangeFrom, rangeTo, zone, cursor],
			queryFn: () =>
				listCalendar({
					from: rangeFrom,
					to: rangeTo,
					zone,
					limit: 50,
					cursor: cursor || undefined
				}),
			enabled: canRead && zoneQuery.isSuccess,
			networkMode: 'always',
			retry: false
		}),
		clientOf
	);

	// Pages accumulate inside one range only; a response whose own from/to
	// no longer matches the current range can never paint (stale fence).
	function eventKey(e: CalendarEvent): string {
		return `${e.kind}-${e.titleId}-${e.episodeId ?? e.releaseType ?? ''}-${e.utcSeconds ?? e.sourceDate ?? ''}`;
	}
	let loaded = $state<CalendarEvent[]>([]);
	let loadedKey = $state('');
	const rangeKey = $derived(`${rangeFrom}|${rangeTo}|${zone}`);
	$effect(() => {
		if (loadedKey !== rangeKey) {
			loadedKey = rangeKey;
			loaded = [];
			cursor = '';
		}
	});
	$effect(() => {
		const d = calendarQuery.data;
		if (!d || d.from !== rangeFrom || d.to !== rangeTo || d.zone !== zone) return;
		const seen = new Set(loaded.map(eventKey));
		const fresh = (d.events ?? []).filter((e) => !seen.has(eventKey(e)));
		if (fresh.length > 0) loaded = [...loaded, ...fresh];
	});

	let saving = $state(false);
	let saveError = $state(false);
	let savedNote = $state(false);
	async function saveZone() {
		saving = true;
		saveError = false;
		savedNote = false;
		try {
			const pref: CalendarZone = zoneQuery.data ?? {
				state: 'absent',
				revision: null,
				calendarZone: null
			};
			await patchCalendarZone({
				zone,
				expectedRevision: pref.state === 'configured' ? pref.revision : null,
				requestId: crypto.randomUUID()
			});
			cursor = '';
			await zoneQuery.refetch();
			savedNote = true;
		} catch {
			saveError = true;
		} finally {
			saving = false;
		}
	}

	const events = $derived(
		calendarQuery.data?.from === rangeFrom &&
			calendarQuery.data?.to === rangeTo &&
			calendarQuery.data?.zone === zone
			? loaded
			: []
	);
	const dated = $derived(events.filter((e) => e.precision !== 'unknown'));
	const unknown = $derived(events.filter((e) => e.precision === 'unknown'));
	const groups = $derived.by(() => {
		const map = new SvelteMap<string, CalendarEvent[]>();
		for (const e of dated) {
			const key = e.civilDate || e.sourceDate || '';
			map.set(key, [...(map.get(key) ?? []), e]);
		}
		return [...map.entries()].sort(([a], [b]) => a.localeCompare(b));
	});
	const denied = $derived(current.isSuccess && !canRead);
	const failure = $derived.by(() => {
		const err = calendarQuery.error;
		return err instanceof ApiError ? err.code : 'offline';
	});
	function badge(e: CalendarEvent): string[] {
		return calendarEventBadges(e, options);
	}
	function label(e: CalendarEvent): string {
		return calendarEventLabel(e, options);
	}
</script>

<section class="flex flex-col gap-6" aria-label={m.calendar_title()}>
	{#if current.isPending || (canRead && zoneQuery.isPending)}
		<Status>{m.calendar_loading()}</Status>
	{:else if denied || current.isError || zoneQuery.isError}
		<Status tone="fault">{m.calendar_error()}</Status>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.calendar_retry()}</Button>
	{:else}
		<form
			class="flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void saveZone();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.calendar_zone_label()}
				<input
					class="rounded-control bg-surface px-3 py-2 text-body text-ink"
					type="text"
					bind:value={zoneInput}
					placeholder={zone}
					aria-label={m.calendar_zone_label()}
				/>
			</label>
			<Button type="submit" disabled={saving}>{m.calendar_zone_save()}</Button>
			{#if savedNote}<Status tone="done">{m.calendar_zone_saved()}</Status>{/if}
			{#if saveError}<Status tone="fault">{m.calendar_error()}</Status>{/if}
		</form>

		<div class="flex flex-wrap items-center gap-2" role="group" aria-label={m.calendar_title()}>
			<Button
				variant="ghost"
				aria-pressed={layout === 'agenda'}
				onclick={() => {
					layout = 'agenda';
					cursor = '';
				}}>{m.calendar_layout_agenda()}</Button
			>
			<Button
				variant="ghost"
				aria-pressed={layout === 'month'}
				onclick={() => {
					layout = 'month';
					cursor = '';
				}}>{m.calendar_layout_month()}</Button
			>
			<Button
				variant="ghost"
				aria-pressed={layout === 'week'}
				onclick={() => {
					layout = 'week';
					cursor = '';
				}}>{m.calendar_layout_week()}</Button
			>
		</div>
		<fieldset class="flex flex-wrap gap-3">
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.collapseMultipleEpisodes} />
				{m.calendar_option_collapse()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showCoverArt} />
				{m.calendar_option_cover()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showEpisodeInformation} />
				{m.calendar_option_episode_info()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showMovieInformation} />
				{m.calendar_option_movie_info()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showFinaleIcons} />
				{m.calendar_option_finale()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showSpecialIcons} />
				{m.calendar_option_special()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.showCutoffIcons} />
				{m.calendar_option_cutoff()}
			</label>
			<label class="flex items-center gap-1 text-label text-ink-muted">
				<input type="checkbox" bind:checked={options.fullColorEvents} />
				{m.calendar_option_full_color()}
			</label>
		</fieldset>

		<FeedSubscription {zone} {from} to={agendaTo} enabled={canRead} {queryClient} />

		{#if calendarQuery.isError}
			<Status tone="fault">{m.calendar_error()} ({failure})</Status>
			<Button variant="ghost" onclick={() => void calendarQuery.refetch()}
				>{m.calendar_retry()}</Button
			>
		{:else if layout === 'month'}
			{#if calendarQuery.isPending}<Status>{m.calendar_loading()}</Status>{/if}
			<MonthView
				queryClient={clientOf()}
				monthFrom={month.from}
				monthTo={month.to}
				today={from}
				events={dated}
				{unknown}
				unknownTotal={calendarQuery.data?.unknownTotal ?? unknown.length}
				dayCounts={calendarQuery.data?.dayCounts ?? {}}
				nextCursor={calendarQuery.data?.nextCursor}
				{options}
				onPrev={() => shiftMonth(-1)}
				onNext={() => shiftMonth(1)}
				onToday={() => {
					monthAnchor = from;
					cursor = '';
				}}
				onMore={() => {
					cursor = calendarQuery.data?.nextCursor ?? '';
				}}
			/>
		{:else if layout === 'week'}
			{#if calendarQuery.isPending}<Status>{m.calendar_loading()}</Status>{/if}
			<WeekView
				queryClient={clientOf()}
				weekFrom={week.from}
				weekTo={week.to}
				today={from}
				events={dated}
				{unknown}
				unknownTotal={calendarQuery.data?.unknownTotal ?? unknown.length}
				nextCursor={calendarQuery.data?.nextCursor}
				{options}
				onPrev={() => shiftWeek(-1)}
				onNext={() => shiftWeek(1)}
				onToday={() => {
					weekAnchor = from;
					cursor = '';
				}}
				onMore={() => {
					cursor = calendarQuery.data?.nextCursor ?? '';
				}}
			/>
		{:else if calendarQuery.isPending}
			<Status>{m.calendar_loading()}</Status>
		{:else if events.length === 0}
			<Status>{m.calendar_empty()}</Status>
		{:else}
			{#each groups as [day, items] (day)}
				<section aria-label={day}>
					<h2 class="pb-2 text-label text-ink-muted">{day}</h2>
					<ul class="flex flex-col gap-2">
						{#each groupDayEvents(items, options.collapseMultipleEpisodes) as unit (unit.key)}
							{#if unit.events.length > 1}
								<li
									class="rounded-cover px-4 py-3 {options.fullColorEvents
										? 'bg-rail text-rail-ink'
										: 'bg-surface text-ink'}"
								>
									<span class="text-body"
										>{unit.events[0].titleName} S{unit.events[0].season ?? ''}</span
									>
									<ul class="flex flex-col gap-1 ps-4">
										{#each unit.events as e (eventKey(e))}
											<li class="text-label">
												{label(e)}
												{#each badge(e) as b (b)}<span class="ps-2">{b}</span>{/each}
											</li>
										{/each}
									</ul>
								</li>
							{:else}
								{@const e = unit.events[0]}
								<li
									class="flex items-start gap-2 rounded-cover px-4 py-3 {options.fullColorEvents
										? 'bg-rail text-rail-ink'
										: 'bg-surface text-ink'}"
								>
									{#if options.showCoverArt}
										<Artwork
											titleId={e.titleId}
											name={e.titleName}
											variant="thumb"
											queryClient={clientOf()}
										/>
									{/if}
									<span class="text-body text-ink">{label(e)}</span>
									{#each badge(e) as b (b)}
										<span class="ps-2 text-label text-ink-muted">{b}</span>
									{/each}
									<span class="ps-2 text-label text-ink-muted">{e.precision}</span>
								</li>
							{/if}
						{/each}
					</ul>
				</section>
			{/each}
			{#if unknown.length > 0}
				<section aria-label={m.calendar_unknown()}>
					<h2 class="pb-2 text-label text-ink-muted">
						{m.calendar_unknown()} ({calendarQuery.data?.unknownTotal ?? unknown.length})
					</h2>
					<ul class="flex flex-col gap-2">
						{#each unknown as e (eventKey(e))}
							<li class="rounded-cover bg-surface px-4 py-3 text-body text-ink-muted">
								{label(e)}
								<span class="ps-2 text-label">{e.precision}</span>
							</li>
						{/each}
					</ul>
				</section>
			{/if}
			{#if calendarQuery.data?.nextCursor}
				<Button
					variant="ghost"
					onclick={() => {
						cursor = calendarQuery.data?.nextCursor ?? '';
					}}>{m.calendar_next_page()}</Button
				>
			{/if}
		{/if}
	{/if}
</section>
