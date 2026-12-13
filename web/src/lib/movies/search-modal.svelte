<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		grabRelease,
		searchReleases,
		type Release,
		type ReleaseSearchResult
	} from '../api';
	import Button from '../ui/Button.svelte';
	import { languageOf } from '../title-language';

	type Indexer = { id: number; name: string };
	type SourceState = {
		id: number;
		name: string;
		state: 'pending' | 'ok' | 'unavailable' | 'exhausted';
		count: number;
	};

	let {
		open = true,
		query = '',
		indexers = [],
		clientId = '',
		slots = [],
		executionId = 0,
		onclose = () => {},
		ongrabbed = () => {}
	}: {
		open?: boolean;
		query?: string;
		indexers?: Indexer[];
		clientId?: string;
		slots?: number[];
		executionId?: number;
		onclose?: () => void;
		ongrabbed?: (result: unknown) => void;
	} = $props();

	type Phase =
		| 'idle'
		| 'pending'
		| 'results'
		| 'partial'
		| 'no-result'
		| 'unavailable'
		| 'exhausted'
		| 'denied'
		| 'error';

	let phase = $state<Phase>('idle');
	let lastQuery = '';
	let active = $state('');
	let failure = $state('');
	let sources = $state<SourceState[]>([]);
	let results = $state.raw<Release[]>([]);
	let status = $state('');
	let grabbing = $state(0);
	let expired = $state('');
	let expiredQuery = $state('');
	let dialog: HTMLDialogElement | undefined = $state();
	let resultsRegion: HTMLElement | undefined = $state();
	// Each search owns a generation: a response for an older query is dropped.
	let generation = 0;
	// Grabbing needs the identity a search route supplies; without it the
	// surface is search-only and no Grab control is rendered.
	const canGrab = $derived(Boolean(clientId) && slots.length > 0 && executionId > 0);

	onMount(() => {
		const returnFocus = document.activeElement as HTMLElement | null;
		dialog?.showModal();
		return () => {
			dialog?.close();
			returnFocus?.focus();
		};
	});

	$effect(() => {
		if (!open || !query || indexers.length === 0) return;
		if (lastQuery === query) return;
		lastQuery = query;
		void search(query);
	});

	function size(bytes: number): string {
		if (bytes <= 0) return '';
		const units = ['B', 'KiB', 'MiB', 'GiB'];
		let value = bytes;
		let unit = 0;
		while (value >= 1024 && unit < units.length - 1) {
			value /= 1024;
			unit++;
		}
		return `${value < 10 && unit > 0 ? value.toFixed(1) : Math.round(value)} ${units[unit]}`;
	}

	function reasonText(error: unknown): string {
		if (!(error instanceof ApiError)) return m.search_offline();
		switch (error.code) {
			case 'offline':
				return m.search_offline();
			case 'queue_full':
				return m.search_busy();
			case 'budget_exhausted':
				return m.search_exhausted();
			case 'forbidden':
				return m.search_denied();
			case 'recovering':
			case 'source_disabled':
			case 'source_not_found':
			case 'source_unhealthy':
				return m.search_unavailable();
			default:
				return m.search_error();
		}
	}

	function sourceText(source: SourceState): string {
		if (source.state === 'pending') return m.search_source_pending({ name: source.name });
		if (source.state === 'unavailable') return m.search_source_unavailable({ name: source.name });
		if (source.state === 'exhausted') return m.search_source_exhausted({ name: source.name });
		return source.count === 1
			? m.search_source_one({ name: source.name })
			: m.search_source_ok({ name: source.name, count: String(source.count) });
	}

	async function search(text: string) {
		const current = ++generation;
		active = text;
		phase = 'pending';
		status = '';
		failure = '';
		expired = '';
		expiredQuery = '';
		grabbing = 0;
		results = [];
		sources = indexers.map((indexer) => ({ ...indexer, state: 'pending', count: 0 }));
		let denied = false;
		const answered = await Promise.all(
			indexers.map(async (indexer, index): Promise<ReleaseSearchResult | undefined> => {
				try {
					return await searchReleases(indexer.id, text);
				} catch (error) {
					if (current !== generation) return undefined;
					const source = sources[index];
					if (error instanceof ApiError && error.status === 403) denied = true;
					else if (error instanceof ApiError && error.status === 429 && source)
						source.state = 'exhausted';
					else {
						if (source) source.state = 'unavailable';
						failure = reasonText(error);
					}
					return undefined;
				}
			})
		);
		// A newer query owns the panel now: this answer is stale.
		if (current !== generation) return;
		if (denied) {
			phase = 'denied';
			sources = [];
			return;
		}
		const collected: Release[] = [];
		let complete = 0;
		for (const [index, result] of answered.entries()) {
			const source = sources[index];
			if (!source) continue;
			if (result?.state === 'complete') {
				complete++;
				source.state = 'ok';
				source.count = result.releases?.length ?? 0;
				collected.push(...(result.releases ?? []));
			} else if (source.state === 'pending') {
				source.state = 'unavailable';
			}
		}
		results = collected;
		const failed = sources.length - complete;
		if (collected.length > 0) {
			phase = failed > 0 ? 'partial' : 'results';
		} else if (complete === sources.length) {
			phase = 'no-result';
		} else if (sources.some((source) => source.state === 'exhausted')) {
			phase = 'exhausted';
		} else if (complete > 0) {
			phase = 'partial';
		} else if (failure) {
			phase = 'error';
		} else {
			phase = 'unavailable';
		}
	}

	function research() {
		if (!expiredQuery) return;
		void search(expiredQuery);
	}

	async function retry() {
		await search(active);
		await tick();
		resultsRegion?.focus();
	}

	async function grab(release: Release) {
		const artifact = release.artifact;
		if (!artifact || !clientId || slots.length === 0 || executionId <= 0) {
			status = m.search_artifact_missing();
			return;
		}
		grabbing = release.ref.id;
		status = m.search_grabbing({ title: release.title });
		try {
			const result = await grabRelease({
				clientId,
				releaseId: release.ref.id,
				releaseRevision: release.ref.revision,
				searchId: release.ref.searchId,
				queryId: release.ref.queryId,
				artifactId: artifact.id,
				artifactKind: artifact.kind as 'torrent' | 'nzb' | 'magnet',
				releaseKey: release.ref.key,
				title: release.title,
				protocol: release.protocol as 'torrent' | 'usenet',
				slots,
				executionId
			});
			status = result.reconciling
				? m.search_grabbed_reconciling({ title: release.title })
				: m.search_grabbed({ title: release.title });
			ongrabbed(result);
		} catch (error) {
			if (error instanceof ApiError && error.code === 'release_expired') {
				expired = m.search_expired();
				expiredQuery = String(error.params.query ?? release.title);
				status = '';
				return;
			}
			if (error instanceof ApiError && error.status === 403) {
				phase = 'denied';
				return;
			}
			if (error instanceof ApiError && error.status === 429) {
				status = m.search_exhausted();
				return;
			}
			status = m.search_error();
		} finally {
			grabbing = 0;
		}
	}
