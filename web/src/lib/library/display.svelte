<script module lang="ts">
	// The closed local display choices over one Library query. These are
	// presentation only: never source facts, action grants or query fields.
	export type LibraryView = 'posters' | 'shelf' | 'table';
	export type PosterSize = 'small' | 'medium' | 'large';
	export type Density = 'comfortable' | 'compact';
	export type ColumnKey = 'title' | 'status' | 'monitored' | 'profile' | 'kind' | 'size' | 'spine';

	export type ColumnOption = { key: ColumnKey; visible: boolean };
	export type ViewOptions = {
		view: LibraryView;
		posterSize: PosterSize;
		density: Density;
		showTitle: boolean;
		showMonitored: boolean;
		showProfile: boolean;
		columns: ColumnOption[];
	};

	export const COLUMN_KEYS: ColumnKey[] = [
		'title',
		'status',
		'monitored',
		'profile',
		'kind',
		'size',
		'spine'
	];

	export const DEFAULT_VIEW_OPTIONS: ViewOptions = {
		view: 'posters',
		posterSize: 'medium',
		density: 'comfortable',
		showTitle: true,
		showMonitored: true,
		showProfile: true,
		columns: COLUMN_KEYS.map((key) => ({ key, visible: true }))
	};

	const views: LibraryView[] = ['posters', 'shelf', 'table'];
	const posterSizes: PosterSize[] = ['small', 'medium', 'large'];
	const densities: Density[] = ['comfortable', 'compact'];

	function isColumnOption(value: unknown): value is ColumnOption {
		if (typeof value !== 'object' || value === null) return false;
		const row = value as Record<string, unknown>;
		return (
			COLUMN_KEYS.includes(row.key as ColumnKey) &&
			typeof row.visible === 'boolean' &&
			Object.keys(row).length === 2
		);
	}

	/** Accepts only the exact closed shape: known enums, every column key
	 * once, and the required title column present and visible. */
	export function validateViewOptions(value: unknown): ViewOptions | undefined {
		if (typeof value !== 'object' || value === null) return undefined;
		const options = value as Record<string, unknown>;
		if (!views.includes(options.view as LibraryView)) return undefined;
		if (!posterSizes.includes(options.posterSize as PosterSize)) return undefined;
		if (!densities.includes(options.density as Density)) return undefined;
		if (
			typeof options.showTitle !== 'boolean' ||
			typeof options.showMonitored !== 'boolean' ||
			typeof options.showProfile !== 'boolean'
		)
			return undefined;
		if (!Array.isArray(options.columns) || options.columns.length !== COLUMN_KEYS.length)
			return undefined;
		if (!options.columns.every(isColumnOption)) return undefined;
		const keys = options.columns.map((column) => column.key);
		if (new Set(keys).size !== COLUMN_KEYS.length) return undefined;
		const title = options.columns.find((column) => column.key === 'title');
		if (!title?.visible) return undefined;
		return {
			view: options.view as LibraryView,
			posterSize: options.posterSize as PosterSize,
			density: options.density as Density,
			showTitle: options.showTitle,
			showMonitored: options.showMonitored,
			showProfile: options.showProfile,
			columns: options.columns.map((column) => ({ ...column }))
		};
	}

	/** Poster columns for a size at a container width. Phone widths drop to
	 * two columns so a poster never overflows its cell. */
	export function posterColumns(size: PosterSize, width: number): number {
		const base = size === 'small' ? 6 : size === 'large' ? 3 : 4;
		if (width <= 0) return base;
		if (width < 640) return size === 'small' ? 3 : 2;
		return base;
	}

	/** The one ordering operation: keyboard buttons and drag both move a
	 * column through here. Returns a new array, clamped at both ends. */
	export function moveColumn(
		columns: ColumnOption[],
		key: ColumnKey,
		delta: number
	): ColumnOption[] {
		const from = columns.findIndex((column) => column.key === key);
		if (from < 0) return columns;
		const to = Math.max(0, Math.min(columns.length - 1, from + delta));
		if (to === from) return columns;
		const next = [...columns];
		const [moved] = next.splice(from, 1);
		next.splice(to, 0, moved);
		return next;
	}
</script>

