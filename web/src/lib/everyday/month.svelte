<script module lang="ts">
	import type { CalendarEvent } from '../api';
	import { SvelteMap } from 'svelte/reactivity';
	import type { QueryClient } from '@tanstack/svelte-query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The shared presentation owner is calendar.svelte's controls; this
	// component only renders the options it is handed, never copies them.
	export type CalendarDisplayOptions = {
		collapseMultipleEpisodes: boolean;
		showCoverArt: boolean;
		showEpisodeInformation: boolean;
		showMovieInformation: boolean;
		showFinaleIcons: boolean;
		showSpecialIcons: boolean;
		showCutoffIcons: boolean;
		fullColorEvents: boolean;
	};

	export function calendarEventLabel(e: CalendarEvent, o: CalendarDisplayOptions): string {
		if (e.kind === 'series') {
			return o.showEpisodeInformation
				? `${e.titleName} S${e.season ?? ''}E${e.number ?? ''}`
				: e.titleName;
		}
		return o.showMovieInformation ? `${e.titleName} (${e.releaseType ?? ''})` : e.titleName;
	}

	export function calendarEventBadges(e: CalendarEvent, o: CalendarDisplayOptions): string[] {
		const out: string[] = [];
		if (e.premiere === true || e.premiereFact === 'known_true') out.push(m.calendar_premiere());
		if (o.showFinaleIcons && (e.finale === true || e.finaleFact === 'known_true'))
			out.push(m.calendar_finale());
		if (o.showSpecialIcons && e.special === true) out.push(m.calendar_special());
		// Cutoff paints only from explicit qualified evidence on the event;
		// the aggregate DTO carries none today, so unknown stays unmarked.
		const cutoffFact = (e as CalendarEvent & { cutoffFact?: string }).cutoffFact;
		if (o.showCutoffIcons && cutoffFact === 'known_unmet') out.push(m.calendar_cutoff_unmet());
		return out;
	}

	export type CalendarUnit = { key: string; events: CalendarEvent[] };

	// Collapse groups only series events sharing title and season; every
	// original event stays a member of its unit, never a representative.
	export function groupDayEvents(events: CalendarEvent[], collapse: boolean): CalendarUnit[] {
		const units: CalendarUnit[] = [];
		const byKey = new SvelteMap<string, CalendarUnit>();
		for (const e of events) {
			if (collapse && e.kind === 'series') {
				const key = `series-${e.titleId}-s${e.season ?? ''}`;
				const unit = byKey.get(key);
				if (unit) {
					unit.events.push(e);
					continue;
				}
				const fresh: CalendarUnit = { key, events: [e] };
				byKey.set(key, fresh);
				units.push(fresh);
			} else {
				units.push({
					key: `${e.kind}-${e.titleId}-${e.episodeId ?? e.releaseType ?? ''}-${e.utcSeconds ?? e.sourceDate ?? ''}`,
					events: [e]
				});
			}
		}
		return units;
	}
</script>

<script lang="ts">
	import { SvelteDate, SvelteSet } from 'svelte/reactivity';
	import Artwork from '../media/Artwork.svelte';
	import Button from '../ui/Button.svelte';

	type Props = {
		monthFrom: string;
		monthTo: string;
		today: string;
		events: CalendarEvent[];
		unknown: CalendarEvent[];
		unknownTotal: number;
		dayCounts: Record<string, number>;
		nextCursor?: string;
		options: CalendarDisplayOptions;
		onPrev: () => void;
		queryClient?: QueryClient;
		onNext: () => void;
		onToday: () => void;
		onMore: () => void;
	};
	let {
		monthFrom,
		monthTo,
		today,
		events,
		unknown,
		unknownTotal,
		dayCounts,
		nextCursor,
		options,
		onPrev,
		queryClient,
		onNext,
		onToday,
		onMore
	}: Props = $props();

	function addDays(date: string, days: number): string {
		const d = new SvelteDate(`${date}T12:00:00Z`);
		d.setUTCDate(d.getUTCDate() + days);
		return d.toISOString().slice(0, 10);
	}
	const days = $derived.by(() => {
		const out: string[] = [];
		for (let d = monthFrom; d <= monthTo; d = addDays(d, 1)) out.push(d);
		return out;
	});
	const leadBlanks = $derived(new SvelteDate(`${monthFrom}T12:00:00Z`).getUTCDay());
	const weekdayNames = $derived.by(() => {
		const fmt = new Intl.DateTimeFormat(undefined, { weekday: 'narrow', timeZone: 'UTC' });
		return Array.from({ length: 7 }, (_, i) =>
			fmt.format(new SvelteDate(Date.UTC(2024, 0, 7 + i, 12)))
		);
	});
	const byDay = $derived.by(() => {
		const map = new SvelteMap<string, CalendarEvent[]>();
		for (const e of events) {
			const key = e.civilDate || e.sourceDate || '';
			map.set(key, [...(map.get(key) ?? []), e]);
		}
		return map;
	});

	let activeDate = $state('');
	// The active day survives a month change: same day-of-month clamped into
	// the new month, today when the selection falls outside the new range.
	const active = $derived.by(() => {
		if (activeDate >= monthFrom && activeDate <= monthTo) return activeDate;
		if (today >= monthFrom && today <= monthTo) return today;
		if (activeDate) {
			const clamped = `${monthFrom.slice(0, 8)}${activeDate.slice(8, 10)}`;
			if (clamped >= monthFrom && clamped <= monthTo) return clamped;
		}
		return monthFrom;
	});

	const expandedDays = new SvelteSet<string>();
	const expandedGroups = new SvelteSet<string>();
