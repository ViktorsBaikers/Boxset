<script lang="ts">
	import {
		ApiError,
		applySeriesScope,
		previewSeriesScope,
		type ScopePreview,
		type ScopePreviewBody,
		type SeriesOperation
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Preset =
		'all' | 'future' | 'missing' | 'existing' | 'first_season' | 'latest_season' | 'pilot' | 'none';
	type FutureKind = 'none' | 'regular' | 'selected_seasons';
	type FutureRule = ScopePreviewBody['futureRule'];

	type Props = {
		titleId: number;
		slotId: number;
		slotLabel?: string;
		expectedRevision?: number;
		mappingRevision?: number;
		canManage?: boolean;
		onApplied?: (operation: SeriesOperation) => void;
	};
	let {
		titleId,
		slotId,
		slotLabel = undefined,
		expectedRevision = 0,
		mappingRevision = 0,
		canManage = true,
		onApplied = undefined
	}: Props = $props();

	const presets: Preset[] = [
		'all',
		'future',
		'missing',
		'existing',
		'first_season',
		'latest_season',
		'pilot',
		'none'
	];
	const futureKinds: FutureKind[] = ['none', 'regular', 'selected_seasons'];

	const presetWord = (name: Preset): string => {
		switch (name) {
			case 'all':
				return m.series_preset_all();
			case 'future':
				return m.series_preset_future();
			case 'missing':
				return m.series_preset_missing();
			case 'existing':
				return m.series_preset_existing();
			case 'first_season':
				return m.series_preset_first_season();
			case 'latest_season':
				return m.series_preset_latest_season();
			case 'pilot':
				return m.series_preset_pilot();
			case 'none':
				return m.series_preset_none();
		}
	};
	const futureWord = (kind: FutureKind): string => {
		switch (kind) {
			case 'regular':
				return m.series_monitoring_future_regular();
			case 'selected_seasons':
				return m.series_monitoring_future_selected();
			default:
				return m.series_monitoring_future_none();
		}
	};

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
	}

	let preset = $state<Preset>('all');
	let futureKind = $state<FutureKind>('none');
	let seasonsText = $state('');
	let preview = $state<ScopePreview | null>(null);
	let applied = $state<SeriesOperation | null>(null);
	let busy = $state<'preview' | 'apply' | null>(null);
	let failure = $state<'conflict' | 'denied' | 'error' | null>(null);
	let seasonsInvalid = $state(false);

	let tick = $state(Date.now());
	$effect(() => {
		if (!preview) return;
		const timer = setInterval(() => (tick = Date.now()), 1000);
		return () => clearInterval(timer);
	});
	const expired = $derived(preview !== null && preview.expiresAt * 1000 <= tick);
	const expiryWord = $derived(
		preview
			? m.series_scope_expires({
					when: new Intl.DateTimeFormat(undefined, {
						dateStyle: 'medium',
						timeStyle: 'short'
					}).format(new Date(preview.expiresAt * 1000))
				})
			: ''
	);
	const denied = $derived(!canManage || failure === 'denied');

	function futureRule(): FutureRule | null {
		if (preset === 'none' || futureKind === 'none') return { kind: 'none' };
		if (futureKind === 'regular') return { kind: 'regular' };
		const seasons = seasonsText.split(',').map((part) => Number(part.trim()));
		const invalid =
			seasons.length === 0 ||
			seasons.some((s) => !Number.isSafeInteger(s) || s < 1) ||
			new Set(seasons).size !== seasons.length;
		if (invalid) return null;
		return { kind: 'selected_seasons', seasons, mappingRevision };
	}

	function fail(error: unknown): void {
		const status = error instanceof ApiError ? error.status : 0;
		if (status === 409) {
			failure = 'conflict';
			preview = null;
		} else if (status === 401 || status === 403) {
			failure = 'denied';
		} else {
			failure = 'error';
		}
	}

	async function doPreview(): Promise<void> {
		if (!canManage || busy) return;
		const rule = futureRule();
		seasonsInvalid = rule === null;
		if (rule === null) return;
		busy = 'preview';
		failure = null;
		applied = null;
		preview = null;
		try {
			preview = await previewSeriesScope(titleId, {
				slotId,
				target: { kind: 'series', mappingRevision },
				preset,
				futureRule: rule,
				evaluationZone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
				expectedRevision,
				requestId: requestId()
			});
		} catch (error) {
			fail(error);
		} finally {
			busy = null;
		}
	}

	async function doApply(): Promise<void> {
		if (!preview || expired || busy || !canManage) return;
		busy = 'apply';
		failure = null;
		try {
			applied = await applySeriesScope(titleId, preview.id, preview.revision, requestId());
			preview = null;
			onApplied?.(applied);
		} catch (error) {
			fail(error);
		} finally {
			busy = null;
		}
	}
