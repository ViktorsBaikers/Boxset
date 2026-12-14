<script lang="ts">
	import { onMount } from 'svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';
	import {
		ApiError,
		getCurrentPreferences,
		listPreferenceLocales,
		patchCurrentPreferences,
		session,
		type LocaleManifest,
		type PreferenceSnapshot
	} from '../../../lib/api';
	import PreferencesForm from '../../../lib/preferences/preferences.svelte';
	import {
		DEFAULT_PREFERENCES,
		effectiveReducedMotion,
		resolveTheme,
		snapshotMatchesSession,
		snapshotValues,
		type PreferenceValues
	} from '../../../lib/preferences/preferences';
	import Button from '../../../lib/ui/Button.svelte';

	type Phase = 'loading' | 'ready' | 'denied' | 'unavailable' | 'error';

	let phase = $state<Phase>('loading');
	let status = $state('');
	let snapshot = $state<PreferenceSnapshot | null>(null);
	let manifest = $state<LocaleManifest | null>(null);
	let values = $state<PreferenceValues>({ ...DEFAULT_PREFERENCES });
	let saving = $state(false);
	// Bumped on every load start: a response held across a newer load (or a
	// subject change) finds its generation stale and never paints.
	let generation = 0;

	function applyConfirmed(next: PreferenceSnapshot) {
		const v = snapshotValues(next);
		const root = document.documentElement;
		root.dataset.theme = resolveTheme(
			v.theme,
			window.matchMedia('(prefers-color-scheme: light)').matches
		);
		root.dataset.density = v.density;
		root.dataset.reducedMotion = String(
			effectiveReducedMotion(v, window.matchMedia('(prefers-reduced-motion: reduce)').matches)
		);
	}

	function failPhase(err: unknown): Phase {
		if (err instanceof ApiError) {
			if (err.status === 403 || err.status === 409) return 'denied';
			if (err.status === 503 || err.code === 'offline') return 'unavailable';
		}
		return 'error';
	}

	async function load() {
		const gen = ++generation;
		phase = 'loading';
		status = '';
		try {
			const [current, snap, man] = await Promise.all([
				session(),
				getCurrentPreferences(),
				listPreferenceLocales()
			]);
			if (gen !== generation) return;
			// Final gate: the snapshot's own subject must be this session's
			// subject, checked again immediately before anything paints.
			if (!snapshotMatchesSession(snap, current)) {
				phase = 'denied';
				return;
			}
			snapshot = snap;
			manifest = man;
			values = snapshotValues(snap);
			phase = 'ready';
			applyConfirmed(snap);
		} catch (err) {
			if (gen !== generation) return;
			phase = failPhase(err);
		}
	}

	function newRequestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	async function save() {
		if (!snapshot || saving) return;
		const gen = generation;
		saving = true;
		status = '';
		try {
			await patchCurrentPreferences({
				requestId: newRequestId(),
				expectedRevision: snapshot.revision,
				theme: values.theme,
				density: values.density,
				reducedMotion: values.reducedMotion,
				language: values.language,
				advanced: values.advanced
			});
			// The acknowledgement is historical: refetch and confirm the
			// current row under this same subject before painting it.
			const [current, snap] = await Promise.all([session(), getCurrentPreferences()]);
			if (gen !== generation || !snapshotMatchesSession(snap, current)) {
				phase = 'denied';
				return;
			}
			snapshot = snap;
			values = snapshotValues(snap);
			applyConfirmed(snap);
			status = m.preferences_saved();
		} catch (err) {
			if (err instanceof ApiError && err.code === 'revision_conflict') {
				status = m.preferences_stale();
				await load();
			} else if (err instanceof ApiError && (err.status === 403 || err.status === 409)) {
				phase = 'denied';
			} else if (err instanceof ApiError && (err.status === 503 || err.code === 'offline')) {
				phase = 'unavailable';
			} else {
				status = m.preferences_generic_error();
			}
		} finally {
			saving = false;
		}
	}

	onMount(() => {
		void load();
		return () => {
			generation++;
		};
	});
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.preferences_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.preferences_loading()}</p>
	{:else if phase === 'denied'}
		<p role="status" class="text-body text-fault">{m.preferences_denied()}</p>
	{:else if phase === 'unavailable'}
		<p role="status" class="text-body text-fault">{m.preferences_unavailable()}</p>
		<Button variant="ghost" onclick={() => void load()}>{m.preferences_retry()}</Button>
	{:else if phase === 'error'}
		<p role="status" class="text-body text-fault">{m.preferences_error()}</p>
		<Button variant="ghost" onclick={() => void load()}>{m.preferences_retry()}</Button>
	{:else}
		{#if status}
			<p role="status" class="text-body text-ink-muted">{status}</p>
		{/if}
		<PreferencesForm
			bind:values
			locales={manifest?.locales.map((l) => l.tag) ?? []}
			{saving}
			onsave={() => void save()}
		/>
	{/if}
</section>