</script>

<section aria-label={monthFrom.slice(0, 7)} class="flex flex-col gap-3">
	<div class="flex flex-wrap items-center gap-2">
		<Button variant="ghost" onclick={onPrev}>{m.calendar_month_prev()}</Button>
		<h2 class="text-label text-ink-muted" aria-live="polite">{monthFrom.slice(0, 7)}</h2>
		<Button variant="ghost" onclick={onNext}>{m.calendar_month_next()}</Button>
		<Button variant="ghost" onclick={onToday}>{m.calendar_month_today()}</Button>
	</div>

	<div
		class="grid grid-cols-7 gap-1 max-sm:grid-cols-1"
		role="grid"
		aria-label={monthFrom.slice(0, 7)}
	>
		{#each weekdayNames as name, i (i)}
			<p aria-hidden="true" class="text-center text-label text-ink-muted max-sm:hidden">{name}</p>
		{/each}
		{#each Array.from({ length: leadBlanks }, (_, i) => i) as i (i)}
			<span aria-hidden="true" class="max-sm:hidden"></span>
		{/each}
		{#each days as day (day)}
			{@const dayUnits = groupDayEvents(byDay.get(day) ?? [], options.collapseMultipleEpisodes)}
			{@const shown = expandedDays.has(day) ? dayUnits : dayUnits.slice(0, 2)}
			{@const hidden = dayUnits.length - shown.length}
			<section
				aria-label={day}
				class="flex min-h-24 flex-col gap-1 rounded-cover border border-rule bg-board p-1"
			>
				<button
					type="button"
					class:list-active={day === active}
					class="rounded-control px-1 py-0.5 text-start text-label text-ink"
					aria-current={day === active ? 'date' : undefined}
					onclick={() => {
						activeDate = day;
					}}
				>
					{Number(day.slice(8, 10))}{dayCounts[day] ? ` (${dayCounts[day]})` : ''}
				</button>
				<ul class="flex flex-col gap-1">
					{#each shown as unit (unit.key)}
						{#if unit.events.length > 1}
							<li
								class="rounded-cover px-1 py-0.5 {options.fullColorEvents
									? 'bg-rail text-rail-ink'
									: 'bg-surface text-ink'}"
							>
								<button
									type="button"
									class="text-body"
									aria-expanded={expandedGroups.has(`${day}:${unit.key}`)}
									onclick={() => {
										const k = `${day}:${unit.key}`;
										if (expandedGroups.has(k)) expandedGroups.delete(k);
										else expandedGroups.add(k);
									}}
								>
									{unit.events[0].titleName} S{unit.events[0].season ?? ''}
								</button>
								{#if expandedGroups.has(`${day}:${unit.key}`)}
									<ul class="flex flex-col gap-0.5 ps-2">
										{#each unit.events as e (`${e.episodeId ?? e.number ?? ''}-${e.utcSeconds ?? e.sourceDate ?? ''}`)}
											<li class="text-label">
												{calendarEventLabel(e, options)}
												{#each calendarEventBadges(e, options) as b (b)}
													<span class="ps-1">{b}</span>
												{/each}
											</li>
										{/each}
									</ul>
								{/if}
							</li>
						{:else}
							{@const e = unit.events[0]}
							<li
								class="flex items-start gap-1 rounded-cover px-1 py-0.5 {options.fullColorEvents
									? 'bg-rail text-rail-ink'
									: 'bg-surface text-ink'}"
							>
								{#if options.showCoverArt}
									<Artwork titleId={e.titleId} name={e.titleName} variant="thumb" {queryClient} />
								{/if}
								<span class="text-body">
									{calendarEventLabel(e, options)}
									{#each calendarEventBadges(e, options) as b (b)}
										<span class="ps-1 text-label">{b}</span>
									{/each}
								</span>
							</li>
						{/if}
					{/each}
				</ul>
				{#if hidden > 0}
					<Button
						variant="ghost"
						onclick={() => {
							expandedDays.add(day);
						}}>{m.calendar_month_more_on({ count: hidden, date: day })}</Button
					>
				{/if}
			</section>
		{/each}
	</div>

	{#if nextCursor}
		<Button variant="ghost" onclick={onMore}>{m.calendar_next_page()}</Button>
	{/if}

	{#if unknown.length > 0}
		<section aria-label={m.calendar_unknown()}>
			<h2 class="pb-2 text-label text-ink-muted">{m.calendar_unknown()} ({unknownTotal})</h2>
			<ul class="flex flex-col gap-2">
				{#each unknown as e (`${e.kind}-${e.titleId}-${e.episodeId ?? e.releaseType ?? ''}`)}
					<li class="rounded-cover bg-surface px-4 py-3 text-body text-ink-muted">
						{calendarEventLabel(e, options)}
						<span class="ps-2 text-label">{e.precision}</span>
					</li>
				{/each}
			</ul>
		</section>
	{/if}
</section>

<style>
	.list-active {
		outline: 2px solid var(--color-focus);
	}
</style>
