<script lang="ts">
	import {
		ApiError,
		executeInteropProfiles,
		previewInteropProfiles,
		type InteropProfilesDecision,
		type InteropProfilesFieldDiff,
		type InteropProfilesOperation,
		type InteropProfilesPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Quality-profile reconcile: preview the exact whole-profile diff
	// first (cutoff, ordered items, sizes retained), choose explicitly
	// on conflicts, then apply. Unsupported remote fields are shown and
	// block the save; unmanaged local profiles are shown as kept. The
	// server enforces mode, identity, CAS and audit rules; this
	// component only shows the planned diff and collects decisions.
	let { editable }: { editable: boolean } = $props();

	let instanceId = $state('');
	let mode = $state('off');
	let busy = $state('');
	let fault = $state('');
	let done = $state('');
	let preview = $state<InteropProfilesPreview | null>(null);
	let operation = $state<InteropProfilesOperation | null>(null);
	let choices = $state<Record<string, string>>({});

	const changed = $derived((preview?.diffs ?? []).filter((d) => d.change !== 'unchanged'));
	const canPreview = $derived(editable && instanceId.trim() !== '');
	const canExecute = $derived(editable && preview !== null && busy === '');

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
	}

	function fail(error: unknown) {
		const status = error instanceof ApiError ? error.status : 0;
		fault =
			status === 403
				? m.interop_denied()
				: status === 409
					? m.interop_profiles_stale()
					: m.interop_profiles_error();
		done = '';
	}

	function resetPreview() {
		preview = null;
		operation = null;
		choices = {};
	}

	async function runPreview(event: SubmitEvent) {
		event.preventDefault();
		busy = 'preview';
		fault = '';
		done = '';
		try {
			preview = await previewInteropProfiles({ instanceId: instanceId.trim(), mode });
			operation = null;
			choices = {};
		} catch (error) {
			preview = null;
			fail(error);
		} finally {
			busy = '';
		}
	}

	async function runExecute() {
		if (!preview) return;
		busy = 'execute';
		fault = '';
		done = '';
		const decisions: InteropProfilesDecision[] = Object.entries(choices)
			.filter(([, choice]) => choice !== '')
			.map(([sourceId, choice]) => ({ sourceId, choice }));
		try {
			operation = await executeInteropProfiles({
				requestId: requestId(),
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode,
				decisions
			});
			done = m.interop_profiles_done();
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function outcomeLabel(outcome: string): string {
		switch (outcome) {
			case 'applied':
				return m.interop_profiles_outcome_applied();
			case 'rejected':
				return m.interop_profiles_outcome_rejected();
			case 'unknown':
				return m.interop_profiles_outcome_unknown();
			case 'blocked':
				return m.interop_profiles_outcome_blocked();
			case 'conflict':
				return m.interop_profiles_outcome_conflict();
			case 'retained':
				return m.interop_profiles_outcome_retained();
			case 'stopped':
				return m.interop_profiles_outcome_stopped();
			default:
				return m.interop_profiles_outcome_skipped();
		}
	}

	function setChoice(key: string, choice: string) {
		choices = { ...choices, [key]: choice };
	}

	function fieldText(diff: InteropProfilesFieldDiff): string {
		return (diff.fields ?? [])
			.map((f) => `${f.field}: ${f.local || '—'} → ${f.remote || '—'}`)
			.join('; ');
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-profiles-heading">
	<h2 id="interop-profiles-heading" class="text-title text-ink">{m.interop_profiles_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_profiles_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-profiles-instance"
				label={m.interop_profiles_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					resetPreview();
				}}
				required
			/>
			<div class="flex flex-col gap-1">
				<label for="interop-profiles-mode" class="text-control text-ink"
					>{m.interop_profiles_mode()}</label
				>
				<select
					id="interop-profiles-mode"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					value={mode}
					onchange={(event) => {
						mode = event.currentTarget.value;
						resetPreview();
					}}
				>
					<option value="off">{m.interop_profiles_mode_off()}</option>
					<option value="pull">{m.interop_profiles_mode_pull()}</option>
					<option value="push">{m.interop_profiles_mode_push()}</option>
					<option value="two_way">{m.interop_profiles_mode_two_way()}</option>
				</select>
			</div>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_profiles_preview()}
			</Button>
		</form>

		{#if fault}
			<Status tone="fault">{fault}</Status>
		{/if}
		{#if done}
			<Status tone="done">{done}</Status>
		{/if}

		{#if preview}
			<section
				class="flex flex-col gap-3 rounded-board border border-rule bg-board p-4"
				aria-label={m.interop_profiles_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_profiles_preview()}</h3>
				{#if changed.length === 0}
					<Status>{m.interop_profiles_no_changes()}</Status>
				{:else}
					<ul class="flex flex-col gap-3">
						{#each changed as diff (diff.sourceId)}
							{@const key = diff.sourceId}
							{@const fields = fieldText(diff)}
							<li class="flex flex-col gap-2 rounded-control border border-rule p-3">
								<p class="text-body text-ink">
									{diff.sourceId} · {diff.name || diff.sourceId}: {diff.change} · {diff.action}{diff.unmanaged
										? ` · ${m.interop_profiles_unmanaged()}`
										: ''}
								</p>
								{#if fields}
									<p class="text-data text-ink-muted">{fields}</p>
								{/if}
								{#if diff.unsupported && diff.unsupported.length > 0}
									<p class="text-data text-ink-muted">
										{m.interop_profiles_unsupported()}: {diff.unsupported.join(', ')}
									</p>
								{/if}
								{#if diff.action === 'conflict'}
									<fieldset class="flex flex-col gap-1">
										<legend class="text-control text-ink">{outcomeLabel('conflict')}</legend>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_local'}
												onchange={() => setChoice(key, 'keep_local')}
											/>
											{m.interop_profiles_keep_local()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_remote'}
												onchange={() => setChoice(key, 'keep_remote')}
											/>
											{m.interop_profiles_keep_remote()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'skip'}
												onchange={() => setChoice(key, 'skip')}
											/>
											{m.interop_profiles_skip()}
										</label>
									</fieldset>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
				<div>
					<Button type="button" variant="primary" disabled={!canExecute} onclick={runExecute}>
						{busy === 'execute' ? m.interop_loading() : m.interop_profiles_execute()}
					</Button>
				</div>
			</section>
		{/if}

		{#if operation}
			<section class="flex flex-col gap-3" aria-label={m.interop_profiles_done()}>
				<h3 class="text-title text-ink">{m.interop_profiles_done()}</h3>
				<ul class="flex flex-col gap-1">
					{#each operation.outcomes ?? [] as outcome (outcome.sourceId)}
						<li class="text-body text-ink">
							{outcome.sourceId} · {outcome.profileKey || outcome.sourceId} · {outcomeLabel(
								outcome.outcome
							)}{outcome.reason ? ` · ${outcome.reason}` : ''}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
