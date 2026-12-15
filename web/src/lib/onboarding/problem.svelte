<script lang="ts">
	import type { Request, Symptom } from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import SymptomReview from '../requests/SymptomReview.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The private problem-report step, mounted in setup. The page
	// owns the reads and writes: the original own-symptoms list
	// behind the requests paint fence, the original report and
	// resolve/reopen operations, and the admin-only identify
	// operation. Three separate facts stay separate here: reporting
	// files an unknown-copy problem and grants nothing, identifying
	// (admin only) names the affected copy and changes nothing
	// else, and only an explicit resolve at the current revision
	// closes the report. Replacing, cancelling or losing a copy
	// never closes it by implication, and no copy is removed,
	// replaced or resolved by this surface.
	type Props = {
		symptoms?: Symptom[] | null;
		requests?: Request[] | null;
		denied?: boolean;
		unavailable?: boolean;
		editable?: boolean;
		canIdentify?: boolean;
		busy?: boolean;
		formError?: string;
		onReport?: (requestId: number, note: string) => void;
		onResolve?: (symptom: Symptom) => void;
		onReopen?: (symptom: Symptom) => void;
		onIdentify?: (symptom: Symptom, fileId: number) => void;
	};

	let {
		symptoms,
		requests,
		denied,
		unavailable,
		editable,
		canIdentify,
		busy,
		formError,
		onReport,
		onResolve,
		onReopen,
		onIdentify
	}: Props = $props();

	let selectedRequestId = $state<number | undefined>(undefined);
	const reportRequestId = $derived(selectedRequestId ?? requests?.[0]?.id ?? 0);
	let identifyText = $state<Record<number, string>>({});

	function identifyFileId(symptom: Symptom): number {
		const parsed = Number((identifyText[symptom.id] ?? '').trim());
		return Number.isInteger(parsed) && parsed > 0 ? parsed : 0;
	}

	function submitIdentify(symptom: Symptom) {
		const fileId = identifyFileId(symptom);
		if (fileId > 0) onIdentify?.(symptom, fileId);
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-problem-title">
	<h2 id="onboarding-problem-title" class="text-control">{m.onboarding_problem_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_problem_intro()}</p>

	{#if denied}
		<Status tone="fault">{m.onboarding_problem_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_problem_denied_next()}</p>
	{:else if unavailable}
		<Status tone="fault">{m.onboarding_problem_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_problem_unavailable_next()}</p>
	{:else if !symptoms}
		<Status>{m.onboarding_problem_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_problem_unchecked_next()}</p>
	{:else}
		{#if editable}
			{#if requests && requests.length > 0}
				<div class="flex flex-col gap-1">
					<label for="problem-request" class="text-control text-ink">
						{m.onboarding_problem_request_label()}
					</label>
					<select
						id="problem-request"
						value={reportRequestId}
						onchange={(event) => (selectedRequestId = Number(event.currentTarget.value))}
						class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					>
						{#each requests as request (request.id)}
							<option value={request.id}>{request.scopeText}</option>
						{/each}
					</select>
				</div>
			{/if}
			{#if formError}
				<Status tone="fault">{formError}</Status>
			{/if}
			{#if !requests || requests.length === 0}
				<p class="text-ink-muted">{m.onboarding_problem_no_request()}</p>
			{/if}
			<SymptomReview
				{symptoms}
				pending={busy}
				failed={false}
				onreport={(note) => onReport?.(reportRequestId, note)}
				onresolve={(symptom) => onResolve?.(symptom)}
				onreopen={(symptom) => onReopen?.(symptom)}
			/>
		{:else}
			<ul class="flex flex-col gap-2">
				{#each symptoms as symptom (symptom.id)}
					<li class="flex flex-col gap-1">
						<p class="text-body text-ink">{symptom.note}</p>
						<p class="text-data text-ink-muted">
							{symptom.status === 'resolved'
								? m.request_symptom_resolved()
								: m.request_symptom_unresolved()}
						</p>
						<p class="text-data text-ink-muted">
							{symptom.unknownVersion
								? m.request_symptom_unknown()
								: m.request_symptom_identified()}
						</p>
					</li>
				{/each}
			</ul>
		{/if}

		{#if canIdentify}
			<p class="text-ink-muted">{m.onboarding_problem_identify_help()}</p>
			{#each symptoms.filter((s) => s.status !== 'resolved' && s.unknownVersion) as symptom (symptom.id)}
				<div class="flex flex-wrap items-end gap-2">
					<Field
						id={`problem-identify-${symptom.id}`}
						label={m.onboarding_problem_identify_label()}
						value={identifyText[symptom.id] ?? ''}
						oninput={(e) => (identifyText[symptom.id] = e.currentTarget.value)}
						inputmode="numeric"
						maxlength={20}
					/>
					<Button
						type="button"
						disabled={busy || identifyFileId(symptom) === 0}
						onclick={() => submitIdentify(symptom)}
					>
						{m.onboarding_problem_identify_action()}
					</Button>
				</div>
			{/each}
		{/if}
	{/if}

	<p class="text-ink-muted">{m.onboarding_problem_preserved()}</p>
</section>
