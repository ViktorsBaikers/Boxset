<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		acquisitionHandling,
		saveAcquisitionHandling,
		type AcquisitionHandlingPatch,
		type AcquisitionHandlingSettings
	} from '../api';
	import Button from '../ui/Button.svelte';

	let { editable }: { editable: boolean } = $props();

	type Choice = '' | 'true' | 'false';

	let revision = $state(0);
	let completed = $state<Choice>('');
	let autoFailed = $state<Choice>('');
	let autoInteractive = $state<Choice>('');
	let loadedCompleted = $state<Choice>('');
	let loadedAutoFailed = $state<Choice>('');
	let loadedAutoInteractive = $state<Choice>('');
	let loading = $state(true);
	let loadError = $state('');
	let busy = $state(false);
	let saveError = $state('');
	let saved = $state(false);

	function choice(value: boolean | undefined): Choice {
		return value === undefined ? '' : value ? 'true' : 'false';
	}

	function apply(settings: AcquisitionHandlingSettings) {
		revision = settings.revision;
		completed = choice(settings.completedHandling);
		autoFailed = choice(settings.autoRedownloadFailed);
		autoInteractive = choice(settings.autoRedownloadInteractiveFailures);
		loadedCompleted = completed;
		loadedAutoFailed = autoFailed;
		loadedAutoInteractive = autoInteractive;
	}

	function failureText(cause: unknown, fallback: () => string): string {
		if (cause instanceof ApiError && cause.status === 401) return m.session_required();
		if (cause instanceof ApiError && cause.status === 403) return m.handling_denied();
		if (cause instanceof ApiError && (cause.status === 503 || cause.code === 'recovering'))
			return m.handling_unavailable();
		if (cause instanceof ApiError && cause.status === 409 && cause.code === 'revision_conflict')
			return m.handling_conflict();
		return fallback();
	}

	onMount(async () => {
		if (!editable) {
			loading = false;
			return;
		}
		try {
			apply(await acquisitionHandling());
		} catch (cause) {
			loadError = failureText(cause, m.handling_error);
		} finally {
			loading = false;
		}
	});

	async function save() {
		busy = true;
		saveError = '';
		saved = false;
		const patch: AcquisitionHandlingPatch = { expectedRevision: revision };
		if (completed !== '' && completed !== loadedCompleted)
			patch.completedHandling = completed === 'true';
		if (autoFailed !== '' && autoFailed !== loadedAutoFailed)
			patch.autoRedownloadFailed = autoFailed === 'true';
		if (autoInteractive !== '' && autoInteractive !== loadedAutoInteractive)
			patch.autoRedownloadInteractiveFailures = autoInteractive === 'true';
		try {
			apply(await saveAcquisitionHandling(patch));
			saved = true;
		} catch (cause) {
			saveError = failureText(cause, m.handling_save_error);
		} finally {
			busy = false;
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="handling-title">
	<h2 id="handling-title" class="text-title text-ink">{m.handling_title()}</h2>
	<p class="text-body text-ink-muted">{m.handling_intro()}</p>
	{#if !editable}
		<p role="status" class="text-body text-fault">{m.handling_denied()}</p>
	{:else if loading}
		<p role="status" class="text-body text-ink-muted">{m.handling_loading()}</p>
	{:else if loadError}
		<p role="status" class="text-body text-fault">{loadError}</p>
	{:else}
		<form
			class="flex flex-col gap-2"
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.handling_completed_label()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={completed}
				>
					<option value="">{m.handling_keep()}</option>
					<option value="true">{m.handling_on()}</option>
					<option value="false">{m.handling_off()}</option>
				</select>
			</label>
			<p class="text-label text-ink-muted">{m.handling_completed_help()}</p>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.handling_auto_failed_label()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={autoFailed}
				>
					<option value="">{m.handling_keep()}</option>
					<option value="true">{m.handling_on()}</option>
					<option value="false">{m.handling_off()}</option>
				</select>
			</label>
			<p class="text-label text-ink-muted">{m.handling_auto_failed_help()}</p>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.handling_auto_interactive_label()}
				<select
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={autoInteractive}
				>
					<option value="">{m.handling_keep()}</option>
					<option value="true">{m.handling_on()}</option>
					<option value="false">{m.handling_off()}</option>
				</select>
			</label>
			<p class="text-label text-ink-muted">{m.handling_auto_interactive_help()}</p>
			<div class="flex gap-2">
				<Button type="submit" variant="primary" disabled={busy}>
					{busy ? m.handling_saving() : m.handling_save()}
				</Button>
			</div>
		</form>
	{/if}
	{#if saveError}
		<p role="status" class="text-body text-fault">{saveError}</p>
	{/if}
	{#if saved}
		<p role="status" class="text-body text-ink">{m.handling_saved()}</p>
	{/if}
</section>
