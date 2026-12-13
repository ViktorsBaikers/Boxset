<script lang="ts">
	import {
		ApiError,
		previewInteropSync,
		reassignInteropManager,
		type InteropManagerFieldInput,
		type InteropManagerScope,
		type InteropSyncPreview
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Declared-manager section: preview actual managed fields, see the
	// durable edit location and the bounded corrective outcome, then assign,
	// reassign or unmanage. One corrective send per field+baseline is
	// enforced server-side; this component only shows the outcome.
	let { editable }: { editable: boolean } = $props();

	type Row = { entityId: string; fieldId: string; desiredValue: string };
	let instanceId = $state('');
	let declaredManager = $state('');
	let editLocation = $state('');
	let rows = $state<Row[]>([{ entityId: '', fieldId: 'cutoff', desiredValue: '' }]);
	let busy = $state('');
	let fault = $state('');
	let preview = $state<InteropSyncPreview | null>(null);
	let scope = $state<InteropManagerScope | null>(null);
	let done = $state('');

	const fields = $derived(
		rows
			.filter((r) => r.entityId.trim() !== '' && r.fieldId.trim() !== '')
			.map((r) => ({
				entityId: r.entityId.trim(),
				fieldId: r.fieldId.trim(),
				desiredValue: r.desiredValue
			})) satisfies InteropManagerFieldInput[]
	);
	const canPreview = $derived(editable && instanceId.trim() !== '' && fields.length > 0);
	const canAssign = $derived(
		editable &&
			preview !== null &&
			(preview.stoppedReason === undefined || (preview.fields?.length ?? 0) === 0)
	);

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
					? m.interop_manager_stale()
					: m.interop_manager_error();
		done = '';
	}

	async function runPreview(event: SubmitEvent) {
		event.preventDefault();
		busy = 'preview';
		fault = '';
		done = '';
		try {
			preview = await previewInteropSync({
				instanceId: instanceId.trim(),
				groupCode: 'quality_profiles_definitions',
				declaredManager: declaredManager.trim(),
				editLocation: editLocation.trim(),
				scopeId: scope?.id,
				fields
			});
		} catch (error) {
			preview = null;
			fail(error);
		} finally {
			busy = '';
		}
	}

	async function assign(unmanage: boolean) {
		if (!preview) return;
		busy = unmanage ? 'unmanage' : 'assign';
		fault = '';
		done = '';
		try {
			scope = await reassignInteropManager(scope?.id ?? 'new', {
				requestId: requestId(),
				scopeId: scope?.id,
				expectedRevision: scope?.revision,
				previewId: preview.id,
				expectedPreviewRevision: preview.revision,
				mode: 'push',
				instanceId: instanceId.trim(),
				groupCode: 'quality_profiles_definitions',
				declaredManager: declaredManager.trim(),
				editLocation: editLocation.trim(),
				newBaselineDigest: preview.baselineDigest,
				newManagedFields: unmanage ? [] : fields
			});
			done = unmanage ? m.interop_manager_unmanaged() : m.interop_manager_assigned();
			preview = null;
		} catch (error) {
			fail(error);
		} finally {
			busy = '';
		}
	}

	function addRow() {
		if (rows.length < 10) rows = [...rows, { entityId: '', fieldId: '', desiredValue: '' }];
	}

	function fieldState(state: string): string {
		switch (state) {
			case 'applied':
				return m.interop_manager_field_applied();
			case 'unknown':
				return m.interop_manager_field_unknown();
			case 'spent':
				return m.interop_manager_field_spent();
			default:
				return m.interop_manager_field_pending();
		}
	}

	function stoppedText(previewOrScope: InteropSyncPreview | InteropManagerScope): string {
		if ('stoppedReason' in previewOrScope && previewOrScope.stoppedReason) {
			return previewOrScope.stoppedReason === 'adoption_unproved'
				? m.interop_manager_adoption_unproved()
				: m.interop_manager_writer_unavailable();
		}
		return previewOrScope.state === 'stopped' ? m.interop_manager_stopped() : '';
	}
</script>

