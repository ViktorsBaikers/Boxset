<script lang="ts">
	import type { ClientView, PathMappingDecision } from '../api';
	import Clients from '../settings/clients.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The download-client step. Saving reuses the settings client form
	// unchanged: it is built from the client's own declared schema fields
	// and saves through the same authorized create/patch owner, so no
	// onboarding copy of the field inventory exists. The path check below
	// is independent evidence: reaching the client never certifies that
	// its download paths land in the configured folders, and a mismatch
	// blocks only work that uses those paths — the saved settings and
	// the form above stay exactly as they are. With no mapping decision
	// from the producer the paths read unchecked, never verified.
	type Props = {
		clientId?: string;
		mapping?: PathMappingDecision | null;
		routeCapability?: string;
		onSaved?: (client: ClientView) => void;
	};

	let { clientId, mapping, routeCapability, onSaved }: Props = $props();

	const mismatch = $derived(mapping != null && !mapping.verified);
	const linesUp = $derived(mapping != null && mapping.verified);
	const routeNotCurrent = $derived(routeCapability !== undefined && routeCapability !== 'current');

	function reasonText(reason: NonNullable<PathMappingDecision['reasons']>[number]): string {
		const code = reason.code ?? '';
		const field = reason.field ?? '';
		if (/^[a-z_]+$/.test(code) && /^[a-zA-Z]+$/.test(field))
			return m.onboarding_downloader_mapping_reason({ code, field });
		return m.onboarding_downloader_mapping_reason_unknown();
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-downloader-title">
	<h2 id="onboarding-downloader-title" class="text-control">{m.onboarding_downloader_title()}</h2>
	<Clients {clientId} onchanged={(client: ClientView) => onSaved?.(client)} />

	<h3 id="onboarding-downloader-mapping-title" class="text-control">
		{m.onboarding_downloader_mapping_title()}
	</h3>
	{#if linesUp}
		<Status tone="done">{m.onboarding_downloader_mapping_ok()}</Status>
	{:else if mismatch}
		<Status tone="fault">{m.onboarding_downloader_mapping_mismatch()}</Status>
		{#each mapping?.reasons ?? [] as reason, i (reason.code + ':' + reason.field + ':' + i)}
			<p class="text-ink-muted">{reasonText(reason)}</p>
		{/each}
	{:else if routeNotCurrent}
		<Status>{m.onboarding_downloader_mapping_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_downloader_mapping_route()}</p>
	{:else}
		<Status>{m.onboarding_downloader_mapping_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_downloader_mapping_unchecked_next()}</p>
	{/if}
</section>
