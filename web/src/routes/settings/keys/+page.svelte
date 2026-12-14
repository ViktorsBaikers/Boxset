<script lang="ts">
	import { createQuery, createMutation, useQueryClient } from '@tanstack/svelte-query';
	import {
		ApiError,
		listKeyMetadata,
		patchKeyMetadata,
		revokeKey,
		session,
		type KeyMetadata
	} from '../../../lib/api';
	import Field from '../../../lib/ui/Field.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	type Scope = KeyMetadata['scope'];

	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canManage = $derived(current.data?.rights.includes('keys:manage') ?? false);

	let cursor = $state<string | undefined>(undefined);
	const keys = createQuery(() => ({
		queryKey: ['settings-keys', cursor],
		queryFn: ({ signal }) => listKeyMetadata(50, cursor, signal),
		enabled: canManage,
		retry: false
	}));

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.keys_error();
	});

	const listed = $derived(keys.data?.items ?? []);
	const nextCursor = $derived(keys.data?.nextCursor);
	let formError = $state('');
	let savedId = $state(0);
	let names = $state<Record<number, string>>({});
	let scopes = $state<Record<number, Scope>>({});
	let revokedId = $state(0);

	const scopeLabel = (scope: Scope): string => {
		if (scope === 'read') return m.keys_scope_read();
		if (scope === 'write') return m.keys_scope_write();
		if (scope === 'indexer-admin') return m.keys_scope_indexer_admin();
		return m.keys_scope_admin();
	};

	const patch = createMutation(() => ({
		mutationFn: (key: KeyMetadata) =>
			patchKeyMetadata(key.id, {
				expectedRevision: key.revision,
				name: names[key.id] ?? key.name,
				scope: scopes[key.id] ?? key.scope
			}),
		onSuccess: async (updated) => {
			savedId = updated.id;
			formError = '';
			await queryClient.invalidateQueries({ queryKey: ['settings-keys'] });
		},
		onError: () => {
			formError = m.keys_save_failed();
		}
	}));

	const revoke = createMutation(() => ({
		mutationFn: (key: KeyMetadata) =>
			revokeKey(key.id, {
				expectedRevision: key.revision,
				requestId: crypto.randomUUID()
			}),
		onSuccess: async (revoked) => {
			revokedId = revoked.id;
			formError = '';
			await queryClient.invalidateQueries({ queryKey: ['settings-keys'] });
		},
		onError: () => {
			formError = m.keys_revoke_failed();
		}
	}));
</script>

<svelte:head><title>{m.keys_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.keys_title()}</h1>
	{#if current.isPending}
		<Status>{m.keys_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canManage}
		<Status tone="fault">{m.keys_denied()}</Status>
	{:else}
		<section class="flex flex-col gap-2" aria-labelledby="keys-terminal-title">
			<h2 id="keys-terminal-title" class="text-title">{m.keys_terminal_title()}</h2>
			<p class="text-body text-ink-muted">{m.keys_terminal_body()}</p>
		</section>

		{#if keys.isPending}
			<Status>{m.keys_loading()}</Status>
		{:else if keys.isError}
			<Status tone="fault">{m.keys_error()}</Status>
		{:else if listed.length === 0}
			<Status>{m.keys_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-4" aria-label={m.keys_title()}>
				{#each listed as key (key.id)}
					<li class="flex flex-col gap-2 border-b border-rule pb-4">
						<form
							class="flex flex-wrap items-end gap-3"
							onsubmit={(event) => {
								event.preventDefault();
								patch.mutate(key);
							}}
						>
							<Field
								id="key-name-{key.id}"
								label={m.keys_name()}
								value={names[key.id] ?? key.name}
								oninput={(e) => (names[key.id] = e.currentTarget.value)}
								maxlength={128}
								required
							/>
							<div class="flex flex-col gap-1">
								<label for="key-scope-{key.id}" class="text-control text-ink">
									{m.keys_scope()}
								</label>
								<select
									id="key-scope-{key.id}"
									bind:value={scopes[key.id]}
									class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
								>
									<option value="read" selected={key.scope === 'read'}>
										{m.keys_scope_read()}
									</option>
									<option value="write" selected={key.scope === 'write'}>
										{m.keys_scope_write()}
									</option>
									<option value="indexer-admin" selected={key.scope === 'indexer-admin'}>
										{m.keys_scope_indexer_admin()}
									</option>
									<option value="admin" selected={key.scope === 'admin'}>
										{m.keys_scope_admin()}
									</option>
								</select>
							</div>
							<Button type="submit" variant="primary" disabled={patch.isPending}>
								{m.keys_save()}
							</Button>
							<Button type="button" disabled={revoke.isPending} onclick={() => revoke.mutate(key)}>
								{m.keys_revoke()}
							</Button>
						</form>
						<p class="text-data text-ink-muted">
							{m.keys_owner()}: {key.username} · {scopeLabel(key.scope)} · {m.keys_rights()}:
							{key.rights.join(', ')}
						</p>
						{#if savedId === key.id}
							<Status tone="done">{m.keys_saved()}</Status>
						{/if}
						{#if revokedId === key.id}
							<Status tone="done">{m.keys_revoked()}</Status>
						{/if}
					</li>
				{/each}
			</ul>
			{#if nextCursor}
				<Button type="button" onclick={() => (cursor = nextCursor)}>
					{m.keys_more()}
				</Button>
			{/if}
		{/if}

		{#if formError}
			<Status tone="fault">{formError}</Status>
		{/if}
	{/if}
</main>
