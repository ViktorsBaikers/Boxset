<script lang="ts">
	import { ApiError, patchVersionsBatch, type VersionSummary } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let {
		versions,
		selected,
		onapplied = undefined
	}: {
		versions: VersionSummary[];
		selected: number[];
		onapplied?: (summaries: VersionSummary[]) => void;
	} = $props();

	let busy = $state(false);
	let failure = $state<'retirement_required' | 'other' | undefined>(undefined);

	async function unmonitorSelected() {
		const items = versions
			.filter((version) => selected.includes(version.policy.slotId))
			.map((version) => ({
				slotId: version.policy.slotId,
				patch: {
					expectedRevision: version.policy.revision,
					monitored: false
				}
			}));
		if (items.length === 0) return;
		busy = true;
		failure = undefined;
		try {
			const applied = await patchVersionsBatch(items);
			onapplied?.(applied);
		} catch (error) {
			failure =
				error instanceof ApiError && error.code === 'retirement_required'
					? 'retirement_required'
					: 'other';
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex flex-col gap-2">
	<Button disabled={busy || selected.length === 0} onclick={unmonitorSelected}>
		{m.version_editor_unmonitor()}
	</Button>
	{#if failure === 'retirement_required'}
		<Status tone="fault">{m.version_editor_retirement_required()}</Status>
	{:else if failure === 'other'}
		<Status tone="fault">{m.version_editor_invalid()}</Status>
	{/if}
</div>
