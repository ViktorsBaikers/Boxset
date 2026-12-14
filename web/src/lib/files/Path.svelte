<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { diagnosePath, ApiError, type PathReport } from '../api';
	import Button from '../ui/Button.svelte';

	let { editable }: { editable: boolean } = $props();
	let rootPath = $state('');
	let checking = $state(false);
	let status = $state('');
	let report = $state<PathReport | null>(null);
	let changed = $state(false);

	async function diagnose() {
		if (!rootPath.trim()) return;
		checking = true;
		status = '';
		try {
			const next = await diagnosePath(rootPath.trim());
			changed =
				report !== null &&
				report.rootPath === next.rootPath &&
				Boolean(report.rootDigest) &&
				Boolean(next.rootDigest) &&
				report.rootDigest !== next.rootDigest;
			report = next;
		} catch (error) {
			status =
				error instanceof ApiError && error.status === 403
					? m.files_path_denied()
					: m.files_catalogue_error();
		} finally {
			checking = false;
		}
	}

	function row(label: string, value: string) {
		return { label, value };
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.files_path_title()}</h2>
	<p class="text-body text-ink-muted">{m.files_path_intro()}</p>

	<form
		class="flex flex-wrap items-end gap-3"
		onsubmit={(event) => {
			event.preventDefault();
			void diagnose();
		}}
	>
		<label class="flex flex-col gap-1 text-label text-ink-muted">
			{m.files_path_label()}
			<input
				type="text"
				class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
				bind:value={rootPath}
				disabled={!editable || checking}
			/>
		</label>
		<Button type="submit" disabled={!editable || checking || !rootPath.trim()}>
			{checking ? m.files_path_checking() : m.files_path_diagnose()}
		</Button>
	</form>
	{#if !editable}
		<p role="status" class="text-body text-ink-muted">{m.files_path_denied()}</p>
	{/if}

	{#if status}
		<p role="status" class="text-body text-fault">{status}</p>
	{:else if report}
		{#if changed}
			<p role="alert" class="text-body text-fault">{m.files_path_changed()}</p>
		{/if}
		{#if report.state === 'unavailable'}
			<p role="status" class="text-body text-fault">
				{report.evidence === 'permission_denied'
					? m.files_path_permission()
					: m.files_path_unavailable()}
			</p>
		{:else}
			<dl class="flex flex-col gap-2">
				{#each [row(m.files_path_state(), report.state), row(m.files_path_case(), report.case), row(m.files_path_normalize(), report.normalize), row(m.files_path_hardlink(), report.hardlink), row(m.files_path_bin(), report.binRename), ...(report.rootDigest ? [row(m.files_path_identity(), report.rootDigest)] : [])] as item (item.label)}
					<div class="flex flex-wrap gap-2">
						<dt class="text-label text-ink-muted">{item.label}</dt>
						<dd class="text-data text-ink">{item.value}</dd>
					</div>
				{/each}
			</dl>
		{/if}
	{/if}
</section>
