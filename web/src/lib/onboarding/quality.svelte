<script lang="ts">
	import Profiles from '../settings/profiles.svelte';
	import Comparison from './comparison.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The quality-recipe step. Editing reuses the ordinary Settings quality
	// editor unchanged: it loads the installed profiles, lets the operator
	// reorder qualities, choose the cutoff and size bounds, and saves through
	// the same revision-checked patch, so what setup saves is exactly what
	// Settings shows afterwards and a stale save refuses instead of
	// overwriting a newer recipe. No onboarding copy of the profile facts
	// exists. The canonical producer exposes no explicit movie/series kind,
	// proper mode or per-track language needs yet, so this step invents none
	// of them; those distinctions arrive only with that producer.
	type Props = {
		editable: boolean;
	};

	let { editable }: Props = $props();
</script>

<section class="flex flex-col gap-2" aria-labelledby="onboarding-quality-title">
	<h2 id="onboarding-quality-title" class="text-control">{m.onboarding_quality_title()}</h2>
	<p class="text-ink-muted">{m.onboarding_quality_note()}</p>
	<Profiles {editable} />
	<Comparison />
</section>