<section class="flex flex-col gap-4" aria-labelledby="interop-manager-heading">
	<h2 id="interop-manager-heading" class="text-title text-ink">{m.interop_manager_title()}</h2>
	<p class="text-body text-ink-muted">{m.interop_manager_intro()}</p>
	{#if !editable}
		<Status tone="fault">{m.interop_denied()}</Status>
	{:else}
		<form class="flex flex-col gap-4" onsubmit={runPreview}>
			<Field
				id="interop-manager-instance"
				label={m.interop_manager_instance()}
				value={instanceId}
				oninput={(event) => {
					instanceId = event.currentTarget.value;
					preview = null;
				}}
				required
			/>
			<Field
				id="interop-manager-name"
				label={m.interop_manager_declared()}
				value={declaredManager}
				oninput={(event) => {
					declaredManager = event.currentTarget.value;
					preview = null;
				}}
				required
			/>
			<Field
				id="interop-manager-edit-location"
				label={m.interop_manager_edit_location()}
				description={m.interop_manager_edit_location_hint()}
				value={editLocation}
				oninput={(event) => {
					editLocation = event.currentTarget.value;
					preview = null;
				}}
				required
			/>
			<fieldset class="flex flex-col gap-3">
				<legend class="text-control text-ink">{m.interop_manager_fields()}</legend>
				{#each rows as row, i (i)}
					<div class="flex flex-wrap gap-3">
						<Field
							id={`interop-manager-entity-${i}`}
							label={m.interop_manager_entity()}
							value={row.entityId}
							oninput={(event) => (row.entityId = event.currentTarget.value)}
							required
						/>
						<Field
							id={`interop-manager-field-${i}`}
							label={m.interop_manager_field()}
							value={row.fieldId}
							oninput={(event) => (row.fieldId = event.currentTarget.value)}
							required
						/>
						<Field
							id={`interop-manager-value-${i}`}
							label={m.interop_manager_desired()}
							value={row.desiredValue}
							oninput={(event) => (row.desiredValue = event.currentTarget.value)}
						/>
					</div>
				{/each}
				<div>
					<Button type="button" disabled={rows.length >= 10} onclick={addRow}>
						{m.interop_manager_add_field()}
					</Button>
				</div>
			</fieldset>
			<Button type="submit" variant="primary" disabled={!canPreview || busy !== ''}>
				{busy === 'preview' ? m.interop_loading() : m.interop_manager_preview()}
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
				aria-label={m.interop_manager_preview()}
			>
				<h3 class="text-title text-ink">{m.interop_manager_preview()}</h3>
				<p class="text-body text-ink">
					{m.interop_manager_edit_location()}: {preview.editLocation}
				</p>
				<p class="text-body text-ink-muted">
					{preview.pausedAdoptionProved && preview.behavioralPolicyProved
						? m.interop_manager_adoption_proved()
						: m.interop_manager_adoption_unproved()}
				</p>
				{#if stoppedText(preview)}
					<Status tone="fault">{stoppedText(preview)}</Status>
				{/if}
				<ul class="flex flex-col gap-1">
					{#each preview.fields as field (field.entityId + '|' + field.fieldId)}
						<li class="text-data text-ink">
							{field.fieldId} · {fieldState(field.correctionState)}
							{#if field.correctionSpent}
								({m.interop_manager_sends({ count: field.correctionSends })})
							{/if}
						</li>
					{/each}
				</ul>
				<div class="flex flex-wrap gap-3">
					<Button
						type="button"
						variant="primary"
						disabled={!canAssign || busy !== ''}
						onclick={() => assign(false)}
					>
						{m.interop_manager_assign()}
					</Button>
					<Button type="button" disabled={busy !== ''} onclick={() => assign(true)}>
						{m.interop_manager_unmanage()}
					</Button>
				</div>
			</section>
		{/if}

		{#if scope}
			<section
				class="flex flex-col gap-3 rounded-board border border-rule bg-board p-4"
				aria-label={m.interop_manager_current()}
			>
				<h3 class="text-title text-ink">{m.interop_manager_current()}</h3>
				<p class="text-body text-ink">
					{m.interop_manager_edit_location()}: {scope.editLocation}
				</p>
				{#if stoppedText(scope)}
					<Status tone="fault">{stoppedText(scope)}</Status>
				{/if}
				<ul class="flex flex-col gap-1">
					{#each scope.fields as field (field.entityId + '|' + field.fieldId)}
						<li class="text-data text-ink">
							{field.fieldId} · {fieldState(field.correctionState)}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>
