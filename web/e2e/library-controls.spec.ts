// The Library filter/sort controls in a real browser: the server owns the
// order and the filtered total; unknown years stay last in both directions.
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';

async function openLibrary(page: Page): Promise<void> {
	await page.goto(origin + 'library');
	await expect(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
}

async function visibleNames(page: Page): Promise<string[]> {
	const posters = page.getByRole('region', { name: 'Posters' });
	const links = posters.getByRole('link');
	await expect(links.first()).toBeVisible();
	return (await links.allTextContents()).map((text) => text.trim());
}

test('sort by year keeps the unknown year last in both directions', async ({ page }) => {
	const failures: string[] = [];
	page.on('pageerror', (error) => failures.push(String(error)));
	await openLibrary(page);
	await page.locator('select').nth(0).selectOption('year');
	await expect.poll(() => visibleNames(page)).toEqual(['Beta', 'America', 'Gamma']);
	await page.locator('select').nth(1).selectOption('desc');
	await expect.poll(() => visibleNames(page)).toEqual(['America', 'Beta', 'Gamma']);
	expect(failures).toEqual([]);
});

test('the monitored preset filters on the server and All restores', async ({ page }) => {
	await openLibrary(page);
	await page.getByRole('button', { name: 'Monitored', exact: true }).click();
	await expect(page.getByRole('region', { name: 'Posters' }).getByText('2 titles')).toBeVisible();
	await expect.poll(() => visibleNames(page)).toEqual(['America', 'Gamma']);
	await page.getByRole('button', { name: 'All', exact: true }).click();
	await expect(page.getByRole('region', { name: 'Posters' }).getByText('3 titles')).toBeVisible();
	await expect.poll(() => visibleNames(page)).toHaveLength(3);
});
