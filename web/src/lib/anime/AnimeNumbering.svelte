<script lang="ts">
	import type { AnimeView } from '../api';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	type Props = {
		view: AnimeView;
		busy?: boolean;
		error?: string;
		onSave: (order: 'absolute' | 'seasonal') => void;
	};
	let { view, busy = false, error, onSave }: Props = $props();

	const disabled = $derived(!view.anime || busy);
	const current = $derived(view.preferredOrder ?? 'seasonal');
</script>

<section aria-labelledby="anime-numbering-heading" class="flex flex-col gap-2">
	<h2 id="anime-numbering-heading" class="text-title text-ink">{m.anime_numbering_heading()}</h2>
	{#if !view.anime}
		<Status>{m.anime_not_anime()}</Status>
	{:else}
		<fieldset class="flex flex-col gap-2" {disabled}>
			<legend class="text-data text-ink-muted">{m.anime_numbering_hint()}</legend>
			<div class="flex flex-wrap gap-4">
				<label class="flex items-center gap-2 text-control text-ink">
					<input
						type="radio"
						name="anime-numbering"
						value="absolute"
						checked={current === 'absolute'}
						onchange={() => onSave('absolute')}
					/>
					{m.anime_numbering_absolute()}
				</label>
				<label class="flex items-center gap-2 text-control text-ink">
					<input
						type="radio"
						name="anime-numbering"
						value="seasonal"
						checked={current === 'seasonal'}
						onchange={() => onSave('seasonal')}
					/>
					{m.anime_numbering_seasonal()}
				</label>
			</div>
		</fieldset>
		{#if busy}
			<Status>{m.anime_numbering_saving()}</Status>
		{/if}
		{#if error}
			<Status tone="fault">{error}</Status>
		{/if}
	{/if}
</section>
