<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		bindIdentity,
		configureIdentityProvider,
		createIdentityProvider,
		listIdentityBindings,
		listIdentityProviders,
		unbindIdentity,
		type IdentityBinding,
		type IdentityProvider,
		type IdentityProviderInput
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let { editable }: { editable: boolean } = $props();

	let providers = $state<IdentityProvider[]>([]);
	let loading = $state(true);
	let loadError = $state('');
	let busy = $state(false);
	let saveError = $state('');
	let saved = $state(false);

	// The form edits the selected provider, or creates a new one while
	// editingId is 0. The client secret field is write-only: blank keeps
	// the sealed secret on configure and sends none on create.
	let editingId = $state(0);
	let expectedRevision = $state(0);
	let enabled = $state(true);
	let kind = $state('keycloak');
	let displayName = $state('');
	let issuer = $state('');
	let clientId = $state('');
	let clientSecret = $state('');
	let credentialConfigured = $state(false);
	let authStyle = $state('client_secret_basic');
	let groupSource = $state('id_token');
	let groupClaim = $state('groups');
	let userInfoUrl = $state('');
	let scopesText = $state('openid');
	let algorithmsText = $state('RS256');
	let mappingsText = $state('');

	// Binding form: link one exact provider subject to one existing account.
	let bindProviderId = $state(0);
	let bindUserId = $state('');
	let bindSubject = $state('');
	let bindBusy = $state(false);
	let bindError = $state('');
	let bound = $state(false);
	let bindings = $state<IdentityBinding[]>([]);
	let unbindError = $state('');

	function failureText(cause: unknown, fallback: () => string): string {
		if (cause instanceof ApiError && cause.status === 401) return m.session_required();
		if (cause instanceof ApiError && cause.status === 403) return m.identity_denied();
		if (cause instanceof ApiError && cause.status === 409) return m.identity_conflict();
		if (cause instanceof ApiError && cause.code === 'secret_required')
			return m.identity_save_failed();
		return fallback();
	}

	function apply(provider: IdentityProvider) {
		editingId = provider.id;
		expectedRevision = provider.revision;
		enabled = provider.enabled;
		kind = provider.kind;
		displayName = provider.displayName;
		issuer = provider.issuer;
		clientId = provider.clientId;
		clientSecret = '';
		credentialConfigured = provider.credentialConfigured;
		authStyle = provider.authStyle;
		groupSource = provider.groupSource;
		groupClaim = provider.groupClaim;
		userInfoUrl = provider.userInfoUrl ?? '';
		scopesText = provider.scopes.join(' ');
		algorithmsText = provider.signingAlgorithms.join(', ');
		mappingsText = provider.groupMappings
			.map((mapping) => `${mapping.group}=${mapping.role}`)
			.join('\n');
	}

	function resetForm() {
		editingId = 0;
		expectedRevision = 0;
		enabled = true;
		kind = 'keycloak';
		displayName = '';
		issuer = '';
		clientId = '';
		clientSecret = '';
		credentialConfigured = false;
		authStyle = 'client_secret_basic';
		groupSource = 'id_token';
		groupClaim = 'groups';
		userInfoUrl = '';
		scopesText = 'openid';
		algorithmsText = 'RS256';
		mappingsText = '';
	}

	async function load() {
		providers = (await listIdentityProviders()).items;
		if (providers.length > 0 && editingId === 0) {
			const first = providers[0];
			if (first) {
				apply(first);
				bindProviderId = first.id;
			}
		}
	}

	onMount(async () => {
		if (!editable) {
			loading = false;
			return;
		}
		try {
			await load();
		} catch (cause) {
			loadError = failureText(cause, m.identity_error);
		} finally {
			loading = false;
		}
	});

	function formInput(): IdentityProviderInput {
		const groupMappings = mappingsText
			.split('\n')
			.map((line) => line.trim())
			.filter((line) => line !== '')
			.map((line) => {
				const [group, role] = line.split('=');
				return {
					group: (group ?? '').trim(),
					role: (role ?? '').trim() as NonNullable<
						IdentityProviderInput['groupMappings']
					>[number]['role']
				};
			});
		return {
			requestId: crypto.randomUUID(),
			...(editingId > 0 ? { expectedRevision } : {}),
			enabled,
			kind: kind as IdentityProviderInput['kind'],
			displayName,
			issuer,
			clientId,
			...(clientSecret !== '' ? { clientSecret } : {}),
			authStyle: authStyle as IdentityProviderInput['authStyle'],
			groupSource: groupSource as IdentityProviderInput['groupSource'],
			groupClaim,
			...(userInfoUrl.trim() !== '' ? { userInfoUrl: userInfoUrl.trim() } : {}),
			scopes: scopesText.split(/\s+/).filter((scope) => scope !== ''),
			signingAlgorithms: algorithmsText
				.split(',')
				.map((alg) => alg.trim())
				.filter((alg) => alg !== ''),
			groupMappings
		};
	}

	async function save(event: SubmitEvent) {
		event.preventDefault();
		busy = true;
		saveError = '';
		saved = false;
		try {
			const input = formInput();
			const record =
				editingId > 0
					? await configureIdentityProvider(editingId, input)
					: await createIdentityProvider(input);
			await load();
			apply(record);
			saved = true;
		} catch (cause) {
			saveError = failureText(cause, m.identity_save_failed);
		} finally {
			busy = false;
		}
	}

	async function refreshBindings() {
		const userId = Number(bindUserId);
		if (!Number.isInteger(userId) || userId <= 0) {
			bindings = [];
			return;
		}
		try {
			bindings = (await listIdentityBindings(userId)).items;
		} catch (cause) {
			unbindError = failureText(cause, m.identity_bind_failed);
		}
	}

	async function bind(event: SubmitEvent) {
		event.preventDefault();
		bindBusy = true;
		bindError = '';
		bound = false;
		try {
			await bindIdentity({
				requestId: crypto.randomUUID(),
				providerId: bindProviderId,
				userId: Number(bindUserId),
				subject: bindSubject
			});
			bound = true;
			await refreshBindings();
		} catch (cause) {
			bindError = failureText(cause, m.identity_bind_failed);
		} finally {
			bindBusy = false;
		}
	}

	async function unbind(binding: IdentityBinding) {
		unbindError = '';
		try {
			await unbindIdentity(binding.id, {
				requestId: crypto.randomUUID(),
				expectedRevision: binding.revision
			});
			await refreshBindings();
		} catch (cause) {
			unbindError = failureText(cause, m.identity_bind_failed);
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="identity-title">
	<h2 id="identity-title" class="text-title text-ink">{m.identity_title()}</h2>
	<p class="text-body text-ink-muted">{m.identity_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.identity_denied()}</Status>
	{:else if loading}
		<Status>{m.identity_loading()}</Status>
	{:else if loadError}
		<Status tone="fault">{loadError}</Status>
	{:else}
		{#if providers.length === 0}
			<Status>{m.identity_empty()}</Status>
		{/if}
		<form class="flex flex-col gap-2" onsubmit={save}>
			{#if providers.length > 0}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.identity_title()}
					<select
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						value={editingId}
						onchange={(event) => {
							const id = Number(event.currentTarget.value);
							const provider = providers.find((item) => item.id === id);
							if (provider) apply(provider);
						}}
					>
						{#each providers as provider (provider.id)}
							<option value={provider.id}>{provider.displayName}</option>
						{/each}
					</select>
				</label>
			{/if}
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_display_name()}
				<input
					id="identity-display-name"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={displayName}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_issuer()}
				<input
					id="identity-issuer"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={issuer}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_client_id()}
				<input
					id="identity-client-id"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={clientId}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_client_secret()}
				{#if credentialConfigured}
					<span class="text-data">{m.identity_client_secret_keep()}</span>
				{/if}
				<input
					id="identity-client-secret"
					type="password"
					autocomplete="new-password"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={clientSecret}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_kind()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={kind}
				>
					<option value="authelia">Authelia</option>
					<option value="authentik">Authentik</option>
					<option value="keycloak">Keycloak</option>
					<option value="pocket_id">Pocket ID</option>
				</select>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_auth_style()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={authStyle}
				>
					<option value="none">none</option>
					<option value="client_secret_basic">client_secret_basic</option>
					<option value="client_secret_post">client_secret_post</option>
				</select>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_group_source()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={groupSource}
				>
					<option value="id_token">id_token</option>
					<option value="userinfo">userinfo</option>
				</select>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_group_claim()}
				<input
					id="identity-group-claim"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={groupClaim}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_userinfo_url()}
				<input
					id="identity-userinfo-url"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={userInfoUrl}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_scopes()}
				<input
					id="identity-scopes"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={scopesText}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_signing_algorithms()}
				<input
					id="identity-algorithms"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={algorithmsText}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_group_mappings()}
				<textarea
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					rows="3"
					bind:value={mappingsText}
					aria-label="Group mappings, one group=role per line"></textarea>
			</label>
			<label class="flex items-center gap-2 text-label text-ink-muted">
				<input type="checkbox" bind:checked={enabled} />
				{m.identity_enabled()}
			</label>
			<div class="flex gap-2">
				<Button type="submit" variant="primary" disabled={busy}>{m.identity_save()}</Button>
				{#if editingId > 0}
					<Button
						type="button"
						disabled={busy}
						onclick={() => {
							resetForm();
							saved = false;
							saveError = '';
						}}>{m.identity_create()}</Button
					>
				{/if}
			</div>
		</form>
		{#if saveError}
			<Status tone="fault">{saveError}</Status>
		{/if}
		{#if saved}
			<Status tone="done">{m.identity_saved()}</Status>
		{/if}

		<h3 class="text-headline text-ink">{m.identity_bind_title()}</h3>
		<p class="text-body text-ink-muted">{m.identity_bind_intro()}</p>
		<form class="flex flex-col gap-2" onsubmit={bind}>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_title()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={bindProviderId}
				>
					{#each providers as provider (provider.id)}
						<option value={provider.id}>{provider.displayName}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_bind_user_id()}
				<input
					id="identity-bind-user-id"
					type="number"
					min="1"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={bindUserId}
					onchange={() => void refreshBindings()}
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.identity_bind_subject()}
				<input
					id="identity-bind-subject"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={bindSubject}
				/>
			</label>
			<div class="flex gap-2">
				<Button type="submit" variant="primary" disabled={bindBusy || providers.length === 0}>
					{m.identity_bind()}
				</Button>
			</div>
		</form>
		{#if bindError}
			<Status tone="fault">{bindError}</Status>
		{/if}
		{#if bound}
			<Status tone="done">{m.identity_bound()}</Status>
		{/if}
		{#if unbindError}
			<Status tone="fault">{unbindError}</Status>
		{/if}
		{#each bindings as binding (binding.id)}
			<div class="flex items-center gap-2">
				<p class="text-body text-ink">{binding.issuer} · {binding.subject}</p>
				{#if binding.enabled}
					<Button type="button" onclick={() => void unbind(binding)}>
						{m.identity_unbind()}
					</Button>
				{/if}
			</div>
		{/each}
	{/if}
</section>
