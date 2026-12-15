<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { ApiError, backupList, createBackup, testBackup, type BackupRecord } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import BackupSchedule from './BackupSchedule.svelte';
	import BackupRecovery from './BackupRecovery.svelte';
	import RestorePreview from './RestorePreview.svelte';

	let { canCreate }: { canCreate: boolean } = $props();
	let items = $state<BackupRecord[]>([]);
	let phase = $state<'loading' | 'ready' | 'denied' | 'error' | 'offline'>('loading');
	let creating = $state(false);
	let notice = $state<
		| 'queued'
		| 'create_denied'
		| 'create_failed'
		| 'test_queued'
		| 'test_denied'
		| 'test_failed'
		| ''
	>('');
	let testingId = $state('');

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			const page = await backupList();
			items = page.items;
			phase = 'ready';
		} catch (error) {
			phase = failurePhase(error);
		}
	}

	function failurePhase(error: unknown): 'denied' | 'offline' | 'error' {
		if (error instanceof ApiError) {
			if (error.code === 'forbidden') return 'denied';
			if (error.code === 'offline') return 'offline';
		}
		return 'error';
	}

	async function create() {
		if (creating) return;
		creating = true;
		notice = '';
		try {
			await createBackup();
			notice = 'queued';
			await load();
		} catch (error) {
			if (error instanceof ApiError && error.code === 'forbidden') {
				notice = 'create_denied';
			} else {
				notice = 'create_failed';
			}
		} finally {
			creating = false;
		}
	}

	async function testRestore(item: BackupRecord) {
		if (testingId) return;
		testingId = item.id;
		notice = '';
		try {
			await testBackup(item.id);
			notice = 'test_queued';
			await load();
		} catch (error) {
			if (error instanceof ApiError && error.code === 'forbidden') {
				notice = 'test_denied';
			} else {
				notice = 'test_failed';
			}
		} finally {
			testingId = '';
		}
	}

	function restoreTestedLabel(item: BackupRecord): string {
		if (!item.restoreTestedAt) return '';
		const when = new Date(item.restoreTestedAt).toLocaleString(undefined, {
			dateStyle: 'medium',
			timeStyle: 'short'
		});
		return ` · ${m.backups_restore_tested({ when })}`;
	}

	function classLabel(item: BackupRecord): string {
		switch (item.class) {
			case 'scheduled':
				return m.backups_class_scheduled();
			case 'pre_migration':
				return m.backups_class_pre_migration();
			default:
				return m.backups_class_manual();
		}
	}

	function validationLabel(item: BackupRecord): string {
		switch (item.validation) {
			case 'valid':
				return m.backups_validation_valid();
			case 'invalid':
				return m.backups_validation_invalid();
			default:
				return m.backups_validation_unknown();
		}
	}

	function keyLabel(item: BackupRecord): string {
		switch (item.keyState) {
			case 'available':
				return m.backups_key_available();
			case 'missing':
				return m.backups_key_missing();
			case 'mismatch':
				return m.backups_key_mismatch();
			default:
				return m.backups_key_unknown();
		}
	}

	function restoreLabel(item: BackupRecord): string {
		switch (item.restoreTest) {
			case 'passed':
				return m.backups_restore_passed();
			case 'failed':
				return m.backups_restore_failed();
			case 'unavailable':
				return m.backups_restore_unavailable();
			default:
				return m.backups_restore_never();
		}
	}

	function createdLabel(item: BackupRecord): string {
		const when = new Date(item.createdAt).toLocaleString(undefined, {
			dateStyle: 'medium',
			timeStyle: 'short'
		});
		return m.backups_created({ when });
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="backups-title">
	<h2 id="backups-title" class="text-title text-ink">{m.backups_title()}</h2>
	<p class="text-body text-ink-muted">{m.backups_intro()}</p>
	<div>
		<Button variant="primary" disabled={!canCreate || creating} onclick={create}>
			{creating ? m.backups_creating() : m.backups_create()}
		</Button>
	</div>
	{#if notice === 'queued'}
		<Status>{m.backups_queued()}</Status>
	{:else if notice === 'create_denied'}
		<Status tone="fault">{m.backups_create_denied()}</Status>
	{:else if notice === 'create_failed'}
		<Status tone="fault">{m.backups_create_failed()}</Status>
	{:else if notice === 'test_queued'}
		<Status>{m.backups_test_queued()}</Status>
	{:else if notice === 'test_denied'}
		<Status tone="fault">{m.backups_test_denied()}</Status>
	{:else if notice === 'test_failed'}
		<Status tone="fault">{m.backups_test_failed()}</Status>
	{/if}
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.backups_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.backups_offline()}</Status>
		<Button onclick={() => void load()}>{m.backups_retry()}</Button>
	{:else if phase === 'error'}
		<Status tone="fault">{m.backups_error()}</Status>
		<Button onclick={() => void load()}>{m.backups_retry()}</Button>
	{:else if items.length === 0}
		<Status>{m.backups_empty()}</Status>
	{:else}
		<ul class="flex flex-col gap-3">
			{#each items as item (item.id)}
				<li class="flex flex-col gap-1">
					<p class="text-body text-ink">
						{classLabel(item)} ·
						{item.state === 'review' ? m.backups_state_review() : m.backups_state_ready()} ·
						{validationLabel(item)}
					</p>
					<p class="wrap-anywhere text-body text-ink-muted">
						{m.backups_contents({ size: `${item.sizeBytes ?? '0'} B` })} · {createdLabel(item)}
					</p>
					<p class="wrap-anywhere text-body text-ink-muted">
						{keyLabel(item)} · {restoreLabel(item)}{restoreTestedLabel(item)}
					</p>
					<div>
						<Button
							disabled={!canCreate || testingId === item.id || item.validation !== 'valid'}
							onclick={() => void testRestore(item)}
						>
							{m.backups_test_restore()}
						</Button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
	<BackupRecovery />
	<RestorePreview />
	<BackupSchedule />
</section>
