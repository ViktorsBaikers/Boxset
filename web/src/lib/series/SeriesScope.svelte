<script lang="ts">
	import type { ScopePreview } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Preset =
		'all' | 'future' | 'missing' | 'existing' | 'first_season' | 'latest_season' | 'pilot' | 'none';

	type Props = {
		preview: ScopePreview | null;
		busy: boolean;
		error: string | null;
		canManage: boolean;
		canFollow: boolean;
		onPreview: (preset: Preset) => void;
		onApply: () => void;
		onFollow: () => void;
		onPresetChange?: () => void;
	};
	let {
		preview,
		busy,
		error,
		canManage,
		canFollow,
		onPreview,
		onApply,
		onFollow,
		onPresetChange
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
	let preset = $state<Preset>('all');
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
</script>

<section aria-labelledby="series-scope-heading" class="flex flex-col gap-3">
	<h2 id="series-scope-heading" class="text-title text-ink">{m.series_scope_heading()}</h2>
	<div class="flex flex-wrap items-end gap-2">
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.series_scope_preset()}
			<select
				bind:value={preset}
				onchange={() => onPresetChange?.()}
				disabled={!canManage || busy}
				class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
			>
				{#each presets as name (name)}
					<option value={name}>{presetWord(name)}</option>
				{/each}
			</select>
		</label>
		<Button disabled={!canManage || busy} onclick={() => onPreview(preset)}>
			{m.series_scope_preview()}
		</Button>
	</div>
	{#if preview}
		<Status tone={expired ? 'fault' : 'done'}>
			{expired
				? m.series_expired()
				: `${m.series_scope_selected({ count: preview.selectedCount })} ${expiryWord}`}
		</Status>
		{#if canManage}
			<div class="flex flex-wrap gap-2">
				<Button variant="primary" disabled={busy || expired} onclick={onApply}>
					{m.series_scope_apply()}
				</Button>
			</div>
		{/if}
	{/if}
	{#if canManage && canFollow}
		<div class="flex flex-wrap gap-2">
			<Button disabled={busy} onclick={onFollow}>
				{m.series_scope_follow()}
			</Button>
		</div>
	{/if}
	{#if error}
		<Status tone="fault">{error}</Status>
	{/if}
</section>
