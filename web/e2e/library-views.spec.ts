// The three Library views over one server page in a real browser: Posters,
// Shelf and Table keep the server order and total, Shelf/Table cells carry
// positions, hiding a column removes it, and the phone width does not
// overflow in any view.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';

async function openLibrary(page: Page): Promise<void> {
	await page.goto(origin + 'library');
	await expect(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
}

test('shelf and table render the same server page with positions', async ({ page }) => {
	const failures: string[] = [];
	page.on('pageerror', (error) => failures.push(String(error)));
	page.on('console', (message) => {
		if (message.type() === 'error') failures.push(message.text());
	});
	await openLibrary(page);
	await page.getByLabel('View', { exact: true }).selectOption('shelf');
	await expect(page.getByRole('heading', { level: 2, name: 'Shelf' })).toBeVisible();
	const shelf = page.getByRole('list', { name: 'Shelf' });
	await expect(shelf.getByRole('link', { name: 'America' })).toBeVisible();
	const first = shelf.getByRole('listitem').first();
	await expect(first).toHaveAttribute('aria-setsize', '3');
	await expect(first).toHaveAttribute('aria-posinset', '1');

	await page.getByLabel('View', { exact: true }).selectOption('table');
	await expect(page.getByRole('heading', { level: 2, name: 'Table' })).toBeVisible();
	const table = page.getByRole('list', { name: 'Table' });
	await expect(table.getByRole('link', { name: 'America' })).toBeVisible();
	await expect(table.getByText('HD-1080p').first()).toBeVisible();
	await page.getByRole('checkbox', { name: 'Quality profile' }).uncheck();
	await expect(table.getByText('HD-1080p')).toHaveCount(0);
	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
	expect(failures).toEqual([]);
});

test('every view stays readable on a phone without overflow', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await openLibrary(page);
	for (const view of ['posters', 'shelf', 'table'] as const) {
		await page.getByLabel('View', { exact: true }).selectOption(view);
		await expect(page.getByText('3 titles')).toBeVisible();
		const overflow = await page.evaluate(
			() => document.documentElement.scrollWidth <= window.innerWidth + 1
		);
		expect(overflow, view).toBe(true);
	}
});
