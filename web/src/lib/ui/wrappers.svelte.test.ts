import axe from 'axe-core';
import { createRawSnippet } from 'svelte';
import { afterAll, afterEach, expect, test } from 'vitest';
import { commands, page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import PosterGrid from './PosterGrid.svelte';
import Tabs from './Tabs.svelte';
import VirtualList from './VirtualList.svelte';

// The gate line prints only when every test in this file passed.
let everyTestPassed = true;
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
});
afterAll(() => {
	if (everyTestPassed) console.log('GATE AC-020 axe-apg');
});

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: WCAG_TAGS }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

function panel(text: string) {
	return createRawSnippet(() => ({ render: () => `<p>${text}</p>` }));
}

const tabs = [
	{ value: 'home', label: 'Home', content: panel('Home panel') },
	{ value: 'library', label: 'Library', content: panel('Library panel') },
	{ value: 'activity', label: 'Activity', content: panel('Activity panel') }
];

test('Tabs exposes the APG tablist, tab and tabpanel roles and passes axe', async () => {
	await render(Tabs, { props: { tabs, label: 'Library sections' } });
	await expect.element(page.getByRole('tablist', { name: 'Library sections' })).toBeInTheDocument();
	expect(page.getByRole('tab').elements()).toHaveLength(3);
	await expect
		.element(page.getByRole('tab', { name: 'Home' }))
		.toHaveAttribute('aria-selected', 'true');
	await expect.element(page.getByRole('tabpanel', { name: 'Home' })).toBeVisible();
	await expectNoAxeViolation();
});

test('Tabs arrows, Home and End move focus and selection; Tab enters the panel', async () => {
	await render(Tabs, { props: { tabs, label: 'Library sections' } });
	const home = page.getByRole('tab', { name: 'Home' });
	const library = page.getByRole('tab', { name: 'Library' });
	const activity = page.getByRole('tab', { name: 'Activity' });
	await userEvent.click(home);
	expect(home.element()).toBe(document.activeElement);

	await userEvent.keyboard('{ArrowRight}');
	await expect.element(library).toHaveAttribute('aria-selected', 'true');
	expect(library.element()).toBe(document.activeElement);
	await expect.element(page.getByRole('tabpanel', { name: 'Library' })).toBeVisible();

	await userEvent.keyboard('{ArrowRight}');
	await expect.element(activity).toHaveAttribute('aria-selected', 'true');
	await userEvent.keyboard('{ArrowLeft}');
	await expect.element(library).toHaveAttribute('aria-selected', 'true');
	await userEvent.keyboard('{End}');
	await expect.element(activity).toHaveAttribute('aria-selected', 'true');
	await userEvent.keyboard('{Home}');
	await expect.element(home).toHaveAttribute('aria-selected', 'true');

	await userEvent.keyboard('{Tab}');
	expect(document.activeElement?.getAttribute('role')).toBe('tabpanel');
	await expectNoAxeViolation();
});

type Row = { id: number; title: string };
const rows: Row[] = Array.from({ length: 1000 }, (_, i) => ({ id: i, title: `Row ${i}` }));
const rowSnippet = createRawSnippet<[unknown, number]>((getItem) => ({
	render: () => `<span>${(getItem() as Row).title}</span>`
}));

test('VirtualList exposes list roles, assistive totals and keyboard scrolling', async () => {
	const { container } = await render(VirtualList, {
		props: { data: rows, label: 'Synthetic rows', itemSize: 32, children: rowSnippet }
	});
	container.style.height = '320px';
	const list = page.getByRole('list', { name: 'Synthetic rows' });
	await expect.element(list).toHaveAttribute('tabindex', '0');
	await expect.poll(() => page.getByRole('listitem').elements().length).toBeGreaterThan(0);
	const first = page.getByRole('listitem').first();
	await expect.element(first).toHaveAttribute('aria-setsize', '1000');
	await expect.element(first).toHaveAttribute('aria-posinset', '1');

	await userEvent.click(list);
	expect(list.element()).toBe(document.activeElement);
	await userEvent.keyboard('{PageDown}');
	await expect.poll(() => list.element().scrollTop).toBeGreaterThan(0);
	await expectNoAxeViolation();
});

type Poster = { id: number; title: string };
const posters: Poster[] = Array.from({ length: 40 }, (_, i) => ({ id: i, title: `Poster ${i}` }));
const posterSnippet = createRawSnippet<[unknown, number]>((getItem) => ({
	render: () => `<span>${(getItem() as Poster).title}</span>`
}));

test('PosterGrid exposes one listitem per poster with totals and keyboard scrolling', async () => {
	const { container } = await render(PosterGrid, {
		props: {
			data: posters,
			label: 'Synthetic posters',
			columns: 4,
			rowSize: 120,
			children: posterSnippet
		}
	});
	container.style.height = '320px';
	const grid = page.getByRole('list', { name: 'Synthetic posters' });
	await expect.poll(() => page.getByRole('listitem').elements().length).toBeGreaterThan(0);
	const first = page.getByRole('listitem').first();
	await expect.element(first).toHaveAttribute('aria-setsize', '40');
	await expect.element(first).toHaveAttribute('aria-posinset', '1');

	await userEvent.click(grid);
	expect(grid.element()).toBe(document.activeElement);
	await userEvent.keyboard('{PageDown}');
	await expect.poll(() => grid.element().scrollTop).toBeGreaterThan(0);
	await expectNoAxeViolation();
});

test('statusContract returns the canonical document and refuses arguments', async () => {
	const doc = await commands.statusContract();
	const { components } = doc as {
		components?: { schemas?: { Status?: { properties?: { state?: { enum?: unknown } } } } };
	};
	const words = components?.schemas?.Status?.properties?.state?.enum;
	expect(Array.isArray(words)).toBe(true);
	expect(words).toContain('ready');
	const call = commands.statusContract as (...args: unknown[]) => Promise<unknown>;
	await expect(call('/src/internal/api/openapi.json')).rejects.toThrow('arguments refused');
});
