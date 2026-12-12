<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		addMovie,
		libraries,
		metadataStatus,
		profiles,
		searchMovies,
		type Library,
		type SearchResult
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { onadded, onclose }: { onadded: () => void; onclose: () => void } = $props();
	let query = $state('');
	let results = $state<SearchResult[]>([]);
	let profilesList = $state<{ name: string }[]>([]);
	let profile = $state('');
	let libraryList = $state<Library[]>([]);
	let libraryId = $state(0);
	let monitored = $state(true);
	let phase = $state<'idle' | 'searching' | 'ready' | 'empty' | 'error' | 'adding' | 'added'>(
		'idle'
	);
	let status = $state('');
	let keyMissing = $state(false);
	let keyUnreadable = $state(false);

	$effect(() => {
		void load();
	});

	// languageOf names the script's own language so a browser picks per-script
	// fallbacks instead of synthesizing Latin glyphs for another script.
	function languageOf(text: string): string | undefined {
		if (!text || /^[\p{Script=Latin}\p{N}\p{P}\p{Zs}]*$/u.test(text)) return 'en';
		if (/[\p{Script=Hiragana}\p{Script=Katakana}]/u.test(text)) return 'ja';
		if (/\p{Script=Hangul}/u.test(text)) return 'ko';
		if (/\p{Script=Han}/u.test(text)) return 'zh';
		return undefined;
	}

	async function load() {
		try {
			const key = await metadataStatus();
			keyMissing = !key.configured;
			keyUnreadable = key.unreadable === true;
		} catch {
			keyMissing = false;
			keyUnreadable = false;
		}
		try {
			profilesList = await profiles();
			profile = profilesList[0]?.name ?? '';
		} catch {
			profilesList = [];
		}
		try {
			libraryList = await libraries();
			libraryId = libraryList[0]?.id ?? 0;
		} catch {
			libraryList = [];
			libraryId = 0;
		}
	}

	async function search() {
		phase = 'searching';
		status = '';
		try {
			results = await searchMovies(query);
			phase = results.length === 0 ? 'empty' : 'ready';
		} catch (error) {
			phase = 'error';
			status =
				error instanceof ApiError && error.code === 'metadata_key_missing'
					? m.add_movie_key_missing()
					: error instanceof ApiError && error.code === 'metadata_key_unreadable'
						? m.metadata_unreadable()
						: error instanceof ApiError && error.code === 'metadata_key_invalid'
							? m.metadata_invalid()
							: m.add_movie_search_error();
			keyMissing = error instanceof ApiError && error.code === 'metadata_key_missing';
			keyUnreadable = error instanceof ApiError && error.code === 'metadata_key_unreadable';
		}
	}

	async function add(result: SearchResult) {
		if (!libraryId) {
			phase = 'error';
			status = m.add_movie_library_missing();
			return;
		}
		phase = 'adding';
		status = '';
		try {
			await addMovie({ tmdbId: result.tmdbId, libraryId, profile, monitored });
			phase = 'added';
			status = m.add_movie_added({ title: result.title });
			await new Promise((resolve) => setTimeout(resolve, 400));
			onadded();
		} catch (error) {
			phase = 'error';
			status =
				error instanceof ApiError && error.code === 'metadata_key_missing'
					? m.add_movie_key_missing()
					: error instanceof ApiError && error.code === 'metadata_key_unreadable'
						? m.metadata_unreadable()
						: error instanceof ApiError && error.code === 'metadata_key_invalid'
							? m.metadata_invalid()
							: error instanceof ApiError && error.code === 'movie_invalid'
								? m.add_movie_library_missing()
								: m.add_movie_error();
		}
	}
</script>

<section class="rounded-board border border-rule bg-board p-4">
	<h2 class="text-title">{m.add_movie_title()}</h2>
	{#if keyMissing || keyUnreadable}
		<Status tone="fault">
			{keyUnreadable ? m.metadata_unreadable() : m.add_movie_key_missing()}
		</Status>
	{:else}
		<form
			class="mt-3 flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void search();
			}}
		>
			<label class="flex min-w-48 flex-1 flex-col gap-1 text-label text-ink-muted">
				{m.add_movie_search_label()}
				<input
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={query}
					required
					maxlength="200"
				/>
			</label>
			<Button type="submit" disabled={phase === 'searching'}>
				{phase === 'searching' ? m.add_movie_searching() : m.add_movie_search()}
			</Button>
		</form>
		{#if phase === 'empty'}
			<Status>{m.add_movie_no_results()}</Status>
		{:else if phase === 'error' && status}
			<Status tone="fault">{status}</Status>
		{/if}
		{#if results.length > 0}
			<ul class="mt-4 flex flex-col gap-2">
				{#each results as result (result.tmdbId)}
					<li class="flex flex-wrap items-center gap-3 rounded-control border border-rule p-3">
						<span class="min-w-0 flex-1 text-control text-ink" lang={languageOf(result.title)}>
							{result.title}{#if result.year}
								({result.year}){/if}
						</span>
						<Button disabled={phase === 'adding' || !profile} onclick={() => add(result)}>
							{phase === 'adding' ? m.add_movie_adding() : m.add_movie_submit()}
						</Button>
					</li>
				{/each}
			</ul>
			<div class="mt-3 flex flex-wrap items-end gap-3">
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.add_movie_library()}
					<select
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={libraryId}
					>
						{#each libraryList as library (library.id)}
							<option value={library.id}>{library.name}</option>
						{/each}
					</select>
				</label>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.add_movie_profile()}
					<select
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={profile}
					>
						{#each profilesList as p (p.name)}
							<option value={p.name}>{p.name}</option>
						{/each}
					</select>
				</label>
				<label class="flex items-center gap-2 text-control text-ink">
					<input type="checkbox" bind:checked={monitored} />
					{m.add_movie_monitored()}
				</label>
			</div>
		{/if}
		{#if status && phase !== 'error'}
			<Status tone="done">{status}</Status>
		{/if}
	{/if}
	<div class="mt-4">
		<Button variant="ghost" onclick={onclose}>{m.add_movie_close()}</Button>
	</div>
</section>
