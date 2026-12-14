<script lang="ts">
	import Indexers from '../settings/indexers.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The indexer step. Saving and importing reuse the settings indexer
	// surface unchanged: it is built from the admitted field schema and
	// saves through the indexer owner, and its Prowlarr pull previews
	// reviewed changes (mask-only secrets, partial pages that cannot
	// apply yet) before applying the exact reviewed plan. No onboarding
	// copy of the field inventory or the import logic exists, so local
	// fields the manager does not manage stay exactly as saved here.
	type Props = {
		editable: boolean;
	};

	let { editable }: Props = $props();
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-indexers-title">
	<h2 id="onboarding-indexers-title" class="text-control">{m.onboarding_indexers_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_indexers_note()}</p>
	<Indexers {editable} />
</section>
