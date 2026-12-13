<script lang="ts">
	import type { Symptom } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Private symptom review: the reporter files what went wrong and
	// explicitly resolves or reopens it. Unknown-copy and identified
	// states stay distinct; nothing here replaces, removes or
	// resolves any copy by implication, and no success is shown
	// before the owner refetches the durable symptom list.
	let {
		symptoms = [],
		pending = false,
		failed = false,
		onreport,
		onresolve,
		onreopen
	}: {
		symptoms?: Symptom[];
		pending?: boolean;
		failed?: boolean;
		onreport: (note: string) => void;
		onresolve: (symptom: Symptom) => void;
		onreopen: (symptom: Symptom) => void;
	} = $props();

	let note = $state('');
</script>

<section class="flex flex-col gap-3" aria-label={m.request_symptom_title()}>
	<span class="text-title">{m.request_symptom_title()}</span>
	<p class="text-body text-ink-muted">{m.request_symptom_help()}</p>
	{#if failed}
		<Status tone="fault">{m.request_symptom_failed()}</Status>
	{/if}
	{#each symptoms as symptom (symptom.id)}
		<div class="flex flex-col gap-1">
			<p class="text-body text-ink">{symptom.note}</p>
			<p class="text-data text-ink-muted">
				{symptom.status === 'resolved'
					? m.request_symptom_resolved()
					: m.request_symptom_unresolved()}
			</p>
			<p class="text-data text-ink-muted">
				{symptom.unknownVersion ? m.request_symptom_unknown() : m.request_symptom_identified()}
			</p>
			<span class="flex gap-2">
				{#if symptom.status === 'resolved'}
					<Button onclick={() => onreopen(symptom)} disabled={pending}>
						{m.request_symptom_reopen_action()}
					</Button>
				{:else}
					<Button onclick={() => onresolve(symptom)} disabled={pending}>
						{pending ? m.request_symptom_resolve_pending() : m.request_symptom_resolve_action()}
					</Button>
				{/if}
			</span>
		</div>
	{/each}
	<label for="symptom-note" class="text-control text-ink">
		{m.request_symptom_note_label()}
	</label>
	<textarea
		id="symptom-note"
		class="w-full rounded-control border border-rule bg-board px-3 py-2 text-body text-ink"
		bind:value={note}
		rows="3"
		maxlength="500"></textarea>
	<span class="flex gap-2">
		<Button onclick={() => onreport(note.trim())} disabled={pending || note.trim() === ''}>
			{pending ? m.request_symptom_report_pending() : m.request_symptom_report_action()}
		</Button>
	</span>
</section>
