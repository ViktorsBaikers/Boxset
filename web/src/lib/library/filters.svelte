<script lang="ts">
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The closed 33-property movie filter matrix. Draft rows stay local until
	// Apply; the applied document leaves as one bounded JSON string the
	// server validates against the same matrix. Values the library does not
	// have stay unknown there — never zero, false or empty.
	type Kind = 'bool' | 'string' | 'exact' | 'int' | 'rating' | 'date' | 'array-text' | 'array-tag';

	type PropertyDef = {
		name: string;
		label: string;
		kind: Kind;
		operators: string[];
		allowed?: string[];
	};

	const stringOps = [
		'contains',
		'not-contains',
		'equal',
		'not-equal',
		'starts-with',
		'not-starts-with',
		'ends-with',
		'not-ends-with'
	];
	const numberOps = ['eq', 'neq', 'gt', 'gte', 'lt', 'lte'];
	const dateOps = ['before', 'after', 'in-last', 'not-in-last', 'in-next', 'not-in-next'];
	const arrayOps = ['contains', 'does-not-contain'];

	const PROPERTIES: PropertyDef[] = [
		{ name: 'monitored', label: 'Monitored', kind: 'bool', operators: ['is'] },
		{ name: 'title', label: 'Title', kind: 'string', operators: stringOps },
		{ name: 'quality-profile', label: 'Quality profile', kind: 'string', operators: stringOps },
		{ name: 'added', label: 'Date added (Unix seconds)', kind: 'int', operators: numberOps },
		{ name: 'year', label: 'Year', kind: 'int', operators: numberOps },
		{ name: 'path', label: 'Path', kind: 'string', operators: stringOps },
		{ name: 'size', label: 'Size (bytes)', kind: 'int', operators: numberOps },
		{ name: 'genres', label: 'Genres', kind: 'array-text', operators: arrayOps },
		{ name: 'original-language', label: 'Original language', kind: 'string', operators: stringOps },
		{ name: 'release-groups', label: 'Release groups', kind: 'array-text', operators: arrayOps },
		{ name: 'certification', label: 'Certification', kind: 'string', operators: stringOps },
		{ name: 'tags', label: 'Tags (by tag ID)', kind: 'array-tag', operators: arrayOps },
		{
			name: 'release-status',
			label: 'Release status',
			kind: 'exact',
			operators: ['is', 'is-not'],
			allowed: ['tba', 'announced', 'in_cinemas', 'released', 'deleted', 'unknown']
		},
		{
			name: 'considered-available',
			label: 'Considered available',
			kind: 'bool',
			operators: ['is']
		},
		{
			name: 'minimum-availability',
			label: 'Minimum availability',
			kind: 'exact',
			operators: ['is', 'is-not'],
			allowed: ['announced', 'in_cinemas', 'released']
		},
		{ name: 'original-title', label: 'Original title', kind: 'string', operators: stringOps },
		{ name: 'studio', label: 'Studio', kind: 'string', operators: stringOps },
		{ name: 'collection', label: 'Collection', kind: 'string', operators: stringOps },
		{ name: 'cinemas', label: 'Cinema release', kind: 'date', operators: dateOps },
		{ name: 'physical', label: 'Physical release', kind: 'date', operators: dateOps },
		{ name: 'digital', label: 'Digital release', kind: 'date', operators: dateOps },
		{ name: 'release-date', label: 'Release date', kind: 'date', operators: dateOps },
		{ name: 'runtime', label: 'Runtime (minutes)', kind: 'int', operators: numberOps },
		{ name: 'file-qualities', label: 'File qualities', kind: 'array-text', operators: arrayOps },
		{ name: 'keywords', label: 'Keywords', kind: 'array-text', operators: arrayOps },
		{ name: 'tmdb-rating', label: 'TMDB rating (0–10)', kind: 'rating', operators: numberOps },
		{ name: 'imdb-rating', label: 'IMDb rating (0–10)', kind: 'rating', operators: numberOps },
		{
			name: 'rotten-tomatoes-rating',
			label: 'Rotten Tomatoes rating (0–100)',
			kind: 'rating',
			operators: numberOps
		},
		{ name: 'trakt-rating', label: 'Trakt rating (0–10)', kind: 'rating', operators: numberOps },
		{ name: 'tmdb-votes', label: 'TMDB votes', kind: 'int', operators: numberOps },
		{ name: 'imdb-votes', label: 'IMDb votes', kind: 'int', operators: numberOps },
		{ name: 'trakt-votes', label: 'Trakt votes', kind: 'int', operators: numberOps },
		{ name: 'popularity', label: 'Popularity', kind: 'rating', operators: numberOps }
	];

	type Draft = { property: string; operator: string; value: string };

	let { onfilter }: { onfilter: (filter: string) => void } = $props();

	let drafts = $state<Draft[]>([]);
	let applied = $state(0);

	const control =
		'rounded-control border border-rule bg-board px-3 py-2 text-control text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink';

	function defOf(property: string): PropertyDef {
		return PROPERTIES.find((p) => p.name === property) ?? PROPERTIES[0];
	}

	function addDraft(): void {
		if (drafts.length >= 64) return;
		const first = PROPERTIES[0];
		drafts = [...drafts, { property: first.name, operator: first.operators[0], value: '' }];
	}

	function setProperty(index: number, event: Event): void {
		const property = (event.currentTarget as HTMLSelectElement).value;
		const def = defOf(property);
		drafts[index] = { property, operator: def.operators[0], value: '' };
	}

	function setOperator(index: number, event: Event): void {
		drafts[index] = {
			...drafts[index],
			operator: (event.currentTarget as HTMLSelectElement).value,
			value: ''
		};
	}

	function setValue(index: number, event: Event): void {
		drafts[index] = { ...drafts[index], value: (event.currentTarget as HTMLInputElement).value };
	}

	function removeDraft(index: number): void {
		drafts = drafts.filter((_, i) => i !== index);
	}

	function encodeValue(draft: Draft): unknown {
		const def = defOf(draft.property);
		if (def.kind === 'bool') return draft.value === 'true';
		if (def.kind === 'int' || def.kind === 'array-tag') return Number(draft.value);
		if (def.kind === 'rating') return Number(draft.value);
		if (
			def.kind === 'date' &&
			(draft.operator.includes('last') || draft.operator.includes('next'))
		) {
			return Number(draft.value);
		}
		return draft.value;
	}

	function apply(): void {
		const predicates = drafts
			.filter((d) => d.value !== '')
			.map((d) => ({ property: d.property, operator: d.operator, value: encodeValue(d) }));
		applied = predicates.length;
		onfilter(predicates.length === 0 ? '' : JSON.stringify({ predicates }));
	}

	function clear(): void {
		drafts = [];
		applied = 0;
		onfilter('');
	}

	function preset(monitored: boolean | undefined): void {
		drafts =
			monitored === undefined
				? []
				: [{ property: 'monitored', operator: 'is', value: String(monitored) }];
		applied = drafts.length;
		onfilter(
			drafts.length === 0
				? ''
				: JSON.stringify({
						predicates: [{ property: 'monitored', operator: 'is', value: monitored }]
					})
		);
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="library-filters-heading">
	<h2 id="library-filters-heading" class="text-data text-ink-muted">
		{m.library_controls_filters()}
	</h2>
	<div class="flex flex-wrap gap-2">
		<Button onclick={() => preset(undefined)}>{m.library_controls_preset_all()}</Button>
		<Button onclick={() => preset(true)}>{m.library_controls_preset_monitored()}</Button>
		<Button onclick={() => preset(false)}>{m.library_controls_preset_unmonitored()}</Button>
	</div>
	{#each drafts as draft, index (index)}
		{@const def = defOf(draft.property)}
		<div class="flex flex-wrap items-end gap-2">
			<label class="flex flex-col gap-1">
				<span class="text-data text-ink-muted">{m.library_controls_filter_property()}</span>
				<select
					class={control}
					aria-label={m.library_controls_filter_property()}
					value={draft.property}
					onchange={(e) => setProperty(index, e)}
				>
					{#each PROPERTIES as property (property.name)}
						<option value={property.name}>{property.label}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1">
				<span class="text-data text-ink-muted">{m.library_controls_filter_operator()}</span>
				<select
					class={control}
					aria-label={m.library_controls_filter_operator()}
					value={draft.operator}
					onchange={(e) => setOperator(index, e)}
				>
					{#each def.operators as operator (operator)}
						<option value={operator}>{operator}</option>
					{/each}
				</select>
			</label>
			<label class="flex flex-col gap-1">
				<span class="text-data text-ink-muted">{m.library_controls_filter_value()}</span>
				{#if def.kind === 'bool'}
					<select
						class={control}
						aria-label={m.library_controls_filter_value()}
						value={draft.value}
						oninput={(e) => setValue(index, e)}
					>
						<option value="">—</option>
						<option value="true">true</option>
						<option value="false">false</option>
					</select>
				{:else if def.kind === 'exact'}
					<select
						class={control}
						aria-label={m.library_controls_filter_value()}
						value={draft.value}
						oninput={(e) => setValue(index, e)}
					>
						<option value="">—</option>
						{#each def.allowed ?? [] as option (option)}
							<option value={option}>{option}</option>
						{/each}
					</select>
				{:else if def.kind === 'date' && (draft.operator === 'before' || draft.operator === 'after')}
					<input
						type="date"
						class={control}
						aria-label={m.library_controls_filter_value()}
						value={draft.value}
						oninput={(e) => setValue(index, e)}
					/>
				{:else if def.kind === 'int' || def.kind === 'rating' || def.kind === 'array-tag' || def.kind === 'date'}
					<input
						type="number"
						class={control}
						value={draft.value}
						oninput={(e) => setValue(index, e)}
					/>
				{:else}
					<input
						type="text"
						class={control}
						aria-label={m.library_controls_filter_value()}
						value={draft.value}
						oninput={(e) => setValue(index, e)}
					/>
				{/if}
			</label>
			<Button onclick={() => removeDraft(index)}>
				{m.library_controls_filter_remove({ property: def.label })}
			</Button>
		</div>
	{/each}
	<div class="flex flex-wrap gap-2">
		<Button onclick={addDraft}>{m.library_controls_filter_add()}</Button>
		<Button onclick={apply}>{m.library_controls_filter_apply()}</Button>
		<Button onclick={clear}>{m.library_controls_filter_clear()}</Button>
	</div>
	{#if applied > 0}
		<Status>{m.library_controls_filter_active({ count: applied })}</Status>
	{/if}
	<Status>{m.library_controls_filter_unknown()}</Status>
</section>
