<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { page } from '$app/state';
	import { m } from '../../../../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		saveSettingsResource,
		settingsOperations,
		settingsResource,
		settingsSchema,
		type SettingsField,
		type SettingsOperation,
		type SettingsSchema,
		type SettingsSnapshot,
		type SettingsValueInput
	} from '../../../../../lib/api';
	import Button from '../../../../../lib/ui/Button.svelte';
	import Diagnostics from '../../../../../lib/settings/diagnostics.svelte';

	const kind = $derived(page.params.kind ?? '');
	const id = $derived(page.params.id ?? '');

	let phase = $state<'loading' | 'ready' | 'error' | 'denied' | 'unsupported'>('loading');
	let status = $state('');
	let schema = $state<SettingsSchema | null>(null);
	let snapshot = $state<SettingsSnapshot | null>(null);
	let operations = $state<SettingsOperation[]>([]);
	let form = $state<Record<string, string | number | boolean>>({});
	let secrets = $state<Record<string, string>>({});
	let saving = $state(false);
	let dirty = $state(false);
	let guardOpen = $state(false);
	let pendingUrl = $state<URL | null>(null);
	let pendingExternal = $state(false);
	let guard: HTMLElement | undefined = $state();
	let leaving = false;
	let loadedSubjectKey = $state('');

	type GuardNavigation = {
		cancel: () => void;
		willUnload?: boolean;
		to?: { url: URL; route?: { id: string | null } | null } | null;
	};

	beforeNavigate((navigation: GuardNavigation) => {
		if (leaving || !dirty) return;
		navigation.cancel();
		if (!navigation.to) return;
		pendingUrl = navigation.to.url;
		pendingExternal = Boolean(navigation.willUnload || !navigation.to.route);
		guardOpen = true;
		void tick().then(() => guard?.focus());
	});

	function keepEditing() {
		guardOpen = false;
		pendingUrl = null;
		pendingExternal = false;
	}

	async function discardAndLeave() {
		if (!pendingUrl) return;
		const url = pendingUrl;
		const external = pendingExternal;
		guardOpen = false;
		pendingUrl = null;
		pendingExternal = false;
		dirty = false;
		leaving = true;
		try {
			if (external) window.location.assign(url.href);
			else await goto(url.pathname + url.search + url.hash);
		} catch {
			status = m.settings_resource_navigation_failed();
		}
	}

	function markDirty() {
		dirty = true;
	}

	function denied(error: unknown): boolean {
		return error instanceof ApiError && error.status === 403;
	}

	const fieldLabels: Record<string, () => string> = {
		name: m.settings_resource_field_name,
		enabled: m.settings_resource_field_enabled,
		priority: m.settings_resource_field_priority,
		originScheme: m.settings_resource_field_origin_scheme,
		originHost: m.settings_resource_field_origin_host,
		originPort: m.settings_resource_field_origin_port,
		tlsPinSPKI: m.settings_resource_field_tls_pin,
		username: m.settings_resource_field_username,
		password: m.settings_resource_field_password,
		apiKey: m.settings_resource_field_api_key,
		startPaused: m.settings_resource_field_start_paused,
		addPaused: m.settings_resource_field_add_paused,
		category: m.settings_resource_field_category,
		downloadDir: m.settings_resource_field_download_dir,
		watchDirectory: m.settings_resource_field_watch_directory,
		watchRelativePath: m.settings_resource_field_watch_relative_path,
		readOnly: m.settings_resource_field_read_only,
		removeCompletedDownloads: m.settings_resource_field_remove_completed,
		removeFailedDownloads: m.settings_resource_field_remove_failed
	};

	// A field without compiled copy cannot be rendered honestly: the whole
	// form is unsupported and save stays disabled instead of falling back
	// to the raw field identifier.
	function hasUnsupportedField(): boolean {
		return (schema?.fields ?? []).some((field) => !fieldLabels[field.id]);
	}

	function fill(snap: SettingsSnapshot) {
		const values: Record<string, string | number | boolean> = {};
		for (const value of snap.values) {
			if (value.null) continue;
			if (value.kind === 'boolean') values[value.fieldId] = value.bool === true;
			else if (value.kind === 'integer') values[value.fieldId] = Number(value.value ?? 0);
			else values[value.fieldId] = value.value ?? '';
		}
		form = values;
		secrets = {};
	}

	async function loadHistory() {
		try {
			const pageResult = await settingsOperations(kind, id, { limit: 20 });
			operations = pageResult.items;
		} catch {
			operations = [];
		}
	}

	async function load() {
		phase = 'loading';
		status = '';
		try {
			const [loadedSchema, loadedSnapshot] = await Promise.all([
				settingsSchema(kind, id),
				settingsResource(kind, id)
			]);
			schema = loadedSchema;
			snapshot = loadedSnapshot;
			loadedSubjectKey = loadedSnapshot.subject.permissionKey;
			// A snapshot delivered under another subject than the schema
			// read is not painted: both reads must belong to one delivery.
			if (loadedSchema.subject.permissionKey !== loadedSubjectKey) {
				phase = 'error';
				status = m.settings_resource_error();
				return;
			}
			fill(loadedSnapshot);
			phase = hasUnsupportedField() ? 'unsupported' : 'ready';
			dirty = false;
			void loadHistory();
		} catch (error) {
			phase = denied(error) ? 'denied' : 'error';
			status = denied(error) ? m.settings_resource_denied() : m.settings_resource_error();
		}
	}

	onMount(() => {
		void load();
	});

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
	}

	function secretFields(): SettingsField[] {
		return (schema?.fields ?? []).filter((field) => field.masked);
	}

	function visibleFields(): SettingsField[] {
		return (schema?.fields ?? []).filter((field) => !field.masked);
	}

	function buildValues(): SettingsValueInput[] {
		const out: SettingsValueInput[] = [];
		for (const field of visibleFields()) {
			const raw = form[field.id];
			if (raw === undefined) continue;
			if (field.kind === 'boolean') {
				out.push({ fieldId: field.id, kind: 'boolean', bool: raw === true });
			} else if (field.kind === 'integer') {
				out.push({ fieldId: field.id, kind: 'integer', value: String(raw) });
			} else if (field.kind === 'enum') {
				out.push({ fieldId: field.id, kind: 'enum', value: String(raw) });
			} else {
				out.push({ fieldId: field.id, kind: 'string', value: String(raw) });
			}
		}
		for (const field of secretFields()) {
			const value = secrets[field.id] ?? '';
			out.push(
				value
					? { fieldId: field.id, kind: 'secret', action: 'replace', value }
					: { fieldId: field.id, kind: 'secret', action: 'keep' }
			);
		}
		return out;
	}

	async function save(event: SubmitEvent) {
		event.preventDefault();
		if (!schema || !snapshot || saving) return;
		saving = true;
		status = '';
		// Secret controls clear as soon as the payload is serialized; the
		// mutation inputs handed to the transport are the only copy left.
		const values = buildValues();
		secrets = {};
		try {
			const result = await saveSettingsResource(kind, id, {
				requestId: requestId(),
				expectedRevision: snapshot.revision,
				schemaRevision: schema.revision,
				schemaDigest: schema.schemaDigest,
				values,
				origin: 'settings.downloaders'
			});
			snapshot = result.snapshot;
			fill(result.snapshot);
			dirty = false;
			status = m.settings_resource_saved();
			operations = [result.operation, ...operations];
		} catch (error) {
			secrets = {};
			if (error instanceof ApiError && error.status === 409) {
				status = m.settings_resource_stale();
				void load();
			} else if (denied(error)) {
				status = m.settings_resource_denied();
				phase = 'denied';
			} else if (error instanceof ApiError && error.status === 422) {
				status = m.settings_resource_field_invalid();
			} else {
				status = m.settings_resource_generic_error();
				void loadHistory();
			}
		} finally {
			saving = false;
		}
	}

	function secretState(fieldId: string): boolean {
		return snapshot?.credentialStates.some((s) => s.fieldId === fieldId && s.configured) ?? false;
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.settings_resource_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.settings_resource_loading()}</p>
	{:else if phase === 'denied'}
		<p role="status" class="text-body text-fault">{m.settings_resource_denied()}</p>
	{:else if phase === 'unsupported'}
		<p role="status" class="text-body text-fault">{m.settings_resource_unsupported()}</p>
		<Diagnostics {operations} />
	{:else if phase === 'error'}
		<p role="status" class="text-body text-fault">{status || m.settings_resource_error()}</p>
		<Button variant="ghost" onclick={() => void load()}>{m.settings_resource_retry()}</Button>
	{:else}
		{#if status}
			<p role="status" class="text-body text-ink-muted">{status}</p>
		{/if}

		{#if guardOpen}
			<div
				bind:this={guard}
				tabindex="-1"
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-panel border border-rule bg-board p-4"
			>
				<p class="text-body text-ink">{m.settings_resource_unsaved()}</p>
				<Button variant="ghost" onclick={keepEditing}>
					{m.settings_resource_keep_editing()}
				</Button>
				<Button variant="primary" onclick={() => void discardAndLeave()}>
					{m.settings_resource_discard_leave()}
				</Button>
			</div>
		{/if}

		<form
			class="flex flex-col gap-3 rounded-panel border border-rule bg-board p-4"
			oninput={markDirty}
			onchange={markDirty}
			onsubmit={save}
		>
			{#each visibleFields() as field (field.id)}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{fieldLabels[field.id]?.()}
					{#if field.kind === 'boolean'}
						<input
							type="checkbox"
							class="self-start"
							checked={form[field.id] === true}
							onchange={(event) => {
								form[field.id] = event.currentTarget.checked;
							}}
						/>
					{:else if field.kind === 'enum'}
						<select
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							disabled={field.readOnly}
							bind:value={form[field.id]}
						>
							{#each field.options ?? [] as option (option)}
								<option value={option}>{option}</option>
							{/each}
						</select>
					{:else if field.kind === 'integer'}
						<input
							type="number"
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={form[field.id]}
							required={field.required}
							readonly={field.readOnly}
						/>
					{:else}
						<input
							type="text"
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={form[field.id]}
							required={field.required}
							readonly={field.readOnly}
						/>
					{/if}
				</label>
			{/each}

			{#each secretFields() as field (field.id)}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{fieldLabels[field.id]?.()}
					<input
						type="password"
						autocomplete="off"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={secrets[field.id]}
					/>
					<span class="text-data text-ink-muted">
						{secretState(field.id)
							? m.settings_resource_secret_keep()
							: m.settings_resource_secret_required()}
					</span>
				</label>
			{/each}

			<Button type="submit" variant="primary" disabled={saving}>
				{saving ? m.settings_resource_saving() : m.settings_resource_save()}
			</Button>
		</form>

		<Diagnostics {operations} />
	{/if}
</section>
