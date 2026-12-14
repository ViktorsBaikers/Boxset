<script lang="ts">
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The media-server step. Every state is the media-server owner's own
	// fact carried verbatim: saved is not connected, a refresh reply is
	// not a catalogue sighting, and a catalogue sighting is not proof
	// the server can play the file — each reads in its own words with
	// its own next action. Pending, partial, denied, unavailable,
	// expired, revoked, unsupported, failed and unknown never borrow
	// the connected wording, and an unrecognised state reads unknown,
	// never connected. With no evidence at all the step reads
	// unconfigured: no media-server settings producer is wired into
	// this page yet, so nothing here invents a save or a connection
	// the owner has not reported.
	export type MediaServerEvidence = {
		state: string;
		reason?: string;
		kind?: string;
	};

	type Props = {
		evidence?: MediaServerEvidence | null;
	};

	let { evidence }: Props = $props();

	function kindText(kind: string | undefined): string | undefined {
		switch (kind) {
			case 'plex':
				return 'Plex';
			case 'jellyfin':
				return 'Jellyfin';
			case 'emby':
				return 'Emby';
			default:
				return undefined;
		}
	}

	function reasonText(reason: string | undefined): string | undefined {
		switch (reason) {
			case 'pin_changed':
				return m.onboarding_media_reason_pin_changed();
			case 'provider_rejected':
				return m.onboarding_media_reason_rejected();
			case 'invalid_target':
				return m.onboarding_media_reason_invalid();
			case 'disabled':
				return m.onboarding_media_reason_disabled();
			case 'path_invisible':
				return m.onboarding_media_reason_path_invisible();
			case 'lost_ack':
				return m.onboarding_media_reason_lost_ack();
			default:
				return undefined;
		}
	}

	const state = $derived(evidence?.state ?? 'unconfigured');
	const kind = $derived(kindText(evidence?.kind));
	const reason = $derived(reasonText(evidence?.reason));
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-media-title">
	<h2 id="onboarding-media-title" class="text-control">{m.onboarding_media_title()}</h2>
	{#if kind}
		<p class="text-ink-muted">{m.onboarding_media_kind({ kind })}</p>
	{/if}
	{#if state === 'unconfigured'}
		<Status>{m.onboarding_media_unconfigured()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unconfigured_next()}</p>
	{:else if state === 'connecting' || state === 'pending'}
		<Status>{m.onboarding_media_connecting()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_pending_next()}</p>
	{:else if state === 'configured'}
		<Status>{m.onboarding_media_configured()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_configured_next()}</p>
	{:else if state === 'connected'}
		<Status tone="done">{m.onboarding_media_connected()}</Status>
	{:else if state === 'acknowledged_unobserved' || state === 'acknowledged'}
		<Status>{m.onboarding_media_acknowledged()}</Status>
	{:else if state === 'observed'}
		<Status tone="done">{m.onboarding_media_observed()}</Status>
	{:else if state === 'delayed'}
		<Status>{m.onboarding_media_delayed()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_pending_next()}</p>
	{:else if state === 'denied' || state === 'refused'}
		<Status tone="fault">{m.onboarding_media_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_denied_next()}</p>
	{:else if state === 'unavailable'}
		<Status tone="fault">{m.onboarding_media_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unavailable_next()}</p>
	{:else if state === 'expired'}
		<Status tone="fault">{m.onboarding_media_expired()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_expired_next()}</p>
	{:else if state === 'revoked'}
		<Status tone="fault">{m.onboarding_media_revoked()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_revoked_next()}</p>
	{:else if state === 'unsupported'}
		<Status tone="fault">{m.onboarding_media_unsupported()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unsupported_next()}</p>
	{:else if state === 'failed'}
		<Status tone="fault">{m.onboarding_media_failed()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unknown_next()}</p>
	{:else if state === 'reconciling'}
		<Status>{m.onboarding_media_reconciling()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unknown_next()}</p>
	{:else}
		<Status>{m.onboarding_media_unknown()}</Status>
		<p class="text-ink-muted">{m.onboarding_media_unknown_next()}</p>
	{/if}
	{#if reason}
		<p class="text-ink-muted">{reason}</p>
	{/if}
	<p class="text-ink-muted">{m.onboarding_media_no_certify()}</p>
</section>
