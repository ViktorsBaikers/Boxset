<script lang="ts">
	import { resolve } from '$app/paths';
	import type { CalendarItem, SeriesCalendarPage } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Artwork colours arrive as the producer's precomputed descriptor only.
	// This surface never derives ink from fill: a descriptor without valid
	// channels falls back to the board/ink tokens.
	type ArtworkInk = { fill?: readonly number[] | null; ink?: readonly number[] | null };

	type Props = {
		status: 'loading' | 'error' | 'denied' | 'ready';
		pages?: SeriesCalendarPage[];
		unknownItems?: CalendarItem[];
		unknownTotal?: number;
		today?: string;
		now?: Date;
		artwork?: Readonly<Record<number, ArtworkInk>>;
		onRetry?: () => void;
	};
	let {
		status,
		pages = [],
		unknownItems = [],
		unknownTotal = undefined,
		today = '',
		now = undefined,
		artwork = {},
		onRetry = undefined
	}: Props = $props();

	const zone = $derived(pages[0]?.interval.zone ?? '');
	const unknownCount = $derived(unknownTotal ?? pages[0]?.unknownTotal ?? 0);
	// A held page for another civil day never paints as today.
	const stale = $derived(
		pages[0] !== undefined && today !== '' && pages[0].interval.startDate !== today
	);
	const items = $derived.by(() => {
		const all = pages.flatMap((p) => p.items).filter((it) => it.displayDay === today);
		return all.sort((a, b) => (a.displayTime || '99:99').localeCompare(b.displayTime || '99:99'));
	});
	const timed = $derived(items.filter((it) => it.group === 'timed' && it.displayTime));

	const stateWord = (state: string): string => {
		switch (state) {
			case 'available':
				return m.series_state_available();
			case 'unaired':
				return m.series_state_unaired();
			case 'unknown_air':
				return m.series_state_unknown_air();
			case 'unmonitored':
				return m.series_state_unmonitored();
			case 'grabbing':
				return m.series_state_grabbing();
			case 'partial':
				return m.series_state_partial();
			case 'upgrade':
				return m.series_state_upgrade();
			case 'blocked':
				return m.series_state_blocked();
			default:
				return m.series_state_missing();
		}
	};

	const itemLine = (it: CalendarItem): string => {
		const name = it.headerDenied ? m.series_detail_name_unknown() : (it.name ?? it.titleName);
		const when = it.headerDenied
			? m.series_air_unknown()
			: it.group === 'timed' && it.displayTime
				? m.series_calendar_timed({ time: it.displayTime, zone: it.displayZone || zone })
				: it.group === 'date_only'
					? it.displayZone
						? `${m.series_calendar_date_only()} · ${m.series_calendar_source_zone({ zone: it.displayZone })}`
						: m.series_calendar_date_only()
					: m.series_air_unknown();
		return `${name} — ${m.series_episode_identity({ season: String(it.season), number: String(it.number) })} · ${when} · ${stateWord(it.state)}`;
	};

	const rgb = (channels: readonly number[] | null | undefined): string | undefined => {
		if (!channels || channels.length !== 3) return undefined;
		if (!channels.every((c) => Number.isInteger(c) && c >= 0 && c <= 255)) return undefined;
		return `rgb(${channels.join(', ')})`;
	};
	const slotStyle = (it: CalendarItem): string => {
		const descriptor = artwork[it.titleId];
		const fill = rgb(descriptor?.fill);
		const ink = rgb(descriptor?.ink);
		const parts: string[] = [];
		if (fill) parts.push(`--tonight-fill: ${fill}`);
		if (ink) parts.push(`--tonight-ink: ${ink}`);
		return parts.join('; ');
	};

	const pct = (minutes: number): string => `${((minutes / 1440) * 100).toFixed(2)}%`;
	const tickLeft = (time: string): string => {
		const [h, min] = time.split(':').map(Number);
		return pct((h || 0) * 60 + (min || 0));
	};
	const nowLeft = $derived.by(() => {
		if (!now || !zone) return undefined;
		try {
			const parts = new Intl.DateTimeFormat('en-US', {
				timeZone: zone,
				hour: '2-digit',
				minute: '2-digit',
				hourCycle: 'h23'
			}).formatToParts(now);
			const get = (type: string) => Number(parts.find((p) => p.type === type)?.value ?? 0);
			return pct(get('hour') * 60 + get('minute'));
		} catch {
			return undefined;
		}
	});
	const showLoading = $derived(status === 'loading' || stale);
