<script lang="ts">
	import type { CalendarItem, SeriesCalendarPage } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		status: 'loading' | 'error' | 'denied' | 'ready';
		pages?: SeriesCalendarPage[];
		unknownItems?: CalendarItem[];
		today?: string;
		view?: 'week' | 'agenda';
		onRetry?: () => void;
		onLoadMore?: () => void;
	};
	let {
		status,
		pages = [],
		unknownItems = [],
		today = '',
		view = 'agenda',
		onRetry = undefined,
		onLoadMore = undefined
	}: Props = $props();

	const items = $derived(pages.flatMap((p) => p.items));
	const unknownTotal = $derived(pages[0]?.unknownTotal ?? 0);
	const zone = $derived(pages[0]?.interval.zone ?? '');
	const hasMore = $derived(Boolean(pages.at(-1)?.nextCursor));

	const days = $derived.by(() => {
		const seen: string[] = [];
		for (const it of items) {
			if (it.displayDay && !seen.includes(it.displayDay)) seen.push(it.displayDay);
		}
		return seen;
	});
	const onDay = (day: string) => items.filter((it) => it.displayDay === day);

	const itemLine = (it: CalendarItem): string => {
		const name = it.headerDenied ? m.series_detail_name_unknown() : (it.name ?? it.titleName);
		const when = it.headerDenied
			? m.series_air_unknown()
			: it.group === 'timed' && it.displayTime
				? m.series_calendar_timed({
						time: it.displayTime,
						zone: it.displayZone || zone
					})
				: it.group === 'date_only'
					? it.displayZone
						? `${m.series_calendar_date_only()} · ${m.series_calendar_source_zone({ zone: it.displayZone })}`
						: m.series_calendar_date_only()
					: m.series_air_unknown();
		return `${name} — ${m.series_episode_identity({ season: String(it.season), number: String(it.number) })} · ${when} · ${it.state}`;
	};
</script>

<section aria-labelledby="series-calendar-heading" class="flex flex-col gap-4">
	{#if status === 'loading'}
		<Status>{m.series_calendar_loading()}</Status>
	{:else if status === 'error'}
		<Status tone="fault">{m.series_calendar_error()}</Status>
		{#if onRetry}
			<Button variant="ghost" onclick={onRetry}>{m.calendar_retry()}</Button>
		{/if}
	{:else if status === 'denied'}
		<Status tone="fault">{m.series_calendar_denied()}</Status>
	{:else}
		<h2 id="series-calendar-heading" class="text-title text-ink">
			{m.series_calendar_heading()}
		</h2>
		{#if zone}
			<p class="text-data text-ink-muted">{m.series_calendar_zone({ zone })}</p>
		{/if}
		{#if items.length === 0}
			<Status>{m.series_calendar_empty()}</Status>
		{:else if view === 'week'}
			<div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-7">
				{#each days as day (day)}
					<section
						aria-current={day === today ? 'date' : undefined}
						aria-label={day}
						class="flex min-w-0 flex-col gap-2"
					>
						<h3 class="text-control break-words text-ink">
							{day}
							{#if day === today}
								· {m.series_calendar_today()}
							{/if}
						</h3>
						<ul class="flex flex-col gap-2">
							{#each onDay(day) as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
								<li class="rounded-cover border border-rule bg-board px-3 py-2">
									<p class="text-data break-words text-ink" data-testid="series-calendar-item">
										{itemLine(it)}
									</p>
								</li>
							{/each}
						</ul>
					</section>
				{/each}
			</div>
		{:else}
			{#each days as day (day)}
				<section aria-current={day === today ? 'date' : undefined} class="flex flex-col gap-2">
					<h3 class="text-control text-ink">
						<time datetime={day}>{day}</time>
						{#if day === today}
							· {m.series_calendar_today()}
						{/if}
					</h3>
					<ul class="flex flex-col gap-2">
						{#each onDay(day) as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
							<li class="rounded-cover border border-rule bg-board px-3 py-2">
								<p class="text-data break-words text-ink" data-testid="series-calendar-item">
									{itemLine(it)}
								</p>
							</li>
						{/each}
					</ul>
				</section>
			{/each}
		{/if}
		{#if hasMore && onLoadMore}
			<Button variant="ghost" onclick={onLoadMore}>{m.series_calendar_load_more()}</Button>
		{/if}
		{#if unknownTotal > 0}
			<section aria-labelledby="series-calendar-unknown-heading" class="flex flex-col gap-2">
				<h3 id="series-calendar-unknown-heading" class="text-control text-ink">
					{m.series_calendar_unknown_heading()}
				</h3>
				<p class="text-data text-ink-muted">
					{m.series_calendar_unknown_count({ count: String(unknownTotal) })}
				</p>
				<ul class="flex flex-col gap-2">
					{#each unknownItems as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
						<li class="rounded-cover border border-rule bg-board px-3 py-2">
							<p class="text-data break-words text-ink" data-testid="series-calendar-unknown">
								{itemLine(it)}
							</p>
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
