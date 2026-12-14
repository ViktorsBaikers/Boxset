<script lang="ts">
	import { goto } from '$app/navigation';
	import { tick } from 'svelte';
	import Button from '../ui/Button.svelte';
	import Field from '../ui/Field.svelte';
	import MoreOptions from './form.svelte';
	import {
		matchesSettingsQuery,
		SETTINGS_GROUPS,
		SETTINGS_PAGES,
		type SettingsEntry
	} from './copy';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		dirty?: boolean;
		revoked?: boolean;
		onDiscard?: () => void;
	};

	let { dirty = false, revoked = false, onDiscard }: Props = $props();

	const groupLabel: Record<string, () => string> = {
		libraries: m.settings_nav_libraries,
		quality: m.settings_nav_quality,
		sources: m.settings_nav_sources,
		downloaders: m.settings_nav_downloaders,
		lists: m.settings_nav_lists,
		connections: m.connections_title,
		'users-access': m.settings_nav_users_access,
		general: m.settings_nav_general
	};
	const pageLabel: Record<string, () => string> = {
		naming: m.naming_title,
		acquisition: m.settings_acquisition_title,
		'sign-in-provider': m.identity_title,
		files: m.files_catalogue_title,
		system: m.artwork_cache_title,
		identity: m.identity_admin_title,
		interop: m.interop_title,
		keys: m.keys_title,
		requests: m.request_policy_title
	};

	type Entry = SettingsEntry & { label: string };
	const groups: Entry[] = SETTINGS_GROUPS.map((entry) => ({
		...entry,
		label: groupLabel[entry.id]?.() ?? entry.id
	}));
	const pages: Entry[] = SETTINGS_PAGES.map((entry) => ({
		...entry,
		label: pageLabel[entry.id]?.() ?? entry.id
	}));
	const all: Entry[] = [...groups, ...pages];

	let query = $state('');
	let guardOpen = $state(false);
	let pendingHref = $state<string | null>(null);
	let status = $state('');
	let guard: HTMLElement | undefined = $state();
	let trigger: HTMLElement | null = null;
	let leaving = false;

	const matches = $derived(
		query.trim()
			? all.filter((entry) => matchesSettingsQuery(query, entry.label, entry.aliases))
			: []
	);
	const searching = $derived(query.trim().length > 0);

	// Revocation overrides the guard: a session that lost its rights never
	// traps the operator behind a draft they may no longer save.
	$effect(() => {
		if (revoked && guardOpen) {
			guardOpen = false;
			pendingHref = null;
		}
	});

	function keepEditing() {
		guardOpen = false;
		pendingHref = null;
		trigger?.focus();
	}

	async function leave(href: string) {
		leaving = true;
		try {
			await goto(href);
		} catch {
			status = m.settings_nav_navigation_failed();
		} finally {
			leaving = false;
		}
	}

	async function discardAndLeave() {
		const href = pendingHref;
		guardOpen = false;
		pendingHref = null;
		// Explicit discard clears the draft signal in the owner, then the
		// pending navigation proceeds exactly once.
		onDiscard?.();
		if (href) await leave(href);
	}

	function navigate(event: MouseEvent, href: string) {
		if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
		event.preventDefault();
		if (leaving) return;
		if (dirty && !revoked) {
			pendingHref = href;
			trigger = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
			guardOpen = true;
			void tick().then(() => guard?.focus());
			return;
		}
		void leave(href);
	}

	function clearSearch() {
		query = '';
		status = '';
		document.getElementById('settings-search')?.focus();
	}
</script>

<div data-settings-nav>
	<nav aria-label={m.settings_nav_label()} class="flex flex-col gap-3">
		<Field
			id="settings-search"
			label={m.settings_nav_search_label()}
			description={m.settings_nav_search_hint()}
			type="search"
			value={query}
			oninput={(event) => (query = event.currentTarget.value)}
		/>
		{#if searching}
			{#if matches.length === 0}
				<p role="status" class="text-body text-ink-muted">
					{m.settings_nav_no_hit({ query: query.trim() })}
				</p>
				<Button variant="ghost" onclick={clearSearch}>{m.settings_nav_clear_search()}</Button>
			{:else}
				<ul class="flex flex-wrap gap-2">
					{#each matches as entry (entry.id + entry.href)}
						<li>
							{#if entry.href}
								<a
									class="inline-block rounded-control border border-rule bg-board px-3 py-2 text-control text-ink hover:border-rule-strong"
									href={entry.href}
									onclick={(event) => navigate(event, entry.href!)}
								>
									{entry.label}
								</a>
							{:else}
								<span class="inline-block px-3 py-2 text-control text-ink-dim" aria-disabled="true">
									{entry.label} ({m.settings_nav_not_available()})
								</span>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		{:else}
			<ul class="flex gap-2 overflow-x-auto md:flex-wrap md:overflow-visible">
				{#each groups as entry (entry.id)}
					<li class="shrink-0">
						{#if entry.href}
							<a
								class="inline-block rounded-control border border-rule bg-board px-3 py-2 text-control text-ink hover:border-rule-strong"
								href={entry.href}
								onclick={(event) => navigate(event, entry.href!)}
							>
								{entry.label}
							</a>
						{:else}
							<span class="inline-block px-3 py-2 text-control text-ink-dim" aria-disabled="true">
								{entry.label} ({m.settings_nav_not_available()})
							</span>
						{/if}
					</li>
				{/each}
			</ul>
			<MoreOptions label={m.settings_nav_more_options()}>
				<ul class="flex flex-wrap gap-2">
					{#each pages as entry (entry.id)}
						<li>
							<a
								class="inline-block rounded-control border border-rule bg-board px-3 py-2 text-control text-ink hover:border-rule-strong"
								href={entry.href}
								onclick={(event) => navigate(event, entry.href!)}
							>
								{entry.label}
							</a>
						</li>
					{/each}
				</ul>
			</MoreOptions>
		{/if}
		{#if guardOpen}
			<div
				bind:this={guard}
				tabindex="-1"
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-panel border border-rule bg-board p-4"
			>
				<p class="text-body text-ink">{m.settings_nav_unsaved()}</p>
				<Button variant="ghost" onclick={keepEditing}>{m.settings_clients_keep_editing()}</Button>
				<Button variant="primary" onclick={discardAndLeave}>
					{m.settings_clients_discard_leave()}
				</Button>
			</div>
		{/if}
		{#if status}
			<p role="status" class="text-body text-fault">{status}</p>
		{/if}
	</nav>
</div>
