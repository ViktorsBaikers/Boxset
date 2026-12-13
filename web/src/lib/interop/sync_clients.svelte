<script lang="ts">
	import {
		ApiError,
		executeInteropClients,
		previewInteropClients,
		type InteropClientsDecision,
		type InteropClientsDiff,
		type InteropClientsOperation,
		type InteropClientsPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Download-client reconcile: preview the exact whole-client diff
	// first, choose explicitly on conflicts and soft removals, supply
	// write-only credentials only where a pull needs them, then apply.
	// A credential is sent once to apply and never shown again; the
	// server enforces mode, identity, CAS, category-evidence and audit
	// rules and this component only shows the planned diff and
	// collects decisions. Until the canonical reader/writer is bound
	// the server refuses or stops truthfully and nothing is saved.
	let { editable }: { editable: boolean } = $props();

	let instanceId = $state('');
	let mode = $state('off');
	let busy = $state('');
	let fault = $state('');
	let done = $state('');
	let preview = $state<InteropClientsPreview | null>(null);
	let operation = $state<InteropClientsOperation | null>(null);
	let choices = $state<Record<string, string>>({});
	let credentials = $state<Record<string, Record<string, string>>>({});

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
					? m.interop_clients_stale()
					: m.interop_clients_error();
		done = '';
	}

	function resetPreview() {
		preview = null;
		operation = null;
		choices = {};
		credentials = {};
	}

	async function runPreview(event: SubmitEvent) {
		event.preventDefault();
		busy = 'preview';
		fault = '';
		done = '';
		try {
			preview = await previewInteropClients({ instanceId: instanceId.trim(), mode });
			operation = null;
			choices = {};
			credentials = {};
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
		const decisions: InteropClientsDecision[] = [];
		for (const [sourceId, choice] of Object.entries(choices)) {
			if (choice !== '') decisions.push({ sourceId, choice });
		}
		for (const diff of changed) {
			const supplied = credentials[diff.sourceId] ?? {};
			const secrets: Record<string, string> = {};
			for (const [field, value] of Object.entries(supplied)) {
				if (value !== '') secrets[field] = value;
			}
			if (Object.keys(secrets).length === 0) continue;
			const existing = decisions.find((d) => d.sourceId === diff.sourceId);
			if (existing) {
				existing.secrets = { ...existing.secrets, ...secrets };
			} else {
				decisions.push({ sourceId: diff.sourceId, choice: '', secrets });
			}
		}
		try {
			operation = await executeInteropClients({
				requestId: requestId(),
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode,
				decisions
			});
			done = m.interop_clients_done();
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function outcomeLabel(outcome: string): string {
		switch (outcome) {
			case 'applied':
				return m.interop_clients_outcome_applied();
			case 'rejected':
				return m.interop_clients_outcome_rejected();
			case 'unknown':
				return m.interop_clients_outcome_unknown();
			case 'blocked':
				return m.interop_clients_outcome_blocked();
			case 'conflict':
				return m.interop_clients_outcome_conflict();
			case 'retained':
				return m.interop_clients_outcome_retained();
			case 'stopped':
				return m.interop_clients_outcome_stopped();
			default:
				return m.interop_clients_outcome_skipped();
		}
	}

	function setChoice(key: string, choice: string) {
		choices = { ...choices, [key]: choice };
	}

	function setCredential(key: string, field: string, value: string) {
		credentials = { ...credentials, [key]: { ...credentials[key], [field]: value } };
	}

	function credentialFields(diff: InteropClientsDiff): string[] {
		const fields: string[] = [];
		for (const state of [...(diff.remoteCredentials ?? []), ...(diff.localCredentials ?? [])]) {
			if (!fields.includes(state.field)) {
				fields.push(state.field);
			}
		}
		return fields;
	}

	function fieldText(diff: InteropClientsDiff): string {
		return (diff.fields ?? [])
			.map((f) => `${f.field}: ${f.local || '—'} → ${f.remote || '—'}`)
			.join('; ');
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-clients-heading">
	<h2 id="interop-clients-heading" class="text-title text-ink">{m.interop_clients_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_clients_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-clients-instance"
				label={m.interop_clients_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					resetPreview();
				}}
				required
			/>
			<div class="flex flex-col gap-1">
				<label for="interop-clients-mode" class="text-control text-ink"
					>{m.interop_clients_mode()}</label
				>
				<select
					id="interop-clients-mode"
					class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
					value={mode}
					onchange={(event) => {
						mode = event.currentTarget.value;
						resetPreview();
					}}
				>
					<option value="off">{m.interop_clients_mode_off()}</option>
					<option value="pull">{m.interop_clients_mode_pull()}</option>
					<option value="push">{m.interop_clients_mode_push()}</option>
					<option value="two_way">{m.interop_clients_mode_two_way()}</option>
				</select>
			</div>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_clients_preview()}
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
				aria-label={m.interop_clients_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_clients_preview()}</h3>
				{#if changed.length === 0}
					<Status>{m.interop_clients_no_changes()}</Status>
				{:else}
					<ul class="flex flex-col gap-3">
						{#each changed as diff (diff.sourceId)}
							{@const key = diff.sourceId}
							{@const fields = fieldText(diff)}
							<li class="flex flex-col gap-2 rounded-control border border-rule p-3">
								<p class="text-body text-ink">
									{diff.sourceId} · {diff.name || diff.sourceId}: {diff.change} · {diff.action}{diff.unmanaged
										? ` · ${m.interop_clients_unmanaged()}`
										: ''}
								</p>
								{#if fields}
									<p class="text-data text-ink-muted">{fields}</p>
								{/if}
								{#if diff.unsupported && diff.unsupported.length > 0}
									<p class="text-data text-ink-muted">
										{m.interop_clients_unsupported()}: {diff.unsupported.join(', ')}
									</p>
								{/if}
								{#if diff.categoryBlock}
									<p class="text-data text-ink-muted">
										{m.interop_clients_category_blocked()}: {diff.categoryBlock}
									</p>
								{/if}
								{#if diff.credentialRequired}
									{#each credentialFields(diff) as field (field)}
										<Field
											id={`interop-clients-credential-${key}-${field}`}
											type={field === 'username' ? 'text' : 'password'}
											autocomplete="off"
											label={m.interop_clients_credential({ field })}
											value={credentials[key]?.[field] ?? ''}
											oninput={(event) => setCredential(key, field, event.currentTarget.value)}
										/>
									{/each}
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
											{m.interop_clients_keep_local()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'keep_remote'}
												onchange={() => setChoice(key, 'keep_remote')}
											/>
											{m.interop_clients_keep_remote()}
										</label>
										<label class="flex items-center gap-2 text-body text-ink">
											<input
												type="radio"
												name={`choice-${key}`}
												checked={choices[key] === 'skip'}
												onchange={() => setChoice(key, 'skip')}
											/>
											{m.interop_clients_skip()}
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
										{m.interop_clients_confirm_remove()}
									</label>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
				<div>
					<Button type="button" variant="primary" disabled={!canExecute} onclick={runExecute}>
						{busy === 'execute' ? m.interop_loading() : m.interop_clients_execute()}
					</Button>
				</div>
			</section>
		{/if}

		{#if operation}
			<section class="flex flex-col gap-3" aria-label={m.interop_clients_done()}>
				<h3 class="text-title text-ink">{m.interop_clients_done()}</h3>
				<ul class="flex flex-col gap-1">
					{#each operation.outcomes ?? [] as outcome (outcome.sourceId)}
						<li class="text-body text-ink">
							{outcome.sourceId} · {outcome.clientKey || outcome.sourceId} · {outcomeLabel(
								outcome.outcome
							)}{outcome.reason ? ` · ${outcome.reason}` : ''}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