</script>

<section aria-labelledby="series-tonight-heading" class="flex flex-col gap-3">
	{#if showLoading}
		<Status>{m.series_tonight_loading()}</Status>
	{:else if status === 'error'}
		<Status tone="fault">{m.series_tonight_error()}</Status>
		{#if onRetry}
			<Button variant="ghost" onclick={onRetry}>{m.calendar_retry()}</Button>
		{/if}
	{:else if status === 'denied'}
		<Status tone="fault">{m.series_tonight_denied()}</Status>
	{:else}
		<div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
			<h2 id="series-tonight-heading" class="text-title text-ink">
				{m.series_tonight_heading()}
			</h2>
			<time class="text-data text-ink-muted" datetime={today}>{today}</time>
			<span class="text-data text-ink-muted">· {m.series_calendar_today()}</span>
			{#if zone}
				<span class="text-data text-ink-muted">{m.series_calendar_zone({ zone })}</span>
			{/if}
		</div>
		{#if items.length === 0}
			<Status>{m.series_tonight_empty()}</Status>
		{:else}
			<div class="tonight-ruler" data-testid="tonight-ruler" aria-hidden="true">
				{#each timed as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
					<span
						data-testid="tonight-tick"
						class="tonight-tick"
						style="left: {tickLeft(it.displayTime ?? '')}"
					></span>
				{/each}
				{#if nowLeft}
					<span data-testid="tonight-now-marker" class="tonight-now" style="left: {nowLeft}"></span>
				{/if}
			</div>
			<ul class="tonight-list flex gap-2 overflow-x-auto pb-1">
				{#each items as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
					<li
						data-testid="tonight-item"
						data-grabbing={it.state === 'grabbing' ? 'true' : undefined}
						class="tonight-slot min-w-56 scroll-mt-4 rounded-cover border px-3 py-2 {it.state ===
						'grabbing'
							? 'border-live outline-2 outline-live'
							: 'border-rule'}"
						style={slotStyle(it) || undefined}
						onfocusin={(event) =>
							event.currentTarget.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })}
					>
						<a
							class="text-data break-words text-ink"
							data-testid="tonight-item-line"
							href={resolve('/series/[id]', { id: String(it.titleId) })}
						>
							{itemLine(it)}
						</a>
					</li>
				{/each}
			</ul>
		{/if}
		{#if unknownCount > 0}
			<section aria-labelledby="series-tonight-unknown-heading" class="flex flex-col gap-2">
				<h3 id="series-tonight-unknown-heading" class="text-control text-ink">
					{m.series_calendar_unknown_heading()}
				</h3>
				<p class="text-data text-ink-muted">
					{m.series_calendar_unknown_count({ count: String(unknownCount) })}
				</p>
				<ul class="flex flex-col gap-2">
					{#each unknownItems as it (`${it.titleId}:${it.slotId}:${it.episodeId}`)}
						<li class="rounded-cover border border-rule bg-board px-3 py-2">
							<p class="text-data break-words text-ink" data-testid="tonight-unknown">
								{itemLine(it)}
							</p>
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>

<style>
	.tonight-slot {
		background: var(--tonight-fill, var(--color-board));
		color: var(--tonight-ink, var(--color-ink));
	}
	.tonight-ruler {
		position: relative;
		display: none;
		height: 1.25rem;
		border-bottom: 1px solid var(--color-rule);
	}
	@media (min-width: 1081px) {
		.tonight-ruler {
			display: block;
		}
		.tonight-list {
			flex-direction: column;
			overflow: visible;
		}
		.tonight-slot {
			min-width: 0;
		}
	}
	.tonight-tick {
		position: absolute;
		bottom: 0;
		width: 2px;
		height: 0.5rem;
		background: var(--color-ink-muted);
	}
	.tonight-now {
		position: absolute;
		bottom: 0;
		width: 2px;
		height: 1.25rem;
		background: var(--color-live);
	}
	@media (forced-colors: active) {
		.tonight-slot {
			background: Canvas;
			color: CanvasText;
		}
		.tonight-tick,
		.tonight-now {
			background: CanvasText;
		}
	}
</style>
