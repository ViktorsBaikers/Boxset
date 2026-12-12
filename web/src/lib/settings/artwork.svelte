<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		artworkCache,
		clearArtworkCache,
		evictArtworkCache,
		saveArtworkCacheCap,
		ApiError,
		type ArtworkCacheInventory
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { editable }: { editable: boolean } = $props();
	let inv = $state<ArtworkCacheInventory | null>(null);
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let status = $state('');
	let partial = $state(false);
	let capBytes = $state(0);
	let busy = $state(false);
	let fault = $state(false);
	const capInvalid = $derived.by(() => {
		const v: unknown = capBytes;
		return (
			typeof v !== 'number' ||
			!Number.isFinite(v) ||
			!Number.isInteger(v) ||
			v < 1 ||
			v > 64 * 1024 * 1024 * 1024
		);
	});

	$effect(() => {
		void load();
	});

	function message(error: unknown): string {
		if (error instanceof ApiError && error.status === 403) {
			return m.artwork_cache_denied();
		}
		return m.artwork_cache_error();
	}

	async function load() {
		if (inv === null) phase = 'loading';
		status = '';
		try {
			inv = await artworkCache();
			capBytes = inv.finalCapBytes;
			phase = 'ready';
		} catch (error) {
			phase = 'error';
			status = message(error);
		}
	}

	async function saveCap() {
		if (capInvalid) return;
		busy = true;
		status = '';
		partial = false;
		fault = false;
		try {
			await saveArtworkCacheCap({
				finalBytes: capBytes,
				temporaryBytes: inv?.temporaryCapBytes ?? 0
			});
			await load();
			status = m.artwork_cache_saved();
		} catch (error) {
			status = message(error);
			fault = true;
		} finally {
			busy = false;
		}
	}

	async function clear() {
		busy = true;
		status = '';
		partial = false;
		fault = false;
		try {
			const result = await clearArtworkCache();
			partial = !result.complete;
			fault = partial;
			await load();
			status = partial ? m.artwork_cache_partial() : m.artwork_cache_cleared();
		} catch (error) {
			status = message(error);
			fault = true;
		} finally {
			busy = false;
		}
	}

	async function evict() {
		busy = true;
		status = '';
		partial = false;
		fault = false;
		try {
			const result = await evictArtworkCache();
			partial = !result.complete;
			fault = partial;
			await load();
			status = partial ? m.artwork_cache_partial() : m.artwork_cache_evicted();
		} catch (error) {
			status = message(error);
			fault = true;
		} finally {
			busy = false;
		}
	}
</script>

<section class="flex flex-col gap-4" aria-busy={busy || phase === 'loading'}>
	<h2 class="text-title text-ink">{m.artwork_cache_title()}</h2>
	<p class="text-body text-ink-muted">{m.artwork_cache_intro()}</p>

	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.artwork_cache_loading()}</p>
	{:else if phase === 'error'}
		<Status tone="fault">{status}</Status>
		<Button type="button" onclick={() => void load()}>{m.offline_retry()}</Button>
	{:else if inv}
		{#if status}
			<Status tone={fault ? 'fault' : 'done'}>{status}</Status>
		{/if}
		<dl class="flex flex-col gap-2">
			<div class="flex flex-wrap gap-2">
				<dt class="text-label text-ink-muted">{m.artwork_cache_final()}</dt>
				<dd class="text-data text-ink">
					{inv.finalBytes.toLocaleString()} / {inv.finalCapBytes.toLocaleString()} · {inv.finalFiles}
					·
					{inv.generations}
				</dd>
			</div>
			<div class="flex flex-wrap gap-2">
				<dt class="text-label text-ink-muted">{m.artwork_cache_temporary()}</dt>
				<dd class="text-data text-ink">
					{inv.temporaryBytes.toLocaleString()} / {inv.temporaryCapBytes.toLocaleString()} · {inv.temporaryFiles}
				</dd>
			</div>
		</dl>

		<form
			class="flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void saveCap();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.artwork_cache_cap_label()}
				<input
					type="number"
					min="1"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={capBytes}
					disabled={!editable || busy}
					aria-invalid={capInvalid}
				/>
				{#if capInvalid}
					<span role="alert" class="text-fault">{m.artwork_cache_cap_invalid()}</span>
				{/if}
			</label>
			<Button type="submit" disabled={!editable || busy || capInvalid}
				>{m.artwork_cache_save_cap()}</Button
			>
		</form>

		<div class="flex flex-wrap gap-3">
			<Button type="button" disabled={!editable || busy} onclick={() => void evict()}>
				{m.artwork_cache_evict()}
			</Button>
			<Button type="button" disabled={!editable || busy} onclick={() => void clear()}>
				{busy ? m.artwork_cache_clearing() : m.artwork_cache_clear()}
			</Button>
		</div>
		{#if !editable}
			<p role="status" class="text-body text-ink-muted">{m.artwork_cache_denied()}</p>
		{/if}
	{/if}
</section>
