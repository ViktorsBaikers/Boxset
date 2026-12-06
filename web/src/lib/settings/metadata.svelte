<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, metadataStatus, saveMetadataKey, type MetadataStatus } from '../api';
	import Button from '../ui/Button.svelte';

	let { editable }: { editable: boolean } = $props();
	let current = $state<MetadataStatus | undefined>(undefined);
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let key = $state('');
	let saving = $state(false);
	let status = $state('');

	$effect(() => {
		if (editable) void load();
		else phase = 'ready';
	});

	async function load() {
		phase = 'loading';
		try {
			current = await metadataStatus();
			phase = 'ready';
		} catch {
			phase = 'error';
		}
	}

	async function save() {
		saving = true;
		status = '';
		try {
			current = await saveMetadataKey(key.trim());
			key = '';
			status = m.metadata_saved();
		} catch (error) {
			if (error instanceof ApiError && error.code === 'metadata_key_invalid')
				status = m.metadata_invalid();
			else if (error instanceof ApiError && error.code === 'metadata_key_unreadable')
				status = m.metadata_unreadable();
			else status = m.metadata_error();
		} finally {
			saving = false;
		}
	}
</script>

<section class="flex flex-col gap-3">
	<h2 class="text-title text-ink">{m.metadata_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.loading_status()}</p>
	{:else if phase === 'error'}
		<p role="status" class="text-body text-fault">{m.metadata_error()}</p>
	{:else}
		{#if current?.configured}
			{#if current.unreadable}
				<p role="status" class="text-body text-fault">{m.metadata_unreadable()}</p>
			{:else}
				<p role="status" class="text-body text-ink-muted">
					{current.source === 'env'
						? m.metadata_key_source_env({ masked: current.masked ?? '' })
						: m.metadata_key_stored({ masked: current.masked ?? '' })}
				</p>
			{/if}
		{:else if !editable}
			<p role="status" class="text-body text-ink-muted">{m.metadata_denied()}</p>
		{:else}
			<p role="status" class="text-body text-ink-muted">{m.metadata_key_missing()}</p>
		{/if}
		{#if editable}
			<form
				class="flex flex-col gap-2"
				onsubmit={(event) => {
					event.preventDefault();
					void save();
				}}
			>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.metadata_key_label()}
					<input
						type="password"
						autocomplete="off"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={key}
						minlength="8"
						maxlength="64"
						required
					/>
				</label>
				<p class="text-label text-ink-muted">{m.metadata_key_help()}</p>
				<div>
					<Button type="submit" variant="primary" disabled={saving}>
						{saving ? m.metadata_saving() : m.metadata_save()}
					</Button>
				</div>
			</form>
		{/if}
		{#if status}
			<p role="status" class="text-body text-ink-muted">{status}</p>
		{/if}
	{/if}
</section>
