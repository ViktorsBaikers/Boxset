<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { catalogue, scanCatalogue, ApiError, type Catalogue } from '../api';
	import Button from '../ui/Button.svelte';

	let { editable }: { editable: boolean } = $props();
	let view = $state<Catalogue | null>(null);
	let phase = $state<'loading' | 'ready' | 'empty' | 'error'>('loading');
	let status = $state('');
	let rootPath = $state('');
	let scanning = $state(false);

	$effect(() => {
		void load();
	});

	function message(error: unknown): string {
		if (error instanceof ApiError && error.status === 403) {
			return m.files_catalogue_denied();
		}
		return m.files_catalogue_error();
	}

	async function load() {
		phase = 'loading';
		status = '';
		try {
			view = await catalogue();
			phase = view.generation ? 'ready' : 'empty';
		} catch (error) {
			phase = 'error';
			status = message(error);
		}
	}

	async function scan() {
		if (!rootPath.trim()) return;
		scanning = true;
		status = '';
		try {
			const generation = await scanCatalogue(rootPath.trim());
			await load();
			if (generation.state !== 'complete') {
				status = m.files_catalogue_partial();
			}
		} catch (error) {
			status =
				error instanceof ApiError && error.code === 'root_unavailable'
					? m.files_catalogue_root_unavailable()
					: message(error);
		} finally {
			scanning = false;
		}
	}

	function stateLabel(classification: string): string {
		return classification === 'candidate'
			? m.files_catalogue_candidate()
			: m.files_catalogue_unmatched();
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.files_catalogue_title()}</h2>
	<p class="text-body text-ink-muted">{m.files_catalogue_intro()}</p>

	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.files_catalogue_loading()}</p>
	{:else if phase === 'error' && !view?.generation}
		<p role="status" class="text-body text-fault">{status}</p>
		<Button type="button" onclick={() => void load()}>{m.offline_retry()}</Button>
	{:else}
		{#if status}
			<p role="status" class="text-body text-fault">{status}</p>
		{/if}

		{#if phase === 'empty' || !view?.generation}
			<p role="status" class="text-body text-ink-muted">{m.files_catalogue_empty()}</p>
		{:else}
			<p role="status" class="text-data text-ink-muted">
				{m.files_catalogue_summary({
					count: String(view.observations?.length ?? 0),
					candidates: String(view.generation.candidateCount),
					unmatched: String(view.generation.unknownCount),
					rootPath: view.generation.rootPath
				})}
			</p>
			<ul class="flex flex-col gap-2">
				{#each view.observations ?? [] as observation (observation.rawRelativePath)}
					<li class="rounded-board border border-rule bg-board p-3">
						<span class="text-control text-ink">{observation.rawRelativePath}</span>
						<span class="text-data text-ink-muted">
							{observation.kind} · {stateLabel(observation.classification)}
						</span>
					</li>
				{/each}
			</ul>
		{/if}

		<form
			class="flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void scan();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.files_catalogue_root_label()}
				<input
					type="text"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={rootPath}
					disabled={!editable || scanning}
				/>
			</label>
			<Button type="submit" disabled={!editable || scanning || !rootPath.trim()}>
				{scanning ? m.files_catalogue_scanning() : m.files_catalogue_scan()}
			</Button>
		</form>
		{#if !editable}
			<p role="status" class="text-body text-ink-muted">{m.files_catalogue_denied()}</p>
		{/if}
	{/if}
</section>
