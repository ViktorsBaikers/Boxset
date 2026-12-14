<script lang="ts">
	import type { ProgressSnapshot, StepProgress } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Presentational seven-step progress. The mark (what the operator did)
	// and the capability (what currently works) are shown as separate texts:
	// a skipped step reads "Skipped · Not checked yet", never a success.
	// Commit buttons appear only when the caller supplies onCommit, i.e.
	// only for steps whose original owner body actually exists.
	type Props = {
		snapshot: ProgressSnapshot;
		busyStep?: string;
		onSkip?: (step: string) => void;
		onCommit?: (step: string) => void;
	};

	let { snapshot, busyStep, onSkip, onCommit }: Props = $props();

	const stepNames: Record<string, () => string> = {
		folders: () => m.onboarding_step_folders(),
		downloader: () => m.onboarding_step_downloader(),
		indexers: () => m.onboarding_step_indexers(),
		quality: () => m.onboarding_step_quality(),
		media_server: () => m.onboarding_step_media_server(),
		library_import: () => m.onboarding_step_library_import(),
		health: () => m.onboarding_step_health()
	};
	const actionNames: Record<string, () => string> = {
		folders: () => m.onboarding_action_folders(),
		downloader: () => m.onboarding_action_downloader(),
		indexers: () => m.onboarding_action_indexers(),
		quality: () => m.onboarding_action_quality(),
		media_server: () => m.onboarding_action_media_server(),
		library_import: () => m.onboarding_action_library_import(),
		health: () => m.onboarding_action_health()
	};

	function markText(step: StepProgress): string {
		switch (step.mark) {
			case 'committed':
				return m.onboarding_mark_committed();
			case 'skipped':
				return m.onboarding_mark_skipped();
			default:
				return m.onboarding_mark_unvisited();
		}
	}

	function capabilityText(step: StepProgress): string {
		switch (step.capability) {
			case 'pending':
				return m.onboarding_capability_pending();
			case 'current':
				return m.onboarding_capability_current();
			case 'stale':
				return m.onboarding_capability_stale();
			case 'failed':
				return m.onboarding_capability_failed();
			case 'partial':
				return m.onboarding_capability_partial();
			case 'unknown':
				return m.onboarding_capability_unknown();
			default:
				return m.onboarding_capability_unchecked();
		}
	}

	function name(step: string): string {
		return (stepNames[step] ?? (() => step))();
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="onboarding-title">
	<h1 id="onboarding-title" class="text-title">{m.onboarding_title()}</h1>
	<p class="text-ink-muted">{m.onboarding_intro()}</p>
	<p class="text-ink">{m.onboarding_resume({ step: name(snapshot.resumeStep) })}</p>
	{#if snapshot.completed}
		<Status>{m.onboarding_completed()}</Status>
	{/if}
	<ol class="flex flex-col gap-2">
		{#each snapshot.steps as step (step.step)}
			<li class="rounded-cover border border-rule bg-board p-3">
				<details open={step.step === snapshot.resumeStep}>
					<summary class="cursor-pointer text-control">
						<span>{name(step.step)}</span>
						<span class="text-ink-muted">— {markText(step)} · {capabilityText(step)}</span>
					</summary>
					<div class="mt-2 flex flex-wrap items-center gap-2">
						{#if step.capability === 'stale' || step.capability === 'failed' || step.capability === 'unknown'}
							<Status tone="fault">{capabilityText(step)}</Status>
						{:else if step.capability === 'current'}
							<Status tone="done">{capabilityText(step)}</Status>
						{:else}
							<Status>{capabilityText(step)}</Status>
						{/if}
						{#if onCommit}
							<Button
								variant="primary"
								disabled={busyStep === step.step}
								onclick={() => onCommit?.(step.step)}
							>
								{(actionNames[step.step] ?? (() => step.step))()}
							</Button>
						{/if}
						{#if onSkip && step.mark !== 'skipped'}
							<Button
								variant="ghost"
								disabled={busyStep === step.step}
								onclick={() => onSkip?.(step.step)}
							>
								{m.onboarding_skip()}
							</Button>
						{/if}
					</div>
				</details>
			</li>
		{/each}
	</ol>
</section>
