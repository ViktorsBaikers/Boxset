<script lang="ts">
	import { tick } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		indexers,
		createIndexer,
		updateIndexer,
		deleteIndexer,
		testIndexer,
		pullIndexers,
		indexerSettings,
		saveIndexerSettings,
		ApiError,
		type Indexer,
		type IndexerField,
		type IndexerInput,
		type IndexerSettings
	} from '../api';
	import Button from '../ui/Button.svelte';

	let { editable, refresh = 0 }: { editable: boolean; refresh?: unknown } = $props();

	let phase = $state<'loading' | 'ready' | 'empty' | 'denied' | 'error'>('loading');
	let status = $state('');
	let items = $state<Indexer[]>([]);
	let settings = $state<IndexerSettings | null>(null);
	let testing = $state(0);
	let enabling = $state(0);
	let saving = $state(false);
	let editing = $state(0);
	let editRevision = $state(0);
	let confirming = $state(0);
	let removing = $state(0);
	let pulling = $state(false);
	let pullUrl = $state('');
	let pullKey = $state('');
	let rssDraft = $state(30);
	let form = $state<Record<string, string | number | boolean>>({});
	let editEnabled = $state(false);
	let formHeading = $state<HTMLHeadingElement>();
	let list = $state<HTMLUListElement>();

	const fields = $derived<IndexerField[]>(settings?.fields ?? []);
	const editName = $derived(items.find((item) => item.id === editing)?.name ?? '');
	const torrentKind = $derived(String(form.kind ?? '') === 'torznab');

	// Every blank form starts from the same provider default, so the kind select
	// always holds a valid value after add, save, cancel or a reload.
	function defaultForm(): Record<string, string | number | boolean> {
		return {
			key: '',
			name: '',
			kind: 'newznab',
			baseUrl: '',
			apiPath: '/api',
			apiKey: '',
			enabled: false,
			apiLimit: 1,
			apiWindowSeconds: 60,
			grabLimit: 1,
			grabWindowSeconds: 60
		};
	}

	function label(field: IndexerField): string {
		switch (field.name) {
			case 'key':
				return m.settings_indexers_key();
			case 'name':
				return m.settings_indexers_name();
			case 'kind':
				return m.settings_indexers_kind();
			case 'baseUrl':
				return m.settings_indexers_base_url();
			case 'apiPath':
				return m.settings_indexers_api_path();
			case 'apiKey':
				return m.settings_indexers_api_key();
			case 'enabled':
				return m.settings_indexers_enabled();
			case 'priority':
				return m.settings_indexers_priority();
			case 'apiLimit':
				return m.settings_indexers_api_limit();
			case 'apiWindowSeconds':
				return m.settings_indexers_api_window();
			case 'grabLimit':
				return m.settings_indexers_grab_limit();
			case 'grabWindowSeconds':
				return m.settings_indexers_grab_window();
			default:
				return field.label;
		}
	}

	$effect(() => {
		void refresh;
		void load();
	});

	function denied(error: unknown): boolean {
		return error instanceof ApiError && error.status === 403;
	}

	function conflict(error: unknown): boolean {
		return error instanceof ApiError && error.status === 409 && error.code === 'revision_conflict';
	}

	function exists(error: unknown): boolean {
		return error instanceof ApiError && error.status === 409 && error.code === 'indexer_exists';
	}

	function invalid(error: unknown): boolean {
		return error instanceof ApiError && error.status === 400;
	}

	function testFailed(error: unknown): boolean {
		return error instanceof ApiError && error.code === 'indexer_test_failed';
	}

	// A provider refusal names a plain cause and the next action, never the raw
	// protocol token.
	function refusal(error: unknown, name: string): string {
		const code = error instanceof ApiError ? error.code : 'offline';
		switch (code) {
			case 'provider_auth_failed':
				return m.settings_indexers_failed_auth({ name });
			case 'provider_body_rejected':
				return m.settings_indexers_failed_body({ name });
			case 'provider_caps_incomplete':
				return m.settings_indexers_failed_partial({ name });
			default:
				return m.settings_indexers_failed_generic({ name });
		}
	}

	async function load() {
		phase = 'loading';
		status = '';
		try {
			const [list, loaded] = await Promise.all([indexers(), indexerSettings()]);
			items = list;
			settings = loaded;
			rssDraft = loaded.rss.minutes;
			if (Object.keys(form).length === 0) {
				form = defaultForm();
			}
			phase = list.length === 0 ? 'empty' : 'ready';
		} catch (error) {
			phase = denied(error) ? 'denied' : 'error';
			status = denied(error) ? m.settings_indexers_denied() : m.settings_indexers_error();
		}
	}

	function input(): IndexerInput {
		const value = (name: string, fallback: string) => String(form[name] ?? fallback);
		return {
			key: value('key', ''),
			name: value('name', ''),
			kind: value('kind', 'newznab') === 'torznab' ? 'torznab' : 'newznab',
			baseUrl: value('baseUrl', ''),
			apiPath: value('apiPath', '/api'),
			apiKey: value('apiKey', ''),
			// A new source has no Test yet, so it cannot start enabled; the row
			// action enables it after a successful Test.
			enabled: false,
			apiLimit: Number(value('apiLimit', '1')),
			apiWindowSeconds: Number(value('apiWindowSeconds', '60')),
			grabLimit: Number(value('grabLimit', '1')),
			grabWindowSeconds: Number(value('grabWindowSeconds', '60')),
			expectedRevision: 0
		};
	}

	async function submit() {
		if (editing) {
			await saveEdit();
			return;
		}
		await add();
	}

	function startEdit(item: Indexer) {
		editing = item.id;
		editRevision = item.configRevision;
		editEnabled = item.enabled;
		confirming = 0;
		status = '';
		form = {
			key: item.key,
			name: item.name,
			kind: item.kind,
			baseUrl: item.baseUrl,
			apiPath: item.apiPath,
			apiKey: '',
			enabled: item.enabled,
			apiLimit: item.apiLimit,
			apiWindowSeconds: item.apiWindowSeconds,
			grabLimit: item.grabLimit,
			grabWindowSeconds: item.grabWindowSeconds
		};
		void tick().then(() => formHeading?.focus());
	}

	function cancelEdit() {
		editing = 0;
		editRevision = 0;
		editEnabled = false;
		form = defaultForm();
		status = '';
	}

	// testedConfigChanged reports whether the edit would move the row off the
	// provider configuration its Test admitted, using the same comparison the
	// source owner applies before it lets an enabled row stay enabled.
	function testedConfigChanged(): boolean {
		const item = items.find((current) => current.id === editing);
		if (!item) return true;
		const value = (name: string) => String(form[name] ?? '');
		const baseUrl = value('baseUrl').replace(/\/+$/, '');
		const apiPath = value('apiPath') === '' ? '/api' : value('apiPath');
		return (
			value('name') !== item.name ||
			(value('kind') === 'torznab' ? 'torznab' : 'newznab') !== item.kind ||
			baseUrl !== item.baseUrl ||
			(apiPath.startsWith('/') ? apiPath : `/${apiPath}`) !== item.apiPath ||
			value('apiKey') !== '' ||
			Number(value('apiLimit')) !== item.apiLimit ||
			Number(value('apiWindowSeconds')) !== item.apiWindowSeconds ||
			Number(value('grabLimit')) !== item.grabLimit ||
			Number(value('grabWindowSeconds')) !== item.grabWindowSeconds
		);
	}

	async function saveEdit() {
		saving = true;
		status = m.settings_indexers_saving();
		try {
			// The tested configuration is what the stored row holds. A changed
			// one cannot stay enabled, so the save disables it and the answer
			// says so instead of pretending nothing changed.
			const changed = testedConfigChanged();
			const updated = await updateIndexer(editing, {
				...input(),
				enabled: editEnabled && !changed,
				expectedRevision: editRevision
			});
			items = items.map((current) => (current.id === updated.id ? updated : current));
			status =
				editEnabled && !updated.enabled
					? m.settings_indexers_saved_disabled({ name: updated.name })
					: m.settings_indexers_saved({ name: updated.name });
			editing = 0;
			editRevision = 0;
			editEnabled = false;
			form = defaultForm();
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: conflict(error)
					? m.settings_indexers_stale()
					: invalid(error)
						? m.settings_indexers_invalid()
						: m.settings_indexers_error();
		} finally {
			saving = false;
		}
	}

	async function remove(item: Indexer) {
		removing = item.id;
		status = m.settings_indexers_removing({ name: item.name });
		try {
			await deleteIndexer(item.id);
			const index = items.findIndex((current) => current.id === item.id);
			items = items.filter((current) => current.id !== item.id);
			phase = items.length === 0 ? 'empty' : 'ready';
			confirming = 0;
			if (editing === item.id) cancelEdit();
			status = m.settings_indexers_removed({ name: item.name });
			void tick().then(() => {
				// Focus the row that took the removed one's place; a last row
				// hands focus back to the form heading.
				const next = items[index === -1 ? 0 : index];
				const target = next
					? list?.querySelector<HTMLButtonElement>(`[data-remove="${next.id}"]`)
					: undefined;
				(target ?? formHeading)?.focus();
			});
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: error instanceof ApiError && error.code === 'indexer_in_use'
					? m.settings_indexers_in_use()
					: m.settings_indexers_error();
		} finally {
			removing = 0;
		}
	}

	async function add() {
		saving = true;
		status = m.settings_indexers_saving();
		try {
			const created = await createIndexer(input());
			items = [...items, created];
			phase = 'ready';
			status = m.settings_indexers_saved({ name: created.name });
			form = defaultForm();
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: exists(error)
					? m.settings_indexers_exists()
					: invalid(error)
						? m.settings_indexers_invalid()
						: m.settings_indexers_error();
		} finally {
			saving = false;
		}
	}

	async function runTest(item: Indexer) {
		testing = item.id;
		status = m.settings_indexers_testing({ name: item.name });
		try {
			const result = await testIndexer(item.id);
			const unsupported = result.capabilities.unsupportedModes ?? [];
			status =
				unsupported.length > 0
					? m.settings_indexers_unsupported({
							name: item.name,
							protocol: result.capabilities.protocol,
							representation: result.capabilities.representation,
							modes: unsupported.join(', ')
						})
					: m.settings_indexers_ok({
							name: item.name,
							protocol: result.capabilities.protocol,
							representation: result.capabilities.representation
						});
		} catch (error) {
			status = refusal(error, item.name);
		} finally {
			testing = 0;
		}
	}

	async function enable(item: Indexer) {
		enabling = item.id;
		status = m.settings_indexers_enabling({ name: item.name });
		try {
			const updated = await updateIndexer(item.id, {
				key: item.key,
				name: item.name,
				kind: item.kind === 'torznab' ? 'torznab' : 'newznab',
				baseUrl: item.baseUrl,
				apiPath: item.apiPath,
				apiKey: '',
				enabled: true,
				apiLimit: item.apiLimit,
				apiWindowSeconds: item.apiWindowSeconds,
				grabLimit: item.grabLimit,
				grabWindowSeconds: item.grabWindowSeconds,
				expectedRevision: item.configRevision
			});
			items = items.map((current) => (current.id === updated.id ? updated : current));
			status = m.settings_indexers_saved({ name: updated.name });
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: testFailed(error)
					? m.settings_indexers_failed_generic({ name: item.name })
					: conflict(error)
						? m.settings_indexers_stale()
						: invalid(error)
							? m.settings_indexers_invalid()
							: m.settings_indexers_error();
		} finally {
			enabling = 0;
		}
	}

	async function saveRSS() {
		if (!settings) return;
		saving = true;
		status = '';
		try {
			const next = await saveIndexerSettings(rssDraft, settings.rss.revision);
			settings = next;
			rssDraft = next.rss.minutes;
			status = next.rss.enabled
				? m.settings_indexers_rss_saved({ served: String(next.rss.clamped) })
				: m.settings_indexers_rss_disabled();
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: conflict(error)
					? m.settings_indexers_stale()
					: invalid(error)
						? m.settings_indexers_rss_invalid()
						: m.settings_indexers_error();
		} finally {
			saving = false;
		}
	}

	async function pull() {
		pulling = true;
		status = m.settings_indexers_pulling();
		try {
			const result = await pullIndexers({ baseUrl: pullUrl, apiKey: pullKey });
			items = await indexers();
			phase = items.length === 0 ? 'empty' : 'ready';
			pullKey = '';
			status = m.settings_indexers_pulled({
				added: String(result.added),
				skipped: String(result.skipped)
			});
		} catch (error) {
			status = denied(error)
				? m.settings_indexers_denied()
				: error instanceof ApiError && error.code === 'indexer_pull_failed'
					? m.settings_indexers_pull_failed()
					: m.settings_indexers_error();
		} finally {
			pulling = false;
		}
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.settings_indexers_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.settings_indexers_loading()}</p>
	{:else if phase === 'denied'}
		<p role="status" class="text-body text-fault">{m.settings_indexers_denied()}</p>
	{:else if phase === 'error'}
		<p role="status" class="text-body text-fault">{status || m.settings_indexers_error()}</p>
	{:else}
		{#if status}
			<p role="status" class="text-body text-ink-muted">{status}</p>
		{:else if !editable}
			<p role="status" class="text-body text-ink-muted">{m.settings_indexers_denied()}</p>
		{/if}

		{#if settings}
			<div class="rounded-board border border-rule bg-board p-4">
				<h3 class="text-control text-ink">{m.settings_indexers_rss_title()}</h3>
				<div class="mt-3 flex flex-wrap items-end gap-3">
					<label class="flex flex-col gap-1 text-label text-ink-muted">
						{m.settings_indexers_rss_limit()}
						<input
							type="number"
							min="-1000"
							max="1000"
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={rssDraft}
							disabled={!editable}
						/>
					</label>
					<Button variant="primary" disabled={!editable || saving} onclick={saveRSS}>
						{m.settings_indexers_rss_save()}
					</Button>
				</div>
				<p class="mt-2 text-data text-ink-muted">
					{settings.rss.enabled
						? m.settings_indexers_rss_clamped({
								stored: String(settings.rss.minutes),
								served: String(settings.rss.clamped)
							})
						: m.settings_indexers_rss_disabled()}
				</p>
			</div>
		{/if}

		{#if phase === 'empty'}
			<p role="status" class="text-body text-ink-muted">{m.settings_indexers_empty()}</p>
		{:else}
			<ul class="flex flex-col gap-3" bind:this={list}>
				{#each items as item (item.id)}
					<li class="rounded-board border border-rule bg-board p-4">
						<div class="flex flex-wrap items-center gap-3">
							<h3 class="text-control text-ink">{item.name}</h3>
							<span class="text-data text-ink-muted">{item.kind}</span>
							<span class="text-data text-ink-muted">{item.masked}</span>
							<Button
								variant="ghost"
								disabled={!editable || testing === item.id}
								aria-label={m.settings_indexers_test({ name: item.name })}
								onclick={() => runTest(item)}
							>
								{m.settings_indexers_test({ name: item.name })}
							</Button>
							{#if item.enabled}
								<span class="text-data text-ink-muted">{m.settings_indexers_enabled()}</span>
							{:else}
								<Button
									variant="ghost"
									disabled={!editable || enabling === item.id}
									aria-label={m.settings_indexers_enable({ name: item.name })}
									onclick={() => enable(item)}
								>
									{m.settings_indexers_enable({ name: item.name })}
								</Button>
							{/if}
							<Button
								variant="ghost"
								disabled={!editable || saving}
								aria-label={m.settings_indexers_edit({ name: item.name })}
								onclick={() => startEdit(item)}
							>
								{m.settings_indexers_edit({ name: item.name })}
							</Button>
							{#if confirming === item.id}
								<Button
									variant="ghost"
									disabled={!editable || removing === item.id}
									aria-label={m.settings_indexers_confirm_remove({ name: item.name })}
									onclick={() => remove(item)}
								>
									{m.settings_indexers_confirm_remove({ name: item.name })}
								</Button>
								<Button
									variant="ghost"
									disabled={!editable || removing === item.id}
									onclick={() => {
										confirming = 0;
									}}
								>
									{m.settings_indexers_cancel()}
								</Button>
							{:else}
								<Button
									variant="ghost"
									disabled={!editable || removing === item.id}
									aria-label={m.settings_indexers_remove({ name: item.name })}
									data-remove={item.id}
									onclick={() => {
										confirming = item.id;
									}}
								>
									{m.settings_indexers_remove({ name: item.name })}
								</Button>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
		{/if}

		{#if editable}
			<div class="flex flex-col gap-3 rounded-board border border-rule bg-board p-4">
				<h3 class="text-control text-ink">{m.settings_indexers_pull()}</h3>
				<div class="flex flex-wrap items-end gap-3">
					<label class="flex flex-col gap-1 text-label text-ink-muted">
						{m.settings_indexers_pull_base_url()}
						<input
							type="url"
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={pullUrl}
							disabled={!editable || pulling}
						/>
					</label>
					<label class="flex flex-col gap-1 text-label text-ink-muted">
						{m.settings_indexers_pull_api_key()}
						<input
							type="password"
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							bind:value={pullKey}
							disabled={!editable || pulling}
						/>
					</label>
					<Button variant="ghost" disabled={!editable || pulling} onclick={pull}>
						{m.settings_indexers_pull()}
					</Button>
				</div>
			</div>

			<form
				class="flex flex-col gap-3 rounded-board border border-rule bg-board p-4"
				onsubmit={(event) => {
					event.preventDefault();
					void submit();
				}}
			>
				<h3 class="text-control text-ink" tabindex="-1" bind:this={formHeading}>
					{editing
						? m.settings_indexers_edit_title_name({ name: editName })
						: m.settings_indexers_add()}
				</h3>
				<div class="flex flex-wrap gap-3">
					{#each fields as field (field.name)}
						{#if field.name === 'enabled'}
							<!-- A new source cannot be enabled before its Test. -->
						{:else}
							<label class="flex flex-col gap-1 text-label text-ink-muted">
								{label(field)}
								{#if field.kind === 'boolean'}
									<input
										type="checkbox"
										checked={form[field.name] === true}
										onchange={(event) => {
											form[field.name] = event.currentTarget.checked;
										}}
									/>
								{:else if field.options?.length}
									<select
										class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
										bind:value={form[field.name]}
										required={field.required}
									>
										{#each field.options as option (option)}
											<option value={option}>{option}</option>
										{/each}
									</select>
								{:else}
									<input
										type={field.kind === 'secret'
											? 'password'
											: field.kind === 'number'
												? 'number'
												: 'text'}
										class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
										bind:value={form[field.name]}
										required={field.required}
									/>
								{/if}
							</label>
						{/if}
					{/each}
				</div>
				{#if torrentKind}
					<p class="text-data text-ink-muted">{m.settings_indexers_torznab_note()}</p>
				{/if}
				<div class="flex flex-wrap gap-3">
					<Button type="submit" variant="primary" disabled={saving}>
						{editing ? m.settings_indexers_save() : m.settings_indexers_add()}
					</Button>
					{#if editing}
						<Button variant="ghost" disabled={saving} onclick={cancelEdit}>
							{m.settings_indexers_cancel()}
						</Button>
					{/if}
				</div>
			</form>
		{/if}
	{/if}
</section>
