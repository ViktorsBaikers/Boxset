<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		completeSeriesSelection,
		getSeriesSelection,
		skipSeriesSelectionMember,
		type SeriesSelection
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	type Phase = 'loading' | 'ready' | 'denied' | 'error';

	let {
		titleId,
		workId,
		executionId = 0,
		canManage = false
	}: {
		titleId: number;
		workId: number;
		executionId?: number;
		canManage?: boolean;
	} = $props();

	let phase = $state<Phase>('loading');
	let selection = $state.raw<SeriesSelection | null>(null);
	let failure = $state('');
	let skipReason = $state('');
	let busy = $state(false);
	let completed = $state(false);
	let generation = 0;

	const canSkip = $derived(canManage && skipReason.trim().length > 0 && !busy);
	const canComplete = $derived(canManage && executionId > 0 && !busy && !completed);

	async function load() {
		const current = ++generation;
		phase = 'loading';
		failure = '';
		try {
			const view = await getSeriesSelection(titleId, workId);
			if (current !== generation) return;
			selection = view;
			completed = view.workState === 'completed';
			phase = 'ready';
		} catch (error) {
			if (current !== generation) return;
			selection = null;
			if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
				phase = 'denied';
			} else {
				phase = 'error';
				failure = m.series_import_error();
			}
		}
	}

	$effect(() => {
		void load();
	});

	async function evidenceDigest(slotId: number, reason: string): Promise<string> {
		const bytes = new TextEncoder().encode(`series-import-skip:${workId}:${slotId}:${reason}`);
		const digest = await crypto.subtle.digest('SHA-256', bytes);
		return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function skipMember(slotId: number) {
		const reason = skipReason.trim();
		if (!reason) return;
		busy = true;
		failure = '';
		try {
			selection = await skipSeriesSelectionMember(titleId, workId, slotId, {
				reason,
				evidenceSha256: await evidenceDigest(slotId, reason)
			});
			phase = 'ready';
		} catch {
			failure = m.series_import_error();
		} finally {
			busy = false;
		}
	}

	async function completeSelection() {
		busy = true;
		failure = '';
		try {
			await completeSeriesSelection(titleId, workId, { executionId });
			completed = true;
			await load();
		} catch {
			failure = m.series_import_error();
		} finally {
			busy = false;
		}
	}

	function memberWord(member: SeriesSelection['members'][number]): string {
		if (member.skipped) return m.series_import_skipped();
		return member.outcomeState || member.state;
	}

	function skippable(member: SeriesSelection['members'][number]): boolean {
		return member.outcomeState !== 'imported' && member.outcomeState !== 'ignored';
	}
</script>

<section aria-labelledby="series-import-heading" class="flex flex-col gap-3">
	<h2 id="series-import-heading" class="text-title text-ink">{m.series_import_heading()}</h2>

	{#if phase === 'loading'}
		<Status>{m.series_import_loading()}</Status>
	{:else if phase === 'denied'}
		<Status tone="fault">{m.series_import_denied()}</Status>
	{:else if phase === 'error'}
		<Status tone="fault">{failure}</Status>
		<Button variant="ghost" onclick={() => void load()}>{m.series_import_retry()}</Button>
	{:else if selection}
		<p role="status" class="text-body text-ink-muted">
			{m.series_import_remaining_wanted({ count: selection.remainingWanted })}
		</p>
		{#if failure}
			<Status tone="fault">{failure}</Status>
		{/if}
		<ul class="flex flex-col gap-2">
			{#each selection.members as member (member.slotId)}
				<li class="flex flex-wrap items-center gap-2">
					<span class="text-body text-ink">{member.ordinal}. {memberWord(member)}</span>
					<span class="text-body text-ink-muted">
						{m.series_import_attested({ attested: member.attested, targets: member.targets })}
					</span>
					{#if canManage && skippable(member) && !completed}
						<Button
							variant="ghost"
							disabled={!canSkip}
							onclick={() => void skipMember(member.slotId)}
						>
							{m.series_import_skip_action()}
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
		{#if canManage && !completed}
			<label class="flex flex-col gap-1 text-control text-ink">
				{m.series_import_skip_reason()}
				<input
					class="rounded-control border border-rule bg-board px-2 py-1 text-body text-ink"
					type="text"
					bind:value={skipReason}
				/>
			</label>
		{/if}
		{#if completed}
			<Status>{m.series_import_completed()}</Status>
		{:else if canManage}
			<Button disabled={!canComplete} onclick={() => void completeSelection()}>
				{m.series_import_complete_action()}
			</Button>
		{/if}
	{/if}
</section>
