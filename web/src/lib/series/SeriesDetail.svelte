<script lang="ts">
	import type { SeriesDetail as Detail, SeriesEpisodePage, SeriesOperation } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import SeriesMonitoring from './SeriesMonitoring.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		status: 'loading' | 'error' | 'denied' | 'ready';
		detail?: Detail;
		episodes?: SeriesEpisodePage;
		onRetry?: () => void;
		onLoadMore?: () => void;
		canManageMonitoring?: boolean;
		onMonitoringApplied?: (operation: SeriesOperation) => void;
	};
	let {
		status,
		detail = undefined,
		episodes = undefined,
		onRetry = undefined,
		onLoadMore = undefined,
		canManageMonitoring = true,
		onMonitoringApplied = undefined
	}: Props = $props();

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

	const airWord = (ep: NonNullable<SeriesEpisodePage['items']>[number]): string => {
		if (ep.headerDenied || ep.air.precision === 'unknown') return m.series_air_unknown();
		if (ep.air.precision === 'date' && ep.air.sourceDate)
			return m.series_air_date({ date: ep.air.sourceDate });
		if (ep.air.precision === 'instant' && ep.air.sourceUtc)
			return m.series_air_instant({ when: String(ep.air.sourceUtc) });
		return m.series_air_unknown();
	};

	const progress = $derived(
		detail && detail.stats.progressKnown
			? m.series_detail_progress({
					downloaded: String(detail.stats.progressNumerator),
					total: String(detail.stats.progressDenominator)
				})
			: m.series_detail_progress_unknown()
	);
</script>

<section aria-labelledby="series-detail-heading" class="flex flex-col gap-4">
	{#if status === 'loading'}
		<Status>{m.series_detail_loading()}</Status>
	{:else if status === 'error'}
		<Status tone="fault">{m.series_detail_error()}</Status>
		{#if onRetry}
			<Button variant="ghost" onclick={onRetry}>{m.search_retry()}</Button>
		{/if}
	{:else if status === 'denied'}
		<Status tone="fault">{m.library_denied()}</Status>
	{:else if detail}
		<header class="flex flex-col gap-1">
			<h2 id="series-detail-heading" class="text-title break-words text-ink">{detail.name}</h2>
			<p class="text-data text-ink-muted">
				{detail.slotLabel || detail.slotProfile} · #{detail.slotId}
			</p>
			<p class="text-data text-ink-muted">{progress}</p>
			{#if detail.headerDenied || detail.sourceState === 'denied'}
				<p class="text-data text-ink-muted">{m.series_detail_source_denied()}</p>
			{:else if detail.sourceState === 'unavailable'}
				<p class="text-data text-ink-muted">{m.series_detail_source_denied()}</p>
			{/if}
			{#if detail.partial}
				<p class="text-data text-ink-muted">{m.series_detail_partial()}</p>
			{/if}
			{#if !detail.castKnown || detail.cast.length === 0}
				<p class="text-data text-ink-muted">{m.series_detail_cast_unknown()}</p>
			{:else}
				<ul class="flex flex-col gap-1" aria-label={m.series_detail_cast_unknown()}>
					{#each detail.cast as member (member.provider + ':' + member.providerId + ':' + member.name)}
						<li class="text-data break-words text-ink">{member.name}</li>
					{/each}
				</ul>
			{/if}
		</header>

		<section aria-labelledby="series-detail-seasons-heading" class="flex flex-col gap-2">
			<h3 id="series-detail-seasons-heading" class="text-control text-ink">
				{m.series_detail_seasons()}
			</h3>
			{#if detail.seasons.length === 0}
				<Status>{m.series_detail_empty()}</Status>
			{:else}
				<ul class="flex flex-col gap-1">
					{#each detail.seasons as season (season.season)}
						<li class="text-data text-ink">
							{m.series_detail_season({ season: String(season.season) })}
							· {m.series_detail_counts({
								total: String(season.total),
								monitored: String(season.monitored),
								available: String(season.available)
							})}
							{#if season.unknownAir > 0}
								· {m.series_air_unknown()}
							{/if}
							{#if season.conflictingAir > 0}
								· {m.series_detail_air_conflict()}
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</section>

		<SeriesMonitoring
			titleId={detail.titleId}
			slotId={detail.slotId}
			slotLabel={detail.slotLabel || detail.slotProfile}
			expectedRevision={detail.stats.scopeRevision}
			mappingRevision={detail.mappingRevision}
			canManage={canManageMonitoring}
			onApplied={onMonitoringApplied}
		/>

		<section aria-labelledby="series-detail-episodes-heading" class="flex flex-col gap-2">
			<h3 id="series-detail-episodes-heading" class="text-control text-ink">
				{m.series_detail_episodes()}
			</h3>
			{#if !episodes || episodes.items.length === 0}
				<Status>{m.series_detail_empty()}</Status>
			{:else}
				<ul class="flex flex-col gap-2">
					{#each episodes.items as ep (ep.episodeId)}
						<li class="rounded-cover border border-rule bg-board px-3 py-2">
							<p class="text-body break-words text-ink">
								{ep.name ?? m.series_detail_name_unknown()}
							</p>
							<p class="text-data text-ink-muted">
								{m.series_episode_identity({
									season: String(ep.season),
									number: String(ep.number)
								})}
								· {stateWord(ep.state)} · {airWord(ep)}
								{#if ep.premiere.known && ep.premiere.value}
									· {m.series_detail_premiere()}
								{/if}
								{#if ep.finale.known && ep.finale.value}
									· {m.series_detail_finale()}
								{/if}
								{#if ep.airConflict}
									· {m.series_detail_air_conflict()}
								{/if}
							</p>
							{#if ep.overview}
								<p class="text-data line-clamp-3 break-words text-ink-muted">{ep.overview}</p>
							{/if}
						</li>
					{/each}
				</ul>
				{#if episodes.nextCursor && onLoadMore}
					<Button variant="ghost" onclick={onLoadMore}>{m.series_detail_load_more()}</Button>
				{/if}
			{/if}
		</section>
	{/if}
</section>
