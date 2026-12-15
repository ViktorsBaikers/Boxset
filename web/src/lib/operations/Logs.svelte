<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, logList, type LogEntry, type LogLevel } from '../api';
	import { subscribeLogs } from '../events/client';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	type Phase = 'loading' | 'ready' | 'denied' | 'unavailable' | 'error' | 'offline';

	let entries = $state<LogEntry[]>([]);
	let phase = $state<Phase>('loading');
	let level = $state<LogLevel | ''>('');
	let queryInput = $state('');
	let appliedQuery = $state('');
	let live = $state(true);
	let watermark = $state(0);
	let gap = $state(false);
	let resyncing = $state(false);

	const rank: Record<LogLevel, number> = { debug: 0, info: 1, warn: 2, error: 3 };

	function matches(entry: LogEntry): boolean {
		if (level && rank[entry.level] < rank[level]) return false;
		if (!appliedQuery) return true;
		const q = appliedQuery.toLowerCase();
		if (entry.message.toLowerCase().includes(q)) return true;
		return Object.values(entry.attrs ?? {}).some((v) => v.toLowerCase().includes(q));
	}

	async function load() {
		const wantedLevel = level;
		const wantedQuery = appliedQuery;
		phase = 'loading';
		try {
			const page = await logList(wantedLevel || undefined, wantedQuery || undefined);
			if (wantedLevel !== level || wantedQuery !== appliedQuery) return;
			entries = page.entries ?? [];
			watermark = page.watermark;
			gap = page.gap;
			resyncing = false;
			phase = 'ready';
		} catch (error) {
			if (wantedLevel !== level || wantedQuery !== appliedQuery) return;
			phase = failurePhase(error);
		}
	}

	function failurePhase(error: unknown): Phase {
		if (error instanceof ApiError) {
			if (error.code === 'forbidden') return 'denied';
			if (error.code === 'offline') return 'offline';
			if (error.code === 'recovering') return 'unavailable';
		}
		return 'error';
	}

	function applySearch(event: SubmitEvent) {
		event.preventDefault();
		appliedQuery = queryInput.trim();
		void load();
	}

	function resume() {
		live = true;
		resyncing = false;
		void load();
	}

	// The live tail rides the one confirmed stream: identity loss clears
	// before any new identity can paint, a sequence jump resyncs from a
	// fresh snapshot, and while paused frames are dropped, not queued.
	$effect(() => {
		return subscribeLogs((entry) => {
			if (entry === null) {
				entries = [];
				watermark = 0;
				gap = false;
				void load();
				return;
			}
			if (!live || phase !== 'ready') return;
			if (entry.seq <= watermark) return;
			if (watermark > 0 && entry.seq > watermark + 1) {
				resyncing = true;
				void load();
				return;
			}
			watermark = entry.seq;
			if (matches(entry)) entries = [...entries.slice(-99), entry];
		});
	});

	$effect(() => {
		// Level is a server-side filter: changing it loads a fresh page.
		const selected = level;
		void selected;
		void load();
	});
</script>

<section class="flex flex-col gap-3" aria-labelledby="logs-title">
	<h2 id="logs-title" class="text-title text-ink">{m.logs_title()}</h2>
	<p class="text-body text-ink-muted">{m.logs_intro()}</p>

	{#if phase === 'denied'}
		<Status tone="fault">{m.logs_denied()}</Status>
	{:else if phase === 'unavailable'}
		<Status tone="fault">{m.logs_unavailable()}</Status>
		<div><Button onclick={() => void load()}>{m.logs_retry()}</Button></div>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.logs_offline()}</Status>
		<div><Button onclick={() => void load()}>{m.logs_retry()}</Button></div>
	{:else if phase === 'error'}
		<Status tone="fault">{m.logs_error()}</Status>
		<div><Button onclick={() => void load()}>{m.logs_retry()}</Button></div>
	{:else}
		<div class="flex flex-wrap items-end gap-2">
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.logs_level_all()}
				<select
					bind:value={level}
					aria-label={m.logs_level_all()}
					class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink hover:border-rule-strong"
				>
					<option value="">{m.logs_level_all()}</option>
					<option value="debug">{m.logs_level_debug()}</option>
					<option value="info">{m.logs_level_info()}</option>
					<option value="warn">{m.logs_level_warn()}</option>
					<option value="error">{m.logs_level_error()}</option>
				</select>
			</label>
			<form class="flex items-end gap-2" onsubmit={applySearch}>
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.logs_search_label()}
					<input
						type="search"
						bind:value={queryInput}
						placeholder={m.logs_search_placeholder()}
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					/>
				</label>
				<Button type="submit">{m.logs_search_label()}</Button>
			</form>
			<Button
				variant={live ? 'default' : 'primary'}
				aria-pressed={live}
				onclick={() => (live ? (live = false) : resume())}
			>
				{live ? m.logs_pause() : m.logs_resume()}
			</Button>
		</div>

		{#if resyncing}
			<Status>{m.logs_resync()}</Status>
		{:else if gap}
			<Status tone="fault">{m.logs_gap()}</Status>
			<div><Button onclick={resume}>{m.logs_resume()}</Button></div>
		{:else if live}
			<Status tone="done">{m.logs_live()}</Status>
		{:else}
			<Status>{m.logs_paused()}</Status>
		{/if}

		{#if phase === 'loading'}
			<Status>{m.loading_status()}</Status>
		{:else if entries.length === 0}
			<Status>{m.logs_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-2" aria-label={m.logs_title()}>
				{#each entries as entry (entry.seq)}
					<li class="flex flex-col gap-1 border-b border-rule pb-2">
						<p class="text-label text-ink-muted">
							{new Date(entry.time).toLocaleTimeString(undefined, {
								hour: '2-digit',
								minute: '2-digit',
								second: '2-digit'
							})}
							· {entry.level.toUpperCase()}
						</p>
						<p class="wrap-anywhere text-body text-ink">{entry.message}</p>
						{#if entry.attrs}
							<p class="wrap-anywhere text-body text-ink-muted">
								{m.logs_attrs()}: {Object.entries(entry.attrs)
									.map(([k, v]) => `${k}=${v}`)
									.join(' · ')}
							</p>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
</section>
