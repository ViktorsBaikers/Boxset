<script lang="ts">
	import type { AssignmentCandidate, AssignmentOutcome, Catalogue } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The existing-media adoption step. The preview is the original
	// catalogue scan's own inventory: nested candidates (media and their
	// subtitle sidecars) are listed with the folder they were found in,
	// and everything else reads present-but-not-adoptable — never
	// invented as a match. Confirming calls the original assignment
	// owner with the operator's verified correspondence for that exact
	// file and slot; the owner alone decides assigned, ambiguous or
	// blocked and issues the receipt. A guessed, duplicated, stolen or
	// drifted candidate records nothing and carries no receipt here,
	// replaying a confirmed file returns its same receipt, and no
	// outcome ever moves, copies, renames or deletes an original.
	type Props = {
		catalogue?: Catalogue | null;
		unavailable?: boolean;
		rootKey?: string;
		editable?: boolean;
		busy?: boolean;
		outcomes?: AssignmentOutcome[];
		onConfirm?: (candidate: AssignmentCandidate) => void;
	};

	let { catalogue, unavailable, rootKey, editable, busy, outcomes, onConfirm }: Props = $props();

	const generation = $derived(catalogue?.generation ?? null);
	const complete = $derived(generation != null && generation.state === 'complete');
	const stale = $derived(generation != null && generation.state !== 'complete');
	const candidates = $derived(
		(catalogue?.observations ?? []).filter((o) => o.classification === 'candidate')
	);
	const unmatched = $derived(
		(catalogue?.observations ?? []).filter((o) => o.classification !== 'candidate')
	);
	const outcomeByPath = $derived(
		new Map((outcomes ?? []).map((o) => [o.relativePath ?? '', o] as const))
	);

	let slotInputs = $state<Record<string, string>>({});
	let refInputs = $state<Record<string, string>>({});

	function kindText(kind: string): string {
		if (kind === 'media') return m.onboarding_adoption_kind_media();
		if (kind === 'subtitle') return m.onboarding_adoption_kind_subtitle();
		return m.onboarding_adoption_kind_other();
	}

	function reasonText(reason: string | undefined): string {
		switch (reason) {
			case 'correspondence_unverified':
				return m.onboarding_adoption_reason_correspondence_unverified();
			case 'duplicate_claim':
				return m.onboarding_adoption_reason_duplicate_claim();
			case 'duplicate_correspondence':
				return m.onboarding_adoption_reason_duplicate_correspondence();
			case 'ownership_conflict':
				return m.onboarding_adoption_reason_ownership_conflict();
			case 'file_identity_changed':
				return m.onboarding_adoption_reason_file_identity_changed();
			case 'destination_mismatch':
				return m.onboarding_adoption_reason_destination_mismatch();
			case 'compound_target_outside_slot':
				return m.onboarding_adoption_reason_compound_target_outside_slot();
			case 'duplicate_target':
				return m.onboarding_adoption_reason_duplicate_target();
			case 'destination_unknown':
				return m.onboarding_adoption_reason_destination_unknown();
			case 'destination_collision':
				return m.onboarding_adoption_reason_destination_collision();
			case 'root_unavailable':
				return m.onboarding_adoption_reason_root_unavailable();
			case 'root_changed':
				return m.onboarding_adoption_reason_root_changed();
			default:
				return m.onboarding_adoption_reason_unknown();
		}
	}

	function canConfirm(path: string, outcome: AssignmentOutcome | undefined): boolean {
		if (!editable || !rootKey || busy || outcome?.state === 'assigned') return false;
		const slot = Number(slotInputs[path] ?? '');
		return Number.isInteger(slot) && slot > 0 && (refInputs[path] ?? '').trim().length > 0;
	}

	function confirm(path: string, sizeBytes: number) {
		if (!rootKey) return;
		onConfirm?.({
			slotId: Number(slotInputs[path] ?? ''),
			rootKey,
			relativePath: path,
			sizeBytes,
			correspondenceRef: (refInputs[path] ?? '').trim()
		});
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-adoption-title">
	<h2 id="onboarding-adoption-title" class="text-control">{m.onboarding_adoption_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_adoption_intro()}</p>

	{#if unavailable}
		<Status tone="fault">{m.onboarding_adoption_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_adoption_unavailable_next()}</p>
	{:else if !catalogue || !generation}
		<Status>{m.onboarding_adoption_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_adoption_unchecked_next()}</p>
	{:else if stale}
		<Status tone="fault">{m.onboarding_adoption_stale()}</Status>
		<p class="text-ink-muted">{m.onboarding_adoption_stale_next()}</p>
	{:else if complete}
		{#if candidates.length === 0}
			<Status>{m.onboarding_adoption_unchecked()}</Status>
			<p class="text-ink-muted">{m.onboarding_adoption_unchecked_next()}</p>
		{:else}
			<h3 class="text-control">{m.onboarding_adoption_candidates()}</h3>
			{#if editable && !rootKey}
				<p class="text-ink-muted">{m.onboarding_adoption_root_missing()}</p>
			{/if}
			<ul class="flex flex-col gap-2">
				{#each candidates as observation (observation.rawRelativePath)}
					{@const outcome = outcomeByPath.get(observation.rawRelativePath)}
					<li class="rounded-board border border-rule bg-board p-3">
						<span class="text-control text-ink">{observation.rawRelativePath}</span>
						<span class="text-data text-ink-muted">
							{kindText(observation.kind)} · {observation.sizeBytes}
						</span>
						{#if outcome?.state === 'assigned' && outcome.receipt}
							<div class="mt-1">
								<Status tone="done">
									{m.onboarding_adoption_assigned({ receipt: outcome.receipt })}
								</Status>
							</div>
						{:else}
							{#if outcome && outcome.state !== 'assigned'}
								<div class="mt-1">
									<Status tone="fault">{reasonText(outcome.reason)}</Status>
								</div>
							{/if}
							{#if editable && rootKey}
								<form
									class="mt-2 flex flex-wrap items-end gap-3"
									onsubmit={(event) => {
										event.preventDefault();
										confirm(observation.rawRelativePath, observation.sizeBytes);
									}}
								>
									<label class="flex flex-col gap-1 text-label text-ink-muted">
										{m.onboarding_adoption_slot_label({
											path: observation.rawRelativePath
										})}
										<input
											type="number"
											min="1"
											step="1"
											class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
											bind:value={slotInputs[observation.rawRelativePath]}
											disabled={busy}
										/>
									</label>
									<label class="flex flex-col gap-1 text-label text-ink-muted">
										{m.onboarding_adoption_ref_label({
											path: observation.rawRelativePath
										})}
										<input
											type="text"
											class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
											bind:value={refInputs[observation.rawRelativePath]}
											disabled={busy}
										/>
									</label>
									<Button
										type="submit"
										disabled={!canConfirm(observation.rawRelativePath, outcome)}
									>
										{m.onboarding_adoption_confirm()}
									</Button>
								</form>
							{/if}
						{/if}
					</li>
				{/each}
			</ul>
		{/if}

		{#if unmatched.length > 0}
			<h3 class="text-control">{m.onboarding_adoption_unmatched()}</h3>
			<p class="text-ink-muted">{m.onboarding_adoption_unmatched_note()}</p>
			<ul class="flex flex-col gap-1">
				{#each unmatched as observation (observation.rawRelativePath)}
					<li class="flex flex-wrap gap-2">
						<span>{observation.rawRelativePath}</span>
						<span class="text-ink-muted">{kindText(observation.kind)}</span>
					</li>
				{/each}
			</ul>
		{/if}
	{/if}

	<p class="text-ink-muted">{m.onboarding_adoption_preserved()}</p>
</section>
