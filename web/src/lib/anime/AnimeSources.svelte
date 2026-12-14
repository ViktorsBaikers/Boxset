<script lang="ts">
	import type { AnimeView } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = { view: AnimeView };
	let { view }: Props = $props();
</script>

<section aria-labelledby="anime-sources-heading" class="flex flex-col gap-5">
	<div class="flex flex-col gap-1">
		<h2 id="anime-sources-heading" class="text-title text-ink">{m.anime_sources_heading()}</h2>
		{#if view.anime}
			<p class="text-data text-ink-muted">
				{view.preferredOrder === 'absolute' ? m.anime_order_absolute() : m.anime_order_seasonal()}
			</p>
		{:else}
			<Status>{m.anime_not_anime()}</Status>
		{/if}
	</div>

	<div class="flex flex-col gap-2">
		<h3 class="text-control text-ink">{m.anime_aliases_heading()}</h3>
		{#if view.aliases.length === 0}
			<Status>{m.anime_aliases_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-2">
				{#each view.aliases as alias (alias.text + alias.source.family + alias.source.release)}
					<li class="rounded-cover border border-rule bg-board px-3 py-2">
						<p class="text-body text-ink" lang={alias.language || undefined} dir="auto">
							<bdi>{alias.text}</bdi>
						</p>
						<p class="text-data text-ink-muted">
							{alias.source.family} · {alias.role}
							{#if alias.ambiguity === 'collision'}
								· {m.anime_alias_collision()}
							{/if}
						</p>
					</li>
				{/each}
			</ul>
		{/if}
	</div>

	<div class="flex flex-col gap-2">
		<h3 class="text-control text-ink">{m.anime_crossids_heading()}</h3>
		{#if view.crossIds.length === 0}
			<Status>{m.anime_crossids_empty()}</Status>
		{:else}
			<ul class="flex flex-col gap-2">
				{#each view.crossIds as cross (cross.leftNamespace + ':' + cross.leftId + cross.rightNamespace + ':' + cross.rightId)}
					<li class="rounded-cover border border-rule bg-board px-3 py-2">
						<p class="text-body text-ink">
							{cross.leftNamespace}:{cross.leftId} ↔ {cross.rightNamespace}:{cross.rightId}
						</p>
						<p class="text-data text-ink-muted">
							{cross.source.family}
							{#if cross.disposition !== 'corroborated'}
								· {cross.disposition}
							{/if}
						</p>
					</li>
				{/each}
			</ul>
		{/if}
	</div>

	{#if view.attributions.length === 0}
		<Status>{m.anime_sources_empty()}</Status>
	{:else}
		<ul class="flex flex-col gap-2" aria-label={m.anime_sources_heading()}>
			{#each view.attributions as attribution (attribution.id)}
				<li class="text-data text-ink-muted">
					<span class="text-ink">{attribution.label}:</span>
					{attribution.notice}
				</li>
			{/each}
		</ul>
	{/if}
</section>
