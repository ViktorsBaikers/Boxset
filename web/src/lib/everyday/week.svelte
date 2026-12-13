<script lang="ts">
	import { SvelteDate, SvelteMap, SvelteSet } from 'svelte/reactivity';
	import Artwork from '../media/Artwork.svelte';
	import Button from '../ui/Button.svelte';
	import {
		calendarEventBadges,
		calendarEventLabel,
		groupDayEvents,
		type CalendarDisplayOptions
	} from './month.svelte';
	import type { CalendarEvent } from '../api';
	import type { QueryClient } from '@tanstack/svelte-query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Week consumes the same roster and shared display options as Month.
	// Events arrive in authorized instant order and stay in that order
	// inside each civil day: equal wall time is never re-sorted or merged.
	type Props = {
		weekFrom: string;
		weekTo: string;
		today: string;
		events: CalendarEvent[];
		unknown: CalendarEvent[];
		unknownTotal: number;
		nextCursor?: string;
		options: CalendarDisplayOptions;
		onPrev: () => void;
		onNext: () => void;
		onToday: () => void;
		onMore: () => void;
		queryClient?: QueryClient;
	};
	let {
		weekFrom,
		weekTo,
		today,
		events,
		unknown,
		unknownTotal,
		nextCursor,
		options,
		onPrev,
		onNext,
		onToday,
		onMore,
		queryClient
	}: Props = $props();

	// Civil-date stepping on date strings: one step is one local calendar
	// day (23h, 24h or 25h long), never a fixed 7x24h instant span.
	function addDays(date: string, days: number): string {
		const d = new SvelteDate(`${date}T12:00:00Z`);
		d.setUTCDate(d.getUTCDate() + days);
		return d.toISOString().slice(0, 10);
	}
	const days = $derived.by(() => {
		const out: string[] = [];
		for (let d = weekFrom; d <= weekTo; d = addDays(d, 1)) out.push(d);
		return out;
	});
	const byDay = $derived.by(() => {
		const map = new SvelteMap<string, CalendarEvent[]>();
		for (const e of events) {
			const key = e.civilDate || e.sourceDate || '';
			map.set(key, [...(map.get(key) ?? []), e]);
		}
		return map;
	});

	const expandedGroups = new SvelteSet<string>();
</script>

<section aria-label={`${weekFrom} – ${weekTo}`} class="flex flex-col gap-3">
	<div class="flex flex-wrap items-center gap-2">
		<Button variant="ghost" onclick={onPrev}>{m.calendar_week_prev()}</Button>
		<h2 class="text-label text-ink-muted" aria-live="polite">{weekFrom} – {weekTo}</h2>
		<Button variant="ghost" onclick={onNext}>{m.calendar_week_next()}</Button>
		<Button variant="ghost" onclick={onToday}>{m.calendar_week_today()}</Button>
	</div>

	{#each days as day (day)}
		{@const dayUnits = groupDayEvents(byDay.get(day) ?? [], options.collapseMultipleEpisodes)}
		<section
			aria-label={day}
			aria-current={day === today ? 'date' : undefined}
			class="rounded-cover border border-rule bg-board p-3"
		>
			<h3 class="pb-2 text-label text-ink-muted">
				{day}{#if day === today}<span class="ps-2">{m.calendar_week_today()}</span>{/if}
			</h3>
			{#if dayUnits.length > 0}
				<ul class="flex flex-col gap-2">
					{#each dayUnits as unit (unit.key)}
						{#if unit.events.length > 1}
							<li
								class="rounded-cover px-3 py-2 {options.fullColorEvents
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
												<span class="ps-1">{e.precision}</span>
											</li>
										{/each}
									</ul>
								{/if}
							</li>
						{:else}
							{@const e = unit.events[0]}
							<li
								class="flex items-start gap-2 rounded-cover px-3 py-2 {options.fullColorEvents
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
									<span class="ps-2 text-label">{e.precision}</span>
								</span>
							</li>
						{/if}
					{/each}
				</ul>
			{/if}
		</section>
	{/each}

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
