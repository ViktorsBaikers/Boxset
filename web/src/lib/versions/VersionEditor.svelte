<script lang="ts">
	import type { VersionSummary } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	export type VersionEditorValues = {
		label: string;
		profileName: string;
		monitored: boolean;
	};

	let {
		summary = undefined,
		saving = false,
		error = undefined,
		onsave,
		oncancel = undefined
	}: {
		summary?: VersionSummary;
		saving?: boolean;
		error?: 'conflict' | 'denied' | 'invalid' | 'retirement_required' | 'other';
		onsave: (values: VersionEditorValues) => void;
		oncancel?: () => void;
	} = $props();

	let label = $state('');
	let profileName = $state('');
	let monitored = $state(true);
	$effect(() => {
		label = summary?.policy.label ?? '';
		profileName = summary?.policy.profileName ?? '';
		monitored = summary?.policy.monitored ?? true;
	});

	const errorText = $derived.by(() => {
		if (error === 'conflict') return m.version_editor_conflict();
		if (error === 'denied') return m.version_editor_denied();
		if (error === 'invalid') return m.version_editor_invalid();
		if (error === 'retirement_required') return m.version_editor_retirement_required();
		if (error === 'other') return m.version_editor_invalid();
		return undefined;
	});

	function submit(event: SubmitEvent) {
		event.preventDefault();
		onsave({ label, profileName, monitored });
	}
</script>

<form onsubmit={submit} class="flex flex-col gap-3">
	<h3 class="text-label text-ink">{m.version_editor_title()}</h3>
	<div class="flex flex-col gap-1">
		<label for="version-editor-label" class="text-control text-ink"
			>{m.version_editor_label()}</label
		>
		<input
			id="version-editor-label"
			class="rounded-control border border-rule bg-board px-2 py-1 text-control text-ink"
			bind:value={label}
			maxlength={128}
			disabled={saving}
		/>
	</div>
	<div class="flex flex-col gap-1">
		<label for="version-editor-profile" class="text-control text-ink"
			>{m.version_editor_profile()}</label
		>
		<input
			id="version-editor-profile"
			class="rounded-control border border-rule bg-board px-2 py-1 text-control text-ink"
			bind:value={profileName}
			maxlength={128}
			required
			disabled={saving}
		/>
	</div>
	<label class="flex items-center gap-2 text-control text-ink">
		<input type="checkbox" bind:checked={monitored} disabled={saving} />
		{m.version_editor_monitored()}
	</label>
	{#if errorText}
		<Status tone="fault">{errorText}</Status>
	{/if}
	<div class="flex gap-2">
		<Button type="submit" variant="primary" disabled={saving}>
			{saving ? m.version_editor_saving() : m.version_editor_save()}
		</Button>
		{#if oncancel}
			<Button variant="ghost" disabled={saving} onclick={oncancel}>
				{m.version_editor_cancel()}
			</Button>
		{/if}
	</div>
</form>
