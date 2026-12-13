<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		previewPathMapping,
		verifyPathMapping,
		type PathMappingDecision,
		type PathMappingRequest
	} from '../api';
	import Button from '../ui/Button.svelte';

	let { editable }: { editable: boolean } = $props();

	let clientId = $state('');
	let remotePrefix = $state('');
	let remotePath = $state('');
	let sourceRoot = $state('');
	let destinationRoot = $state('');
	let destinationPath = $state('');
	let sizeText = $state('');
	let mode = $state<'preview' | 'verify'>('preview');
	let busy = $state(false);
	let error = $state('');
	let result = $state<PathMappingDecision | undefined>(undefined);

	function request(): PathMappingRequest {
		const size = Number(sizeText.trim());
		return {
			...(clientId.trim() ? { clientId: clientId.trim() } : {}),
			remotePrefix: remotePrefix.trim(),
			remotePath: remotePath.trim(),
			sourceRoot: sourceRoot.trim(),
			destinationRoot: destinationRoot.trim(),
			destinationPath: destinationPath.trim(),
			...(sizeText.trim() && Number.isFinite(size) && size >= 0
				? { sizeBytes: Math.trunc(size) }
				: {})
		};
	}

	async function check() {
		busy = true;
		error = '';
		result = undefined;
		try {
			result =
				mode === 'verify'
					? await verifyPathMapping(request())
					: await previewPathMapping(request());
		} catch (cause) {
			if (cause instanceof ApiError && cause.status === 401) error = m.session_required();
			else if (cause instanceof ApiError && cause.status === 403) error = m.mapping_denied();
			else if (cause instanceof ApiError && (cause.status === 503 || cause.code === 'recovering'))
				error = m.mapping_unavailable();
			else error = m.mapping_error();
		} finally {
			busy = false;
		}
	}

	const stateText = $derived.by(() => {
		switch (result?.state) {
			case 'suggested':
				return m.mapping_state_suggested();
			case 'verified':
				return m.mapping_state_verified();
			case 'conflict':
				return m.mapping_state_conflict();
			case 'unavailable':
				return m.mapping_state_unavailable();
			case 'invalid':
				return m.mapping_state_invalid();
			default:
				return result?.state ?? '';
		}
	});
</script>

<section class="flex flex-col gap-3" aria-labelledby="mapping-title">
	<h2 id="mapping-title" class="text-title text-ink">{m.mapping_title()}</h2>
	<p class="text-body text-ink-muted">{m.mapping_intro()}</p>
	{#if !editable}
		<p role="status" class="text-body text-fault">{m.mapping_denied()}</p>
	{:else}
		<form
			class="flex flex-col gap-2"
			onsubmit={(event) => {
				event.preventDefault();
				void check();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_client_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={clientId}
					maxlength="128"
				/>
			</label>
			<p class="text-label text-ink-muted">{m.mapping_client_help()}</p>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_remote_prefix_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={remotePrefix}
					maxlength="1024"
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_remote_path_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={remotePath}
					maxlength="2048"
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_source_root_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={sourceRoot}
					maxlength="128"
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_destination_root_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={destinationRoot}
					maxlength="128"
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_destination_path_label()}
				<input
					type="text"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={destinationPath}
					maxlength="2048"
					required
				/>
			</label>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.mapping_size_label()}
				<input
					type="number"
					min="0"
					step="1"
					inputmode="numeric"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={sizeText}
				/>
			</label>
			<div class="flex gap-2">
				<Button
					type="submit"
					variant="primary"
					disabled={busy}
					onclick={() => {
						mode = 'preview';
					}}
				>
					{busy && mode === 'preview' ? m.mapping_busy() : m.mapping_preview()}
				</Button>
				<Button
					type="submit"
					disabled={busy}
					onclick={() => {
						mode = 'verify';
					}}
				>
					{busy && mode === 'verify' ? m.mapping_busy() : m.mapping_verify()}
				</Button>
			</div>
		</form>
	{/if}
	{#if error}
		<p role="status" class="text-body text-fault">{error}</p>
	{/if}
	{#if result}
		<dl class="flex flex-col gap-2">
			<div class="flex flex-col gap-1">
				<dt class="text-label text-ink-muted">{m.mapping_state_label()}</dt>
				<dd class="text-data text-ink">{stateText}</dd>
			</div>
			{#if result.relativePath}
				<div class="flex flex-col gap-1">
					<dt class="text-label text-ink-muted">{m.mapping_relative_label()}</dt>
					<dd class="text-data text-ink"><code>{result.relativePath}</code></dd>
				</div>
			{/if}
			<div class="flex flex-col gap-1">
				<dt class="text-label text-ink-muted">{m.mapping_headroom_label()}</dt>
				<dd class="text-data text-ink"><code>{result.databaseHeadroom}</code></dd>
			</div>
			{#if result.mode}
				<div class="flex flex-col gap-1">
					<dt class="text-label text-ink-muted">{m.mapping_mode_label()}</dt>
					<dd class="text-data text-ink"><code>{result.mode}</code></dd>
				</div>
			{/if}
			{#if result.requiredBytes > 0}
				<div class="flex flex-col gap-1">
					<dt class="text-label text-ink-muted">{m.mapping_required_label()}</dt>
					<dd class="text-data text-ink">{result.requiredBytes}</dd>
				</div>
			{/if}
			{#if result.freeBytes > 0}
				<div class="flex flex-col gap-1">
					<dt class="text-label text-ink-muted">{m.mapping_free_label()}</dt>
					<dd class="text-data text-ink">{result.freeBytes}</dd>
				</div>
			{/if}
		</dl>
		{#if result.transferable}
			<p role="status" class="text-body text-ink">{m.mapping_transferable()}</p>
		{:else if result.verified}
			<p role="status" class="text-body text-ink-muted">{m.mapping_not_transferable()}</p>
		{/if}
		{#if result.reasons && result.reasons.length > 0}
			<div class="flex flex-col gap-1">
				<p class="text-label text-ink-muted">{m.mapping_reasons_label()}</p>
				<ul class="flex flex-col gap-1">
					{#each result.reasons as reason (reason.code + reason.field)}
						<li class="text-data text-fault">
							{#if reason.code === 'custody_unavailable'}
								{m.mapping_reason_custody()}
							{:else}
								<code>{reason.code}</code> · {reason.field}
							{/if}
						</li>
					{/each}
				</ul>
			</div>
		{/if}
	{/if}
</section>
