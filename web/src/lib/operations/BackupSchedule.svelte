<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		backupSchedule,
		saveBackupSchedule,
		type BackupScheduleSave,
		type BackupScheduleSettings
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';

	type Phase = 'loading' | 'ready' | 'denied' | 'offline' | 'error';
	type Notice = 'saved' | 'conflict' | 'denied' | 'error' | '';

	let phase = $state<Phase>('loading');
	let notice = $state<Notice>('');
	let saving = $state(false);
	let settings = $state<BackupScheduleSettings | null>(null);

	let enabled = $state(false);
	let rule = $state<'interval' | 'daily'>('interval');
	let minutes = $state('1440');
	let localTime = $state('04:00');
	let zone = $state(Intl.DateTimeFormat().resolvedOptions().timeZone);

	const snapshot = $derived(
		settings
			? JSON.stringify({
					enabled,
					rule,
					minutes,
					localTime,
					zone
				})
			: ''
	);
	const savedSnapshot = $derived(settings ? formOf(settings) : '');
	const dirty = $derived(settings !== null && snapshot !== savedSnapshot);

	const intervalError = $derived.by(() => {
		if (rule !== 'interval') return undefined;
		const value = Number(minutes);
		if (!Number.isInteger(value) || value < 1 || value > 36000) {
			return m.backups_schedule_interval_error();
		}
		return undefined;
	});
	const zoneError = $derived.by(() => {
		if (rule !== 'daily') return undefined;
		if (zone.trim() === '') return m.backups_schedule_zone_error();
		try {
			Intl.DateTimeFormat(undefined, { timeZone: zone.trim() });
			return undefined;
		} catch {
			return m.backups_schedule_zone_error();
		}
	});

	function formOf(current: BackupScheduleSettings): string {
		return JSON.stringify({
			enabled: current.enabled,
			rule: current.rule === 'daily' ? 'daily' : 'interval',
			minutes:
				current.intervalSeconds !== undefined
					? String(Math.round(current.intervalSeconds / 60))
					: '1440',
			localTime: current.localTime ?? '04:00',
			zone: current.zone ?? Intl.DateTimeFormat().resolvedOptions().timeZone
		});
	}

	function apply(current: BackupScheduleSettings) {
		settings = current;
		enabled = current.enabled;
		rule = current.rule === 'daily' ? 'daily' : 'interval';
		minutes =
			current.intervalSeconds !== undefined
				? String(Math.round(current.intervalSeconds / 60))
				: '1440';
		localTime = current.localTime ?? '04:00';
		zone = current.zone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
	}

	async function load() {
		phase = 'loading';
		try {
			apply(await backupSchedule());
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

	async function save() {
		if (!settings || saving || intervalError || zoneError) return;
		saving = true;
		notice = '';
		const body: BackupScheduleSave =
			rule === 'interval'
				? {
						expectedRevision: settings.revision,
						enabled,
						rule,
						intervalSeconds: Number(minutes) * 60
					}
				: {
						expectedRevision: settings.revision,
						enabled,
						rule,
						localTime,
						zone: zone.trim()
					};
		try {
			apply(await saveBackupSchedule(body));
			notice = 'saved';
			phase = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.code === 'revision_conflict') {
				notice = 'conflict';
				await load();
			} else if (error instanceof ApiError && error.code === 'forbidden') {
				notice = 'denied';
			} else if (error instanceof ApiError && error.code === 'validation_failed') {
				notice = 'error';
			} else {
				notice = 'error';
			}
		} finally {
			saving = false;
		}
	}

	function stateMessage(): string {
		switch (settings?.state) {
			case 'enabled':
				return m.backups_schedule_state_enabled();
			case 'disabled':
				return m.backups_schedule_state_disabled();
			default:
				return m.backups_schedule_state_unconfigured();
		}
	}

	function nextDueLabel(): string | null {
		if (!settings?.enabled || !settings.nextDueAt) return null;
		const when = new Date(settings.nextDueAt).toLocaleString(undefined, {
			dateStyle: 'medium',
			timeStyle: 'short'
		});
		return m.backups_schedule_next_due({ when });
	}

	$effect(() => {
		void load();
	});
</script>

<section class="flex flex-col gap-3" aria-labelledby="backup-schedule-title">
	<h3 id="backup-schedule-title" class="text-title text-ink">{m.backups_schedule_title()}</h3>
	<p class="text-body text-ink-muted">{m.backups_schedule_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.loading_status()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.backups_denied()}</Status>
	{:else if phase === 'offline'}
		<Status tone="fault">{m.backups_offline()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if phase === 'error'}
		<Status tone="fault">{m.backups_error()}</Status>
		<div><Button onclick={() => void load()}>{m.backups_retry()}</Button></div>
	{:else if settings}
		<Status>{stateMessage()}</Status>
		{#if nextDueLabel()}
			<p class="wrap-anywhere text-body text-ink-muted">{nextDueLabel()}</p>
		{/if}
		<form
			class="flex flex-col gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			<label class="flex items-center gap-2 text-control text-ink">
				<input type="checkbox" bind:checked={enabled} disabled={saving} />
				{m.backups_schedule_enabled()}
			</label>
			<div class="flex flex-col gap-1">
				<label for="backup-schedule-rule" class="text-control text-ink">
					{m.backups_schedule_rule_label()}
				</label>
				<select
					id="backup-schedule-rule"
					bind:value={rule}
					disabled={saving}
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink hover:border-rule-strong"
				>
					<option value="interval">{m.backups_schedule_rule_interval()}</option>
					<option value="daily">{m.backups_schedule_rule_daily()}</option>
				</select>
			</div>
			{#if rule === 'interval'}
				<Field
					id="backup-schedule-minutes"
					label={m.backups_schedule_interval_label()}
					description={m.backups_schedule_interval_hint()}
					error={intervalError}
					type="number"
					min="1"
					max="36000"
					step="1"
					value={minutes}
					oninput={(event) => (minutes = event.currentTarget.value)}
					disabled={saving}
				/>
			{:else}
				<Field
					id="backup-schedule-time"
					label={m.backups_schedule_time_label()}
					type="time"
					value={localTime}
					oninput={(event) => (localTime = event.currentTarget.value)}
					disabled={saving}
				/>
				<Field
					id="backup-schedule-zone"
					label={m.backups_schedule_zone_label()}
					description={m.backups_schedule_zone_hint()}
					error={zoneError}
					value={zone}
					oninput={(event) => (zone = event.currentTarget.value)}
					disabled={saving}
				/>
			{/if}
			{#if notice === 'saved'}
				<Status tone="done">{m.backups_schedule_saved()}</Status>
			{:else if notice === 'conflict'}
				<Status tone="fault">{m.backups_schedule_conflict()}</Status>
			{:else if notice === 'denied'}
				<Status tone="fault">{m.backups_schedule_denied()}</Status>
			{:else if notice === 'error'}
				<Status tone="fault">{m.backups_schedule_error()}</Status>
			{/if}
			<div>
				<Button
					type="submit"
					variant="primary"
					disabled={!dirty || saving || !!intervalError || !!zoneError}
				>
					{saving ? m.backups_schedule_saving() : m.backups_schedule_save()}
				</Button>
			</div>
		</form>
	{/if}
</section>
