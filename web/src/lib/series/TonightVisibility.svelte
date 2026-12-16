<script lang="ts">
	import { onMount, tick, type Snippet } from 'svelte';
	import { resolve } from '$app/paths';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import {
		isNewerTonightRecord,
		readTonightPreference,
		tonightRecordFromStorageValue,
		tonightVisibilityKey,
		writeTonightPreference,
		type StorageLike,
		type TonightPreferenceRecord
	} from './tonight-preference';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		children?: Snippet;
		// Settings renders only the control; the Library strip wraps Tonight.
		standalone?: boolean;
	};

	let { children = undefined, standalone = false }: Props = $props();

	const key = tonightVisibilityKey(resolve('/').replace(/\/$/, ''));
	const storage = (): StorageLike | null => {
		try {
			return localStorage;
		} catch {
			return null;
		}
	};

	const initial = readTonightPreference(storage(), key);
	let current: TonightPreferenceRecord = {
		visibility: initial.visibility,
		revision: initial.revision,
		writer: initial.writer
	};
	let visibility = $state(initial.visibility);
	let saveFailed = $state(false);
	// Revision written by this tab's Hide; Undo applies only against it.
	let pendingUndoRevision = $state<number | null>(null);

	let stripWrap = $state<HTMLElement | null>(null);
	let toastWrap = $state<HTMLElement | null>(null);
	const focusIn = (wrap: HTMLElement | null, testid: string): boolean => {
		const target = wrap?.querySelector<HTMLElement>(`[data-testid="${testid}"]`);
		if (!target) return false;
		target.focus();
		return true;
	};

	function apply(result: ReturnType<typeof writeTonightPreference>) {
		current = result.record;
		visibility = result.record.visibility;
		saveFailed = !result.persisted;
	}

	async function hide() {
		const result = writeTonightPreference({ storage: storage(), key, visibility: 'hidden' });
		pendingUndoRevision = result.record.revision;
		apply(result);
		await tick();
		focusIn(toastWrap, 'tonight-undo');
	}

	async function undo() {
		if (pendingUndoRevision === null) return;
		const result = writeTonightPreference({
			storage: storage(),
			key,
			visibility: 'visible',
			expectedRevision: pendingUndoRevision
		});
		pendingUndoRevision = null;
		apply(result);
		await tick();
		if (visibility === 'visible') focusIn(stripWrap, 'tonight-hide');
	}

	async function toggleStandalone() {
		const next = visibility === 'visible' ? 'hidden' : 'visible';
		apply(writeTonightPreference({ storage: storage(), key, visibility: next }));
	}

	function onStorage(event: StorageEvent) {
		if (event.key !== key) return;
		const record = tonightRecordFromStorageValue(event.newValue);
		if (!record || !isNewerTonightRecord(record, current)) return;
		// A later cross-tab choice supersedes any pending Undo from this tab.
		current = record;
		visibility = record.visibility;
		pendingUndoRevision = null;
		saveFailed = false;
		void tick().then(() => {
			if (document.activeElement !== document.body) return;
			// The focused element was unmounted by the flip; never strand focus.
			if (visibility === 'hidden') {
				if (!focusIn(toastWrap, 'tonight-undo')) toastWrap?.focus();
			} else focusIn(stripWrap, 'tonight-hide');
		});
	}

	onMount(() => {
		const stored = readTonightPreference(storage(), key);
		current = {
			visibility: stored.visibility,
			revision: stored.revision,
			writer: stored.writer
		};
		visibility = stored.visibility;
		window.addEventListener('storage', onStorage);
		return () => window.removeEventListener('storage', onStorage);
	});
</script>

{#if standalone}
	<div class="flex flex-col gap-2">
		<Button
			variant="ghost"
			role="switch"
			aria-checked={visibility === 'visible'}
			data-testid="tonight-visibility-toggle"
			onclick={() => void toggleStandalone()}
		>
			{visibility === 'visible' ? m.series_tonight_visible() : m.series_tonight_hidden_word()}
		</Button>
		{#if saveFailed}
			<Status tone="fault">{m.series_tonight_save_failed()}</Status>
		{/if}
	</div>
{:else if visibility === 'visible'}
	{@render children?.()}
	<div bind:this={stripWrap}>
		<Button variant="ghost" data-testid="tonight-hide" onclick={() => void hide()}>
			{m.series_tonight_hide()}
		</Button>
		{#if saveFailed}
			<Status tone="fault">{m.series_tonight_save_failed()}</Status>
		{/if}
	</div>
{:else}
	<div
		bind:this={toastWrap}
		tabindex="-1"
		role="status"
		class="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-cover border border-rule bg-board px-3 py-2"
		data-testid="tonight-hidden-toast"
	>
		<span class="text-control text-ink">{m.series_tonight_hidden()}</span>
		{#if pendingUndoRevision !== null}
			<Button variant="ghost" data-testid="tonight-undo" onclick={() => void undo()}>
				{m.series_tonight_undo()}
			</Button>
		{/if}
		<span class="text-control text-ink-muted">
			{m.series_tonight_hidden_settings()}
			<a
				class="text-ink underline"
				data-testid="tonight-settings-link"
				href={resolve('/settings/library')}>{resolve('/settings/library')}</a
			>
		</span>
		{#if saveFailed}
			<Status tone="fault">{m.series_tonight_save_failed()}</Status>
		{/if}
	</div>
{/if}
