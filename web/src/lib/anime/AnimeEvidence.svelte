<script lang="ts">
	import type { AnimeView } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = { view: AnimeView };
	let { view }: Props = $props();

	const hasEvidence = $derived(view.crossIds.length > 0 || view.aliases.length > 0);

	function dispositionWord(disposition: string): string {
		if (disposition === 'corroborated') return m.anime_evidence_confirmed();
		if (disposition === 'conflict') return m.anime_evidence_conflict();
		return m.anime_evidence_unverified();
	}
</script>

<section aria-labelledby="anime-evidence-heading" class="flex flex-col gap-2">
	<h2 id="anime-evidence-heading" class="text-title text-ink">{m.anime_evidence_heading()}</h2>
	{#if !hasEvidence}
		<Status>{m.anime_evidence_unknown()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each view.crossIds as cross (cross.leftNamespace + ':' + cross.leftId + cross.rightNamespace + ':' + cross.rightId + cross.source.family)}
				<li class="rounded-cover border border-rule bg-board px-3 py-2">
					<p class="text-body text-ink">
						{cross.leftNamespace}:{cross.leftId} ↔ {cross.rightNamespace}:{cross.rightId}
					</p>
					<p class="text-data text-ink-muted">
						{cross.source.family} · {dispositionWord(cross.disposition)}
					</p>
				</li>
			{/each}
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
</section>
