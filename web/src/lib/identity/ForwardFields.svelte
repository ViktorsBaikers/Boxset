<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		bindIdentity,
		configureIdentityForward,
		getIdentityForward,
		type IdentityForward,
		type IdentityForwardInput
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { editable }: { editable: boolean } = $props();

	let loading = $state(true);
	let loadError = $state('');
	let busy = $state(false);
	let saveError = $state('');
	let saved = $state(false);
	let current = $state<IdentityForward | null>(null);

	let enabled = $state(true);
	let issuer = $state('');
	let providerIdText = $state('');
	let peersText = $state('');
	let subjectHeader = $state('');
	let groupsHeader = $state('');
	let mappingsText = $state('');

	let bindUserId = $state('');
	let bindSubject = $state('');
	let bindBusy = $state(false);
	let bindError = $state('');
	let bound = $state(false);

	const configured = $derived(current?.state === 'current' && current.config != null);
	const configId = $derived(current?.config?.id ?? 0);

	function failureText(cause: unknown): string {
		if (cause instanceof ApiError && cause.status === 401) return m.session_required();
		if (cause instanceof ApiError && cause.status === 403) return m.identity_denied();
		if (cause instanceof ApiError && cause.status === 409) return m.identity_conflict();
		if (cause instanceof ApiError && cause.code === 'forward_config_invalid')
			return m.forward_save_failed();
		return m.forward_save_failed();
	}

	function apply(forward: IdentityForward) {
		current = forward;
		const cfg = forward.config;
		if (!cfg) return;
		enabled = cfg.enabled;
		issuer = cfg.issuer;
		providerIdText = cfg.providerId ? String(cfg.providerId) : '';
		peersText = cfg.trustedPeers.join('\n');
		subjectHeader = cfg.subjectHeader;
		groupsHeader = cfg.groupsHeader;
		mappingsText = cfg.groupMappings
			.map((mapping) => `${mapping.group}=${mapping.role}`)
			.join('\n');
	}

	async function load() {
		apply(await getIdentityForward());
	}

	onMount(async () => {
		if (!editable) {
			loading = false;
			return;
		}
		try {
			await load();
		} catch (cause) {
			loadError =
				cause instanceof ApiError && cause.status === 401
					? m.session_required()
					: m.identity_error();
		} finally {
			loading = false;
		}
	});

	function parseMappings() {
		const mappings: { group: string; role: 'admin' | 'member' | 'viewer' }[] = [];
		for (const line of mappingsText.split('\n')) {
			const trimmed = line.trim();
			if (!trimmed) continue;
			const at = trimmed.indexOf('=');
			if (at <= 0) return null;
			const role = trimmed.slice(at + 1).trim();
			if (role !== 'admin' && role !== 'member' && role !== 'viewer') return null;
			mappings.push({ group: trimmed.slice(0, at).trim(), role });
		}
		return mappings;
	}

	async function save(event: SubmitEvent) {
		event.preventDefault();
		saveError = '';
		saved = false;
		const mappings = parseMappings();
		const peers = peersText
			.split('\n')
			.map((line) => line.trim())
			.filter(Boolean);
		const providerId = providerIdText.trim() === '' ? undefined : Number(providerIdText);
		if (
			!mappings ||
			peers.length === 0 ||
			(providerId !== undefined && !Number.isInteger(providerId))
		) {
			saveError = m.forward_save_failed();
			return;
		}
		const input: IdentityForwardInput = {
			requestId: crypto.randomUUID(),
			enabled,
			issuer: issuer.trim(),
			...(providerId !== undefined ? { providerId } : {}),
			trustedPeers: peers,
			subjectHeader: subjectHeader.trim(),
			groupsHeader: groupsHeader.trim(),
			groupsEncoding: 'json_array',
			groupMappings: mappings
		};
		if (configured && current?.config) input.expectedRevision = current.config.revision;
		busy = true;
		try {
			apply(await configureIdentityForward(input));
			saved = true;
		} catch (cause) {
			saveError = failureText(cause);
		} finally {
			busy = false;
		}
	}

	async function bind(event: SubmitEvent) {
		event.preventDefault();
		bindError = '';
		bound = false;
		const userId = Number(bindUserId);
		if (!Number.isInteger(userId) || userId <= 0 || !bindSubject.trim() || configId <= 0) {
			bindError = m.forward_save_failed();
			return;
		}
		bindBusy = true;
		try {
			await bindIdentity({
				requestId: crypto.randomUUID(),
				forwardConfigId: configId,
				userId,
				subject: bindSubject.trim()
			});
			bound = true;
		} catch (cause) {
			bindError = failureText(cause);
		} finally {
			bindBusy = false;
		}
	}
