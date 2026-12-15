<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		backupList,
		restorePreview,
		type BackupRecord,
		type RestorePreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let items = $state<BackupRecord[]>([]);
	let token = $state('');
	let preview = $state<RestorePreview | null>(null);
	let phase = $state<'loading' | 'ready' | 'denied' | 'error' | 'offline'>('loading');

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			const page = await backupList(50);
			items = page.items;
			token = items[0]?.id ?? '';
			await show(token);
		} catch (error) {
			fail(error);
		}
	}

	async function show(selected: string) {
		preview = await restorePreview(selected || undefined);
		phase = 'ready';
	}

	async function change(event: Event) {
		token = (event.currentTarget as HTMLSelectElement).value;
		phase = 'loading';
		try {
			await show(token);
		} catch (error) {
			fail(error);
		}
	}

	function fail(error: unknown) {
		if (error instanceof ApiError && error.code === 'forbidden') {
			phase = 'denied';
		} else if (error instanceof ApiError && error.code === 'offline') {
			phase = 'offline';
		} else {
			phase = 'error';
		}
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="restore-preview-title">
	<h3 id="restore-preview-title" class="text-title text-ink">{m.restore_preview_title()}</h3>
	<p class="text-body text-ink-muted">{m.restore_preview_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.restore_preview_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.backups_offline()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if phase === 'error'}
		<Status tone="fault">{m.restore_preview_error()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else}
		<div class="flex flex-col gap-1">
			<label for="restore-preview-backup" class="text-control text-ink">
				{m.restore_preview_select()}
			</label>
			<select
				id="restore-preview-backup"
				value={token}
				onchange={change}
				class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink hover:border-rule-strong"
			>
				{#each items as item (item.id)}
					<option value={item.id}>{item.id}</option>
				{/each}
			</select>
		</div>
		{#if preview?.state === 'valid'}
			<p class="text-body text-ink">{m.restore_preview_valid()}</p>
			<p class="wrap-anywhere text-body text-ink-muted">{m.restore_preview_command_hint()}</p>
			<p class="wrap-anywhere text-body text-ink">
				<code>{m.restore_preview_command()}</code>
			</p>
		{:else if preview?.state === 'invalid'}
			<Status tone="fault">{m.restore_preview_invalid()}</Status>
		{:else if preview?.state === 'key_required'}
			<Status tone="fault">{m.restore_preview_key_required()}</Status>
			<p class="wrap-anywhere text-body text-ink">
				<code>{m.backup_recovery_command_import()}</code>
			</p>
		{:else if preview?.state === 'platform_unsupported'}
			<Status tone="fault">{m.restore_preview_platform_unsupported()}</Status>
		{:else if preview?.state === 'recovery_required'}
			<Status tone="fault">{m.restore_preview_recovery_required()}</Status>
		{:else}
			<Status>{m.restore_preview_missing()}</Status>
		{/if}
	{/if}
</section>