</script>

{#if open}
	<dialog
		bind:this={dialog}
		aria-labelledby="search-modal-title"
		class="m-auto w-full max-w-prose rounded-panel border border-rule bg-board p-4 text-ink backdrop:bg-scrim"
		{onclose}
	>
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 id="search-modal-title" class="text-title text-ink">{m.search_title()}</h2>
			<Button variant="ghost" aria-label={m.search_close()} onclick={() => dialog?.close()}>
				{m.search_close()}
			</Button>
		</div>

		<p class="mt-1 text-data text-ink-muted">
			{m.search_query()}: {query}
		</p>

		{#if sources.length > 0}
			<ul class="mt-3 flex flex-col gap-1" aria-label={m.search_query()}>
				{#each sources as source (source.id)}
					<li class="text-data text-ink-muted">{sourceText(source)}</li>
				{/each}
			</ul>
		{/if}

		{#if status}
			<p role="status" class="mt-3 text-body text-ink-muted">{status}</p>
		{/if}

		{#if expired}
			<div class="mt-3 rounded-control border border-rule bg-ground p-3">
				<p class="text-body text-ink">{expired}</p>
				<Button variant="primary" onclick={research}>
					{m.search_expired_action({ query: expiredQuery })}
				</Button>
			</div>
		{/if}

		<div class="mt-3" bind:this={resultsRegion} tabindex="-1" aria-live="polite">
			{#if phase === 'idle'}
				<p class="text-body text-ink-muted">{m.search_submit()}</p>
			{:else if phase === 'pending'}
				<p class="text-body text-ink-muted">{m.search_pending({ name: query })}</p>
			{:else if phase === 'denied'}
				<p class="text-body text-fault">{m.search_denied()}</p>
			{:else if phase === 'exhausted'}
				<p class="text-body text-fault">{m.search_exhausted()}</p>
			{:else if phase === 'error'}
				<p class="text-body text-fault">{failure || m.search_error()}</p>
				<Button variant="ghost" onclick={() => void retry()}>
					{m.search_retry()}
				</Button>
			{:else if phase === 'unavailable'}
				<p class="text-body text-fault">{m.search_unavailable()}</p>
			{:else if phase === 'no-result'}
				<p class="text-body text-ink-muted">{m.search_no_result()}</p>
			{:else}
				{#if phase === 'partial'}
					<p class="text-body text-ink-muted">{m.search_partial()}</p>
				{/if}
				<ul class="mt-2 flex flex-col gap-2">
					{#each results as release (release.ref.id)}
						<li class="flex flex-wrap items-center justify-between gap-2 border-b border-rule pb-2">
							<div class="min-w-0">
								<p
									class="text-control text-ink [overflow-wrap:anywhere]"
									lang={languageOf(release.title)}
								>
									{release.title}
								</p>
								<p class="text-data text-ink-muted">
									{m.search_release_meta({
										protocol: release.protocol,
										size: size(release.sizeBytes ?? 0),
										indexer: release.indexerName ?? ''
									})}
								</p>
							</div>
							{#if canGrab}
								<Button
									variant="primary"
									disabled={!release.artifact || grabbing === release.ref.id}
									aria-label={m.search_grab({ title: release.title })}
									onclick={() => grab(release)}
								>
									{m.search_grab({ title: release.title })}
								</Button>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	</dialog>
{/if}
