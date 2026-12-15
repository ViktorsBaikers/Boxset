<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, backupRecovery, type BackupRecovery } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let recovery = $state<BackupRecovery | null>(null);
	let phase = $state<'loading' | 'ready' | 'denied' | 'error' | 'offline'>('loading');

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			recovery = await backupRecovery();
			phase = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.code === 'forbidden') {
				phase = 'denied';
			} else if (error instanceof ApiError && error.code === 'offline') {
				phase = 'offline';
			} else {
				phase = 'error';
			}
		}
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="backup-recovery-title">
	<h3 id="backup-recovery-title" class="text-title text-ink">{m.backup_recovery_title()}</h3>
	<p class="text-body text-ink-muted">{m.backup_recovery_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.backup_recovery_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.backups_offline()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if phase === 'error'}
		<Status tone="fault">{m.backup_recovery_error()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if recovery?.keyState === 'available'}
		<p class="text-body text-ink">{m.backup_recovery_available()}</p>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_bundle_hint()}</p>
		<p class="wrap-anywhere text-body text-ink">
			<code>{m.backup_recovery_command_bundle()}</code>
		</p>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_db_only()}</p>
	{:else if recovery?.keyState === 'missing'}
		<Status tone="fault">{m.backup_recovery_missing()}</Status>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_import_hint()}</p>
		<p class="wrap-anywhere text-body text-ink">
			<code>{m.backup_recovery_command_import()}</code>
		</p>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_reenter_hint()}</p>
		<p class="wrap-anywhere text-body text-ink">
			<code>{m.backup_recovery_command_reenter()}</code>
		</p>
	{:else if recovery?.keyState === 'mismatch'}
		<Status tone="fault">{m.backup_recovery_mismatch()}</Status>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_import_hint()}</p>
		<p class="wrap-anywhere text-body text-ink">
			<code>{m.backup_recovery_command_import()}</code>
		</p>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_reenter_hint()}</p>
		<p class="wrap-anywhere text-body text-ink">
			<code>{m.backup_recovery_command_reenter()}</code>
		</p>
	{:else}
		<Status>{m.backup_recovery_unknown()}</Status>
		<p class="wrap-anywhere text-body text-ink-muted">{m.backup_recovery_db_only()}</p>
	{/if}
</section>
