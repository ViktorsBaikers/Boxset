<script lang="ts">
	import { tick } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		getSeriesSearch,
		grabSeriesRelease,
		searchSeriesReleases,
		type SeriesReleaseSummary,
		type SeriesSearchBody,
		type SeriesWantedRow
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	type ScopeKind = 'episode' | 'season' | 'series';
	type Phase =
		| 'idle'
		| 'pending'
		| 'results'
		| 'no-result'
		| 'partial'
		| 'unavailable'
		| 'exhausted'
		| 'denied'
		| 'error';

	let {
		titleId,
		slotId = undefined,
		episodes = [],
		canManage = false,
		clientId = '',
		executionId = 0,
		ongrabbed = () => {}
	}: {
		titleId: number;
		slotId?: number;
		episodes?: SeriesWantedRow[];
		canManage?: boolean;
		clientId?: string;
		executionId?: number;
		ongrabbed?: (result: unknown) => void;
	} = $props();

	let scopeKind = $state<ScopeKind>('episode');
	let episodeId = $state<number | undefined>(undefined);
	let seasonText = $state('');
	let phase = $state<Phase>('idle');
	let status = $state('');
	let failure = $state('');
	let results = $state.raw<SeriesReleaseSummary[]>([]);
	let grabbing = $state(0);
	let searchId = $state(0);
	let resultsRegion: HTMLElement | undefined = $state();
	// Each submit owns a generation: a response for an older submit is dropped.
	let generation = 0;
	let lastBody: SeriesSearchBody | null = null;

	const desiredEpisodes = $derived(episodes.filter((row) => row.desired && row.remaining));
	const canGrab = $derived(Boolean(clientId) && executionId > 0);
	const scopeInvalid = $derived(
		slotId === undefined ||
			(scopeKind === 'episode' && (episodeId === undefined || !Number.isSafeInteger(episodeId))) ||
			(scopeKind === 'season' &&
				(!Number.isSafeInteger(Number(seasonText)) ||
					Number(seasonText) < 0 ||
					seasonText.trim() === ''))
	);

	$effect(() => {
		if (episodeId === undefined && desiredEpisodes.length > 0) {
			episodeId = desiredEpisodes[0].episodeId;
		}
		if (seasonText === '' && desiredEpisodes.length > 0) {
			seasonText = String(desiredEpisodes[0].season);
		}
	});

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
	}

	function buildBody(): SeriesSearchBody | null {
		if (slotId === undefined) return null;
		const scope: SeriesSearchBody['scope'] =
			scopeKind === 'episode'
				? { kind: 'episode', episodeIds: [episodeId ?? 0] }
				: scopeKind === 'season'
					? { kind: 'season', season: Number(seasonText) }
					: { kind: 'series' };
		return { slotId, mode: 'interactive', scope, requestId: requestId() };
	}

	function outcomeWord(summary: SeriesReleaseSummary): string {
		if (summary.outcome === 'accepted') return m.series_search_accepted();
		if (summary.outcome === 'rejected') return m.series_search_rejected();
		return m.series_search_review();
	}

	function reasonWord(reason: string): string {
		switch (reason) {
			case 'episode_out_of_scope':
				return m.series_search_reason_out_of_scope();
			case 'release_unparsed':
				return m.series_search_reason_unparsed();
			case 'daily_needs_date_scope':
				return m.series_search_reason_daily();
			case 'no_episode_evidence':
				return m.series_search_reason_no_evidence();
			case 'season_unknown':
				return m.series_search_reason_season_unknown();
			case 'season_pack_in_scope':
				return m.series_search_reason_season_pack();
			case 'in_scope':
				return m.series_search_reason_in_scope();
			default:
				return m.series_search_reason_unparsed();
		}
	}

	function searchErrorWord(error: unknown): string {
		if (!(error instanceof ApiError)) return m.series_search_error();
		if (error.status === 401 || error.status === 403) return m.series_search_denied();
		if (error.status === 429 || error.code === 'budget_exhausted')
			return m.series_search_exhausted();
		if (error.status === 503 || error.code === 'recovering') return m.series_search_unavailable();
		return m.series_search_error();
	}

	async function runSearch(body: SeriesSearchBody) {
		const current = ++generation;
		lastBody = body;
		phase = 'pending';
		status = m.series_search_pending();
		failure = '';
		results = [];
		grabbing = 0;
		try {
			const checkpoint = await searchSeriesReleases(titleId, body);
			if (current !== generation) return;
			searchId = checkpoint.id;
			const page = await getSeriesSearch(titleId, checkpoint.id, 500);
			if (current !== generation) return;
			results = page.items ?? [];
			status = '';
			if (checkpoint.outcome === 'no_result' || page.total === 0) {
				phase = checkpoint.outcome === 'partial' ? 'partial' : 'no-result';
			} else if (checkpoint.outcome === 'partial' || checkpoint.state === 'partial') {
				phase = 'partial';
			} else if (checkpoint.outcome === 'exhausted' || checkpoint.state === 'exhausted') {
				phase = 'exhausted';
			} else if (checkpoint.outcome === 'unavailable' || checkpoint.state === 'unavailable') {
				phase = 'unavailable';
			} else {
				phase = 'results';
			}
		} catch (error) {
			if (current !== generation) return;
			status = '';
			if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
				phase = 'denied';
			} else if (
				error instanceof ApiError &&
				(error.status === 429 || error.code === 'budget_exhausted')
			) {
				phase = 'exhausted';
			} else if (error instanceof ApiError && error.status === 503) {
				phase = 'unavailable';
			} else {
				phase = 'error';
				failure = searchErrorWord(error);
			}
		}
		await tick();
		resultsRegion?.focus();
	}

	async function submit() {
		const body = buildBody();
		if (!body || scopeInvalid) return;
		await runSearch(body);
	}

	async function retry() {
		if (!lastBody) return;
		await runSearch(lastBody);
	}

	async function grab(summary: SeriesReleaseSummary) {
		if (!canGrab || !summary.artifactId) {
			status = m.search_artifact_missing();
			return;
		}
		grabbing = summary.id;
		status = m.series_search_grabbing({ title: summary.name });
		try {
			const result = await grabSeriesRelease(titleId, searchId, {
				clientId,
				executionId,
				releaseId: summary.id,
				releaseRevision: summary.revision,
				queryId: summary.queryId,
				artifactId: summary.artifactId,
				artifactKind: (summary.artifactKind ?? 'torrent') as 'torrent' | 'nzb' | 'magnet'
			});
			status = result.reconciling
				? m.series_search_grabbed_reconciling({ title: summary.name })
				: m.series_search_grabbed({ title: summary.name });
			ongrabbed(result);
		} catch (error) {
			if (error instanceof ApiError && error.status === 403) {
				phase = 'denied';
				status = '';
				return;
			}
			if (error instanceof ApiError && error.status === 429) {
				status = m.series_search_exhausted();
				return;
			}
			status = m.series_search_error();
		} finally {
			grabbing = 0;
		}
	}