</script>

<section aria-labelledby="forward-title" class="flex flex-col gap-4">
	<h2 id="forward-title" class="text-title text-ink">{m.forward_title()}</h2>
	<p class="text-body text-ink-muted">{m.forward_intro()}</p>

	{#if loading}
		<Status>{m.identity_loading()}</Status>
	{:else if loadError}
		<Status tone="fault">{loadError}</Status>
	{:else if !editable}
		<Status>{m.identity_denied()}</Status>
	{:else}
		{#if !configured}
			<Status>{m.forward_absent()}</Status>
		{/if}
		<form class="flex flex-col gap-4" onsubmit={save}>
			<label class="flex items-center gap-2 text-body text-ink">
				<input type="checkbox" bind:checked={enabled} />
				{m.forward_enabled()}
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				m.forward_issuer()
				<input
					id="forward-issuer"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={issuer}
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				m.forward_provider_id()
				<span class="text-data text-ink-dim">m.forward_provider_id_hint()</span>
				<input
					id="forward-provider-id"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={providerIdText}
					inputmode="numeric"
				/>
			</label>
			<div class="flex flex-col gap-1">
				<label for="forward-peers" class="text-control text-ink">{m.forward_peers()}</label>
				<p id="forward-peers-description" class="text-data text-ink-muted">
					{m.forward_peers_hint()}
				</p>
				<textarea
					id="forward-peers"
					aria-describedby="forward-peers-description"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					rows="3"
					bind:value={peersText}
					required></textarea>
			</div>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				m.forward_subject_header()
				<input
					id="forward-subject-header"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={subjectHeader}
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				m.forward_groups_header()
				<input
					id="forward-groups-header"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={groupsHeader}
					required
				/>
			</label>
			<div class="flex flex-col gap-1">
				<label for="forward-mappings" class="text-control text-ink">{m.forward_mappings()}</label>
				<p id="forward-mappings-description" class="text-data text-ink-muted">
					{m.forward_mappings_hint()}
				</p>
				<textarea
					id="forward-mappings"
					aria-describedby="forward-mappings-description"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					rows="4"
					bind:value={mappingsText}></textarea>
			</div>
			{#if saveError}
				<Status tone="fault">{saveError}</Status>
			{/if}
			{#if saved}
				<Status>{m.forward_saved()}</Status>
			{/if}
			<Button type="submit" disabled={busy}>{m.forward_save()}</Button>
		</form>

		{#if configured}
			<form class="flex flex-col gap-4" onsubmit={bind}>
				<h3 class="text-subtitle text-ink">{m.forward_bind_title()}</h3>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					m.forward_bind_user()
					<input
						id="forward-bind-user"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={bindUserId}
						inputmode="numeric"
						required
					/>
				</label>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					m.forward_bind_subject()
					<input
						id="forward-bind-subject"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={bindSubject}
						required
					/>
				</label>
				{#if bindError}
					<Status tone="fault">{bindError}</Status>
				{/if}
				{#if bound}
					<Status>{m.forward_bound()}</Status>
				{/if}
				<Button type="submit" disabled={bindBusy}>{m.forward_bind_button()}</Button>
			</form>
		{/if}
	{/if}
</section>
