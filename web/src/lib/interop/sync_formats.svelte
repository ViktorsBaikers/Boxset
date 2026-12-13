<script lang="ts">
	import {
		ApiError,
		executeInteropFormats,
		previewInteropFormats,
		type InteropFormatsDecision,
		type InteropFormatsFieldDiff,
		type InteropFormatsOperation,
		type InteropFormatsPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Custom-format reconcile: preview the exact whole-format diff
	// first (every condition retained whole), choose explicitly on
	// conflicts, then apply. Unsupported conditions are shown and
	// block the save; unmanaged local formats are shown as kept. No
	// canonical format writer exists yet, so apply stops truthfully
	// with nothing spent. The server enforces mode, identity, CAS and
	// audit rules; this component only shows the planned diff and
	// collects decisions.
	let { editable }: { editable: boolean } = $props();

	let instanceId = $state('');
	let mode = $state('off');
	let busy = $state('');
	let fault = $state('');
	let done = $state('');
	let preview = $state<InteropFormatsPreview | null>(null);
	let operation = $state<InteropFormatsOperation | null>(null);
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
					? m.interop_formats_stale()
					: m.interop_formats_error();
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
			preview = await previewInteropFormats({ instanceId: instanceId.trim(), mode });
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
		const decisions: InteropFormatsDecision[] = Object.entries(choices)
			.filter(([, choice]) => choice !== '')
			.map(([sourceId, choice]) => ({ sourceId, choice }));
		try {
			operation = await executeInteropFormats({
				requestId: requestId(),
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode,
				decisions
			});
			done = m.interop_formats_done();
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function outcomeLabel(outcome: string): string {
		switch (outcome) {
			case 'applied':
				return m.interop_formats_outcome_applied();
			case 'rejected':
				return m.interop_formats_outcome_rejected();
			case 'unknown':
				return m.interop_formats_outcome_unknown();
			case 'blocked':
				return m.interop_formats_outcome_blocked();
			case 'conflict':
				return m.interop_formats_outcome_conflict();
			case 'retained':
				return m.interop_formats_outcome_retained();
			case 'stopped':
				return m.interop_formats_outcome_stopped();
			default:
				return m.interop_formats_outcome_skipped();
		}
	}

	function setChoice(key: string, choice: string) {
		choices = { ...choices, [key]: choice };
	}

	function fieldText(diff: InteropFormatsFieldDiff): string {
		return (diff.fields ?? [])
			.map((f) => `${f.field}: ${f.local || '—'} → ${f.remote || '—'}`)
			.join('; ');
	}

	function conditionText(diff: InteropFormatsFieldDiff): string {
		return (diff.conditions ?? [])
			.map((c) => {
				const body = c.pattern
					? c.pattern
					: (c.values ?? []).join(', ') || `${c.min ?? '—'}..${c.max ?? '—'}`;
				return `${c.name || c.kind}: kind=${c.kind}${c.required ? ' required' : ''}${c.negate ? ' negate' : ''} ${body}`;
			})
			.join('; ');
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-formats-heading">
	<h2 id="interop-formats-heading" class="text-title text-ink">{m.interop_formats_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_formats_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-formats-instance"
				label={m.interop_formats_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					resetPreview();
				}}
				required
			/>
			<div class="flex flex-col gap-1">
				<label for="interop-formats-mode" class="text-control text-ink"
					>{m.interop_formats_mode()}</label
				>
				<select
					id="interop-formats-mode"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					value={mode}
					onchange={(event) => {
						mode = event.currentTarget.value;
						resetPreview();
					}}
				>
					<option value="off">{m.interop_formats_mode_off()}</option>
					<option value="pull">{m.interop_formats_mode_pull()}</option>
					<option value="push">{m.interop_formats_mode_push()}</option>
					<option value="two_way">{m.interop_formats_mode_two_way()}</option>
				</select>
			</div>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_formats_preview()}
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
				aria-label={m.interop_formats_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_formats_preview()}</h3>
				{#if changed.length === 0}
					<Status>{m.interop_formats_no_changes()}</Status>
				{:else}
					<ul class="flex flex-col gap-3">
						{#each changed as diff (diff.sourceId)}
							{@const key = diff.sourceId}
							{@const fields = fieldText(diff)}
							{@const conditions = conditionText(diff)}
							<li class="flex flex-col gap-2 rounded-control border border-rule p-3">
								<p class="text-body text-ink">
									{diff.formatKey} · {diff.sourceId} · {diff.name || diff.sourceId}: {diff.change}
									· {diff.action}{diff.unmanaged ? ` · ${m.interop_formats_unmanaged()}` : ''}
								</p>
								{#if fields}
									<p class="text-data text-ink-muted">{fields}</p>
								{/if}
								{#if conditions}
									<p class="text-data text-ink-muted">
										{m.interop_formats_conditions()}: {conditions}
									</p>
								{/if}
								{#if diff.unsupported && diff.unsupported.length > 0}
									<p class="text-data text-ink-muted">
										{m.interop_formats_unsupported()}: {diff.unsupported.join(', ')}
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
											{m.interop_formats_keep_local()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_remote'}
												onchange={() => setChoice(key, 'keep_remote')}
											/>
											{m.interop_formats_keep_remote()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'skip'}
												onchange={() => setChoice(key, 'skip')}
											/>
											{m.interop_formats_skip()}
										</label>
									</fieldset>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
				<div>
					<Button type="button" variant="primary" disabled={!canExecute} onclick={runExecute}>
						{busy === 'execute' ? m.interop_loading() : m.interop_formats_execute()}
					</Button>
				</div>
			</section>
		{/if}

		{#if operation}
			<section class="flex flex-col gap-3" aria-label={m.interop_formats_done()}>
				<h3 class="text-title text-ink">{m.interop_formats_done()}</h3>
				<ul class="flex flex-col gap-1">
					{#each operation.outcomes ?? [] as outcome (outcome.sourceId)}
						<li class="text-body text-ink">
							{outcome.sourceId} · {outcome.formatKey || outcome.sourceId} · {outcomeLabel(
								outcome.outcome
							)}{outcome.reason ? ` · ${outcome.reason}` : ''}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
