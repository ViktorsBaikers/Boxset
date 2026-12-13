<script lang="ts">
	import { resolve } from '$app/paths';
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import {
		ApiError,
		chooseHouseholdRecovery,
		enableHouseholdModule,
		getHouseholdModule,
		getHouseholdRecovery,
		session,
		stopHouseholdModule,
		type RecoveryItem
	} from '../../../lib/api';
	import ModuleState from '../../../lib/requests/ModuleState.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['household-recovery-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const rights = $derived(current.data?.rights ?? []);
	const canRecover = $derived(rights.includes('system:recover'));

	const scope = createQuery(() => ({
		queryKey: ['household-recovery'],
		queryFn: ({ signal }) => getHouseholdRecovery(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0,
		enabled: canRecover
	}));

	const householdModule = createQuery(() => ({
		queryKey: ['household-module'],
		queryFn: ({ signal }) => getHouseholdModule(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0,
		enabled: canRecover
	}));
	const moduleStopped = $derived(
		householdModule.data !== undefined && householdModule.data.state !== 'enabled'
	);
	const moduleToggle = createMutation(() => ({
		mutationFn: () => (moduleStopped ? enableHouseholdModule() : stopHouseholdModule()),
		onSuccess: (data) => {
			queryClient.setQueryData(['household-module'], data);
		}
	}));

	// Checked requests the owner moves to excluded for this review.
	// Terminal exclusions and unknown items are facts, not choices.
	let moved = $state<number[]>([]);
	const isMoved = (id: number) => moved.includes(id);
	const toggle = (id: number) => {
		moved = isMoved(id) ? moved.filter((x) => x !== id) : [...moved, id];
	};

	const save = createMutation(() => ({
		mutationFn: () => {
			const data = scope.data;
			if (!data) throw new Error('no scope');
			return chooseHouseholdRecovery({
				restoreEpoch: data.restoreEpoch,
				checkedIds: data.checked.filter((i) => !isMoved(i.id)).map((i) => i.id),
				excludedIds: [
					...data.excluded.map((i) => i.id),
					...data.checked.filter((i) => isMoved(i.id)).map((i) => i.id)
				],
				unknownIds: data.unknown.map((i) => i.id)
			});
		},
		onSuccess: (data) => {
			queryClient.setQueryData(['household-recovery'], data);
			moved = [];
		}
	}));

	const failure = $derived.by(() => {
		const err = save.error ?? scope.error;
		const status = err instanceof ApiError ? err.status : 0;
		if (status === 403) return m.household_recovery_denied();
		if (status === 409) return m.household_recovery_conflict();
		if (save.error) return m.household_recovery_failed();
		return m.household_recovery_error();
	});
	const day = (unix: number) => new Date(unix * 1000).toISOString().slice(0, 10);
</script>

<svelte:head><title>{m.household_recovery_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.household_recovery_title()}</h1>
	<p class="text-body text-ink-muted">{m.household_recovery_help()}</p>
	{#if current.isPending || scope.isPending}
		<Status>{m.household_recovery_loading()}</Status>
	{:else if current.isError || scope.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRecover}
		<Status tone="fault">{m.household_recovery_denied()}</Status>
	{:else if scope.data}
		{@const data = scope.data}
		<p class="text-body text-ink">
			{data.mode === 'historical'
				? m.household_recovery_historical()
				: m.household_recovery_current()}
		</p>
		{#if data.checked.length + data.excluded.length + data.unknown.length === 0}
			<p class="text-body text-ink-muted">{m.household_recovery_empty()}</p>
		{/if}

		<section class="flex flex-col gap-3" aria-label={m.household_recovery_checked()}>
			<span class="text-title">{m.household_recovery_checked()}</span>
			{#each data.checked as item (item.id)}
				<div class="flex flex-wrap items-center gap-2">
					<a
						class="text-data text-ink-muted underline"
						href={resolve('/requests/[id]', { id: String(item.id) })}
					>
						#{item.id} · {item.status} · {day(item.createdAt)}
					</a>
					<Button onclick={() => toggle(item.id)} disabled={save.isPending}>
						{isMoved(item.id)
							? m.household_recovery_include_action()
							: m.household_recovery_exclude_action()}
					</Button>
				</div>
			{/each}
		</section>

		<section class="flex flex-col gap-3" aria-label={m.household_recovery_excluded()}>
			<span class="text-title">{m.household_recovery_excluded()}</span>
			{#each data.excluded as item (item.id)}
				<a
					class="text-data text-ink-muted underline"
					href={resolve('/requests/[id]', { id: String(item.id) })}
				>
					#{item.id} · {item.status} · {day(item.createdAt)}
				</a>
			{/each}
			{#each data.checked.filter((i: RecoveryItem) => isMoved(i.id)) as item (item.id)}
				<a
					class="text-data text-ink-muted underline"
					href={resolve('/requests/[id]', { id: String(item.id) })}
				>
					#{item.id} · {item.status} · {day(item.createdAt)}
				</a>
			{/each}
		</section>

		<section class="flex flex-col gap-3" aria-label={m.household_recovery_unknown()}>
			<span class="text-title">{m.household_recovery_unknown()}</span>
			{#each data.unknown as item (item.id)}
				<a
					class="text-data text-ink-muted underline"
					href={resolve('/requests/[id]', { id: String(item.id) })}
				>
					#{item.id} · {item.status} · {day(item.createdAt)}
				</a>
			{/each}
		</section>

		{#if save.isError}
			<Status tone="fault">{failure}</Status>
		{:else if save.isSuccess}
			<Status>{m.household_recovery_saved()}</Status>
		{/if}
		<span class="flex gap-2">
			<Button onclick={() => save.mutate()} disabled={save.isPending}>
				{save.isPending ? m.household_recovery_pending() : m.household_recovery_save()}
			</Button>
		</span>
		{#if householdModule.data && householdModule.data.state !== 'enabled'}
			<ModuleState state={householdModule.data.state} />
		{/if}
		{#if moduleToggle.isError}
			<Status tone="fault">{m.household_module_failed()}</Status>
		{/if}
		<span class="flex gap-2">
			<Button onclick={() => moduleToggle.mutate()} disabled={moduleToggle.isPending}>
				{moduleToggle.isPending
					? m.household_module_pending()
					: moduleStopped
						? m.household_module_enable_action()
						: m.household_module_stop_action()}
			</Button>
		</span>
	{/if}
</main>