</script>

<section aria-labelledby="series-search-heading" class="flex flex-col gap-3">
	<h2 id="series-search-heading" class="text-title text-ink">{m.series_search_heading()}</h2>

	{#if slotId === undefined}
		<Status tone="fault">{m.series_search_slot_missing()}</Status>
	{:else if desiredEpisodes.length === 0}
		<Status>{m.series_search_no_episodes()}</Status>
	{:else}
		<form
			class="flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void submit();
			}}
		>
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.series_search_heading()}
				<select
					bind:value={scopeKind}
					class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
					aria-label={m.series_search_heading()}
				>
					<option value="episode">{m.series_search_scope_episode()}</option>
					<option value="season">{m.series_search_scope_season()}</option>
					<option value="series">{m.series_search_scope_series()}</option>
				</select>
			</label>
			{#if scopeKind === 'episode'}
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.series_search_episode()}
					<select
						bind:value={episodeId}
						class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
						aria-label={m.series_search_episode()}
					>
						{#each desiredEpisodes as row (row.episodeId)}
							<option value={row.episodeId}>
								S{row.season} E{row.number} #{row.episodeId}
							</option>
						{/each}
					</select>
				</label>
			{:else if scopeKind === 'season'}
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.series_search_season()}
					<input
						bind:value={seasonText}
						inputmode="numeric"
						class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
						aria-label={m.series_search_season()}
					/>
				</label>
			{/if}
			<Button type="submit" disabled={!canManage || scopeInvalid}>
				{m.series_search_submit()}
			</Button>
		</form>
	{/if}

	{#if status}
		<p role="status" class="text-body text-ink-muted">{status}</p>
	{/if}

	<div class="flex flex-col gap-2" bind:this={resultsRegion} tabindex="-1" aria-live="polite">
		{#if phase === 'pending'}
			<Status>{m.series_search_pending()}</Status>
		{:else if phase === 'denied'}
			<Status tone="fault">{m.series_search_denied()}</Status>
		{:else if phase === 'exhausted'}
			<Status tone="fault">{m.series_search_exhausted()}</Status>
		{:else if phase === 'unavailable'}
			<Status tone="fault">{m.series_search_unavailable()}</Status>
		{:else if phase === 'error'}
			<Status tone="fault">{failure || m.series_search_error()}</Status>
			<Button variant="ghost" onclick={() => void retry()}>{m.series_search_retry()}</Button>
		{:else if phase === 'no-result'}
			<Status>{m.series_search_no_result()}</Status>
		{:else if phase === 'partial' || phase === 'results'}
			{#if phase === 'partial'}
				<Status>{m.series_search_partial()}</Status>
			{/if}
			<ul class="flex flex-col gap-2">
				{#each results as summary (summary.id)}
					<li class="rounded-cover border border-rule bg-board px-3 py-2">
						<p class="text-body text-ink">{summary.name}</p>
						<p class="text-data text-ink-muted">
							{outcomeWord(summary)} · {reasonWord(summary.reason)}
						</p>
						{#if summary.episodeIds?.length}
							<p class="text-data text-ink-muted">
								Episode {#each summary.episodeIds as episodeID, index (episodeID)}{index > 0
										? ', '
										: ''}{episodeID}{/each}
							</p>
						{/if}
						{#if canGrab && summary.outcome === 'accepted' && summary.artifactId}
							<Button
								variant="primary"
								disabled={grabbing === summary.id}
								onclick={() => void grab(summary)}
							>
								{grabbing === summary.id
									? m.series_search_grabbing({ title: summary.name })
									: m.series_search_grab({ title: summary.name })}
							</Button>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</section>
