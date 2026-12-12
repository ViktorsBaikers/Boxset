<script lang="ts">
	import {
		ApiError,
		connectInterop,
		interopConnections,
		previewInterop,
		type InteropConnectionMeta,
		type InteropImportReport
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let { editable, canPreview }: { editable: boolean; canPreview: boolean } = $props();

	const kinds = [
		'library',
		'tags',
		'quality_profiles',
		'quality_definitions',
		'custom_formats',
		'delay_profiles',
		'release_profiles',
		'roots',
		'remote_paths',
		'indexers',
		'clients',
		'notifications',
		'blocklist',
		'exclusions',
		'history'
	];

	let rows = $state<InteropConnectionMeta[]>([]);
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let loadStatus = $state('');

	let label = $state('');
	let url = $state('');
	let apiKey = $state('');
	let busy = $state('');
	let status = $state('');
	let fault = $state(false);
	let selected = $state<string[]>(['library']);
	let report = $state<InteropImportReport | null>(null);

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			const page = await interopConnections();
			rows = page.items ?? [];
			phase = 'ready';
		} catch (error) {
			phase = 'error';
			loadStatus =
				error instanceof ApiError && error.status === 403 ? m.interop_denied() : m.interop_error();
		}
	}

	function refuse(error: unknown): void {
		fault = true;
		status =
			error instanceof ApiError && error.status === 403 ? m.interop_denied() : m.interop_refused();
	}

	async function connect(event: SubmitEvent) {
		event.preventDefault();
		busy = 'connect';
		fault = false;
		status = '';
		try {
			await connectInterop({
				requestId: crypto.randomUUID().replaceAll('-', ''),
				label: label.trim(),
				url: url.trim(),
				apiKey
			});
			label = '';
			url = '';
			apiKey = '';
			await load();
			status = m.interop_saved();
		} catch (error) {
			refuse(error);
		} finally {
			busy = '';
		}
	}

	async function preview(connectionId: string) {
		busy = 'preview';
		fault = false;
		status = '';
		try {
			report = await previewInterop({
				source: { connectionId },
				entities: selected
			});
			status = m.interop_preview_ready();
		} catch (error) {
			report = null;
			refuse(error);
		} finally {
			busy = '';
		}
	}

	function stateText(state: string): string {
		if (state === 'supported') return m.interop_state_supported();
		if (state === 'unsupported') return m.interop_state_unsupported();
		return m.interop_state_refused();
	}

	function completenessText(value: string): string {
		return value === 'complete'
			? m.interop_completeness_complete()
			: m.interop_completeness_partial();
	}

	function toggleKind(kind: string, checked: boolean) {
		selected = checked ? [...selected, kind] : selected.filter((entry) => entry !== kind);
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.interop_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_intro()}</p>
	{#if phase === 'loading'}
		<Status>{m.interop_loading()}</Status>
	{:else if phase === 'error'}
		<Status tone="fault">{loadStatus}</Status>
	{:else}
		{#if status}
			<Status tone={fault ? 'fault' : 'done'}>{status}</Status>
		{/if}
		{#if rows.length === 0}
			<Status>{m.interop_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-4">
				{#each rows as connection (connection.id)}
					<li class="rounded-board border border-rule bg-board p-4">
						<div class="flex flex-wrap items-end gap-3">
							<h3 class="text-control text-ink">{connection.label}</h3>
							<span class="text-data text-ink-muted">{connection.redactedOrigin}</span>
						</div>
						<p class="mt-2 flex flex-wrap gap-3 text-data text-ink-muted">
							<span>{stateText(connection.state)}</span>
							<span>
								{connection.credentialConfigured
									? m.interop_credential_set()
									: m.interop_no_credential()}
							</span>
						</p>
						{#if canPreview && connection.state === 'supported'}
							<div class="mt-3 flex flex-wrap gap-2">
								<Button
									variant="primary"
									disabled={busy !== ''}
									onclick={() => preview(connection.id)}
								>
									{m.interop_preview()}
								</Button>
							</div>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
		{#if editable}
			<form class="flex flex-col gap-4" onsubmit={connect}>
				<Field
					id="interop-label"
					label={m.interop_label()}
					value={label}
					oninput={(event) => (label = event.currentTarget.value)}
					required
				/>
				<Field
					id="interop-url"
					label={m.interop_url()}
					description={m.interop_url_hint()}
					value={url}
					oninput={(event) => (url = event.currentTarget.value)}
					required
					inputmode="url"
				/>
				<Field
					id="interop-api-key"
					label={m.interop_api_key()}
					description={m.interop_api_key_hint()}
					type="password"
					autocomplete="off"
					value={apiKey}
					oninput={(event) => (apiKey = event.currentTarget.value)}
				/>
				<fieldset class="flex flex-col gap-2">
					<legend class="text-control text-ink">{m.interop_entities()}</legend>
					<div class="flex flex-wrap gap-x-4 gap-y-2">
						{#each kinds as kind (kind)}
							<label class="flex items-center gap-2 text-body text-ink">
								<input
									type="checkbox"
									checked={selected.includes(kind)}
									onchange={(event) => toggleKind(kind, event.currentTarget.checked)}
								/>
								{kind}
							</label>
						{/each}
					</div>
				</fieldset>
				<Button type="submit" variant="primary" disabled={busy !== ''}>
					{m.interop_connect()}
				</Button>
			</form>
		{/if}
		{#if report}
			<section class="flex flex-col gap-4 rounded-board border border-rule bg-board p-4">
				<h3 class="text-title text-ink">{m.interop_preview()}</h3>
				<p class="text-body text-ink">{completenessText(report.completeness)}</p>
				<p class="text-data text-ink-muted">
					{m.interop_observed({ when: report.observedAt })}
				</p>
				<div class="grid gap-4 sm:grid-cols-3">
					<div>
						<h4 class="text-control text-ink">{m.interop_checked()}</h4>
						<ul class="mt-1 flex flex-col gap-1 text-data text-ink-muted">
							{#each report.checked ?? [] as scope (scope.entity)}
								<li>{scope.entity}: {scope.count}</li>
							{/each}
						</ul>
					</div>
					<div>
						<h4 class="text-control text-ink">{m.interop_excluded()}</h4>
						<ul class="mt-1 flex flex-col gap-1 text-data text-ink-muted">
							{#each report.excluded ?? [] as scope (scope.entity)}
								<li>{scope.entity}: {scope.count}</li>
							{/each}
						</ul>
					</div>
					<div>
						<h4 class="text-control text-ink">{m.interop_unknown()}</h4>
						<ul class="mt-1 flex flex-col gap-1 text-data text-ink-muted">
							{#each report.unknown ?? [] as scope (scope.entity)}
								<li>{scope.entity}: {scope.count}</li>
							{/each}
						</ul>
					</div>
				</div>
				<dl class="grid grid-cols-2 gap-2 text-data">
					<div>
						<dt class="text-ink-muted">{m.interop_counts()}</dt>
						<dd class="text-ink">
							{report.counts.selected} / {report.counts.preserve} / {report.counts.conflict} /
							{report.counts.unmappedProfiles} / {report.counts.missingPaths} /
							{report.counts.skip} / {report.counts.unsupported}
						</dd>
					</div>
				</dl>
				<div>
					<h4 class="text-control text-ink">{m.interop_issues()}</h4>
					{#if (report.issues ?? []).length === 0}
						<p class="mt-1 text-data text-ink-muted">{m.interop_no_issues()}</p>
					{:else}
						<ul class="mt-1 flex flex-col gap-1 text-data text-ink-muted">
							{#each (report.issues ?? []).slice(0, 20) as issue (issue.sourceKey.sourceId + issue.kind)}
								<li>{issue.sourceKey.sourceId}: {issue.kind}</li>
							{/each}
						</ul>
					{/if}
				</div>
			</section>
		{/if}
	{/if}
</section>
