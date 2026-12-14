<script lang="ts">
	import { goto } from '$app/navigation';
	import { Dialog } from 'bits-ui';
	import {
		ApiError,
		getEverydayPreferences,
		getEverydaySearch,
		patchEverydayPreferences,
		type EverydaySearchPage,
		type EverydaySearchResult,
		type ShortcutBinding,
		type UserPreference
	} from '../api';
	import { normalizeSearchTerm } from '../library/query';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Palette and shortcut ownership. The delivered action registry below
	// is the one command list a binding may name; hints are painted from
	// the current GET only, never from a patch acknowledgement, so a lost
	// or replayed response cannot resurrect superseded bindings.
	let { enabled = false }: { enabled?: boolean } = $props();

	const commands = [
		{ id: 'library', href: '/library', label: () => m.shell_tab_library() },
		{ id: 'calendar', href: '/calendar', label: () => m.calendar_title() },
		{ id: 'wanted', href: '/wanted', label: () => m.wanted_title() },
		{ id: 'requests', href: '/requests', label: () => m.requests_title() },
		{ id: 'search', href: '/search', label: () => m.shell_tab_search() },
		{ id: 'activity', href: '/activity', label: () => m.shell_tab_activity() },
		{ id: 'health', href: '/health', label: () => m.health_title() }
	] as const;

	let pref = $state<UserPreference | null>(null);
	let prefStatus = $state<'loading' | 'ready' | 'denied' | 'error'>('loading');
	let open = $state(false);
	let recording = $state<string | null>(null);
	let drafts = $state<Record<string, ShortcutBinding | null>>({});
	let draftSingleKey = $state(false);
	let draftLang = $state('');
	let saveStatus = $state<'idle' | 'saving' | 'saved' | 'conflict' | 'denied' | 'error'>('idle');

	const savedShortcuts = $derived(pref?.state === 'configured' ? (pref.shortcuts ?? null) : null);

	function seedDrafts(p: UserPreference) {
		const next: Record<string, ShortcutBinding | null> = {};
		for (const c of commands) next[c.id] = null;
		const sc = p.state === 'configured' ? (p.shortcuts ?? null) : null;
		for (const b of sc?.bindings ?? []) {
			if (b.command in next) next[b.command] = b;
		}
		drafts = next;
		draftSingleKey = sc?.singleKeyEnabled ?? false;
		draftLang = p.state === 'configured' ? (p.displayLanguage ?? '') : '';
	}

	async function loadPref() {
		prefStatus = 'loading';
		try {
			const got = await getEverydayPreferences();
			pref = got;
			seedDrafts(got);
			prefStatus = 'ready';
		} catch (err) {
			prefStatus = err instanceof ApiError && err.status === 403 ? 'denied' : 'error';
		}
	}

	$effect(() => {
		if (enabled) void loadPref();
	});
	$effect(() => {
		if (!open) recording = null;
	});

	function savedBinding(command: string): ShortcutBinding | undefined {
		return (savedShortcuts?.bindings ?? []).find((b) => b.command === command);
	}

	function chordText(b: ShortcutBinding): string {
		const parts = [...(b.modifiers ?? [])].map(
			(mod) => ({ ctrl: 'Ctrl', meta: '⌘', alt: 'Alt', shift: 'Shift' })[mod] ?? mod
		);
		parts.push(b.key.length === 1 ? b.key.toUpperCase() : b.key);
		return parts.join('+');
	}

	function isEditable(target: EventTarget | null): boolean {
		if (!(target instanceof HTMLElement)) return false;
		return (
			target.closest('input, textarea, select, [contenteditable]') !== null ||
			target.isContentEditable
		);
	}

	function normalizeKey(key: string): string {
		return key === ' ' ? 'space' : key.toLowerCase();
	}

	function modifiersOf(event: KeyboardEvent): string[] {
		const out: string[] = [];
		if (event.ctrlKey) out.push('ctrl');
		if (event.metaKey) out.push('meta');
		if (event.altKey) out.push('alt');
		if (event.shiftKey) out.push('shift');
		return out;
	}

	async function onKeydown(event: KeyboardEvent) {
		if (recording) {
			if (event.isComposing || event.repeat) return;
			if (event.key === 'Escape') {
				recording = null;
				event.preventDefault();
				return;
			}
			if (['Control', 'Shift', 'Alt', 'Meta', 'CapsLock'].includes(event.key)) return;
			const command = recording;
			recording = null;
			drafts = {
				...drafts,
				[command]: {
					command,
					key: normalizeKey(event.key),
					modifiers: modifiersOf(event),
					enabled: true
				}
			};
			saveStatus = 'idle';
			event.preventDefault();
			return;
		}
		if (open) {
			if (event.key === 'Escape') {
				open = false;
				event.preventDefault();
			}
			return;
		}
		if (!savedShortcuts || event.isComposing || event.repeat || isEditable(event.target)) return;
		const key = normalizeKey(event.key);
		const mods = modifiersOf(event);
		for (const b of savedShortcuts.bindings ?? []) {
			if (!b.enabled || b.key !== key) continue;
			const sameMods =
				JSON.stringify([...(b.modifiers ?? [])].sort()) === JSON.stringify([...mods].sort());
			if (!sameMods) continue;
			if (mods.length === 0 && !savedShortcuts.singleKeyEnabled) continue;
			const cmd = commands.find((c) => c.id === b.command);
			if (cmd) {
				event.preventDefault();
				await goto(cmd.href);
			}
			return;
		}
	}

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function save() {
		saveStatus = 'saving';
		const bindings = commands
			.map((c) => drafts[c.id])
			.filter((b): b is ShortcutBinding => b !== null && b !== undefined);
		const lang = draftLang.trim();
		try {
			await patchEverydayPreferences({
				requestId: requestId(),
				expectedRevision: pref?.state === 'configured' ? (pref.revision ?? null) : null,
				shortcuts: { singleKeyEnabled: draftSingleKey, bindings },
				...(lang ? { displayLanguage: lang } : {})
			});
			saveStatus = 'saved';
			await loadPref();
		} catch (err) {
			if (err instanceof ApiError && err.status === 409) {
				saveStatus = 'conflict';
				await loadPref();
			} else if (err instanceof ApiError && err.status === 403) {
				saveStatus = 'denied';
			} else {
				saveStatus = 'error';
			}
		}
	}

	function clearDraft(command: string) {
		drafts = { ...drafts, [command]: null };
		saveStatus = 'idle';
	}

	function setDraftEnabled(command: string, enabledFlag: boolean) {
		const b = drafts[command];
		if (!b) return;
		drafts = { ...drafts, [command]: { ...b, enabled: enabledFlag } };
		saveStatus = 'idle';
	}

	// Palette search: same bounded combined page and stale guard as the
	// search page; a late answer for an older term never paints.
	let raw = $state('');
	let searchStatus = $state<'idle' | 'loading' | 'ready' | 'denied' | 'error'>('idle');
	let page = $state<EverydaySearchPage | null>(null);
	let requestSeq = 0;
	let controller: AbortController | null = null;

	async function fetchSearch(term: string) {
		const seq = ++requestSeq;
		controller?.abort();
		controller = new AbortController();
		searchStatus = 'loading';
		page = null;
		try {
			const result = await getEverydaySearch({ q: term, limit: 20 }, controller.signal);
			if (seq !== requestSeq || normalizeSearchTerm(raw) !== term) return;
			page = result;
			searchStatus = 'ready';
		} catch (err) {
			if (seq !== requestSeq) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			searchStatus = err instanceof ApiError && err.status === 403 ? 'denied' : 'error';
		}
	}

	function onSearchInput(event: Event) {
		raw = (event.currentTarget as HTMLInputElement).value;
		const term = normalizeSearchTerm(raw);
		if (term === '') {
			requestSeq++;
			controller?.abort();
			searchStatus = 'idle';
			page = null;
			return;
		}
		void fetchSearch(term);
	}

	function onSearchKeydown(event: KeyboardEvent) {
		if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
		const items = [...document.querySelectorAll<HTMLElement>('[data-palette-result]')];
		if (!items.length) return;
		event.preventDefault();
		const index = items.indexOf(document.activeElement as HTMLElement);
		const nextIndex =
			event.key === 'ArrowDown' ? Math.min(items.length - 1, index + 1) : Math.max(0, index - 1);
		items[nextIndex]?.focus();
	}

	const kindOrder = ['title', 'person', 'setting', 'action'] as const;

	function grouped(items: EverydaySearchResult[] | null | undefined) {
		const out: { kind: string; items: EverydaySearchResult[] }[] = [];
		for (const kind of kindOrder) {
			const group = (items ?? []).filter((i) => i.kind === kind);
			if (group.length) out.push({ kind, items: group });
		}
		return out;
	}

	function kindLabel(kind: string): string {
		switch (kind) {
			case 'title':
				return m.global_search_kind_title();
			case 'person':
				return m.global_search_kind_person();
			case 'setting':
				return m.global_search_kind_setting();
			default:
				return m.global_search_kind_action();
		}
	}
