<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		clientConfig,
		clientSchema,
		createClientConfig,
		testClientConfig,
		updateClientConfig,
		type ClientCreateBody,
		type ClientField,
		type ClientPatchBody,
		type ClientSchema,
		type ClientView
	} from '../api';
	import Button from '../ui/Button.svelte';

	let {
		clientId = '',
		onchanged = () => {}
	}: { clientId?: string; onchanged?: (client: ClientView) => void } = $props();

	let phase = $state<'loading' | 'ready' | 'error' | 'denied'>('loading');
	let status = $state('');
	let schema = $state<ClientSchema | null>(null);
	let client = $state<ClientView | null>(null);
	let kind = $state<'qbittorrent' | 'sabnzbd'>('qbittorrent');
	let profile = $state<'native' | 'decypharr_qbit' | 'rdt_qbit' | 'decypharr_sab' | 'rdt_sab'>(
		'native'
	);
	let form = $state<Record<string, string | number | boolean>>({});
	let secrets = $state<Record<string, string>>({});
	let pinConfirmed = $state(false);
	let saving = $state(false);
	let testing = $state(false);
	let switching = $state(false);
	let failedKind = $state<'qbittorrent' | 'sabnzbd' | null>(null);
	// The latest kind-switch refusal, so load can tell a denial from a failure.
	let switchFailure: unknown = null;
	type GuardNavigation = {
		cancel: () => void;
		willUnload?: boolean;
		to?: { url: URL; route?: { id: string | null } | null } | null;
	};
	let dirty = $state(false);
	let guardOpen = $state(false);
	let pendingUrl = $state<URL | null>(null);
	let pendingExternal = $state(false);
	let guard: HTMLElement | undefined = $state();
	let leaving = false;

	// A form with edits intercepts the next client-side navigation and offers
	// Keep editing / Discard and leave inline, never a stacked modal.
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
			status = m.settings_clients_navigation_failed();
		} finally {
			leaving = false;
		}
	}

	function markDirty(event: Event) {
		const target = event.target;
		if (target instanceof HTMLElement && target.dataset.kindSwitch !== undefined) return;
		dirty = true;
	}

	function denied(error: unknown): boolean {
		return error instanceof ApiError && error.status === 403;
	}

	function stale(error: unknown): boolean {
		return error instanceof ApiError && error.status === 409 && error.code === 'client_conflict';
	}

	function pinChanged(error: unknown): boolean {
		return error instanceof ApiError && error.code === 'client_pin_mismatch';
	}

	function testFailure(error: unknown): string {
		if (error instanceof ApiError && error.status === 403) return m.settings_clients_denied();
		if (error instanceof ApiError && error.status === 429) return m.settings_clients_test_busy();
		if (error instanceof ApiError && error.status >= 400 && error.status < 500)
			return m.settings_clients_test_refused();
		return m.settings_clients_test_unavailable();
	}

	onMount(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		status = '';
		try {
			if (clientId) {
				const [loadedSchema, loaded] = await Promise.all([
					clientSchema({ clientId }),
					clientConfig(clientId)
				]);
				schema = loadedSchema;
				client = loaded;
				kind = loaded.kind === 'sabnzbd' ? 'sabnzbd' : 'qbittorrent';
				profile =
					loaded.implementation === 'decypharr_qbit'
						? 'decypharr_qbit'
						: loaded.implementation === 'rdt_qbit'
							? 'rdt_qbit'
							: loaded.implementation === 'decypharr_sab'
								? 'decypharr_sab'
								: loaded.implementation === 'rdt_sab'
									? 'rdt_sab'
									: 'native';
				fill(loaded);
			} else if (!(await choose(kind))) {
				phase = denied(switchFailure) ? 'denied' : 'error';
				status = denied(switchFailure) ? m.settings_clients_denied() : m.settings_clients_error();
				return;
			}
			phase = 'ready';
			dirty = false;
		} catch (error) {
			phase = denied(error) ? 'denied' : 'error';
			status = denied(error) ? m.settings_clients_denied() : m.settings_clients_error();
		}
	}

	async function choose(
		next: 'qbittorrent' | 'sabnzbd',
		nextProfile: 'native' | 'decypharr_qbit' | 'rdt_qbit' | 'decypharr_sab' | 'rdt_sab' = 'native'
	): Promise<boolean> {
		if (dirty) {
			status = m.settings_clients_unsaved();
			return false;
		}
		const previous = kind;
		const previousProfile = profile;
		kind = next;
		profile = nextProfile;
		switching = true;
		failedKind = null;
		switchFailure = null;
		try {
			const bridgeQuery =
				next === 'qbittorrent' && nextProfile === 'decypharr_qbit'
					? { kind: next, implementation: 'decypharr_qbit', version: '2.7', apiVersion: '2.7' }
					: next === 'qbittorrent' && nextProfile === 'rdt_qbit'
						? { kind: next, implementation: 'rdt_qbit', version: '2.0.142', apiVersion: '2.7' }
						: next === 'sabnzbd' && nextProfile === 'decypharr_sab'
							? {
									kind: next,
									implementation: 'decypharr_sab',
									version: '2.7',
									apiVersion: '4.5.0'
								}
							: next === 'sabnzbd' && nextProfile === 'rdt_sab'
								? {
										kind: next,
										implementation: 'rdt_sab',
										version: '2.0.142',
										apiVersion: '4.4.0'
									}
								: { kind: next };
			const loaded = await clientSchema(bridgeQuery);
			schema = loaded;
			client = null;
			form = {
				name: '',
				originScheme: 'https',
				originHost: '',
				originPort: 0,
				tlsPin: ''
			};
			for (const field of loaded.fields) {
				if (!field.masked) form[field.field] = field.type === 'boolean' ? false : '';
			}
			secrets = {};
			pinConfirmed = false;
			dirty = false;
			return true;
		} catch (error) {
			// The select value already moved: put it back so the shown inventory
			// and the chosen kind stay one answer.
			kind = previous;
			profile = previousProfile;
			failedKind = next;
			switchFailure = error;
			return false;
		} finally {
			switching = false;
		}
	}

	function fill(loaded: ClientView) {
		const values: Record<string, string | number | boolean> = {
			name: loaded.name,
			originScheme: loaded.originScheme,
			originHost: loaded.originHost,
			originPort: loaded.originPort,
			tlsPin: '',
			category: loaded.category,
			...loaded.settings
		};
		// A stored setting arrives as a string: a checkbox compares booleans.
		for (const field of schema?.fields ?? []) {
			if (field.type !== 'boolean') continue;
			const value = values[field.field];
			if (value !== undefined) values[field.field] = value === true || value === 'true';
		}
		if (loaded.removeCompletedDownloads !== undefined)
			values.removeCompletedDownloads = loaded.removeCompletedDownloads;
		if (loaded.removeFailedDownloads !== undefined)
			values.removeFailedDownloads = loaded.removeFailedDownloads;
		form = values;
		secrets = {};
		pinConfirmed = false;
	}

	const fieldLabels: Record<string, () => string> = {
		username: m.settings_clients_field_username,
		password: m.settings_clients_field_password,
		apiKey: m.settings_clients_field_api_key,
		startPaused: m.settings_clients_field_start_paused,
		category: m.settings_clients_field_category,
		removeCompletedDownloads: m.settings_clients_field_remove_completed,
		removeFailedDownloads: m.settings_clients_field_remove_failed
	};

	function fieldLabel(field: ClientField): string {
		return fieldLabels[field.field]?.() ?? field.field;
	}

	function kindLabel(value: string): string {
		return value === 'sabnzbd' ? m.settings_clients_sabnzbd() : m.settings_clients_qbittorrent();
	}

	function maskedFields(): ClientField[] {
		return schema?.fields.filter((field) => field.masked) ?? [];
	}

	function visibleFields(): ClientField[] {
		return schema?.fields.filter((field) => !field.masked) ?? [];
	}

	function requestId(): string {
		// randomUUID is unavailable on a plain-HTTP LAN origin; raw bytes are not.
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
	}

	function values(): NonNullable<ClientCreateBody['values']> {
		const out: NonNullable<ClientCreateBody['values']> = {};
		const settings: Record<string, string> = {};
		for (const field of visibleFields()) {
			const raw = form[field.field];
			if (raw === '' || raw === undefined) continue;
			if (field.field === 'category') out.category = String(raw);
			else if (field.field === 'removeCompletedDownloads')
				out.removeCompletedDownloads = raw === true;
			else if (field.field === 'removeFailedDownloads') out.removeFailedDownloads = raw === true;
			else settings[field.field] = String(raw);
		}
		out.name = String(form.name ?? '');
		out.originScheme = String(form.originScheme ?? '');
		out.originHost = String(form.originHost ?? '');
		out.originPort = Number(form.originPort ?? 0);
		const pin = String(form.tlsPin ?? '').trim();
		if (pin) out.tlsPinSPKI = pin;
		const enabled = form.enabled;
		if (typeof enabled === 'boolean') out.enabled = enabled;
		if (Object.keys(settings).length > 0) out.settings = settings;
		return out;
	}

	function writes() {
		return maskedFields().map((field) => {
			const value = secrets[field.field] ?? '';
			return value
				? { field: field.field, action: 'replace' as const, value }
				: { field: field.field, action: 'keep' as const };
		});
	}

	function fields(): string[] {
		return [
			...(visibleFields().map((field) => field.field) ?? []),
			'name',
			'originScheme',
			'originHost',
			'originPort',
			'tlsPin'
		];
	}

	function missingSecret(): boolean {
		if (client) return false;
		return maskedFields().some((field) => field.required && !(secrets[field.field] ?? ''));
	}

	async function save() {
		if (!schema) return;
		const pin = String(form.tlsPin ?? '').trim();
		if (pin && !pinConfirmed) {
			status = m.settings_clients_pin_required();
			return;
		}
		if (missingSecret()) {
			status = m.settings_clients_secret_required();
			return;
		}
		saving = true;
		status = '';
		try {
			let saved: ClientView;
			if (client) {
				const body: ClientPatchBody = {
					requestId: requestId(),
					expectedRevision: client.revision,
					schemaRevision: schema.revision,
					schemaDigest: schema.digest,
					fields: fields(),
					values: values(),
					secrets: writes()
				};
				saved = await updateClientConfig(client.id, body);
			} else {
				const body: ClientCreateBody = {
					clientId: String(form.clientId ?? ''),
					requestId: requestId(),
					kind,
					implementation: schema.implementation,
					version: schema.version,
					apiVersion: schema.apiVersion,
					schemaRevision: schema.revision,
					schemaDigest: schema.digest,
					fields: fields(),
					values: values(),
					secrets: writes()
				};
				saved = await createClientConfig(body);
			}
			client = saved;
			secrets = {};
			dirty = false;
			status = m.settings_clients_saved({ name: saved.name });
			onchanged(saved);
		} catch (error) {
			status = denied(error)
				? m.settings_clients_denied()
				: stale(error)
					? m.settings_clients_stale()
					: error instanceof ApiError && error.code === 'client_pin_mismatch'
						? m.settings_clients_pin_changed()
						: error instanceof ApiError && error.status === 422
							? m.settings_clients_field_missing()
							: m.settings_clients_generic_error();
		} finally {
			saving = false;
		}
	}

	async function runTest() {
		if (!client) return;
		testing = true;
		status = m.settings_clients_testing({ name: client.name });
		try {
			await testClientConfig(client.id);
			status = m.settings_clients_ok({ name: client.name });
		} catch (error) {
			status = pinChanged(error)
				? m.settings_clients_pin_changed()
				: m.settings_clients_failed({ name: client.name, reason: testFailure(error) });
		} finally {
			testing = false;
		}
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.settings_clients_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.settings_clients_loading()}</p>
	{:else if phase === 'denied'}
		<p role="status" class="text-body text-fault">{m.settings_clients_denied()}</p>
	{:else if phase === 'error'}
		<p role="status" class="text-body text-fault">{status || m.settings_clients_error()}</p>
		<Button variant="ghost" onclick={() => void load()}>{m.settings_clients_retry()}</Button>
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
				<p class="text-body text-ink">{m.settings_clients_unsaved()}</p>
				<Button variant="ghost" onclick={keepEditing}>{m.settings_clients_keep_editing()}</Button>
				<Button variant="primary" onclick={discardAndLeave}>
					{m.settings_clients_discard_leave()}
				</Button>
			</div>
		{/if}

		{#if client}
			<div class="flex flex-wrap items-center gap-3 rounded-panel border border-rule bg-board p-4">
				<div class="min-w-0">
					<h3 class="text-control text-ink">{client.name}</h3>
					<p class="text-data text-ink-muted">
						{kindLabel(client.kind)} · {m.settings_clients_revision({
							revision: String(client.revision)
						})}
					</p>
					<p class="text-data text-ink-muted">
						{client.pinConfigured
							? m.settings_clients_pin_configured()
							: m.settings_clients_pin_missing()}
					</p>
				</div>
				<Button
					variant="ghost"
					disabled={testing}
					aria-label={m.settings_clients_test({ name: client.name })}
					onclick={runTest}
				>
					{m.settings_clients_test({ name: client.name })}
				</Button>
			</div>
		{/if}

		<form
			class="flex flex-col gap-3 rounded-panel border border-rule bg-board p-4"
			oninput={markDirty}
			onchange={markDirty}
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			{#if failedKind}
				<div class="flex flex-wrap items-center gap-3">
					<p role="status" class="text-body text-fault">{m.settings_clients_error()}</p>
					<Button variant="ghost" onclick={() => void choose(failedKind ?? 'qbittorrent')}>
						{m.settings_clients_retry()}
					</Button>
				</div>
			{/if}
			{#if !client}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_kind()}
					<select
						data-kind-switch
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						value={kind}
						disabled={switching}
						onchange={(event) => {
							const select = event.currentTarget;
							const next = select.value as 'qbittorrent' | 'sabnzbd';
							void choose(next).then((accepted) => {
								if (!accepted) select.value = kind;
							});
						}}
					>
						<option value="qbittorrent">{m.settings_clients_qbittorrent()}</option>
						<option value="sabnzbd">{m.settings_clients_sabnzbd()}</option>
					</select>
				</label>
				{#if kind === 'qbittorrent'}
					<label class="flex flex-col gap-1 text-label text-ink-muted">
						{m.settings_clients_profile()}
						<select
							data-kind-switch
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							value={profile}
							disabled={switching}
							onchange={(event) => {
								const select = event.currentTarget;
								const next = select.value as 'native' | 'decypharr_qbit' | 'rdt_qbit';
								void choose('qbittorrent', next).then((accepted) => {
									if (!accepted) select.value = profile;
								});
							}}
						>
							<option value="native">{m.settings_clients_profile_native()}</option>
							<option value="decypharr_qbit">{m.settings_clients_profile_decypharr()}</option>
							<option value="rdt_qbit">{m.settings_clients_profile_rdt()}</option>
						</select>
					</label>
				{:else}
					<label class="flex flex-col gap-1 text-label text-ink-muted">
						{m.settings_clients_sab_profile()}
						<select
							data-kind-switch
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							value={profile}
							disabled={switching}
							onchange={(event) => {
								const select = event.currentTarget;
								const next = select.value as 'native' | 'decypharr_sab' | 'rdt_sab';
								void choose('sabnzbd', next).then((accepted) => {
									if (!accepted) select.value = profile;
								});
							}}
						>
							<option value="native">{m.settings_clients_sab_profile_native()}</option>
							<option value="decypharr_sab">{m.settings_clients_profile_decypharr_sab()}</option>
							<option value="rdt_sab">{m.settings_clients_profile_rdt_sab()}</option>
						</select>
					</label>
				{/if}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_client_id()}
					<input
						type="text"
						required
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={form.clientId}
					/>
				</label>
			{/if}

			<div class="flex flex-wrap gap-3">
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_name()}
					<input
						type="text"
						required
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={form.name}
					/>
				</label>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_scheme()}
					<select
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={form.originScheme}
					>
						<option value="https">https</option>
						<option value="http">http</option>
					</select>
				</label>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_host()}
					<input
						type="text"
						required
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={form.originHost}
					/>
				</label>
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{m.settings_clients_port()}
					<input
						type="number"
						min="1"
						max="65535"
						required
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={form.originPort}
					/>
				</label>
			</div>

			{#each visibleFields() as field (field.field)}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{fieldLabel(field)}
					{#if field.type === 'boolean'}
						<input
							type="checkbox"
							class="self-start"
							checked={form[field.field] === true}
							onchange={(event) => {
								form[field.field] = event.currentTarget.checked;
							}}
						/>
					{:else}
						<input
							type={field.type === 'number' ? 'number' : 'text'}
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={form[field.field]}
							required={field.required}
						/>
					{/if}
				</label>
			{/each}

			{#each maskedFields() as field (field.field)}
				<label class="flex flex-col gap-1 text-label text-ink-muted">
					{fieldLabel(field)}
					<input
						type="password"
						autocomplete="off"
						class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						bind:value={secrets[field.field]}
						required={field.required && !client}
					/>
					<span class="text-data text-ink-muted">
						{client ? m.settings_clients_secret_keep() : m.settings_clients_secret_required()}
					</span>
				</label>
			{/each}

			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.settings_clients_pin()}
				<input
					type="password"
					autocomplete="off"
					class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
					bind:value={form.tlsPin}
				/>
			</label>
			<label class="flex items-center gap-2 text-label text-ink-muted">
				<input
					type="checkbox"
					checked={pinConfirmed}
					onchange={(event) => {
						pinConfirmed = event.currentTarget.checked;
					}}
				/>
				{m.settings_clients_pin_confirm()}
			</label>

			<Button type="submit" variant="primary" disabled={saving || switching || failedKind !== null}>
				{saving
					? m.settings_clients_saving()
					: client
						? m.settings_clients_save()
						: m.settings_clients_add()}
			</Button>
		</form>
	{/if}
</section>
