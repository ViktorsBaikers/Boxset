<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';
	import type { PreferenceValues } from './preferences';

	type Props = {
		values: PreferenceValues;
		locales: string[];
		saving: boolean;
		disabled?: boolean;
		onsave: () => void;
	};

	let { values = $bindable(), locales, saving, disabled = false, onsave }: Props = $props();
</script>

<form
	class="flex flex-col gap-3 rounded-panel border border-rule bg-board p-4"
	onsubmit={(event) => {
		event.preventDefault();
		onsave();
	}}
>
	<label class="flex flex-col gap-1 text-label text-ink-muted">
		<span class="text-control text-ink">{m.preferences_theme()}</span>
		<select
			bind:value={values.theme}
			{disabled}
			class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
		>
			<option value="dark">{m.preferences_theme_dark()}</option>
			<option value="light">{m.preferences_theme_light()}</option>
			<option value="system">{m.preferences_theme_system()}</option>
		</select>
	</label>

	<label class="flex flex-col gap-1 text-label text-ink-muted">
		<span class="text-control text-ink">{m.preferences_density()}</span>
		<select
			bind:value={values.density}
			{disabled}
			class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
		>
			<option value="comfortable">{m.preferences_density_comfortable()}</option>
			<option value="compact">{m.preferences_density_compact()}</option>
		</select>
	</label>

	<label class="flex items-start gap-2 text-body text-ink">
		<input type="checkbox" bind:checked={values.reducedMotion} {disabled} class="mt-1" />
		<span>
			<span class="text-control">{m.preferences_reduced_motion()}</span>
			<span class="block text-data text-ink-muted">{m.preferences_reduced_motion_help()}</span>
		</span>
	</label>

	<label class="flex flex-col gap-1 text-label text-ink-muted">
		<span class="text-control text-ink">{m.preferences_language()}</span>
		<select
			bind:value={values.language}
			{disabled}
			class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
		>
			{#each locales as tag (tag)}
				<option value={tag}>{tag}</option>
			{/each}
		</select>
		{#if locales.length === 0}
			<span class="text-data text-ink-muted">{m.preferences_language_unavailable()}</span>
		{/if}
	</label>

	<label class="flex items-start gap-2 text-body text-ink">
		<input type="checkbox" bind:checked={values.advanced} {disabled} class="mt-1" />
		<span>
			<span class="text-control">{m.preferences_advanced()}</span>
			<span class="block text-data text-ink-muted">{m.preferences_advanced_help()}</span>
		</span>
	</label>

	<Button type="submit" variant="primary" disabled={disabled || saving}>
		{saving ? m.preferences_saving() : m.preferences_save()}
	</Button>
</form>
