<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import {
		ApiError,
		listIdentityBindings,
		observeIdentityBinding,
		relinkIdentity,
		session,
		type IdentityBinding,
		type IdentityBindingObservation
	} from '../../../lib/api';
	import IdentityProviders from '../../../lib/settings/IdentityProviders.svelte';
	import ForwardFields from '../../../lib/identity/ForwardFields.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const current = createQuery(() => ({
		queryKey: ['identity-admin-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const editable = $derived((current.data?.rights ?? []).includes('identity:manage'));

	let userIdText = $state('');
	let bindings = $state<IdentityBinding[]>([]);
	let loaded = $state(false);
	let error = $state('');
	let notice = $state('');
	let observations = $state<Record<number, IdentityBindingObservation>>({});
	let relinkTargets = $state<Record<number, string>>({});

	function failureText(cause: unknown): string {
		if (cause instanceof ApiError && cause.status === 401) return m.session_required();
		if (cause instanceof ApiError && cause.status === 409) return m.identity_conflict();
		return m.identity_admin_failed();
	}

	async function load() {
		error = '';
		notice = '';
		const userId = Number(userIdText);
		if (!Number.isInteger(userId) || userId <= 0) {
			bindings = [];
			loaded = false;
			return;
		}
		try {
			bindings = (await listIdentityBindings(userId)).items;
			observations = {};
			loaded = true;
		} catch (cause) {
			error = failureText(cause);
		}
	}

	async function observe(binding: IdentityBinding) {
		error = '';
		try {
			observations = { ...observations, [binding.id]: await observeIdentityBinding(binding.id) };
		} catch (cause) {
			error = failureText(cause);
		}
	}

	async function relink(binding: IdentityBinding) {
		error = '';
		notice = '';
		const userId = Number(relinkTargets[binding.id] ?? '');
		if (!Number.isInteger(userId) || userId <= 0) return;
		try {
			await relinkIdentity(binding.id, {
				requestId: crypto.randomUUID(),
				expectedRevision: binding.revision,
				userId
			});
			notice = m.identity_admin_relinked();
			await load();
		} catch (cause) {
			error = failureText(cause);
		}
	}
</script>

<svelte:head><title>{m.identity_admin_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.settings_profiles_title()}</h1>
	{#if current.isPending}
		<Status>{m.settings_profiles_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{m.settings_profiles_error()}</Status>
	{:else if !editable}
		<Status tone="fault">{m.identity_denied()}</Status>
	{:else}
		<IdentityProviders {editable} />
		<ForwardFields {editable} />
		<section class="flex flex-col gap-3" aria-labelledby="identity-admin-title">
			<h2 id="identity-admin-title" class="text-title text-ink">{m.identity_admin_title()}</h2>
			<p class="text-body text-ink-muted">{m.identity_admin_intro()}</p>
			<form
				class="flex flex-col gap-2"
				onsubmit={(event) => {
					event.preventDefault();
					void load();
				}}
			>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.identity_admin_user_id()}
					<input
						id="identity-admin-user-id"
						type="number"
						min="1"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={userIdText}
					/>
				</label>
				<div class="flex gap-2">
					<Button type="submit" variant="primary">{m.identity_admin_load()}</Button>
				</div>
			</form>
			{#if error}
				<Status tone="fault">{error}</Status>
			{/if}
			{#if notice}
				<Status tone="done">{notice}</Status>
			{/if}
			{#if loaded && bindings.length === 0}
				<Status>{m.identity_admin_empty()}</Status>
			{/if}
			{#each bindings as binding (binding.id)}
				<div class="flex flex-col gap-2 border-t border-rule py-3">
					<p class="text-body text-ink">{binding.issuer} · {binding.subject}</p>
					<p class="text-body text-ink-muted">
						{m.identity_enabled()}: {binding.enabled ? '✓' : '—'}
					</p>
					{#if observations[binding.id]}
						{@const obs = observations[binding.id]}
						<p class="text-body text-ink">
							{m.identity_admin_state()}: {obs.state} · {m.identity_admin_local_role()}:
							{obs.localRole}
							{#if obs.effectiveRole}
								· {m.identity_admin_effective_role()}: {obs.effectiveRole}
							{/if}
						</p>
						{#if obs.latest}
							<p class="text-body text-ink-muted">
								{m.identity_admin_valid_until()}: {obs.latest.validUntil}
							</p>
						{/if}
					{/if}
					<div class="flex flex-wrap items-end gap-2">
						<Button type="button" onclick={() => void observe(binding)}>
							{m.identity_admin_observe()}
						</Button>
						<label class="flex flex-col gap-1 text-label text-ink-muted">
							{m.identity_admin_relink_to()}
							<input
								id={`identity-admin-relink-${binding.id}`}
								type="number"
								min="1"
								class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
								bind:value={relinkTargets[binding.id]}
							/>
						</label>
						<Button type="button" variant="primary" onclick={() => void relink(binding)}>
							{m.identity_admin_relink()}
						</Button>
					</div>
				</div>
			{/each}
		</section>
	{/if}
</main>
