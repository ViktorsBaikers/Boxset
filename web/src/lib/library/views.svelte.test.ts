// The three Library views over one loaded page set: same server order and
// names in every renderer, script language/direction on foreign titles,
// closed display and column controls, and wrapper-owned positions.
import { QueryClient } from '@tanstack/svelte-query';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Display, {
	DEFAULT_VIEW_OPTIONS,
	posterColumns,
	validateViewOptions,
	type ViewOptions
} from './display.svelte';
import Views from './Views.svelte';
import type { LibraryRow } from './query';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (path.includes('/api/v1/artwork/')) {
			return Promise.resolve(Response.json({ code: 'not_found' }, { status: 404 }));
		}
		return original(...args);
	};
	return { restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());
afterEach(async () => cleanup());

function client(): QueryClient {
	return new QueryClient({
		defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
	});
}

function row(id: number, name: string, extra: Record<string, unknown> = {}): LibraryRow {
	return {
		id,
		name,
		kind: 'movie',
		slotId: id,
		revision: 1,
		monitored: id % 2 === 0,
		profile: 'HD-1080p',
		mediaState: 'on_disk',
		sizeBytes: id * 100,
		spine: { fullCount: 1, omittedCount: 0, marks: [{ id: `slot:${id}:0`, state: 'on_disk' }] },
		...extra
	} as LibraryRow;
}

const rows = [
	row(1, 'America'),
	row(2, 'アメリア'),
	row(3, '서울'),
	row(4, '北京'),
	row(5, 'Ялта')
];

function options(patch: Partial<ViewOptions> = {}): ViewOptions {
	return {
		...DEFAULT_VIEW_OPTIONS,
		columns: DEFAULT_VIEW_OPTIONS.columns.map((column) => ({ ...column })),
		...patch
	};
}

test('posters render the server order with lang, direction and positions', async () => {
	await render(Views, {
		props: { items: rows, resolvedLanguage: 'ja', options: options(), queryClient: client() }
	});
	await expect.element(page.getByRole('link', { name: 'America' })).toBeVisible();
	const names = page
		.getByRole('link')
		.elements()
		.map((element) => element.textContent?.trim());
	expect(names).toEqual(['America', 'アメリア', '서울', '北京', 'Ялта']);
	const foreign = page.getByRole('link', { name: 'アメリア' });
	await expect.element(foreign).toHaveAttribute('lang', 'ja');
	await expect.element(foreign).toHaveAttribute('dir', 'auto');
	const items = page.getByRole('listitem').elements();
	expect(items).toHaveLength(5);
	expect(items[0]).toHaveAttribute('aria-setsize', '5');
	expect(items[0]).toHaveAttribute('aria-posinset', '1');
	expect(items[4]).toHaveAttribute('aria-posinset', '5');
	await expect.element(page.getByText('On disk').first()).toBeVisible();
});

test('shelf renders the same rows inside the virtual list', async () => {
	await render(Views, {
		props: {
			items: rows,
			resolvedLanguage: 'en',
			options: options({ view: 'shelf', density: 'compact' }),
			queryClient: client()
		}
	});
	await expect.element(page.getByRole('link', { name: 'America' })).toBeVisible();
	const items = page.getByRole('listitem').elements();
	expect(items[0]).toHaveAttribute('aria-setsize', '5');
	expect(items[0]).toHaveAttribute('aria-posinset', '1');
	await expect.element(page.getByText(/Monitored/).first()).toBeVisible();
});

test('table honours hidden and reordered columns over the same rows', async () => {
	const custom = options({ view: 'table' });
	custom.columns = [
		{ key: 'status', visible: true },
		{ key: 'title', visible: true },
		{ key: 'monitored', visible: false },
		{ key: 'profile', visible: true },
		{ key: 'kind', visible: true },
		{ key: 'size', visible: true },
		{ key: 'spine', visible: true }
	];
	await render(Views, {
		props: { items: rows, resolvedLanguage: 'en', options: custom, queryClient: client() }
	});
	await expect.element(page.getByRole('link', { name: 'America' })).toBeVisible();
	// The hidden monitored column contributes no cell text; profile stays.
	const firstRow = page.getByRole('listitem').first().element();
	expect(firstRow.textContent).not.toContain('Unmonitored');
	expect(firstRow.textContent).toContain('HD-1080p');
	expect(firstRow.textContent).toContain('Movie');
	expect(firstRow.textContent?.indexOf('On disk')).toBeLessThan(
		firstRow.textContent?.indexOf('America') ?? -1
	);
});

test('hidden titles and profile leave no poster text behind', async () => {
	await render(Views, {
		props: {
			items: rows,
			resolvedLanguage: 'en',
			options: options({ showTitle: false, showProfile: false }),
			queryClient: client()
		}
	});
	expect(page.getByRole('link').elements()).toHaveLength(0);
	expect(document.body.textContent).not.toContain('HD-1080p');
	await expect.element(page.getByText('On disk').first()).toBeVisible();
});

test('the display controls move a column by keyboard through one operation', async () => {
	const seen: ViewOptions[] = [];
	await render(Display, {
		props: {
			options: options({ view: 'table' }),
			onoptionschange: (next: ViewOptions) => seen.push(next)
		}
	});
	await page.getByRole('button', { name: 'Move Size up' }).click();
	expect(seen).toHaveLength(1);
	const keys = seen[0].columns.map((column) => column.key);
	expect(keys.indexOf('size')).toBeLessThan(keys.indexOf('spine'));
	// The required title column cannot be hidden or moved.
	const titleToggle = page.getByRole('checkbox', { name: 'Title' });
	await expect.element(titleToggle).toBeDisabled();
	await expect.element(titleToggle).toBeChecked();
});

test('view options validation is closed and poster columns follow width', () => {
	expect(validateViewOptions(options())).toEqual(options());
	expect(validateViewOptions({ ...options(), view: 'carousel' })).toBeUndefined();
	expect(
		validateViewOptions({
			...options(),
			columns: options().columns.map((column) =>
				column.key === 'title' ? { ...column, visible: false } : column
			)
		})
	).toBeUndefined();
	expect(
		validateViewOptions({
			...options(),
			columns: [...options().columns.slice(1), { key: 'ratings' as never, visible: true }]
		})
	).toBeUndefined();
	expect(
		validateViewOptions({
			...options(),
			columns: options().columns.map((column) =>
				column.key === 'size' ? { key: 'title' as never, visible: true } : column
			)
		})
	).toBeUndefined();
	expect(posterColumns('small', 1200)).toBe(6);
	expect(posterColumns('medium', 1200)).toBe(4);
	expect(posterColumns('large', 390)).toBe(2);
	expect(posterColumns('small', 390)).toBe(3);
});
