<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import type { components } from '../api.gen';

	type MovieManagement = components['schemas']['MovieManagement'];
	type RenamePreview = components['schemas']['RenamePreview'];
	type ImportReviewPage = components['schemas']['ImportReviewPage'];
	type ImportReviewItem = components['schemas']['ImportReviewItem'];
	type AcceptedCorrection = components['schemas']['AcceptedCorrection'];

	let {
		management,
		preview,
		review,
		correction,
		pending = false,
		previewPending = false,
		previewError = '',
		reviewPending = false,
		reviewError = '',
		correctionPending = false,
		correctionError = '',
		denied = false,
		error = '',
		selectedSlot = null,
		onCorrection
	}: {
		management?: MovieManagement;
		preview?: RenamePreview;
		review?: ImportReviewPage;
		correction?: AcceptedCorrection;
		pending?: boolean;
		previewPending?: boolean;
		previewError?: string;
		reviewPending?: boolean;
		reviewError?: string;
		correctionPending?: boolean;
		correctionError?: string;
		denied?: boolean;
		error?: string;
		selectedSlot?: number | null;
		onCorrection?: (slotId: number) => void;
	} = $props();

	let selectedOrdinal = $state<number | null>(null);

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

	function importKind(item: ImportReviewItem): string {
		switch (item.kind) {
			case 'matched':
				return m.review_import_kind_matched();
			case 'unmatched':
				return m.review_import_kind_unmatched();
			case 'conflicting':
				return m.review_import_kind_conflicting();
			case 'technical_unknown':
				return m.review_import_kind_technical_unknown();
			case 'removed':
				return m.review_import_kind_removed();
			default:
				return m.review_import_kind_blocked();
		}
	}

	function importReason(code: string): string {
		switch (code) {
			case 'orphan_file':
				return m.review_import_reason_orphan();
			case 'wrong_client_observation':
				return m.review_import_reason_wrong_client();
			case 'multiple_features':
				return m.review_import_reason_multiple_features();
			case 'identity_conflict':
				return m.review_import_reason_conflict();
			case 'ordinal_ambiguous':
				return m.review_import_reason_ordinal();
			case 'probe_admission_missing':
				return m.review_import_reason_probe_unadmitted();
			case 'technical_unknown':
				return m.review_import_reason_technical_unknown();
			case 'target_stale':
				return m.review_import_reason_target();
			case 'fence_conflict':
				return m.review_import_reason_fence();
			case 'file_quality_not_allowed':
				return m.review_import_reason_quality();
			case 'source_outside_root':
				return m.review_import_reason_root();
			default:
				return m.review_import_reason_generic();
		}
	}

	function correctionOutcome(outcome: string): string {
		switch (outcome) {
			case 'succeeded':
				return m.review_correction_succeeded();
			case 'failed':
				return m.review_correction_failed();
			case 'remaining_fault':
				return m.review_correction_remaining();
			case 'reconciling':
				return m.review_correction_reconciling();
			default:
				return m.review_correction_unknown();
		}
	}

	function select(item: ImportReviewItem) {
		selectedOrdinal = item.ordinal;
		onCorrection?.(item.slotId);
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
		<section class="flex flex-col gap-2" aria-labelledby="review-import-title">
			<h3 id="review-import-title" class="text-label text-ink">{m.review_import_title()}</h3>
			{#if reviewPending}
				<p role="status" class="text-body text-ink-muted">{m.review_import_loading()}</p>
			{:else if reviewError}
				<p role="status" class="text-body text-fault">{reviewError}</p>
			{:else if review}
				<p role="status" class="text-data text-ink-muted">
					{m.review_import_showing({
						shown: String(review.items.length),
						total: String(review.total)
					})}
				</p>
				{#if review.items.length === 0}
					<p class="text-body text-ink-muted">{m.review_import_empty()}</p>
				{:else}
					<ul class="flex flex-col gap-1" aria-label={m.review_import_list()}>
						{#each review.items as item (item.ordinal)}
							<li>
								<button
									type="button"
									class="flex w-full flex-col gap-1 rounded-control border border-rule bg-board p-3 text-start hover:border-rule-strong"
									aria-pressed={selectedSlot === null
										? selectedOrdinal === item.ordinal
										: selectedSlot === item.slotId}
									disabled={correctionPending}
									onclick={() => select(item)}
								>
									<span class="text-control text-ink">{importKind(item)}</span>
									{#if item.reason}
										<span class="text-label text-ink-muted">{importReason(item.reason)}</span>
									{/if}
								</button>
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
			{#if correctionPending}
				<p role="status" class="text-body text-ink-muted">{m.review_correction_pending()}</p>
			{:else if correctionError}
				<p role="status" class="text-body text-fault">{correctionError}</p>
			{:else if correction}
				<div class="flex flex-col gap-1 rounded-control border border-rule p-3">
					<p role="status" class="text-control text-ink">
						{m.review_correction_accepted({ id: String(correction.id) })}
					</p>
					<ul class="flex flex-col gap-1" aria-label={m.review_correction_members()}>
						{#each correction.members as member (member.slotId)}
							<li class="text-data text-ink-muted">
								{correctionOutcome(member.outcome)}
								{#if member.evidence}
									— {member.evidence}
								{/if}
							</li>
						{/each}
					</ul>
				</div>
			{/if}
		</section>
	{/if}
</section>