</script>

<svelte:window onkeydown={onKeydown} />

{#if enabled}
	<div class="flex items-center gap-2 border-b border-rule bg-ground px-4 py-2">
		<Dialog.Root bind:open>
			<Dialog.Trigger>
				{#snippet child({ props })}
					<Button {...props}>{m.nav_open_palette()}</Button>
				{/snippet}
			</Dialog.Trigger>
			<Dialog.Portal>
				<Dialog.Overlay class="fixed z-40 bg-scrim" style="inset: calc(var(--spacing-1) * 0)" />
				<Dialog.Content
					class="fixed inset-4 z-50 m-auto h-fit w-fit overflow-y-auto rounded-panel border border-rule-strong bg-board-raised p-4 text-ink"
					style="max-height: calc(100dvh - var(--spacing-1) * 8)"
				>
					<Dialog.Title class="text-title">{m.nav_palette_title()}</Dialog.Title>
					<Dialog.Description class="mt-1 text-body text-ink-muted">
						{m.nav_palette_hint()}
					</Dialog.Description>
					<div class="mt-4 flex flex-col gap-4">
						<label class="flex flex-col gap-1">
							<span>{m.global_search_label()}</span>
							<input
								type="search"
								value={raw}
								placeholder={m.global_search_placeholder()}
								oninput={onSearchInput}
								onkeydown={onSearchKeydown}
								class="rounded-panel border border-rule bg-board px-3 py-2 text-body text-ink"
							/>
						</label>
						{#if searchStatus === 'loading'}
							<p role="status">{m.global_search_loading()}</p>
						{:else if searchStatus === 'denied'}
							<Status tone="fault">{m.global_search_denied()}</Status>
						{:else if searchStatus === 'error'}
							<Status tone="fault">{m.global_search_error()}</Status>
						{:else if searchStatus === 'ready' && page}
							{#if page.kinds?.some((k) => k.kind === 'person' && k.state === 'unavailable')}
								<Status tone="neutral">{m.global_search_people_unavailable()}</Status>
							{/if}
							{#each grouped(page.items) as group (group.kind)}
								<section aria-labelledby={`palette-${group.kind}`}>
									<h3 id={`palette-${group.kind}`} class="text-control font-medium">
										{kindLabel(group.kind)}
									</h3>
									<ul class="flex flex-col gap-1">
										{#each group.items as item (item.id)}
											<li class="text-control">
												{#if item.href}
													<a
														data-palette-result
														class="underline"
														href={item.href}
														aria-label={m.global_search_open({ label: item.label ?? item.id })}
													>
														<span class="break-words">{item.label || item.id}</span>
													</a>
												{:else}
													<span class="break-words">{item.label || item.id}</span>
												{/if}
											</li>
										{/each}
									</ul>
								</section>
							{/each}
						{/if}

						<section aria-labelledby="nav-shortcuts-title" class="flex flex-col gap-2">
							<h3 id="nav-shortcuts-title" class="text-title">{m.nav_shortcuts_title()}</h3>
							{#if prefStatus === 'error'}
								<Status tone="fault">{m.nav_shortcuts_unavailable()}</Status>
								<Button variant="ghost" onclick={() => void loadPref()}>{m.nav_retry()}</Button>
							{:else if prefStatus === 'denied'}
								<Status tone="fault">{m.nav_denied()}</Status>
							{:else}
								<label class="flex items-center gap-2 text-control">
									<input
										type="checkbox"
										checked={draftSingleKey}
										onchange={(e) => {
											draftSingleKey = (e.currentTarget as HTMLInputElement).checked;
											saveStatus = 'idle';
										}}
									/>
									{m.nav_single_key()}
								</label>
								<ul class="flex flex-col gap-2">
									{#each commands as cmd (cmd.id)}
										{@const saved = savedBinding(cmd.id)}
										{@const draft = drafts[cmd.id] ?? null}
										<li class="flex flex-wrap items-center gap-2 text-control">
											<span class="min-w-28">{cmd.label()}</span>
											{#if saved}
												<kbd
													class="rounded-cover border border-rule px-1.5 text-data text-ink-muted"
												>
													{chordText(saved)}
												</kbd>
												{#if !saved.enabled || ((saved.modifiers ?? []).length === 0 && !savedShortcuts?.singleKeyEnabled)}
													<span class="text-ink-muted">({m.nav_shortcut_not_set()})</span>
												{/if}
											{:else}
												<span class="text-ink-muted">{m.nav_shortcut_not_set()}</span>
											{/if}
											{#if recording === cmd.id}
												<span role="status"
													>{m.nav_shortcut_recording({ command: cmd.label() })}</span
												>
											{:else}
												<Button
													variant="ghost"
													aria-label={m.nav_shortcut_record({ command: cmd.label() })}
													onclick={() => (recording = cmd.id)}
												>
													{m.nav_shortcut_record({ command: cmd.label() })}
												</Button>
											{/if}
											{#if draft}
												<label class="flex items-center gap-1">
													<input
														type="checkbox"
														checked={draft.enabled}
														aria-label={m.nav_binding_enabled({ command: cmd.label() })}
														onchange={(e) =>
															setDraftEnabled(
																cmd.id,
																(e.currentTarget as HTMLInputElement).checked
															)}
													/>
													{m.nav_binding_enabled({ command: cmd.label() })}
												</label>
												<Button
													variant="ghost"
													aria-label={m.nav_shortcut_clear({ command: cmd.label() })}
													onclick={() => clearDraft(cmd.id)}
												>
													{m.nav_shortcut_clear({ command: cmd.label() })}
												</Button>
											{/if}
										</li>
									{/each}
								</ul>
								<label class="flex flex-col gap-1">
									<span>{m.nav_display_language_label()}</span>
									<input
										type="text"
										value={draftLang}
										placeholder={m.nav_display_language_hint()}
										oninput={(e) => (draftLang = (e.currentTarget as HTMLInputElement).value)}
										class="rounded-panel border border-rule bg-board px-3 py-2 text-body text-ink"
									/>
								</label>
								<div class="flex flex-wrap items-center gap-2">
									<Button
										variant="primary"
										disabled={saveStatus === 'saving' || prefStatus !== 'ready'}
										onclick={() => void save()}
									>
										{saveStatus === 'saving' ? m.nav_saving() : m.nav_save_shortcuts()}
									</Button>
									<Button variant="ghost" onclick={() => (open = false)}>
										{m.nav_close()}
									</Button>
								</div>
								{#if saveStatus === 'saved'}
									<p role="status">{m.nav_saved()}</p>
								{:else if saveStatus === 'conflict'}
									<Status tone="fault">{m.nav_conflict()}</Status>
								{:else if saveStatus === 'denied'}
									<Status tone="fault">{m.nav_denied()}</Status>
								{:else if saveStatus === 'error'}
									<Status tone="fault">{m.nav_error()}</Status>
								{/if}
							{/if}
						</section>
					</div>
				</Dialog.Content>
			</Dialog.Portal>
		</Dialog.Root>
	</div>
{/if}
