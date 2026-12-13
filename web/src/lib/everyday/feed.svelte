<script lang="ts">
	import {
		createMutation,
		createQuery,
		useQueryClient,
		type QueryClient
	} from '@tanstack/svelte-query';
	import {
		ApiError,
		createCalendarFeed,
		listCalendarFeeds,
		previewCalendarFeed,
		revokeCalendarFeed,
		type FeedMeta
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The mounted Calendar supplies only the selected zone and civil window.
	// Presentation display options are never accepted here: they cannot
	// become feed options or change what a subscription contains.
	let {
		zone,
		from,
		to,
		enabled,
		queryClient
	}: { zone: string; from: string; to: string; enabled: boolean; queryClient?: QueryClient } =
		$props();
	const contextClient = (() => {
		try {
			return useQueryClient();
		} catch {
			return undefined;
		}
	})();
	const clientOf = () => queryClient ?? (contextClient as QueryClient);

	let label = $state('');
	let token = $state('');
	let language = $state('en');
	let kind = $state<'all' | 'movie' | 'series'>('all');
	let includeSpecials = $state(true);
	let allDay = $state(false);
	let pastDays = $state(30);
	let futureDays = $state(366);
	let tokenError = $state('');
	let notice = $state('');

	const scope = $derived({ libraryId: null, slotId: null, language });
	const options = $derived({
		includeUnmonitored: false,
		allDay,
		tagIds: [],
		seasonPremieresOnly: false,
		includeSpecials,
		releaseTypes: ['cinema', 'digital', 'physical'],
		pastDays,
		futureDays,
		zone,
		kind
	});

	const preview = createQuery(
		() => ({
			queryKey: [
				'calendar-feed-preview',
				zone,
				from,
				to,
				language,
				kind,
				includeSpecials,
				allDay,
				pastDays,
				futureDays
			],
			queryFn: () => previewCalendarFeed({ query: scope, options, from, to }),
			enabled: enabled && zone !== '',
			networkMode: 'always',
			retry: false
		}),
		clientOf
	);
	const feeds = createQuery(
		() => ({
			queryKey: ['calendar-feeds'],
			queryFn: () => listCalendarFeeds(),
			enabled,
			networkMode: 'always',
			retry: false
		}),
		clientOf
	);

	function failureText(err: unknown): string {
		if (err instanceof ApiError) {
			if (err.status === 403) return m.feed_denied();
			if (err.status === 409) return m.feed_conflict();
			if (err.code === 'feed_too_large') return m.feed_too_large();
			if (err.status === 503) return m.feed_unavailable();
		}
		return m.feed_error();
	}

	const save = createMutation(
		() => ({
			mutationFn: async () => {
				const fp = preview.data?.scopeRevision;
				if (!fp) throw new ApiError(503, 'dependency_unavailable');
				return createCalendarFeed({
					requestId: crypto.randomUUID(),
					label,
					token,
					query: scope,
					options,
					expectedScopeRevision: fp
				});
			},
			onSuccess: async () => {
				notice = m.feed_saved();
				await clientOf().invalidateQueries({ queryKey: ['calendar-feeds'] });
				await clientOf().invalidateQueries({ queryKey: ['calendar-feed-preview'] });
			},
			onSettled: () => {
				token = '';
			}
		}),
		clientOf
	);

	const revoke = createMutation(
		() => ({
			mutationFn: (feed: FeedMeta) =>
				revokeCalendarFeed(feed.id, {
					requestId: crypto.randomUUID(),
					expectedRevision: feed.revision
				}),
			onSuccess: async () => {
				await clientOf().invalidateQueries({ queryKey: ['calendar-feeds'] });
			}
		}),
		clientOf
	);

	function submit(event: SubmitEvent) {
		event.preventDefault();
		tokenError = /^[0-9a-f]{64}$/.test(token) ? '' : m.feed_token_invalid();
		if (tokenError) return;
		notice = '';
		save.mutate();
	}
</script>

<section class="flex flex-col gap-3" aria-label={m.feed_title()}>
	<h2 class="text-heading text-ink">{m.feed_title()}</h2>
	<p class="text-data text-ink-muted">{m.feed_intro()}</p>

	{#if preview.isPending}
		<Status>{m.feed_loading()}</Status>
	{:else if preview.isError}
		<Status tone="fault">{failureText(preview.error)}</Status>
		<Button variant="ghost" onclick={() => void preview.refetch()}>{m.calendar_retry()}</Button>
	{:else if preview.data}
		<p class="text-data text-ink">
			{m.feed_counts({
				included: preview.data.included,
				excluded: preview.data.excluded,
				unknown: preview.data.unknown
			})}
		</p>
		{#if (preview.data.events ?? []).length === 0}
			<Status>{m.feed_empty_preview()}</Status>
		{:else}
			<ul class="flex flex-col gap-1">
				{#each preview.data.events ?? [] as ev (ev.titleId + ':' + (ev.episodeId ?? ev.releaseType ?? ''))}
					<li class="text-data text-ink">{ev.civilDate ?? ev.sourceDate ?? ''} {ev.titleName}</li>
				{/each}
			</ul>
		{/if}
	{/if}

	<form class="flex flex-col gap-3" onsubmit={submit}>
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.feed_label()}
			<input
				id="feed-label"
				class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
				bind:value={label}
				required
				maxlength={80}
				autocomplete="off"
			/>
		</label>
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.feed_language_label()}
			<input
				id="feed-language"
				class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
				bind:value={language}
				required
				maxlength={64}
				autocomplete="off"
			/>
		</label>
		<div class="flex flex-wrap gap-3">
			<label class="flex items-center gap-2 text-control text-ink">
				{m.feed_kind_label()}
				<select bind:value={kind} class="rounded-control border border-rule bg-board px-2 py-1">
					<option value="all">All</option>
					<option value="movie">Movies</option>
					<option value="series">Series</option>
				</select>
			</label>
			<label class="flex items-center gap-2 text-control text-ink">
				<input type="checkbox" bind:checked={includeSpecials} />
				{m.feed_specials_label()}
			</label>
			<label class="flex items-center gap-2 text-control text-ink">
				<input type="checkbox" bind:checked={allDay} />
				{m.feed_allday_label()}
			</label>
		</div>
		<div class="flex flex-wrap gap-3">
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.feed_past_days_label()}
				<input
					id="feed-past-days"
					type="number"
					min={0}
					max={3660}
					class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					bind:value={pastDays}
				/>
			</label>
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.feed_future_days_label()}
				<input
					id="feed-future-days"
					type="number"
					min={0}
					max={3660}
					class="rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					bind:value={futureDays}
				/>
			</label>
		</div>
		<label class="flex flex-col gap-1 text-control text-ink">
			{m.feed_token_label()}
			<span class="text-data text-ink-muted">{m.feed_token_help()}</span>
			<input
				id="feed-token"
				type="password"
				class="rounded-control border bg-board px-3 py-2 text-body text-ink"
				class:border-fault={tokenError !== ''}
				class:border-rule={tokenError === ''}
				bind:value={token}
				required
				autocomplete="off"
				spellcheck={false}
				aria-invalid={tokenError !== '' || undefined}
			/>
			{#if tokenError}
				<span class="text-data text-fault">{tokenError}</span>
			{/if}
		</label>
		<div>
			<Button type="submit" variant="primary" disabled={save.isPending || preview.isPending}>
				{m.feed_save()}
			</Button>
		</div>
	</form>

	{#if save.isError}
		<Status tone="fault">{failureText(save.error)}</Status>
	{/if}
	{#if notice}
		<Status tone="done">{notice}</Status>
	{/if}

	{#if feeds.isError}
		<Status tone="fault">{failureText(feeds.error)}</Status>
	{:else if feeds.data}
		<ul class="flex flex-col gap-2">
			{#each feeds.data as feed (feed.id)}
				<li class="flex flex-wrap items-center gap-2 text-data text-ink">
					<span>{feed.label}</span>
					<span class="text-ink-muted">{feed.revoked ? m.feed_revoked() : m.feed_active()}</span>
					{#if !feed.revoked}
						<code>{feed.relativePath}</code>
						<Button variant="ghost" disabled={revoke.isPending} onclick={() => revoke.mutate(feed)}
							>{m.feed_revoke()}</Button
						>
					{/if}
				</li>
			{/each}
		</ul>
		{#if feeds.data.length > 0}
			<p class="text-data text-ink-muted">{m.feed_subscribe_help()}</p>
		{/if}
	{/if}
	{#if revoke.isError}
		<Status tone="fault">{failureText(revoke.error)}</Status>
	{/if}
</section>
