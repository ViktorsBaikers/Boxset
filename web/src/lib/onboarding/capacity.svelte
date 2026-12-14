<script lang="ts">
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Actual transfer space for waiting work. Every number here is the
	// producer's own fact carried verbatim — this step never adds,
	// subtracts or re-derives a requirement: a hardlink or a move needs
	// no extra space, a copy needs its file size plus the producer's
	// mandatory headroom, and free space that could not be read stays
	// unknown, never zero and never enough. Unless the producer's
	// evidence says sufficient and current, the status is waiting,
	// refused or stale, and the waiting work and original files are
	// preserved untouched. With no evidence at all the space reads
	// unchecked, never as a pass.
	export type TransferEvidence = {
		state: string;
		mode: string;
		requestedMode?: string;
		hardlinkOnly?: boolean;
		reason?: string;
		sizeBytes: number;
		requiredBytes: number;
		freeBytes?: number | null;
		sufficient: boolean;
		sufficientKnown: boolean;
		hardlinkSupported?: boolean;
		observedAt: number;
		rootDigest?: string;
		demandPreserved?: boolean;
	};

	type Props = {
		evidence?: TransferEvidence | null;
	};

	let { evidence }: Props = $props();

	function modeText(mode: string | undefined): string {
		switch (mode) {
			case 'hardlink':
				return m.onboarding_capacity_mode_hardlink();
			case 'copy':
				return m.onboarding_capacity_mode_copy();
			case 'rename':
				return m.onboarding_capacity_mode_rename();
			case 'none':
				return m.onboarding_capacity_mode_none();
			default:
				return m.onboarding_capacity_unknown();
		}
	}

	function reasonText(reason: string | undefined): string {
		switch (reason) {
			case 'insufficient_capacity':
				return m.onboarding_capacity_reason_insufficient();
			case 'capacity_unknown':
				return m.onboarding_capacity_reason_unknown_capacity();
			case 'hardlink_unavailable':
				return m.onboarding_capacity_reason_hardlink();
			case 'root_changed':
				return m.onboarding_capacity_reason_root_changed();
			case 'root_unavailable':
				return m.onboarding_capacity_reason_root_unavailable();
			case 'read_only':
				return m.onboarding_capacity_reason_read_only();
			case 'rename_cross_filesystem':
				return m.onboarding_capacity_reason_rename_cross();
			case 'copied_not_linked':
				return m.onboarding_capacity_copied_not_linked();
			default:
				return m.onboarding_capacity_reason_unknown();
		}
	}

	const sufficient = $derived(
		evidence != null && evidence.state === 'sufficient' && evidence.sufficient
	);
	const waiting = $derived(
		evidence != null &&
			(evidence.state === 'waiting' ||
				evidence.state === 'refused' ||
				(evidence.mode === 'none' && evidence.state !== 'stale'))
	);
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-capacity-title">
	<h2 id="onboarding-capacity-title" class="text-control">{m.onboarding_capacity_title()}</h2>
	{#if !evidence || evidence.state === 'unknown'}
		<Status>{m.onboarding_capacity_unknown()}</Status>
	{:else if evidence.state === 'stale'}
		<Status tone="fault">{m.onboarding_capacity_stale()}</Status>
		<p class="text-ink-muted">{reasonText(evidence.reason)}</p>
		<p class="text-ink-muted">{m.onboarding_capacity_fallback_recheck()}</p>
		<p class="text-ink-muted">{m.onboarding_capacity_demand_preserved()}</p>
	{:else if sufficient}
		<Status tone="done">{m.onboarding_capacity_sufficient()}</Status>
		<p class="text-ink-muted">{modeText(evidence.mode)}</p>
		{#if evidence.mode === 'copy' || evidence.reason === 'copied_not_linked'}
			<p class="text-ink-muted">{m.onboarding_capacity_copied_not_linked()}</p>
		{/if}
		{#if evidence.mode === 'rename' || evidence.mode === 'hardlink'}
			<p class="text-ink-muted">{m.onboarding_capacity_fallback_recheck()}</p>
		{/if}
	{:else if waiting}
		<Status tone="fault">
			{evidence.state === 'waiting'
				? m.onboarding_capacity_waiting()
				: m.onboarding_capacity_refused()}
		</Status>
		<p class="text-ink-muted">{m.onboarding_capacity_mode_none()}</p>
		<p class="text-ink-muted">{reasonText(evidence.reason)}</p>
		{#if evidence.hardlinkOnly}
			<p class="text-ink-muted">{m.onboarding_capacity_hardlink_only()}</p>
		{/if}
		<p class="text-ink-muted">{m.onboarding_capacity_demand_preserved()}</p>
	{:else}
		<Status>{m.onboarding_capacity_unknown()}</Status>
	{/if}

	{#if evidence && evidence.state !== 'unknown'}
		<ul class="flex flex-col gap-1">
			<li class="flex flex-wrap gap-2">
				<span class="text-ink-muted">{m.onboarding_capacity_required()}</span>
				<span>{evidence.requiredBytes}</span>
			</li>
			<li class="flex flex-wrap gap-2">
				<span class="text-ink-muted">{m.onboarding_capacity_size()}</span>
				<span>{evidence.sizeBytes}</span>
			</li>
			<li class="flex flex-wrap gap-2">
				<span class="text-ink-muted">{m.onboarding_capacity_free()}</span>
				<span>
					{evidence.freeBytes == null ? m.onboarding_capacity_free_unknown() : evidence.freeBytes}
				</span>
			</li>
		</ul>
	{/if}
</section>
