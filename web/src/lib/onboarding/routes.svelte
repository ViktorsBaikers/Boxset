<script lang="ts">
	import type { OnboardingRoute } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Actual folder-route facts for one exact configured root. Every fact
	// stays independent text: a read-only or stale route never reads as
	// working, and an unavailable check never reads as an empty folder.
	type Props = {
		state: 'loading' | 'denied' | 'error' | 'ready';
		evidence?: OnboardingRoute;
		onRetry?: () => void;
	};

	let { state, evidence, onRetry }: Props = $props();

	function capabilityText(capability: string | undefined): string {
		switch (capability) {
			case 'pending':
				return m.onboarding_capability_pending();
			case 'current':
				return m.onboarding_capability_current();
			case 'stale':
				return m.onboarding_capability_stale();
			case 'failed':
				return m.onboarding_capability_failed();
			case 'partial':
				return m.onboarding_capability_partial();
			case 'unknown':
				return m.onboarding_capability_unknown();
			default:
				return m.onboarding_capability_unchecked();
		}
	}

	function stateText(value: string | undefined): string {
		switch (value) {
			case 'available':
				return m.onboarding_route_state_available();
			case 'read_only':
				return m.onboarding_route_state_read_only();
			case 'unavailable':
				return m.onboarding_route_state_unavailable();
			default:
				return m.onboarding_route_unknown();
		}
	}

	function hardlinkText(value: string | undefined): string {
		switch (value) {
			case 'supported':
				return m.onboarding_route_hardlink_supported();
			case 'unsupported':
				return m.onboarding_route_hardlink_unsupported();
			default:
				return m.onboarding_route_unknown();
		}
	}

	function binText(value: string | undefined): string {
		switch (value) {
			case 'same_filesystem':
				return m.onboarding_route_bin_same();
			case 'cross_filesystem':
				return m.onboarding_route_bin_cross();
			case 'unsupported':
				return m.onboarding_route_bin_unsupported();
			default:
				return m.onboarding_route_unknown();
		}
	}

	function caseText(value: string | undefined): string {
		switch (value) {
			case 'sensitive':
				return m.onboarding_route_case_sensitive();
			case 'insensitive':
				return m.onboarding_route_case_insensitive();
			default:
				return m.onboarding_route_unknown();
		}
	}

	function normalizeText(value: string | undefined): string {
		switch (value) {
			case 'none':
				return m.onboarding_route_normalize_none();
			case 'nfd':
				return m.onboarding_route_normalize_nfd();
			default:
				return m.onboarding_route_unknown();
		}
	}

	function reasonText(reason: { code: string; params?: string[] | null }): string {
		switch (reason.code) {
			case 'route_unobserved':
				return m.onboarding_route_reason_unobserved();
			case 'route_revision':
				return m.onboarding_route_reason_revision();
			case 'route_stale':
				return m.onboarding_route_reason_stale();
			case 'route_read_only':
				return m.onboarding_route_reason_read_only();
			case 'route_unavailable':
				return m.onboarding_route_reason_unavailable();
			case 'route_residual': {
				const evidence = reason.params?.[0] ?? '';
				return /^[a-z_]+$/.test(evidence)
					? m.onboarding_route_reason_residual({ evidence })
					: m.onboarding_route_reason_unknown();
			}
			default:
				return m.onboarding_route_reason_unknown();
		}
	}

	const facts = $derived(
		evidence
			? [
					{ label: m.onboarding_route_state(), value: stateText(evidence.state) },
					{
						label: m.onboarding_route_writable(),
						value: evidence.writable
							? m.onboarding_route_writable_yes()
							: m.onboarding_route_writable_no()
					},
					{ label: m.onboarding_route_hardlink(), value: hardlinkText(evidence.hardlink) },
					{ label: m.onboarding_route_bin(), value: binText(evidence.binRename) },
					{ label: m.onboarding_route_case(), value: caseText(evidence.case) },
					{ label: m.onboarding_route_normalize(), value: normalizeText(evidence.normalize) },
					{
						label: m.onboarding_route_inode(),
						value: evidence.inodeStable
							? m.onboarding_route_inode_stable()
							: m.onboarding_route_inode_unstable()
					}
				]
			: []
	);
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-route-title">
	<h2 id="onboarding-route-title" class="text-control">{m.onboarding_route_title()}</h2>
	{#if state === 'loading'}
		<Status>{m.onboarding_route_loading()}</Status>
	{:else if state === 'denied'}
		<Status tone="fault">{m.onboarding_route_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_route_denied_next()}</p>
	{:else if state === 'error' || !evidence}
		<Status tone="fault">{m.onboarding_route_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_route_unavailable_next()}</p>
		{#if onRetry}
			<Button onclick={() => onRetry?.()}>{m.onboarding_retry()}</Button>
		{/if}
	{:else}
		{#if evidence.capability === 'current'}
			<Status tone="done">{capabilityText(evidence.capability)}</Status>
		{:else if evidence.capability === 'stale' || evidence.capability === 'failed' || evidence.capability === 'partial' || evidence.capability === 'unknown'}
			<Status tone="fault">{capabilityText(evidence.capability)}</Status>
		{:else}
			<Status>{capabilityText(evidence.capability)}</Status>
		{/if}
		<ul class="flex flex-col gap-1">
			{#each facts as fact (fact.label)}
				<li class="flex flex-wrap gap-2">
					<span class="text-ink-muted">{fact.label}</span>
					<span>{fact.value}</span>
				</li>
			{/each}
		</ul>
		{#each evidence.reasons ?? [] as reason, i (reason.code + ':' + i)}
			<p class="text-ink-muted">{reasonText(reason)}</p>
		{/each}
	{/if}
</section>
