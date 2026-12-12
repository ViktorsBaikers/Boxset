<script lang="ts">
	import type { VersionSummary } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		versions,
		selected = $bindable<number[]>([])
	}: {
		versions: VersionSummary[];
		selected: number[];
	} = $props();

	function toggle(slotId: number, checked: boolean) {
		selected = checked ? [...selected, slotId] : selected.filter((id) => id !== slotId);
	}
</script>

<fieldset class="flex flex-col gap-1">
	<legend class="text-label text-ink">{m.version_editor_selected()}</legend>
	{#each versions as version (version.policy.slotId)}
		{@const policy = version.policy}
		<label class="flex items-center gap-2 text-control text-ink">
			<input
				type="checkbox"
				checked={selected.includes(policy.slotId)}
				onchange={(event) =>
					toggle(policy.slotId, (event.currentTarget as HTMLInputElement).checked)}
			/>
			<span>
				{policy.label || policy.key} · {policy.key} · {policy.profileName} ·
				{policy.monitored ? m.version_editor_monitored() : m.version_editor_unmonitored()}
			</span>
		</label>
	{:else}
		<p class="text-control text-ink-muted">{m.version_editor_none_selected()}</p>
	{/each}
</fieldset>
