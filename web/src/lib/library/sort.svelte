<script module lang="ts">
	// The closed 26-sort movie menu. The server owns the order; this control
	// only names it. Unknown values sort last in both directions there.
	export const LIBRARY_SORTS = [
		'monitored',
		'title',
		'studio',
		'quality-profile',
		'added',
		'year',
		'cinemas',
		'digital',
		'physical',
		'release-date',
		'tmdb-rating',
		'imdb-rating',
		'rotten-tomatoes-rating',
		'trakt-rating',
		'popularity',
		'path',
		'size',
		'certification',
		'original-title',
		'original-language',
		'tags',
		'collection',
		'runtime',
		'minimum-availability',
		'status-bar',
		'release-groups'
	] as const;
	export type LibrarySort = (typeof LIBRARY_SORTS)[number];
</script>

<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	const labels: Record<string, string> = {
		monitored: 'Monitored',
		title: 'Title',
		studio: 'Studio',
		'quality-profile': 'Quality profile',
		added: 'Date added',
		year: 'Year',
		cinemas: 'Cinema release',
		digital: 'Digital release',
		physical: 'Physical release',
		'release-date': 'Release date',
		'tmdb-rating': 'TMDB rating',
		'imdb-rating': 'IMDb rating',
		'rotten-tomatoes-rating': 'Rotten Tomatoes rating',
		'trakt-rating': 'Trakt rating',
		popularity: 'Popularity',
		path: 'Path',
		size: 'Size',
		certification: 'Certification',
		'original-title': 'Original title',
		'original-language': 'Original language',
		tags: 'Tags',
		collection: 'Collection',
		runtime: 'Runtime',
		'minimum-availability': 'Minimum availability',
		'status-bar': 'Status',
		'release-groups': 'Release groups'
	};

	let {
		sort = 'title',
		desc = false,
		onchange
	}: {
		sort?: LibrarySort;
		desc?: boolean;
		onchange: (sort: LibrarySort, desc: boolean) => void;
	} = $props();

	const control =
		'rounded-control border border-rule bg-board px-3 py-2 text-control text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink';

	function pickSort(event: Event): void {
		const value = (event.currentTarget as HTMLSelectElement).value as LibrarySort;
		onchange(value, desc);
	}

	function pickDirection(event: Event): void {
		const value = (event.currentTarget as HTMLSelectElement).value;
		onchange(sort, value === 'desc');
	}
</script>

<div class="flex flex-wrap items-end gap-3">
	<label class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{m.library_controls_sort()}</span>
		<select class={control} aria-label={m.library_controls_sort()} value={sort} onchange={pickSort}>
			{#each LIBRARY_SORTS as option (option)}
				<option value={option}>{labels[option] ?? option}</option>
			{/each}
		</select>
	</label>
	<label class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{m.library_controls_sort_direction()}</span>
		<select
			class={control}
			aria-label={m.library_controls_sort_direction()}
			value={desc ? 'desc' : 'asc'}
			onchange={pickDirection}
		>
			<option value="asc">{m.library_controls_sort_ascending()}</option>
			<option value="desc">{m.library_controls_sort_descending()}</option>
		</select>
	</label>
</div>