<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';

	let {
		options,
		onoptionschange
	}: {
		options: ViewOptions;
		onoptionschange: (next: ViewOptions) => void;
	} = $props();

	const control =
		'rounded-control border border-rule bg-board px-3 py-2 text-control text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink';

	let dragged = $state<ColumnKey | undefined>(undefined);

	const columnLabels: Record<ColumnKey, string> = {
		title: m.library_display_column_title(),
		status: m.library_display_column_status(),
		monitored: m.library_display_column_monitored(),
		profile: m.library_display_column_profile(),
		kind: m.library_display_column_kind(),
		size: m.library_display_column_size(),
		spine: m.library_display_column_spine()
	};

	function patch(next: Partial<ViewOptions>): void {
		onoptionschange({ ...options, ...next });
	}

	function toggleColumn(key: ColumnKey, visible: boolean): void {
		patch({ columns: options.columns.map((c) => (c.key === key ? { ...c, visible } : c)) });
	}

	function move(key: ColumnKey, delta: number): void {
		patch({ columns: moveColumn(options.columns, key, delta) });
	}

	function dropOn(target: ColumnKey): void {
		if (!dragged || dragged === target) return;
		const from = options.columns.findIndex((c) => c.key === dragged);
		const to = options.columns.findIndex((c) => c.key === target);
		if (from < 0 || to < 0) return;
		patch({ columns: moveColumn(options.columns, dragged, to - from) });
		dragged = undefined;
	}
</script>

<div class="flex flex-wrap items-end gap-3">
	<label class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{m.library_display_view()}</span>
		<select
			class={control}
			aria-label={m.library_display_view()}
			value={options.view}
			onchange={(event) =>
				patch({ view: (event.currentTarget as HTMLSelectElement).value as LibraryView })}
		>
			<option value="posters">{m.library_display_posters()}</option>
			<option value="shelf">{m.library_display_shelf()}</option>
			<option value="table">{m.library_display_table()}</option>
		</select>
	</label>
	<label class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{m.library_display_density()}</span>
		<select
			class={control}
			aria-label={m.library_display_density()}
			value={options.density}
			onchange={(event) =>
				patch({ density: (event.currentTarget as HTMLSelectElement).value as Density })}
		>
			<option value="comfortable">{m.library_display_comfortable()}</option>
			<option value="compact">{m.library_display_compact()}</option>
		</select>
	</label>
	{#if options.view === 'posters'}
		<label class="flex flex-col gap-1">
			<span class="text-data text-ink-muted">{m.library_display_poster_size()}</span>
			<select
				class={control}
				aria-label={m.library_display_poster_size()}
				value={options.posterSize}
				onchange={(event) =>
					patch({ posterSize: (event.currentTarget as HTMLSelectElement).value as PosterSize })}
			>
				<option value="small">{m.library_display_small()}</option>
				<option value="medium">{m.library_display_medium()}</option>
				<option value="large">{m.library_display_large()}</option>
			</select>
		</label>
	{/if}
	<label class="flex items-center gap-2 text-control text-ink">
		<input
			type="checkbox"
			checked={options.showTitle}
			onchange={(event) => patch({ showTitle: (event.currentTarget as HTMLInputElement).checked })}
		/>
		{m.library_display_show_title()}
	</label>
	<label class="flex items-center gap-2 text-control text-ink">
		<input
			type="checkbox"
			checked={options.showMonitored}
			onchange={(event) =>
				patch({ showMonitored: (event.currentTarget as HTMLInputElement).checked })}
		/>
		{m.library_display_show_monitored()}
	</label>
	<label class="flex items-center gap-2 text-control text-ink">
		<input
			type="checkbox"
			checked={options.showProfile}
			onchange={(event) =>
				patch({ showProfile: (event.currentTarget as HTMLInputElement).checked })}
		/>
		{m.library_display_show_profile()}
	</label>
</div>

{#if options.view === 'table'}
	<div class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{m.library_display_columns()}</span>
		{#each options.columns as column (column.key)}
			<div
				class="flex flex-wrap items-center gap-2"
				role="group"
				aria-label={columnLabels[column.key]}
				draggable={column.key !== 'title'}
				ondragstart={() => (dragged = column.key)}
				ondragover={(event) => event.preventDefault()}
				ondrop={() => dropOn(column.key)}
			>
				<label class="flex items-center gap-2 text-control text-ink">
					<input
						type="checkbox"
						aria-label={columnLabels[column.key]}
						checked={column.visible}
						disabled={column.key === 'title'}
						onchange={(event) =>
							toggleColumn(column.key, (event.currentTarget as HTMLInputElement).checked)}
					/>
					{columnLabels[column.key]}
				</label>
				<Button
					variant="ghost"
					aria-label={m.library_display_move_up({ column: columnLabels[column.key] })}
					disabled={column.key === 'title'}
					onclick={() => move(column.key, -1)}>↑</Button
				>
				<Button
					variant="ghost"
					aria-label={m.library_display_move_down({ column: columnLabels[column.key] })}
					disabled={column.key === 'title'}
					onclick={() => move(column.key, 1)}>↓</Button
				>
			</div>
		{/each}
	</div>
{/if}
