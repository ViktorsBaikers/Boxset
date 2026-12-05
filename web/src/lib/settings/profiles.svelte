<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { profiles, updateProfile, ApiError, type Profile, type ProfilePatch } from '../api';
	import Button from '../ui/Button.svelte';

	type EditableProfile = Omit<Profile, 'items'> & { items: NonNullable<Profile['items']> };
	let { editable }: { editable: boolean } = $props();
	let items = $state<EditableProfile[]>([]);
	let phase = $state<'loading' | 'ready' | 'empty' | 'error'>('loading');
	let status = $state('');
	let saving = $state('');

	$effect(() => {
		void load();
	});

	function message(error: unknown): string {
		if (error instanceof ApiError && error.status === 403) {
			return m.settings_profiles_denied();
		}
		return m.settings_profiles_error();
	}

	async function load() {
		phase = 'loading';
		status = '';
		try {
			items = (await profiles()).map(editableProfile);
			phase = items.length === 0 ? 'empty' : 'ready';
		} catch (error) {
			phase = 'error';
			status = message(error);
		}
	}

	function editableProfile(profile: Profile): EditableProfile {
		return { ...profile, items: profile.items ?? [] };
	}

	function move(profile: EditableProfile, index: number, delta: number) {
		const next = index + delta;
		if (next < 0 || next >= profile.items.length) return;
		const [item] = profile.items.splice(index, 1);
		profile.items.splice(next, 0, item);
	}

	async function save(profile: EditableProfile) {
		saving = profile.name;
		status = '';
		const patch: ProfilePatch = {
			expectedRevision: profile.revision,
			cutoff: profile.cutoff,
			sizeMinMiB: profile.sizeMinMiB,
			sizeMaxMiB: profile.sizeMaxMiB ?? undefined,
			items: profile.items.map((item) => ({
				quality: item.quality,
				allowed: item.allowed,
				customFormatScore: 0
			}))
		};
		try {
			const updated = editableProfile(await updateProfile(profile.name, patch));
			const index = items.findIndex((item: EditableProfile) => item.name === updated.name);
			if (index >= 0) items[index] = updated;
			phase = 'ready';
			status = m.settings_profiles_saved({ name: updated.name });
		} catch (error) {
			status =
				error instanceof ApiError && error.code === 'revision_conflict'
					? m.settings_profiles_stale()
					: message(error);
			phase = 'error';
		} finally {
			saving = '';
		}
	}
</script>

<section class="flex flex-col gap-4">
	<h2 class="text-title text-ink">{m.settings_profiles_title()}</h2>
	{#if phase === 'loading'}
		<p role="status" class="text-body text-ink-muted">{m.settings_profiles_loading()}</p>
	{:else if phase === 'empty'}
		<p role="status" class="text-body text-ink-muted">{m.settings_profiles_empty()}</p>
	{:else if phase === 'error' && items.length === 0}
		<p role="status" class="text-body text-fault">{status}</p>
	{:else}
		{#if status}
			<p role="status" class="text-body text-ink-muted">{status}</p>
		{:else if !editable}
			<p role="status" class="text-body text-ink-muted">{m.settings_profiles_denied()}</p>
		{/if}
		<ul class="flex flex-col gap-4">
			{#each items as profile (profile.name)}
				<li class="rounded-board border border-rule bg-board p-4">
					<div class="flex flex-wrap items-end gap-3">
						<h3 class="text-control text-ink">{profile.name}</h3>
						<span class="text-data text-ink-muted"
							>{m.settings_profiles_revision({ revision: String(profile.revision) })}</span
						>
					</div>
					<div class="mt-3 flex flex-wrap gap-3">
						<label class="flex flex-col gap-1 text-label text-ink-muted">
							{m.settings_profiles_cutoff()}
							<select
								class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
								bind:value={profile.cutoff}
								disabled={!editable}
							>
								{#each profile.items as item (item.quality)}
									<option value={item.quality}>{item.quality}</option>
								{/each}
							</select>
						</label>
						<label class="flex flex-col gap-1 text-label text-ink-muted">
							{m.settings_profiles_min_size()}
							<input
								type="number"
								min="0"
								class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
								bind:value={profile.sizeMinMiB}
								disabled={!editable}
							/>
						</label>
						<label class="flex flex-col gap-1 text-label text-ink-muted">
							{m.settings_profiles_max_size()}
							<input
								type="number"
								min="0"
								placeholder={m.settings_profiles_unlimited()}
								class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
								bind:value={profile.sizeMaxMiB}
								disabled={!editable}
							/>
						</label>
					</div>
					<ol class="mt-3 flex flex-col gap-1">
						{#each profile.items as item, index (item.quality)}
							<li class="flex items-center gap-3">
								<label class="flex min-w-0 flex-1 items-center gap-2 text-control text-ink">
									<input type="checkbox" bind:checked={item.allowed} disabled={!editable} />
									<span>{item.quality}</span>
								</label>
								<Button
									variant="ghost"
									aria-label={m.settings_profiles_move_up({ quality: item.quality })}
									disabled={!editable || index === 0}
									onclick={() => move(profile, index, -1)}
								>
									<svg
										aria-hidden="true"
										focusable="false"
										viewBox="0 0 24 24"
										class="size-4"
										fill="none"
										stroke="currentColor"
										stroke-width="2"
										stroke-linecap="round"
										stroke-linejoin="round"
									>
										<path d="m5 12 7-7 7 7" />
										<path d="M12 19V5" />
									</svg>
								</Button>
								<Button
									variant="ghost"
									aria-label={m.settings_profiles_move_down({ quality: item.quality })}
									disabled={!editable || index === profile.items.length - 1}
									onclick={() => move(profile, index, 1)}
								>
									<svg
										aria-hidden="true"
										focusable="false"
										viewBox="0 0 24 24"
										class="size-4"
										fill="none"
										stroke="currentColor"
										stroke-width="2"
										stroke-linecap="round"
										stroke-linejoin="round"
									>
										<path d="m19 12-7 7-7-7" />
										<path d="M12 5v14" />
									</svg>
								</Button>
							</li>
						{/each}
					</ol>
					{#if editable}
						<div class="mt-3">
							<Button
								variant="primary"
								disabled={saving === profile.name}
								onclick={() => save(profile)}
							>
								{saving === profile.name
									? m.settings_profiles_saving()
									: m.settings_profiles_save()}
							</Button>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
