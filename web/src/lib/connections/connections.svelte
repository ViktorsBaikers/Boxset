<script lang="ts">
	import {
		ApiError,
		createConnection,
		deleteConnection,
		testConnection,
		updateConnection,
		type Connection
	} from '../api';
	import { loadConnections } from './query';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let { editable }: { editable: boolean } = $props();

	let rows = $state<Connection[]>([]);
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let loadStatus = $state('');

	let name = $state('');
	let url = $state('');
	let secret = $state('');
	let pin = $state('');
	let priv = $state(false);
	let busy = $state('');
	let status = $state('');
	let fault = $state(false);
	let confirmDelete = $state(0);

	$effect(() => {
		void load();
	});

	async function load() {
		phase = 'loading';
		try {
			rows = await loadConnections();
			phase = 'ready';
		} catch (error) {
			phase = 'error';
			loadStatus =
				error instanceof ApiError && error.status === 403
					? m.connections_denied()
					: m.connections_error();
		}
	}

	function refuse(error: unknown): void {
		fault = true;
		if (error instanceof ApiError && error.code === 'certificate_pin_changed') {
			status = m.connections_pin_changed({ actualPin: String(error.params.actualPin ?? '') });
			return;
		}
		status = m.connections_refused();
	}

	async function add(event: SubmitEvent) {
		event.preventDefault();
		busy = 'create';
		fault = false;
		status = '';
		try {
			await createConnection({
				name: name.trim(),
				url: url.trim(),
				private: priv,
				enabled: true,
				pin: pin.trim(),
				secret
			});
			name = '';
			url = '';
			secret = '';
			pin = '';
			priv = false;
			await load();
			status = m.connections_saved();
		} catch (error) {
			refuse(error);
		} finally {
			busy = '';
		}
	}

	async function run(connection: Connection, action: () => Promise<void>, done: () => void) {
		busy = `row-${connection.id}`;
		fault = false;
		status = '';
		try {
			await action();
			await load();
			done();
		} catch (error) {
			refuse(error);
		} finally {
			busy = '';
		}
	}

	async function test(connection: Connection) {
		await run(
			connection,
			async () => {
				const result = await testConnection(connection.id);
				status = m.connections_delivered({ status: String(result.statusCode) });
			},
			() => {}
		);
	}

	async function toggle(connection: Connection) {
		await run(
			connection,
			async () => {
				await updateConnection(connection.id, {
					expectedRevision: connection.revision,
					enabled: !connection.enabled
				});
			},
			() => {
				status = m.connections_saved();
			}
		);
	}

	async function remove(connection: Connection) {
		if (confirmDelete !== connection.id) {
			confirmDelete = connection.id;
			return;
		}
		await run(
			connection,
			async () => {
				await deleteConnection(connection.id);
			},
			() => {
				confirmDelete = 0;
				status = m.connections_deleted();
			}
		);
	}

	function originOf(connection: Connection): string {
		return `${connection.origin.scheme}://${connection.origin.host}:${connection.origin.port}`;
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.connections_title()}</h2>
	{#if phase === 'loading'}
		<Status>{m.connections_loading()}</Status>
	{:else if phase === 'error'}
		<Status tone="fault">{loadStatus}</Status>
	{:else}
		{#if status}
			<Status tone={fault ? 'fault' : 'done'}>{status}</Status>
		{/if}
		{#if rows.length === 0}
			<Status>{m.connections_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-4">
				{#each rows as connection (connection.id)}
					<li class="rounded-board border border-rule bg-board p-4">
						<div class="flex flex-wrap items-end gap-3">
							<h3 class="text-control text-ink">{connection.name}</h3>
							<span class="text-data text-ink-muted"
								>{m.connections_origin({ origin: originOf(connection) })}</span
							>
						</div>
						<p class="mt-1 break-all text-data text-ink-muted">{connection.url}</p>
						<p class="mt-2 flex flex-wrap gap-3 text-data text-ink-muted">
							<span>
								{connection.enabled ? m.connections_enabled() : m.connections_disabled()}
							</span>
							<span>
								{connection.credentialSet ? m.connections_has_secret() : m.connections_no_secret()}
							</span>
							{#if connection.pinConfigured}<span>{m.connections_pinned()}</span>{/if}
							{#if connection.lastTest}
								<span>{m.connections_last_test({ status: connection.lastTest.status })}</span>
							{/if}
						</p>
						{#if editable}
							<div class="mt-3 flex flex-wrap gap-2">
								<Button variant="primary" disabled={busy !== ''} onclick={() => test(connection)}>
									{m.connections_test()}
								</Button>
								<Button disabled={busy !== ''} onclick={() => toggle(connection)}>
									{connection.enabled ? m.connections_disable() : m.connections_enable()}
								</Button>
								<Button
									variant="ghost"
									disabled={busy !== ''}
									aria-label={`${m.connections_delete()}: ${connection.name}`}
									onclick={() => remove(connection)}
								>
									{confirmDelete === connection.id
										? m.connections_confirm_delete()
										: m.connections_delete()}
								</Button>
							</div>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
		{#if editable}
			<form class="flex flex-col gap-4" onsubmit={add}>
				<Field
					id="connection-name"
					label={m.connections_name()}
					value={name}
					oninput={(event) => (name = event.currentTarget.value)}
					required
				/>
				<Field
					id="connection-url"
					label={m.connections_url()}
					description={m.connections_url_hint()}
					value={url}
					oninput={(event) => (url = event.currentTarget.value)}
					required
					inputmode="url"
				/>
				<Field
					id="connection-secret"
					label={m.connections_secret()}
					description={m.connections_secret_hint()}
					type="password"
					autocomplete="off"
					value={secret}
					oninput={(event) => (secret = event.currentTarget.value)}
				/>
				<Field
					id="connection-pin"
					label={m.connections_pin()}
					description={m.connections_pin_hint()}
					value={pin}
					oninput={(event) => (pin = event.currentTarget.value)}
					maxlength={64}
				/>
				<label class="flex items-start gap-2 text-control text-ink">
					<input type="checkbox" class="mt-1" bind:checked={priv} />
					<span>
						{m.connections_private()}
						<span class="block text-data text-ink-muted">{m.connections_private_hint()}</span>
					</span>
				</label>
				<div>
					<Button type="submit" variant="primary" disabled={busy !== ''}>
						{m.connections_create()}
					</Button>
				</div>
			</form>
		{/if}
	{/if}
</section>
