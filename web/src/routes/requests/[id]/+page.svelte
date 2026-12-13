<script lang="ts">
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { ApiError, cancelRequest, decideRequest, getRequest, session } from '../../../lib/api';
	import { libraryScope } from '../../../lib/session';
	import { canPaintRequests, requestsQueryKey } from '../../../lib/requests/cache';
	import RequestReview from '../../../lib/requests/RequestReview.svelte';
	import CancelReview from '../../../lib/requests/CancelReview.svelte';
	import RequestStatus from '../../../lib/requests/RequestStatus.svelte';
	import StandingScope from '../../../lib/requests/StandingScope.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const id = $derived(Number(page.params.id ?? 0));
	const validId = $derived(Number.isInteger(id) && id > 0);
	const queryClient = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRead = $derived(
		(current.data?.rights.includes('requests:read_own') ?? false) &&
			(current.data?.rights.includes('requests:write_own') ?? false)
	);
	const canApprove = $derived(current.data?.rights.includes('requests:approve') ?? false);
	const scope = $derived.by(() => (current.data ? libraryScope(current.data) : undefined));
	const paint = $derived(canPaintRequests(current.data, scope));
	const detailKey = $derived(scope ? requestsQueryKey(scope, id) : ['requests', 'pending']);
	const detail = createQuery(() => ({
		queryKey: detailKey,
		queryFn: ({ signal }) => getRequest(id, signal),
		enabled: canRead && validId && paint,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const notFound = $derived(detail.error instanceof ApiError && detail.error.status === 404);
	const open = $derived(
		detail.data?.decision !== 'approved' &&
			detail.data?.decision !== 'denied' &&
			detail.data?.status !== 'cancelled'
	);

	let note = $state('');
	let clientKey = $state(crypto.randomUUID());
	let noteError = $state<string | undefined>(undefined);
	const decision = createMutation(() => ({
		mutationFn: (word: 'approved' | 'denied') =>
			decideRequest(id, {
				expectedRevision: detail.data?.revision ?? 0,
				decision: word,
				note: note.trim() || undefined,
				clientRequestId: clientKey
			}),
		onSuccess: async () => {
			clientKey = crypto.randomUUID();
			noteError = undefined;
			await queryClient.invalidateQueries({ queryKey: detailKey });
		},
		onError: async (error: unknown) => {
			if (error instanceof ApiError && error.status === 409) {
				await queryClient.invalidateQueries({ queryKey: detailKey });
			}
		}
	}));
	const stale = $derived(decision.error instanceof ApiError && decision.error.status === 409);
	const cancel = createMutation(() => ({
		mutationFn: () => cancelRequest(id),
		onSuccess: async () => {
			await queryClient.invalidateQueries({ queryKey: detailKey });
		}
	}));

	function submit(word: 'approved' | 'denied') {
		if (word === 'denied' && note.trim() === '') {
			noteError = m.request_decision_note_required();
			return;
		}
		noteError = undefined;
		decision.mutate(word);
	}
</script>

<svelte:head><title>{m.requests_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-prose flex-col gap-6 px-4 py-8">
	<h1 class="text-headline">{m.requests_title()}</h1>
	{#if current.isPending || detail.isPending}
		<Status>{m.requests_loading()}</Status>
	{:else if current.isError || !canRead}
		<Status tone="fault">{m.requests_denied()}</Status>
	{:else if !validId || notFound}
		<Status tone="fault">{m.requests_not_found()}</Status>
	{:else if detail.isError}
		<Status tone="fault">{m.requests_error()}</Status>
	{:else if !paint}
		<Status>{m.requests_loading()}</Status>
	{:else if detail.data}
		<span class="flex flex-col gap-6">
			<RequestReview request={detail.data} />
			<RequestStatus request={detail.data} />
			<StandingScope request={detail.data} />
			{#if detail.data.status !== 'cancelled'}
				<CancelReview
					pending={cancel.isPending}
					failed={cancel.isError}
					oncancel={() => cancel.mutate()}
				/>
			{/if}
			{#if canApprove && open}
				<section class="flex flex-col gap-3" aria-label={m.request_approvals_title()}>
					<span class="text-title">{m.request_approvals_title()}</span>
					<div class="flex flex-col gap-1">
						<label for="decision-note" class="text-control text-ink">
							{m.request_decision_note()}
						</label>
						<p id="decision-note-description" class="text-data text-ink-muted">
							{m.request_decision_note_help()}
						</p>
						<textarea
							id="decision-note"
							bind:value={note}
							rows="3"
							maxlength="500"
							aria-invalid={noteError ? 'true' : undefined}
							aria-describedby="decision-note-description{noteError ? ' decision-note-error' : ''}"
							class={[
								'w-full rounded-control border bg-board px-3 py-2 text-body text-ink',
								noteError ? 'border-fault' : 'border-rule hover:border-rule-strong'
							]}></textarea>
						{#if noteError}
							<p id="decision-note-error" class="text-data text-fault">{noteError}</p>
						{/if}
					</div>
					{#if stale}
						<Status tone="fault">{m.request_decision_stale()}</Status>
					{:else if decision.isError}
						<Status tone="fault">{m.request_decision_failed()}</Status>
					{/if}
					<span class="flex gap-2">
						<Button
							variant="primary"
							onclick={() => submit('approved')}
							disabled={decision.isPending}
						>
							{m.request_approve()}
						</Button>
						<Button onclick={() => submit('denied')} disabled={decision.isPending}>
							{m.request_deny()}
						</Button>
					</span>
				</section>
			{/if}
		</span>
	{/if}
	<a class="text-control text-ink underline" href={resolve('/requests')}>{m.requests_back()}</a>
</main>
