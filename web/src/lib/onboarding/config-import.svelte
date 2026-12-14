<script lang="ts">
	import type { InteropConnectionMeta, InteropImportReport } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The manager-configuration import step, mounted in setup. The page
	// owns the reads: the original connections list and the original
	// dry preview. Previewing reads the connected source over GET only,
	// seals a dated report, and imports nothing — there is no accept
	// step behind this surface yet, so nothing here claims a
	// confirmation. The report's own categories stay distinct: scopes
	// read, excluded and unknown; counts selected, preserved, skipped,
	// conflicted, unmapped, missing-path and unsupported; and issues by
	// kind. Completeness reads complete, partial or unknown as
	// reported — partial or unknown can never seal a full confirmation,
	// and a repeated preview over unchanged evidence converges to the
	// same digest instead of merging a conflict away. Source media is
	// never written by a preview.
	type Props = {
		connections?: InteropConnectionMeta[] | null;
		unavailable?: boolean;
		denied?: boolean;
		editable?: boolean;
		busy?: boolean;
		report?: InteropImportReport | null;
		onPreview?: (connectionId: string) => void;
	};

	let { connections, unavailable, denied, editable, busy, report, onPreview }: Props = $props();

	function completenessText(value: string | undefined): string {
		if (value === 'complete') return m.onboarding_manager_completeness_complete();
		if (value === 'partial') return m.onboarding_manager_completeness_partial();
		return m.onboarding_manager_completeness_unknown();
	}

	const sealed = $derived(report != null && report.completeness === 'complete');
	const issues = $derived(report?.issues ?? []);
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-manager-title">
	<h2 id="onboarding-manager-title" class="text-control">{m.onboarding_manager_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_manager_intro()}</p>

	{#if denied}
		<Status tone="fault">{m.onboarding_manager_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_manager_denied_next()}</p>
	{:else if unavailable}
		<Status tone="fault">{m.onboarding_manager_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_manager_unavailable_next()}</p>
	{:else if !connections}
		<Status>{m.onboarding_manager_unchecked()}</Status>
		<p class="text-ink-muted">{m.onboarding_manager_unchecked_next()}</p>
	{:else if connections.length === 0}
		<Status>{m.onboarding_manager_no_source()}</Status>
		<p class="text-ink-muted">{m.onboarding_manager_no_source_next()}</p>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each connections as connection (connection.id)}
				<li class="flex flex-wrap items-center gap-2 rounded-board border border-rule bg-board p-3">
					<span class="text-control text-ink">{connection.label}</span>
					<span class="text-data text-ink-muted">{connection.state}</span>
					{#if editable && connection.state === 'supported'}
						<Button disabled={busy} onclick={() => onPreview?.(connection.id)}>
							{m.onboarding_manager_preview()}
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}

	{#if report}
		<section class="flex flex-col gap-2 rounded-board border border-rule bg-board p-4">
			<h3 class="text-control">{m.onboarding_manager_report()}</h3>
			<p class="text-body text-ink">{completenessText(report.completeness)}</p>
			<p class="text-data text-ink-muted">
				{m.onboarding_manager_observed({ when: report.observedAt })}
			</p>
			{#if sealed}
				<p class="text-body text-ink-muted">{m.onboarding_manager_preview_only()}</p>
			{:else}
				<Status tone="fault">{m.onboarding_manager_not_sealed()}</Status>
				<p class="text-ink-muted">{m.onboarding_manager_not_sealed_next()}</p>
			{/if}
			<dl class="grid grid-cols-2 gap-2 text-data">
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_checked()}</dt>
					<dd class="text-ink">
						{#each report.checked ?? [] as scope (scope.entity)}
							<span class="block">{scope.entity}: {scope.count}</span>
						{/each}
					</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_unknown_scope()}</dt>
					<dd class="text-ink">
						{#each report.unknown ?? [] as scope (scope.entity)}
							<span class="block">{scope.entity}: {scope.count}</span>
						{/each}
					</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_excluded()}</dt>
					<dd class="text-ink">
						{#each report.excluded ?? [] as scope (scope.entity)}
							<span class="block">{scope.entity}: {scope.count}</span>
						{/each}
					</dd>
				</div>
			</dl>
			<dl class="grid grid-cols-2 gap-2 text-data">
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_selected()}</dt>
					<dd class="text-ink">{report.counts.selected}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_preserve()}</dt>
					<dd class="text-ink">{report.counts.preserve}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_skip()}</dt>
					<dd class="text-ink">{report.counts.skip}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_conflict()}</dt>
					<dd class="text-ink">{report.counts.conflict}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_unmapped()}</dt>
					<dd class="text-ink">{report.counts.unmappedProfiles}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_missing()}</dt>
					<dd class="text-ink">{report.counts.missingPaths}</dd>
				</div>
				<div>
					<dt class="text-ink-muted">{m.onboarding_manager_count_unsupported()}</dt>
					<dd class="text-ink">{report.counts.unsupported}</dd>
				</div>
			</dl>
			<div>
				<h4 class="text-control">{m.onboarding_manager_issues()}</h4>
				{#if issues.length === 0}
					<p class="text-data text-ink-muted">{m.onboarding_manager_no_issues()}</p>
				{:else}
					<ul class="flex flex-col gap-1 text-data text-ink-muted">
						{#each issues.slice(0, 20) as issue (issue.sourceKey.sourceId + issue.kind)}
							<li>{issue.sourceKey.sourceId}: {issue.kind} ({issue.reason.code})</li>
						{/each}
					</ul>
					{#if issues.length > 20}
						<p class="text-data text-ink-muted">
							{m.onboarding_manager_more_issues({ count: issues.length - 20 })}
						</p>
					{/if}
				{/if}
			</div>
		</section>
	{/if}

	<p class="text-ink-muted">{m.onboarding_manager_preserved()}</p>
</section>
