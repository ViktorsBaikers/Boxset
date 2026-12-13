<script lang="ts">
	import {
		ApiError,
		executeInteropIndexers,
		previewInteropIndexers,
		type InteropIndexersDecision,
		type InteropIndexersDiff,
		type InteropIndexersOperation,
		type InteropIndexersPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Indexer reconcile: preview the exact whole-indexer diff first,
	// choose explicitly on conflicts and soft removals, supply a
	// write-only credential only where a pull needs one, then apply.
	// A credential is sent once to apply and never shown again; the
	// server enforces mode, identity, CAS and audit rules and this
	// component only shows the planned diff and collects decisions.
	let { editable }: { editable: boolean } = $props();

	let instanceId = $state('');
	let mode = $state('off');
	let busy = $state('');
	let fault = $state('');
	let done = $state('');
	let preview = $state<InteropIndexersPreview | null>(null);
	let operation = $state<InteropIndexersOperation | null>(null);
	let choices = $state<Record<string, string>>({});
	let credential = $state<Record<string, string>>({});
	let credential2 = $state<Record<string, string>>({});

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
					? m.interop_indexers_stale()
					: m.interop_indexers_error();
		done = '';
	}

	function resetPreview() {
		preview = null;
		operation = null;
		choices = {};
		credential = {};
		credential2 = {};
	}

	async function runPreview(event: SubmitEvent) {
		event.preventDefault();
		busy = 'preview';
		fault = '';
		done = '';
		try {
			preview = await previewInteropIndexers({ instanceId: instanceId.trim(), mode });
			operation = null;
			choices = {};
			credential = {};
			credential2 = {};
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
		const decisions: InteropIndexersDecision[] = [];
		for (const [sourceId, choice] of Object.entries(choices)) {
			if (choice !== '') decisions.push({ sourceId, choice });
		}
		for (const diff of changed) {
			const secret = credential[diff.sourceId] ?? '';
			const secret2 = credential2[diff.sourceId] ?? '';
			if (secret === '' && secret2 === '') continue;
			const existing = decisions.find((d) => d.sourceId === diff.sourceId);
			if (existing) {
				if (secret !== '') existing.secret = secret;
				if (secret2 !== '') existing.secret2 = secret2;
			} else {
				decisions.push({
					sourceId: diff.sourceId,
					choice: '',
					...(secret !== '' ? { secret } : {}),
					...(secret2 !== '' ? { secret2 } : {})
				});
			}
		}
		try {
			operation = await executeInteropIndexers({
				requestId: requestId(),
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode,
				decisions
			});
			done = m.interop_indexers_done();
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function outcomeLabel(outcome: string): string {
		switch (outcome) {
			case 'applied':
				return m.interop_indexers_outcome_applied();
			case 'rejected':
				return m.interop_indexers_outcome_rejected();
			case 'unknown':
				return m.interop_indexers_outcome_unknown();
			case 'blocked':
				return m.interop_indexers_outcome_blocked();
			case 'conflict':
				return m.interop_indexers_outcome_conflict();
			case 'retained':
				return m.interop_indexers_outcome_retained();
			case 'stopped':
				return m.interop_indexers_outcome_stopped();
			default:
				return m.interop_indexers_outcome_skipped();
		}
	}

	function setChoice(key: string, choice: string) {
		choices = { ...choices, [key]: choice };
	}

	function setCredential(key: string, value: string) {
		credential = { ...credential, [key]: value };
	}

	function setCredential2(key: string, value: string) {
		credential2 = { ...credential2, [key]: value };
	}

	function fieldText(diff: InteropIndexersDiff): string {
		return (diff.fields ?? [])
			.map((f) => `${f.field}: ${f.local || '—'} → ${f.remote || '—'}`)
			.join('; ');
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-indexers-heading">
	<h2 id="interop-indexers-heading" class="text-title text-ink">{m.interop_indexers_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_indexers_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-indexers-instance"
				label={m.interop_indexers_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					resetPreview();
				}}
				required
			/>
			<div class="flex flex-col gap-1">
				<label for="interop-indexers-mode" class="text-control text-ink"
					>{m.interop_indexers_mode()}</label
				>
				<select
					id="interop-indexers-mode"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					value={mode}
					onchange={(event) => {
						mode = event.currentTarget.value;
						resetPreview();
					}}
				>
					<option value="off">{m.interop_indexers_mode_off()}</option>
					<option value="pull">{m.interop_indexers_mode_pull()}</option>
					<option value="push">{m.interop_indexers_mode_push()}</option>
					<option value="two_way">{m.interop_indexers_mode_two_way()}</option>
				</select>
			</div>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_indexers_preview()}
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
				aria-label={m.interop_indexers_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_indexers_preview()}</h3>
				{#if changed.length === 0}
					<Status>{m.interop_indexers_no_changes()}</Status>
				{:else}
					<ul class="flex flex-col gap-3">
						{#each changed as diff (diff.sourceId)}
							{@const key = diff.sourceId}
							{@const fields = fieldText(diff)}
							<li class="flex flex-col gap-2 rounded-control border border-rule p-3">
								<p class="text-body text-ink">
									{diff.sourceId} · {diff.name || diff.sourceId}: {diff.change} · {diff.action}{diff.unmanaged
										? ` · ${m.interop_indexers_unmanaged()}`
										: ''}
								</p>
								{#if fields}
									<p class="text-data text-ink-muted">{fields}</p>
								{/if}
								{#if diff.unsupported && diff.unsupported.length > 0}
									<p class="text-data text-ink-muted">
										{m.interop_indexers_unsupported()}: {diff.unsupported.join(', ')}
									</p>
								{/if}
								{#if diff.credentialRequired}
									<Field
										id={`interop-indexers-credential-${key}`}
										type="password"
										autocomplete="off"
										label={m.interop_indexers_credential()}
										value={credential[key] ?? ''}
										oninput={(event) => setCredential(key, event.currentTarget.value)}
									/>
									<Field
										id={`interop-indexers-credential2-${key}`}
										type="password"
										autocomplete="off"
										label={m.interop_indexers_credential2()}
										value={credential2[key] ?? ''}
										oninput={(event) => setCredential2(key, event.currentTarget.value)}
									/>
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
											{m.interop_indexers_keep_local()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_remote'}
												onchange={() => setChoice(key, 'keep_remote')}
											/>
											{m.interop_indexers_keep_remote()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'skip'}
												onchange={() => setChoice(key, 'skip')}
											/>
											{m.interop_indexers_skip()}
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
										{m.interop_indexers_confirm_remove()}
									</label>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
				<div>
					<Button type="button" variant="primary" disabled={!canExecute} onclick={runExecute}>
						{busy === 'execute' ? m.interop_loading() : m.interop_indexers_execute()}
					</Button>
				</div>
			</section>
		{/if}

		{#if operation}
			<section class="flex flex-col gap-3" aria-label={m.interop_indexers_done()}>
				<h3 class="text-title text-ink">{m.interop_indexers_done()}</h3>
				<ul class="flex flex-col gap-1">
					{#each operation.outcomes ?? [] as outcome (outcome.sourceId)}
						<li class="text-body text-ink">
							{outcome.sourceId} · {outcome.indexerKey || outcome.sourceId} · {outcomeLabel(
								outcome.outcome
							)}{outcome.reason ? ` · ${outcome.reason}` : ''}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
