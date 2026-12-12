<script lang="ts">
	import { ApiError, patchVersionPolicy, type VersionSummary } from '../api';
	import Button from '../ui/Button.svelte';
	import VersionEditor, { type VersionEditorValues } from '../versions/VersionEditor.svelte';
	import Actions from './actions.svelte';
	import Selection from './selection.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		versions = $bindable<VersionSummary[]>([]),
		onpatched = undefined
	}: {
		versions: VersionSummary[];
		onpatched?: (summary: VersionSummary) => void;
	} = $props();

	let selected = $state<number[]>([]);
	let editing = $state<VersionSummary | undefined>(undefined);
	let saving = $state(false);
	let error = $state<
		'conflict' | 'denied' | 'invalid' | 'retirement_required' | 'other' | undefined
	>(undefined);

	const editingSummary = $derived(
		editing
			? versions.find((version) => version.policy.slotId === editing?.policy.slotId)
			: undefined
	);

	function replace(summary: VersionSummary) {
		versions = versions.map((version) =>
			version.policy.slotId === summary.policy.slotId ? summary : version
		);
		onpatched?.(summary);
	}

	async function save(values: VersionEditorValues) {
		const target = editingSummary;
		if (!target) return;
		saving = true;
		error = undefined;
		try {
			const summary = await patchVersionPolicy(target.policy.slotId, {
				expectedRevision: target.policy.revision,
				label: values.label,
				profileName: values.profileName,
				monitored: values.monitored
			});
			replace(summary);
			editing = undefined;
		} catch (cause) {
			error =
				cause instanceof ApiError
					? cause.code === 'revision_conflict'
						? 'conflict'
						: cause.code === 'forbidden'
							? 'denied'
							: cause.code === 'retirement_required'
								? 'retirement_required'
								: cause.code === 'validation_failed'
									? 'invalid'
									: 'other'
					: 'other';
		} finally {
			saving = false;
		}
	}

	function edit(slotId: number) {
		editing = versions.find((version) => version.policy.slotId === slotId);
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="library-versions-heading">
	<h2 id="library-versions-heading" class="text-label text-ink">{m.version_editor_title()}</h2>
	<Selection {versions} bind:selected />
	<Actions {versions} {selected} onapplied={(summaries) => summaries.forEach(replace)} />
	{#each versions as version (version.policy.slotId)}
		<Button variant="ghost" onclick={() => edit(version.policy.slotId)}>
			{m.version_editor_save()}: {version.policy.label || version.policy.key}
		</Button>
	{/each}
	{#if editingSummary}
		<VersionEditor
			summary={editingSummary}
			{saving}
			{error}
			onsave={save}
			oncancel={() => (editing = undefined)}
		/>
	{/if}
</section>
