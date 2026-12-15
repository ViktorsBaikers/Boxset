<script lang="ts">
	import { resolve } from '$app/paths';
	import type { RecoveryChoiceBody, RecoveryScope } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Current restart versus historical acquisition scope. An ordinary
	// restart (mode current) resumes the accepted work exactly as it
	// stands: the scope is shown for reading and offers no choice, no
	// confirmation and no renewed permission. Only after a restore
	// advanced the epoch (mode historical) does the owner review the
	// dated checked/excluded/unknown partition and choose; choosing
	// never renews or resumes anything, an unknown item stays unknown
	// and is never treated as absent, and newer work outside the
	// presented scope is untouched. Browsing the shared catalogue is a
	// separate surface and stays usable either way.
	type Props = {
		scope?: RecoveryScope | null;
		denied?: boolean;
		unavailable?: boolean;
		busy?: boolean;
		saved?: boolean;
		formError?: string;
		onChoose?: (body: RecoveryChoiceBody) => void;
		onRetry?: () => void;
	};

	let { scope, denied, unavailable, busy, saved, formError, onChoose, onRetry }: Props = $props();

	// Checked requests the owner moves to excluded for this review.
	// Terminal exclusions and unknown items are facts, not choices.
	let moved = $state<number[]>([]);
	let seenEpoch = $state<number | undefined>(undefined);
	$effect(() => {
		const epoch = scope?.restoreEpoch;
		if (epoch !== seenEpoch) {
			seenEpoch = epoch;
			moved = [];
		}
	});
	const isMoved = (id: number) => moved.includes(id);
	const toggle = (id: number) => {
		moved = isMoved(id) ? moved.filter((x) => x !== id) : [...moved, id];
	};
	const historical = $derived(scope?.mode === 'historical');
	const day = (unix: number) => new Date(unix * 1000).toISOString().slice(0, 10);

	function confirm() {
		if (!scope || !historical || !onChoose) return;
		onChoose({
			restoreEpoch: scope.restoreEpoch,
			checkedIds: scope.checked.filter((i) => !isMoved(i.id)).map((i) => i.id),
			excludedIds: [
				...scope.excluded.map((i) => i.id),
				...scope.checked.filter((i) => isMoved(i.id)).map((i) => i.id)
			],
			unknownIds: scope.unknown.map((i) => i.id)
		});
	}
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-restore-title">
	<h2 id="onboarding-restore-title" class="text-control">{m.household_recovery_title()}</h2>
	<p class="text-ink-muted">{m.household_recovery_help()}</p>

	{#if denied}
		<Status tone="fault">{m.household_recovery_denied()}</Status>
	{:else if unavailable || (scope && !scope.restoreEpoch)}
		<Status tone="fault">{m.household_recovery_error()}</Status>
		{#if onRetry}<Button onclick={() => onRetry()}>{m.onboarding_retry()}</Button>{/if}
	{:else if !scope}
		<Status>{m.household_recovery_loading()}</Status>
	{:else}
		<p class="text-ink">
			{historical ? m.household_recovery_historical() : m.household_recovery_current()}
		</p>
		{#if scope.checked.length + scope.excluded.length + scope.unknown.length === 0}
			<p class="text-ink-muted">{m.household_recovery_empty()}</p>
		{/if}

		<section class="flex flex-col gap-1" aria-label={m.household_recovery_checked()}>
			<span class="text-title">{m.household_recovery_checked()}</span>
			{#each scope.checked as item (item.id)}
				<div class="flex flex-wrap items-center gap-2">
					<a
						class="text-data text-ink-muted underline"
						href={resolve('/requests/[id]', { id: String(item.id) })}
					>
						#{item.id} · {item.status} · {day(item.createdAt)}
					</a>
					{#if historical && onChoose}
						<Button onclick={() => toggle(item.id)} disabled={busy}>
							{isMoved(item.id)
								? m.household_recovery_include_action()
								: m.household_recovery_exclude_action()}
						</Button>
					{/if}
				</div>
			{/each}
		</section>

		<section class="flex flex-col gap-1" aria-label={m.household_recovery_excluded()}>
			<span class="text-title">{m.household_recovery_excluded()}</span>
			{#each scope.excluded as item (item.id)}
				<a
					class="text-data text-ink-muted underline"
					href={resolve('/requests/[id]', { id: String(item.id) })}
				>
					#{item.id} · {item.status} · {day(item.createdAt)}
				</a>
			{/each}
			{#if historical}
				{#each scope.checked.filter((i) => isMoved(i.id)) as item (item.id)}
					<a
						class="text-data text-ink-muted underline"
						href={resolve('/requests/[id]', { id: String(item.id) })}
					>
						#{item.id} · {item.status} · {day(item.createdAt)}
					</a>
				{/each}
			{/if}
		</section>

		<section class="flex flex-col gap-1" aria-label={m.household_recovery_unknown()}>
			<span class="text-title">{m.household_recovery_unknown()}</span>
			{#each scope.unknown as item (item.id)}
				<a
					class="text-data text-ink-muted underline"
					href={resolve('/requests/[id]', { id: String(item.id) })}
				>
					#{item.id} · {item.status} · {day(item.createdAt)}
				</a>
			{/each}
		</section>

		{#if formError}
			<Status tone="fault">{formError}</Status>
		{:else if saved}
			<Status>{m.household_recovery_saved()}</Status>
		{/if}
		{#if historical && onChoose}
			<div>
				<Button onclick={confirm} disabled={busy}>
					{busy ? m.household_recovery_pending() : m.household_recovery_save()}
				</Button>
			</div>
		{/if}
	{/if}
</section>
