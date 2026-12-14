<script lang="ts">
	import type { Request, RequestBody } from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import RequestReview from '../requests/RequestReview.svelte';
	import RequestStatus from '../requests/RequestStatus.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The first private household need, mounted in setup. The page
	// owns the reads and writes: the original own-requests list
	// behind the requests paint fence, and the original create/join
	// operations. This surface paints only the signed-in member's
	// own linked requests — status, reason and exact scope
	// (season, episode, edition, audio and subtitle kept distinct:
	// an exact episode, a whole season whose future episodes are
	// not claimed yet, and a whole title read differently) — and
	// never another person's. Creating or joining saves a private
	// need only: it starts no download and grants no acquisition
	// authority until an admin approves and a matching copy is
	// verified, which the fulfilment line says only when the
	// backend verified it.
	type Props = {
		requests?: Request[] | null;
		denied?: boolean;
		unavailable?: boolean;
		editable?: boolean;
		busy?: boolean;
		formError?: string;
		onCreate?: (body: RequestBody) => void;
		onJoin?: (body: RequestBody) => void;
	};

	let { requests, denied, unavailable, editable, busy, formError, onCreate, onJoin }: Props =
		$props();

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

	function body(): RequestBody {
		const base: RequestBody = { requestId, metadataId, name, kind, slotKey, scopeText };
		const season = Number(seasonText.trim());
		if (seasonText.trim() !== '' && Number.isInteger(season)) base.season = season;
		const episode = Number(episodeText.trim());
		if (episodeText.trim() !== '' && Number.isInteger(episode)) base.episode = episode;
		if (edition.trim() !== '') base.edition = edition.trim();
		if (audioLanguage.trim() !== '') base.audioLanguage = audioLanguage.trim();
		if (subtitleLanguage.trim() !== '') base.subtitleLanguage = subtitleLanguage.trim();
		return base;
	}

	function submit(which: 'create' | 'join') {
		const sent = body();
		// Rotate the client key for the next attempt: the previous
		// submission's identity is spent, and a changed form must
		// never replay under the old key as a conflict.
		requestId = crypto.randomUUID();
		if (which === 'create') onCreate?.(sent);
		else onJoin?.(sent);
	}

	function demandLine(request: Request): string {
		if (request.episode !== undefined && request.season !== undefined)
			return m.request_standing_episode({ season: request.season, episode: request.episode });
		if (request.season !== undefined) return m.request_standing_season({ season: request.season });
		return m.request_standing_title();
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-household-title">
	<h2 id="onboarding-household-title" class="text-control">{m.onboarding_household_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_household_intro()}</p>

	{#if denied}
		<Status tone="fault">{m.onboarding_household_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_household_denied_next()}</p>
	{:else if unavailable}
		<Status tone="fault">{m.onboarding_household_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_household_unavailable_next()}</p>
	{:else if !requests}
		<Status>{m.onboarding_household_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_household_unchecked_next()}</p>
	{:else if requests.length === 0}
		<Status>{m.requests_empty()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each requests as request (request.id)}
				<li class="flex flex-col gap-1 rounded-board border border-rule bg-board p-3">
					<span class="text-control text-ink">{demandLine(request)}</span>
					<RequestReview {request} />
					<RequestStatus {request} />
					{#if request.linked === 'joined'}
						<span class="text-data text-ink-muted">{m.onboarding_household_linked_joined()}</span>
					{:else if request.linked === 'created'}
						<span class="text-data text-ink-muted">{m.onboarding_household_linked_created()}</span>
					{/if}
					{#if request.status === 'requested' || request.status === 'awaiting_approval'}
						<span class="text-data text-ink-muted">{m.onboarding_household_waiting()}</span>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}

	{#if editable}
		<h3 class="text-control">{m.requests_new_title()}</h3>
		<p class="text-data text-ink-muted">{m.requests_scope_optional_help()}</p>
		<form
			class="flex flex-col gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				submit('create');
			}}
		>
			<Field
				id="household-metadata"
				label={m.requests_metadata_id()}
				value={metadataId}
				oninput={(e) => (metadataId = e.currentTarget.value)}
				required
				maxlength={128}
			/>
			<Field
				id="household-name"
				label={m.requests_name()}
				value={name}
				oninput={(e) => (name = e.currentTarget.value)}
				required
				maxlength={512}
			/>
			<div class="flex flex-col gap-1">
				<label for="household-kind" class="text-control text-ink">{m.requests_kind()}</label>
				<select
					id="household-kind"
					bind:value={kind}
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
				>
					<option value="movie">{m.requests_kind_movie()}</option>
					<option value="series">{m.requests_kind_series()}</option>
				</select>
			</div>
			<Field
				id="household-slot"
				label={m.requests_slot_key()}
				value={slotKey}
				oninput={(e) => (slotKey = e.currentTarget.value)}
				required
				maxlength={32}
			/>
			<Field
				id="household-scope"
				label={m.requests_scope()}
				description={m.requests_scope_help()}
				value={scopeText}
				oninput={(e) => (scopeText = e.currentTarget.value)}
				maxlength={256}
			/>
			<Field
				id="household-season"
				label={m.requests_season()}
				value={seasonText}
				oninput={(e) => (seasonText = e.currentTarget.value)}
				inputmode="numeric"
				maxlength={5}
			/>
			<Field
				id="household-episode"
				label={m.requests_episode()}
				value={episodeText}
				oninput={(e) => (episodeText = e.currentTarget.value)}
				inputmode="numeric"
				maxlength={6}
			/>
			<Field
				id="household-edition"
				label={m.requests_edition()}
				value={edition}
				oninput={(e) => (edition = e.currentTarget.value)}
				maxlength={64}
			/>
			<Field
				id="household-audio"
				label={m.requests_audio()}
				value={audioLanguage}
				oninput={(e) => (audioLanguage = e.currentTarget.value)}
				maxlength={64}
			/>
			<Field
				id="household-subtitle"
				label={m.requests_subtitle()}
				value={subtitleLanguage}
				oninput={(e) => (subtitleLanguage = e.currentTarget.value)}
				maxlength={64}
			/>
			{#if formError}
				<Status tone="fault">{formError}</Status>
			{/if}
			<div class="flex flex-wrap gap-3">
				<Button type="submit" variant="primary" disabled={busy}>
					{m.requests_create()}
				</Button>
				<Button type="button" disabled={busy} onclick={() => submit('join')}>
					{m.requests_join()}
				</Button>
			</div>
		</form>
	{/if}

	<p class="text-ink-muted">{m.onboarding_household_preserved()}</p>
</section>
