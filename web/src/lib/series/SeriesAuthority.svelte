<script lang="ts">
	import type { SeriesAuthority } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = { authority: SeriesAuthority };
	let { authority }: Props = $props();

	const healthWord = (state: string): string => {
		switch (state) {
			case 'current':
				return m.series_health_current();
			case 'stale':
				return m.series_health_stale();
			case 'partial':
				return m.series_health_partial();
			case 'auth_required':
				return m.series_health_auth_required();
			case 'rate_limited':
				return m.series_health_rate_limited();
			default:
				return m.series_health_unavailable();
		}
	};
	const providerHref = (provider: string, id: string): string | null => {
		if (!id) return null;
		if (provider === 'tmdb') return `https://www.themoviedb.org/tv/${id}`;
		return null;
	};
</script>

<section aria-labelledby="series-authority-heading" class="flex flex-col gap-3">
	<h2 id="series-authority-heading" class="text-title text-ink">{m.series_authority_heading()}</h2>
	<p class="text-data text-ink-muted">
		{m.series_authority_health({ state: healthWord(authority.health.state) })}
	</p>
	{#if authority.provider}
		<p class="text-data text-ink-muted">
			{m.series_attribution_notice({ provider: authority.provider.toUpperCase() })}
			{#if providerHref(authority.provider, authority.providerId ?? '')}
				<a
					class="text-ink underline"
					href={providerHref(authority.provider, authority.providerId ?? '')}
					target="_blank"
					rel="noreferrer noopener"
				>
					{m.series_attribution_link({ provider: authority.provider.toUpperCase() })}
				</a>
			{/if}
		</p>
	{/if}
	{#if authority.slots.length === 0}
		<Status>{m.series_authority_empty()}</Status>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each authority.slots as slot (slot.slotId)}
				<li class="rounded-cover border border-rule bg-board px-3 py-2">
					<p class="text-body text-ink">
						{slot.label || slot.profile}
						<span class="text-ink-muted">#{slot.slotId}</span>
					</p>
					{#if slot.scope}
						<p class="text-data text-ink-muted">
							{slot.scope.preset} · {slot.scope.follow}
						</p>
					{:else}
						<p class="text-data text-ink-muted">{m.series_authority_no_scope()}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
