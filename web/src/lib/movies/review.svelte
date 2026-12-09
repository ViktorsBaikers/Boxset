<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import type { components } from '../api.gen';

	type MovieManagement = components['schemas']['MovieManagement'];
	type RenamePreview = components['schemas']['RenamePreview'];

	let {
		management,
		preview,
		pending = false,
		previewPending = false,
		previewError = '',
		denied = false,
		error = ''
	}: {
		management?: MovieManagement;
		preview?: RenamePreview;
		pending?: boolean;
		previewPending?: boolean;
		previewError?: string;
		denied?: boolean;
		error?: string;
	} = $props();

	const added = $derived(
		management
			? new Date(management.addedAt * 1000).toLocaleDateString(undefined, { dateStyle: 'medium' })
			: ''
	);

	function operationState(state: string): string {
		switch (state) {
			case 'pending':
				return m.review_state_pending();
			case 'running':
				return m.review_state_running();
			case 'reconciling':
				return m.review_state_reconciling();
			case 'succeeded':
				return m.review_state_succeeded();
			case 'failed':
				return m.review_state_failed();
			case 'review':
				return m.review_state_review();
			default:
				return m.review_state_unknown();
		}
	}

	function operationReason(code: string): string {
		switch (code) {
			case 'destination_collision':
				return m.review_rename_collision();
			case 'root_changed':
			case 'root_unavailable':
				return m.review_rename_reason_root();
			case 'path_invalid':
			case 'path_unsupported':
				return m.review_rename_reason_path();
			case 'no_space':
				return m.review_reason_no_space();
			case 'read_only':
				return m.review_reason_read_only();
			default:
				return m.review_rename_reason_generic();
		}
	}

	function renameReason(code: string): string {
		switch (code) {
			case 'destination_collision':
				return m.review_rename_collision();
			case 'path_invalid':
			case 'path_unsupported':
				return m.review_rename_reason_path();
			case 'root_unavailable':
			case 'root_changed':
				return m.review_rename_reason_root();
			default:
				return m.review_rename_reason_generic();
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="review-title">
	<h2 id="review-title" class="text-title text-ink">{m.review_title()}</h2>
	{#if pending}
		<p role="status" class="text-body text-ink-muted">{m.review_loading()}</p>
	{:else if denied}
		<p role="status" class="text-body text-fault">{m.review_denied()}</p>
	{:else if error}
		<p role="status" class="text-body text-fault">{error}</p>
	{:else if management}
		<dl class="grid grid-cols-2 gap-3 text-control sm:grid-cols-3">
			<div>
				<dt class="text-label text-ink-muted">{m.review_profile()}</dt>
				<dd class="text-ink">{management.policy.profile}</dd>
			</div>
			<div>
				<dt class="text-label text-ink-muted">{m.review_monitored()}</dt>
				<dd class="text-ink">{management.policy.monitored ? m.review_yes() : m.review_no()}</dd>
			</div>
			<div>
				<dt class="text-label text-ink-muted">{m.review_added()}</dt>
				<dd class="text-ink">{added}</dd>
			</div>
		</dl>
		{#if management.destination}
			<p class="text-data text-ink-muted">{management.destination.relativePath}</p>
		{:else}
			<p role="status" class="text-body text-ink-muted">{m.review_no_destination()}</p>
		{/if}
		{#if management.currentOperation}
			<p role="status" class="text-body text-ink-muted">
				{m.review_operation({ state: operationState(management.currentOperation.state) })}
				{#if management.currentOperation.reason}
					— {operationReason(management.currentOperation.reason)}
				{/if}
			</p>
		{/if}
		{#if previewPending}
			<p role="status" class="text-body text-ink-muted">{m.review_preview_loading()}</p>
		{:else if previewError}
			<p role="status" class="text-body text-fault">{previewError}</p>
		{:else if preview}
			{#if !preview.renameEnabled}
				<p role="status" class="text-body text-ink-muted">{m.review_rename_disabled()}</p>
			{:else if preview.changedCount === 0}
				<p role="status" class="text-body text-ink-muted">{m.review_rename_noop()}</p>
			{:else}
				<ul class="flex flex-col gap-2" aria-label={m.review_rename_preview()}>
					{#each preview.items as item (item.fileId)}
						<li class="flex flex-col gap-1">
							<span class="text-data text-ink-muted">{item.from.relativePath}</span>
							<span class="text-data text-ink">{item.to.relativePath}</span>
							{#if item.reason}
								<span class="text-label text-fault">{renameReason(item.reason)}</span>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		{/if}
	{/if}
</section>
