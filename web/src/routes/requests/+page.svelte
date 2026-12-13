<script lang="ts">
	import { tick } from 'svelte';
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import {
		ApiError,
		createRequest,
		getHouseholdModule,
		joinRequest,
		listRequests,
		session,
		type RequestBody
	} from '../../lib/api';
	import { libraryScope } from '../../lib/session';
	import { canPaintRequests, requestsQueryKey } from '../../lib/requests/cache';
	import Field from '../../lib/ui/Field.svelte';
	import RequestReview from '../../lib/requests/RequestReview.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import ModuleState from '../../lib/requests/ModuleState.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	import Button from '../../lib/ui/Button.svelte';
	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRequest = $derived(
		(current.data?.rights.includes('requests:write_own') ?? false) &&
			(current.data?.rights.includes('requests:read_own') ?? false)
	);
	const scope = $derived.by(() => (current.data ? libraryScope(current.data) : undefined));
	const paint = $derived(canPaintRequests(current.data, scope));
	const mine = createQuery(() => ({
		queryKey: scope ? requestsQueryKey(scope) : ['requests', 'pending'],
		queryFn: ({ signal }) => listRequests(signal),
		enabled: canRequest && paint,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const householdModule = createQuery(() => ({
		queryKey: ['household-module'],
		queryFn: ({ signal }) => getHouseholdModule(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0,
		enabled: canRequest
	}));
	const householdState = $derived(householdModule.data?.state);
	const householdStopped = $derived(householdState !== undefined && householdState !== 'enabled');
	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.requests_denied();
		return m.requests_error();
	});

	// Detail return: the clicked request id (never private content) is
	// remembered for this tab only, and focus lands back on that row's
	// link once the same list repaint proves it still exists.
	const returnKey = 'household-request-return';
	$effect(() => {
		if (!mine.data || mine.data.items.length === 0) return;
		let saved: string | null = null;
		try {
			saved = sessionStorage.getItem(returnKey);
		} catch {
			return;
		}
		if (!saved || !/^\d+$/.test(saved)) return;
		void (async () => {
			await tick();
			try {
				sessionStorage.removeItem(returnKey);
			} catch {
				/* storage unavailable: focus simply stays put */
			}
			if (document.activeElement && document.activeElement !== document.body) return;
			document.querySelector<HTMLAnchorElement>(`a[data-request-id="${saved}"]`)?.focus();
		})();
	});
	let metadataId = $state('');
	let name = $state('');
	let kind = $state<'movie' | 'series'>('movie');
	let slotKey = $state('default');
	let seasonText = $state('');
	let episodeText = $state('');
	let edition = $state('');
	let audioLanguage = $state('');
	let subtitleLanguage = $state('');
	let scopeText = $state('');
	let requestId = $state(crypto.randomUUID());
	let formError = $state('');

	const body = (): RequestBody => {
		const base: RequestBody = { requestId, metadataId, name, kind, slotKey, scopeText };
		const season = Number(seasonText.trim());
		if (seasonText.trim() !== '' && Number.isInteger(season)) base.season = season;
		const episode = Number(episodeText.trim());
		if (episodeText.trim() !== '' && Number.isInteger(episode)) base.episode = episode;
		if (edition.trim() !== '') base.edition = edition.trim();
		if (audioLanguage.trim() !== '') base.audioLanguage = audioLanguage.trim();
		if (subtitleLanguage.trim() !== '') base.subtitleLanguage = subtitleLanguage.trim();
		return base;
	};
	const done = async () => {
		requestId = crypto.randomUUID();
		formError = '';
		await queryClient.invalidateQueries({ queryKey: ['requests'] });
	};
	const create = createMutation(() => ({
		mutationFn: () => createRequest(body()),
		onSuccess: done,
		onError: (error) => {
			formError =
				error instanceof ApiError && error.code === 'request_no_candidate'
					? m.requests_no_candidate()
					: m.requests_failed();
		}
	}));
	const join = createMutation(() => ({
		mutationFn: () => joinRequest(body()),
		onSuccess: done,
		onError: (error) => {
			formError =
				error instanceof ApiError && error.code === 'request_no_candidate'
					? m.requests_no_candidate()
					: m.requests_failed();
		}
	}));
</script>

<svelte:head><title>{m.requests_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.requests_title()}</h1>
	{#if current.isPending}
		<Status>{m.requests_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
	{:else if !canRequest}
		<Status tone="fault">{m.requests_denied()}</Status>
	{:else if householdStopped}
		<ModuleState state={householdState ?? 'enabled'} />
	{:else}
		{#if !paint}
			<Status>{m.requests_loading()}</Status>
		{:else if mine.isPending}
			<Status>{m.requests_loading()}</Status>
		{:else if mine.isError}
			<Status tone="fault">{m.requests_error()}</Status>
		{:else if mine.data.items.length === 0}
			<Status>{m.requests_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-2" aria-label={m.requests_title()}>
				{#each mine.data.items as request (request.id)}
					<li class="flex flex-col gap-1">
						<a
							class="text-control text-ink underline"
							data-request-id={request.id}
							onclick={() => {
								try {
									sessionStorage.setItem(returnKey, String(request.id));
								} catch {
									/* return focus is best-effort */
								}
							}}
							href={resolve('/requests/[id]', { id: String(request.id) })}
						>
							<RequestReview {request} />
						</a>
					</li>
				{/each}
			</ul>
		{/if}

		<h2 class="text-title">{m.requests_new_title()}</h2>
		<form class="flex flex-col gap-4">
			<Field
				id="request-metadata"
				label={m.requests_metadata_id()}
				value={metadataId}
				oninput={(e) => (metadataId = e.currentTarget.value)}
				required
				maxlength={128}
			/>
			<Field
				id="request-name"
				label={m.requests_name()}
				value={name}
				oninput={(e) => (name = e.currentTarget.value)}
				required
				maxlength={512}
			/>
			<div class="flex flex-col gap-1">
				<label for="request-kind" class="text-control text-ink">{m.requests_kind()}</label>
				<select
					id="request-kind"
					bind:value={kind}
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
				>
					<option value="movie">{m.requests_kind_movie()}</option>
					<option value="series">{m.requests_kind_series()}</option>
				</select>
			</div>
			<Field
				id="request-slot"
				label={m.requests_slot_key()}
				value={slotKey}
				oninput={(e) => (slotKey = e.currentTarget.value)}
				required
				maxlength={32}
			/>
			<Field
				id="request-scope"
				label={m.requests_scope()}
				description={m.requests_scope_help()}
				value={scopeText}
				oninput={(e) => (scopeText = e.currentTarget.value)}
				maxlength={256}
			/>
			<p class="text-data text-ink-muted">{m.requests_scope_optional_help()}</p>
			<Field
				id="request-season"
				label={m.requests_season()}
				value={seasonText}
				oninput={(e) => (seasonText = e.currentTarget.value)}
				inputmode="numeric"
				maxlength={5}
			/>
			<Field
				id="request-episode"
				label={m.requests_episode()}
				value={episodeText}
				oninput={(e) => (episodeText = e.currentTarget.value)}
				inputmode="numeric"
				maxlength={6}
			/>
			<Field
				id="request-edition"
				label={m.requests_edition()}
				value={edition}
				oninput={(e) => (edition = e.currentTarget.value)}
				maxlength={64}
			/>
			<Field
				id="request-audio"
				label={m.requests_audio()}
				value={audioLanguage}
				oninput={(e) => (audioLanguage = e.currentTarget.value)}
				maxlength={64}
			/>
			<Field
				id="request-subtitle"
				label={m.requests_subtitle()}
				value={subtitleLanguage}
				oninput={(e) => (subtitleLanguage = e.currentTarget.value)}
				maxlength={64}
			/>
			{#if formError}
				<Status tone="fault">{formError}</Status>
			{/if}
			{#if create.isSuccess}
				<Status tone="done">{m.requests_created()}</Status>
			{/if}
			{#if join.isSuccess}
				<Status tone="done">{m.requests_joined()}</Status>
			{/if}
			<div class="flex gap-3">
				<Button
					type="button"
					variant="primary"
					disabled={create.isPending || join.isPending}
					onclick={() => create.mutate()}
				>
					{m.requests_create()}
				</Button>
				<Button
					type="button"
					disabled={create.isPending || join.isPending}
					onclick={() => join.mutate()}
				>
					{m.requests_join()}
				</Button>
			</div>
		</form>
	{/if}
</main>
