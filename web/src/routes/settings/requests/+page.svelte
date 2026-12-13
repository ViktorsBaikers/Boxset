<script lang="ts">
	import { createQuery, createMutation, useQueryClient } from '@tanstack/svelte-query';
	import { ApiError, configureRequestPolicy, getRequestPolicy, session } from '../../../lib/api';
	import Field from '../../../lib/ui/Field.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canApprove = $derived(current.data?.rights.includes('requests:approve') ?? false);

	const policy = createQuery(() => ({
		queryKey: ['request-policy'],
		queryFn: ({ signal }) => getRequestPolicy(signal),
		enabled: canApprove,
		retry: false
	}));

	let enabled = $state(false);
	let maxAdmissions = $state('');
	let windowSeconds = $state('86400');
	let expectedRevision = $state(0);
	let syncedRevision = $state(-1);
	let formError = $state('');

	// Seed the form from the stored singleton once per revision; a
	// save bumps the revision and reseeds from the response.
	$effect(() => {
		const p = policy.data;
		if (!p) return;
		const revision = p.revision ?? 0;
		if (syncedRevision === revision) return;
		syncedRevision = revision;
		expectedRevision = revision;
		enabled = p.enabled;
		maxAdmissions = p.maxAdmissions ? String(p.maxAdmissions) : '';
		windowSeconds = p.windowSeconds ? String(p.windowSeconds) : '86400';
	});

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		return m.request_policy_error();
	});

	const save = createMutation(() => ({
		mutationFn: () =>
			configureRequestPolicy({
				expectedRevision,
				enabled,
				maxAdmissions: enabled ? Number(maxAdmissions) : 0,
				windowSeconds: Number(windowSeconds)
			}),
		onSuccess: async (saved) => {
			formError = '';
			syncedRevision = saved.revision ?? 0;
			expectedRevision = syncedRevision;
			await queryClient.invalidateQueries({ queryKey: ['request-policy'] });
		},
		onError: (error) => {
			formError =
				error instanceof ApiError && error.status === 409
					? m.request_policy_conflict()
					: m.request_policy_failed();
		}
	}));
</script>

<svelte:head><title>{m.request_policy_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.request_policy_title()}</h1>
	{#if current.isPending}
		<Status>{m.request_policy_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canApprove}
		<Status tone="fault">{m.request_policy_denied()}</Status>
	{:else if policy.isPending}
		<Status>{m.request_policy_loading()}</Status>
	{:else if policy.isError}
		<Status tone="fault">{m.request_policy_error()}</Status>
	{:else}
		{#if !policy.data.configured}
			<Status>{m.request_policy_unknown()}</Status>
		{:else if !policy.data.enabled}
			<Status>{m.request_policy_disabled_note()}</Status>
		{/if}

		<form
			class="flex flex-col gap-4"
			onsubmit={(event) => {
				event.preventDefault();
				formError = '';
				save.mutate();
			}}
		>
			<div class="flex items-center gap-2">
				<input id="request-policy-enabled" type="checkbox" bind:checked={enabled} />
				<label for="request-policy-enabled" class="text-control text-ink">
					{m.request_policy_enabled()}
				</label>
			</div>
			{#if enabled}
				<Field
					id="request-policy-max"
					label={m.request_policy_max()}
					type="number"
					min="1"
					step="1"
					required
					value={maxAdmissions}
					oninput={(e) => (maxAdmissions = e.currentTarget.value)}
				/>
			{/if}
			<Field
				id="request-policy-window"
				label={m.request_policy_window()}
				description={m.request_policy_window_help()}
				type="number"
				min="1"
				step="1"
				required
				value={windowSeconds}
				oninput={(e) => (windowSeconds = e.currentTarget.value)}
			/>
			{#if formError}
				<Status tone="fault">{formError}</Status>
			{/if}
			{#if save.isSuccess}
				<Status tone="done">{m.request_policy_saved()}</Status>
			{/if}
			<Button type="submit" variant="primary" disabled={save.isPending}>
				{m.request_policy_save()}
			</Button>
		</form>
	{/if}
</main>
