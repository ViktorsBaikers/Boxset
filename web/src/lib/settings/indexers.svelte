<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import {
		indexers,
		createIndexer,
		updateIndexer,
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
	let pulling = $state(false);
	let pullUrl = $state('');
	let pullKey = $state('');
	let rssDraft = $state(30);
	let form = $state<Record<string, string | number | boolean>>({});

	const fields = $derived<IndexerField[]>(settings?.fields ?? []);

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

	async function load() {
		phase = 'loading';
		status = '';
		try {
			const [list, loaded] = await Promise.all([indexers(), indexerSettings()]);
			items = list;
			settings = loaded;
			rssDraft = loaded.rss.minutes;
			if (Object.keys(form).length === 0) {
				form = {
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

	async function add() {
		saving = true;
		status = '';
		try {
			const created = await createIndexer(input());
			items = [...items, created];
			phase = 'ready';
			status = m.settings_indexers_saved({ name: created.name });
			form = {};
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
			status = m.settings_indexers_ok({
				name: item.name,
				protocol: result.capabilities.protocol,
				representation: result.capabilities.representation
			});
		} catch (error) {
			const code = error instanceof ApiError ? error.code : 'offline';
			status = m.settings_indexers_failed({ name: item.name, reason: code });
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
					? m.settings_indexers_failed({ name: item.name, reason: 'indexer_test_failed' })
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
			<ul class="flex flex-col gap-3">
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
					void add();
				}}
			>
				<h3 class="text-control text-ink">{m.settings_indexers_add()}</h3>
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
				<Button type="submit" variant="primary" disabled={saving}>
					{m.settings_indexers_add()}
				</Button>
			</form>
		{/if}
	{/if}
</section>
