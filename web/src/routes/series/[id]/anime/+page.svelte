<script lang="ts">
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import {
		ApiError,
		animeSources,
		animeView,
		patchAnimeDisplay,
		seriesAuthority,
		session
	} from '../../../../lib/api';
	import AnimeEvidence from '../../../../lib/anime/AnimeEvidence.svelte';
	import AnimeNumbering from '../../../../lib/anime/AnimeNumbering.svelte';
	import AnimeSources from '../../../../lib/anime/AnimeSources.svelte';
	import Button from '../../../../lib/ui/Button.svelte';
	import Status from '../../../../lib/ui/Status.svelte';
	import { m } from '../../../../../.svelte-kit/paraglide/messages.js';

	const titleId = $derived(page.params.id ?? '');
	const validTitle = $derived(/^[1-9][0-9]{0,18}$/.test(titleId));
	const numericTitle = $derived(validTitle ? Number(titleId) : 0);

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const rights = $derived(current.data?.rights ?? []);
	const canRead = $derived(rights.includes('library:read'));

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.anime_denied();
		return m.anime_error();
	});

	// One query owns the authority-to-view chain: chaining a second query's
	// options off the first query's data loops its observer in effects.
	let slotId = $state<number | undefined>(undefined);
	const pageQuery = createQuery(() => ({
		queryKey: ['anime-view', titleId, slotId],
		queryFn: async ({ signal }: { signal?: AbortSignal }) => {
			const tid = titleId;
			const num = numericTitle;
			const chosen = slotId;
			const authority = await seriesAuthority(num, signal);
			const slot = chosen ?? authority.slots[0]?.slotId;
			const view =
				slot === undefined
					? undefined
					: await animeView({ path: { id: tid }, query: { slotId: String(slot) } }, signal);
			return { authority, view };
		},
		enabled: canRead && validTitle,
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const slots = $derived(pageQuery.data?.authority.slots ?? []);
	const activeSlot = $derived(slotId ?? slots[0]?.slotId);
	const sources = createQuery(() => ({
		queryKey: ['anime-sources'],
		queryFn: ({ signal }: { signal?: AbortSignal }) => animeSources({ query: {} }, signal),
		enabled: canRead,
		networkMode: 'always' as const,
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));

	const canManage = $derived(rights.includes('library:manage'));
	const queryClient = useQueryClient();
	const display = createMutation(() => ({
		mutationFn: (order: 'absolute' | 'seasonal') =>
			patchAnimeDisplay(titleId, {
				preferredOrder: order,
				expectedRevision: Number(pageQuery.data?.view?.revision ?? 0)
			}),
		onSettled: async () => {
			await queryClient.invalidateQueries({ queryKey: ['anime-view'] });
		}
	}));
	const displayError = $derived.by(() => {
		if (!display.isError) return undefined;
		const status = display.error instanceof ApiError ? display.error.status : 0;
		if (status === 409) return m.anime_numbering_conflict();
		if (status === 401 || status === 403) return m.anime_numbering_denied();
		return m.anime_numbering_error();
	});
	function saveDisplay(order: 'absolute' | 'seasonal') {
		if (!canManage || !pageQuery.data?.view?.anime) return;
		display.mutate(order);
	}
</script>

<svelte:head><title>{m.anime_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-3xl flex-col gap-6 px-4 py-8">
	<header class="flex flex-wrap items-end justify-between gap-4">
		<h1 class="text-title text-ink">{m.anime_title()}</h1>
	</header>

	{#if current.isPending}
		<Status>{m.anime_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.anime_retry()}</Button>
	{:else if !canRead}
		<Status tone="fault">{m.anime_denied()}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
	{:else if pageQuery.isPending}
		<Status>{m.anime_loading()}</Status>
	{:else if pageQuery.isError}
		<Status tone="fault">{m.anime_error()}</Status>
		<Button variant="ghost" onclick={() => void pageQuery.refetch()}>{m.anime_retry()}</Button>
	{:else if slots.length === 0}
		<Status>{m.anime_error()}</Status>
	{:else}
		{#if slots.length > 1}
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.anime_slot_label()}
				<select
					class="rounded-cover border border-rule bg-board px-2 py-1 text-body text-ink"
					value={activeSlot}
					onchange={(e) => (slotId = Number(e.currentTarget.value))}
				>
					{#each slots as slot (slot.slotId)}
						<option value={slot.slotId}>{slot.label || slot.profile} #{slot.slotId}</option>
					{/each}
				</select>
			</label>
		{/if}

		{#if pageQuery.data?.view}
			<AnimeSources view={pageQuery.data.view} />
			<AnimeNumbering
				view={pageQuery.data.view}
				busy={display.isPending}
				error={displayError}
				onSave={saveDisplay}
			/>
			<AnimeEvidence view={pageQuery.data.view} />
		{/if}

		{#if sources.data && sources.data.items.length > 0}
			<section aria-labelledby="anime-inventory-heading" class="flex flex-col gap-2">
				<h2 id="anime-inventory-heading" class="text-control text-ink">
					{m.anime_inventory_heading()}
				</h2>
				<ul class="flex flex-col gap-1">
					{#each sources.data.items as item (item.source.family + item.source.release + item.source.payloadSha256)}
						<li class="text-data text-ink-muted">
							<span class="text-ink">{item.attribution.label}:</span>
							{item.attribution.notice}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</main>
