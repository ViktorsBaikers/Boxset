<script lang="ts">
	import {
		ApiError,
		executeInteropMembership,
		previewInteropMembership,
		type InteropMembershipDecision,
		type InteropMembershipOperation,
		type InteropMembershipPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Membership/monitoring reconcile: preview the exact four-mode diff
	// first, choose explicitly on conflicts and soft removals, then apply.
	// The server enforces mode, owner, retirement and audit rules; this
	// component only shows the planned diff and collects decisions.
	let { editable }: { editable: boolean } = $props();

	let instanceId = $state('');
	let mode = $state('off');
	let busy = $state('');
	let fault = $state('');
	let done = $state('');
	let preview = $state<InteropMembershipPreview | null>(null);
	let operation = $state<InteropMembershipOperation | null>(null);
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
					? m.interop_membership_stale()
					: m.interop_membership_error();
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
			preview = await previewInteropMembership({ instanceId: instanceId.trim(), mode });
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
		const decisions: InteropMembershipDecision[] = Object.entries(choices)
			.filter(([, choice]) => choice !== '')
			.map(([key, choice]) => {
				const [sourceId, fieldId] = key.split('|');
				return { sourceId, fieldId, choice };
			});
		try {
			operation = await executeInteropMembership({
				requestId: requestId(),
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode,
				decisions
			});
			done = m.interop_membership_done();
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function valueText(v: boolean | null | undefined): string {
		if (v === null || v === undefined) return '—';
		return v ? 'true' : 'false';
	}

	function fieldLabel(fieldId: string): string {
		return fieldId === 'membership'
			? m.interop_membership_field_membership()
			: m.interop_membership_field_monitored();
	}

	function outcomeLabel(outcome: string): string {
		switch (outcome) {
			case 'applied':
				return m.interop_membership_outcome_applied();
			case 'rejected':
				return m.interop_membership_outcome_rejected();
			case 'unknown':
				return m.interop_membership_outcome_unknown();
			case 'blocked':
				return m.interop_membership_outcome_blocked();
			case 'conflict':
				return m.interop_membership_outcome_conflict();
			case 'stopped':
				return m.interop_membership_outcome_stopped();
			default:
				return m.interop_membership_outcome_skipped();
		}
	}

	function setChoice(key: string, choice: string) {
		choices = { ...choices, [key]: choice };
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-membership-heading">
	<h2 id="interop-membership-heading" class="text-title text-ink">
		{m.interop_membership_title()}
	</h2>
	<p class="text-body text-ink-muted">{m.interop_membership_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-membership-instance"
				label={m.interop_membership_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					resetPreview();
				}}
				required
			/>
			<div class="flex flex-col gap-1">
				<label for="interop-membership-mode" class="text-control text-ink"
					>{m.interop_membership_mode()}</label
				>
				<select
					id="interop-membership-mode"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					value={mode}
					onchange={(event) => {
						mode = event.currentTarget.value;
						resetPreview();
					}}
				>
					<option value="off">{m.interop_membership_mode_off()}</option>
					<option value="pull">{m.interop_membership_mode_pull()}</option>
					<option value="push">{m.interop_membership_mode_push()}</option>
					<option value="two_way">{m.interop_membership_mode_two_way()}</option>
				</select>
			</div>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_membership_preview()}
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
				aria-label={m.interop_membership_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_membership_preview()}</h3>
				{#if changed.length === 0}
					<Status>{m.interop_membership_no_changes()}</Status>
				{:else}
					<ul class="flex flex-col gap-3">
						{#each changed as diff (diff.sourceId + '|' + diff.fieldId)}
							{@const key = diff.sourceId + '|' + diff.fieldId}
							<li class="flex flex-col gap-2 rounded-control border border-rule p-3">
								<p class="text-body text-ink">
									{diff.sourceId} · {fieldLabel(diff.fieldId)}: {valueText(diff.baseline)} → {valueText(
										diff.local
									)} / {valueText(diff.remote)}
								</p>
								<p class="text-data text-ink-muted">{diff.change} · {diff.action} · {diff.owner}</p>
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
											{m.interop_membership_keep_local()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_remote'}
												onchange={() => setChoice(key, 'keep_remote')}
											/>
											{m.interop_membership_keep_remote()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'skip'}
												onchange={() => setChoice(key, 'skip')}
											/>
											{m.interop_membership_skip()}
										</label>
									</fieldset>
								{:else if diff.action === 'needs_confirm_soft_delete'}
									<label class="flex items-center gap-2 text-body text-ink">
										<input
											type="checkbox"
											checked={choices[key] === 'confirm_soft_delete'}
											onchange={(event) =>
												setChoice(key, event.currentTarget.checked ? 'confirm_soft_delete' : '')}
										/>
										{m.interop_membership_confirm_remove()}
									</label>
								{:else if diff.action === 'blocked_remote_owned' && diff.fieldId === 'monitored'}
									<label class="flex items-center gap-2 text-body text-ink">
										<input
											type="checkbox"
											checked={choices[key] === 'forward_monitor'}
											onchange={(event) =>
												setChoice(key, event.currentTarget.checked ? 'forward_monitor' : '')}
										/>
										{m.interop_membership_forward()}
									</label>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
				<div>
					<Button type="button" variant="primary" disabled={!canExecute} onclick={runExecute}>
						{busy === 'execute' ? m.interop_loading() : m.interop_membership_execute()}
					</Button>
				</div>
			</section>
		{/if}

		{#if operation}
			<section class="flex flex-col gap-3" aria-label={m.interop_membership_done()}>
				<h3 class="text-title text-ink">{m.interop_membership_done()}</h3>
				<ul class="flex flex-col gap-1">
					{#each operation.outcomes ?? [] as outcome (outcome.sourceId + '|' + outcome.fieldId)}
						<li class="text-body text-ink">
							{outcome.sourceId} · {fieldLabel(outcome.fieldId)} · {outcomeLabel(
								outcome.outcome
							)}{outcome.reason ? ` · ${outcome.reason}` : ''}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
