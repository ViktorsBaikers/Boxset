<script lang="ts">
	import type { SeriesMetadataAccess } from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		access: SeriesMetadataAccess;
		busy: boolean;
		error: string | null;
		canManage: boolean;
		onSave: (mode: 'project' | 'subscriber', pin: string) => void;
		onClear: () => void;
	};
	let { access, busy, error, canManage, onSave, onClear }: Props = $props();

	let mode = $state<'project' | 'subscriber'>('project');
	let pin = $state('');
	let submitted = $state(false);
	const pinMissing = $derived(submitted && mode === 'subscriber' && pin.trim() === '');
</script>

<section aria-labelledby="series-tvdb-heading" class="flex flex-col gap-3">
	<h2 id="series-tvdb-heading" class="text-title text-ink">{m.tvdb_title()}</h2>
	<p class="text-data text-ink-muted">{m.tvdb_channel({ channel: access.channel })}</p>
	<p class="text-data text-ink-muted">
		{access.projectKeyConfigured ? m.tvdb_project_on() : m.tvdb_project_off()} · {access.pinConfigured
			? m.tvdb_pin_on()
			: m.tvdb_pin_off()}
	</p>
	{#if canManage}
		<form
			onsubmit={(event) => {
				event.preventDefault();
				submitted = true;
				if (mode === 'subscriber' && pin.trim() === '') return;
				onSave(mode, pin);
				pin = '';
			}}
			class="flex flex-wrap items-end gap-3"
		>
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.tvdb_mode()}
				<select
					bind:value={mode}
					class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
				>
					<option value="project">{m.tvdb_mode_project()}</option>
					<option value="subscriber">{m.tvdb_mode_subscriber()}</option>
				</select>
			</label>
			{#if mode === 'subscriber'}
				<Field
					id="series-tvdb-pin"
					label={m.tvdb_pin_label()}
					type="password"
					autocomplete="off"
					value={pin}
					error={pinMissing ? m.series_field_required() : undefined}
					oninput={(event) => (pin = event.currentTarget.value)}
				/>
			{/if}
			<Button variant="primary" type="submit" disabled={busy || pinMissing}>
				{mode === 'subscriber' ? m.tvdb_save() : m.tvdb_save_project()}
			</Button>
			{#if access.pinConfigured}
				<Button disabled={busy} onclick={onClear}>{m.tvdb_clear()}</Button>
			{/if}
		</form>
		{#if !access.projectKeyConfigured}
			<Status>{m.tvdb_pin_only()}</Status>
		{/if}
	{/if}
	{#if error}
		<Status tone="fault">{error}</Status>
	{/if}
</section>
