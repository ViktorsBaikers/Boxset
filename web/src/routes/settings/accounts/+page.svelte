<script lang="ts">
	import { createQuery, createMutation, useQueryClient } from '@tanstack/svelte-query';
	import { ApiError, createAccount, listUsers, session } from '../../../lib/api';
	import Field from '../../../lib/ui/Field.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	import Button from '../../../lib/ui/Button.svelte';
	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canManage = $derived(current.data?.rights.includes('accounts:manage') ?? false);
	const users = createQuery(() => ({
		queryKey: ['accounts'],
		queryFn: ({ signal }) => listUsers(signal),
		enabled: canManage,
		retry: false
	}));
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.accounts_error();
	});

	let username = $state('');
	let password = $state('');
	let role = $state<'admin' | 'member' | 'viewer'>('member');
	let requestId = $state(crypto.randomUUID());
	let formError = $state('');

	const create = createMutation(() => ({
		mutationFn: () => createAccount({ requestId, username, password, role }),
		onSuccess: async () => {
			password = '';
			requestId = crypto.randomUUID();
			formError = '';
			await queryClient.invalidateQueries({ queryKey: ['accounts'] });
		},
		onError: () => {
			formError = m.accounts_create_failed();
		}
	}));
</script>

<svelte:head><title>{m.accounts_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.accounts_title()}</h1>
	{#if current.isPending}
		<Status>{m.accounts_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canManage}
		<Status tone="fault">{m.accounts_denied()}</Status>
	{:else}
		{#if users.isPending}
			<Status>{m.accounts_loading()}</Status>
		{:else if users.isError}
			<Status tone="fault">{m.accounts_error()}</Status>
		{:else if users.data.items.length === 0}
			<Status>{m.accounts_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-2" aria-label={m.accounts_title()}>
				{#each users.data.items as user (user.id)}
					<li class="flex items-baseline justify-between gap-4">
						<span class="text-body text-ink">{user.username}</span>
						<span class="text-data text-ink-muted">{user.role}</span>
					</li>
				{/each}
			</ul>
		{/if}
		<p class="text-ink-muted">{m.account_policy_disclosure()}</p>

		<form
			class="flex flex-col gap-4"
			onsubmit={(event) => {
				event.preventDefault();
				create.mutate();
			}}
		>
			<Field
				id="account-username"
				label={m.accounts_username()}
				value={username}
				oninput={(e) => (username = e.currentTarget.value)}
				autocomplete="username"
				required
				maxlength={64}
			/>
			<Field
				id="account-password"
				label={m.accounts_password()}
				type="password"
				value={password}
				oninput={(e) => (password = e.currentTarget.value)}
				autocomplete="new-password"
				required
				maxlength={1024}
			/>
			<div class="flex flex-col gap-1">
				<label for="account-role" class="text-control text-ink">{m.accounts_role()}</label>
				<select
					id="account-role"
					bind:value={role}
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
				>
					<option value="admin">{m.accounts_role_admin()}</option>
					<option value="member">{m.accounts_role_member()}</option>
					<option value="viewer">{m.accounts_role_viewer()}</option>
				</select>
			</div>
			{#if formError}
				<Status tone="fault">{formError}</Status>
			{/if}
			{#if create.isSuccess}
				<Status tone="done">{m.accounts_created()}</Status>
			{/if}
			<Button type="submit" variant="primary" disabled={create.isPending}>
				{m.accounts_create()}
			</Button>
		</form>
	{/if}
</main>
