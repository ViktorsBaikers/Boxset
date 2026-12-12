<script lang="ts">
	import { tick } from 'svelte';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import type { LibraryConfiguration, PolicyComparison } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		configurations: LibraryConfiguration[];
		comparison?: PolicyComparison[];
		loading?: boolean;
		error?: string;
		canManage?: boolean;
		onCreate: (name: string, profileName: string, templateKey: string) => void;
		onCompare: (libraryId: number, titleId: number) => void;
		onRemoveMembership: (libraryId: number, titleId: number) => Promise<void>;
	};

	let {
		configurations,
		comparison = [],
		loading = false,
		error,
		canManage = false,
		onCreate,
		onCompare,
		onRemoveMembership
	}: Props = $props();

	let name = $state('');
	let profileName = $state('');
	let templateKey = $state('hd');
	let titleId = $state('');
	let headingEl = $state<HTMLHeadingElement | null>(null);

	async function remove(libraryId: number, tid: number) {
		await onRemoveMembership(libraryId, tid);
		await tick();
		headingEl?.focus();
	}
</script>

<section aria-labelledby="libraries-heading" class="flex flex-col gap-4">
	<h2 id="libraries-heading" tabindex="-1" bind:this={headingEl}>
		{m.versions_libraries_heading()}
	</h2>
	<p class="text-ink-muted">{m.versions_libraries_intro()}</p>

	{#if loading}
		<Status>{m.versions_loading()}</Status>
	{:else if error}
		<Status tone="fault">{error}</Status>
	{:else if configurations.length === 0}
		<Status>{m.versions_empty()}</Status>
	{:else}
		<ul class="flex flex-col gap-3">
			{#each configurations as cfg (cfg.id)}
				<li class="rounded-cover border border-rule bg-board p-4">
					<p class="text-control">
						{cfg.configuration.name} · {m.versions_revision()}
						{cfg.revision}
					</p>
					<p class="text-ink-muted">
						{m.versions_templates()}: {(cfg.configuration.templates ?? [])
							.map((t) => t.key)
							.join(', ')}
					</p>
					<p class="text-ink-muted">
						{m.versions_defaults()}: {cfg.configuration.defaults.profileName} ·
						{cfg.configuration.defaults.namingLanguage} / {cfg.configuration.defaults
							.searchLanguage}
					</p>
					{#if canManage}
						<div class="mt-2 flex flex-wrap gap-2">
							<Button
								variant="ghost"
								onclick={() => {
									const tid = Number(titleId);
									if (Number.isInteger(tid) && tid > 0) onCompare(cfg.id, tid);
								}}>{m.versions_compare()}</Button
							>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}

	{#if comparison.length > 0}
		<div aria-label={m.versions_comparison_heading()}>
			<h3>{m.versions_comparison_heading()}</h3>
			<ul class="flex flex-col gap-2">
				{#each comparison as row (row.slotId)}
					<li class="rounded-cover border border-rule p-3">
						<p>{m.versions_slot()} {row.slotId} · {m.versions_library()} {row.libraryId}</p>
						{#if (row.differences ?? []).length === 0}
							<p class="text-ink-muted">{m.versions_no_differences()}</p>
						{:else}
							<ul>
								{#each row.differences ?? [] as diff (diff.Field)}
									<li class="text-ink-muted">
										{diff.Field}: {m.versions_have()}
										{diff.Have} · {m.versions_want()}
										{diff.Want}
									</li>
								{/each}
							</ul>
						{/if}
						{#if canManage}
							<Button variant="ghost" onclick={() => void remove(row.libraryId, Number(titleId))}>
								{m.versions_remove_membership()}
							</Button>
						{/if}
					</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if canManage}
		<form
			class="flex flex-col gap-2"
			onsubmit={(event) => {
				event.preventDefault();
				onCreate(name, profileName, templateKey);
			}}
		>
			<label>
				{m.versions_name()}
				<input
					class="ms-2 rounded-control border border-rule bg-ground px-2 py-1"
					bind:value={name}
					required
				/>
			</label>
			<label>
				{m.versions_profile()}
				<input
					class="ms-2 rounded-control border border-rule bg-ground px-2 py-1"
					bind:value={profileName}
					required
				/>
			</label>
			<label>
				{m.versions_template_key()}
				<input
					class="ms-2 rounded-control border border-rule bg-ground px-2 py-1"
					bind:value={templateKey}
					required
				/>
			</label>
			<label>
				{m.versions_title_id()}
				<input
					class="ms-2 rounded-control border border-rule bg-ground px-2 py-1"
					bind:value={titleId}
					inputmode="numeric"
				/>
			</label>
			<Button type="submit" variant="primary">{m.versions_create()}</Button>
		</form>
	{/if}
</section>