</script>

<section
	aria-labelledby="series-monitoring-heading"
	aria-busy={busy !== null}
	class="flex flex-col gap-3"
>
	<h3 id="series-monitoring-heading" class="text-title text-ink">{m.series_scope_heading()}</h3>
	{#if slotLabel}
		<p class="text-data text-ink-muted">{m.series_monitoring_for_slot({ slot: slotLabel })}</p>
	{/if}
	<div class="flex flex-wrap items-end gap-2">
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.series_scope_preset()}
			<select
				bind:value={preset}
				disabled={denied || busy !== null}
				class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
			>
				{#each presets as name (name)}
					<option value={name}>{presetWord(name)}</option>
				{/each}
			</select>
		</label>
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.series_monitoring_future_rule()}
			<select
				bind:value={futureKind}
				disabled={denied || busy !== null || preset === 'none'}
				class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
			>
				{#each futureKinds as kind (kind)}
					<option value={kind}>{futureWord(kind)}</option>
				{/each}
			</select>
		</label>
		{#if futureKind === 'selected_seasons' && preset !== 'none'}
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.series_monitoring_future_seasons()}
				<input
					bind:value={seasonsText}
					disabled={denied || busy !== null}
					inputmode="numeric"
					class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
				/>
			</label>
		{/if}
		<Button disabled={denied || busy !== null} onclick={() => void doPreview()}>
			{m.series_scope_preview()}
		</Button>
	</div>
	{#if futureKind === 'selected_seasons' && preset !== 'none'}
		<p class="text-data text-ink-muted">{m.series_monitoring_future_seasons_hint()}</p>
	{/if}
	{#if preset === 'none'}
		<p class="text-data text-ink-muted">{m.series_monitoring_future_none_clears()}</p>
	{/if}
	{#if busy === 'preview'}
		<Status>{m.series_monitoring_pending_preview()}</Status>
	{:else if busy === 'apply'}
		<Status>{m.series_monitoring_pending_apply()}</Status>
	{/if}
	{#if preview}
		<Status tone={expired ? 'fault' : 'done'}>
			{expired
				? m.series_expired()
				: `${m.series_scope_selected({ count: String(preview.selectedCount) })} ${expiryWord}`}
		</Status>
		<div class="flex flex-wrap gap-2">
			<Button variant="primary" disabled={busy !== null || expired} onclick={() => void doApply()}>
				{m.series_scope_apply()}
			</Button>
		</div>
	{/if}
	{#if applied}
		<Status tone="done">
			{m.series_operation_done({
				action: applied.action,
				applied: String(applied.applied),
				total: String(applied.total)
			})}
		</Status>
	{/if}
	{#if seasonsInvalid}
		<Status tone="fault">{m.series_monitoring_seasons_invalid()}</Status>
	{/if}
	{#if failure === 'conflict'}
		<Status tone="fault">{m.series_scope_stale()}</Status>
	{:else if denied}
		<Status tone="fault">{m.series_monitoring_denied()}</Status>
	{:else if failure === 'error'}
		<Status tone="fault">{m.series_monitoring_error()}</Status>
	{/if}
</section>
